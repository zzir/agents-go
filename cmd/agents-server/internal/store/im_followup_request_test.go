package store

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestIMFollowupReceipts(t *testing.T) {
	ctx := t.Context()
	st, a, def, place := followupFixture(t, false)
	db := st.IM
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	a.Members = StringList{"U1"}
	check(db.SaveAccount(ctx, a, "********"))
	check(db.Verify(ctx, a))
	sess, err := st.Sessions.Get(ctx, def.SessionID)
	check(err)
	at := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	def.RunAt = &at
	claim := func(ts string) *IMRun {
		t.Helper()
		in := &IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", TS: ts, ThreadTS: def.ThreadTS, ChannelID: def.ChannelID, UserID: "U1"}
		check(db.Receive(ctx, in))
		conv, err := db.Attach(ctx, in, place, "thread", "")
		check(err)
		r := &IMRun{ID: NewID(), InboundID: in.ID, AccountID: a.ID, AgentConfigID: a.AgentConfigID, PlaceID: place.ID, Version: a.Version,
			SessionID: conv.SessionID, SessionGen: conv.SessionGen, ChannelID: in.ChannelID, ThreadTS: in.ThreadTS, Source: "slack",
			Initiator: in.UserID, Destination: "thread", Original: "Remind me: " + def.Brief}
		check(db.Claim(ctx, r))
		return r
	}
	// An owner-created schedule can use an arbitrary idempotency key.
	unlinked := claim("123.002")
	owner := *def
	owner.RequestID = unlinked.ID
	check(db.SaveSchedule(ctx, &owner, a.Version, MaxTriggersPerOwner))
	check(db.Settle(ctx, unlinked.ID, "completed", "", nil))

	first := claim("123.003")
	channel := *def
	channel.PostToChannel, channel.FixedMessage = true, true
	check(db.SaveRequestedFollowup(ctx, first, &channel))
	check(db.Settle(ctx, first.ID, "failed", "", nil))
	second := claim("123.004")
	check(db.SaveRequestedFollowup(ctx, second, def))
	check(db.Settle(ctx, second.ID, "completed", "", nil))

	runs, err := db.History(ctx, sess.ID)
	check(err)
	read := func() map[string]IMFollowupReceipt {
		t.Helper()
		rows, err := db.FollowupReceipts(ctx, sess, runs)
		check(err)
		if len(rows) != 2 {
			t.Fatal("expected only committed member requests", rows)
		}
		return rows
	}
	rows := read()
	if r := rows[first.ID]; r.Status != "scheduled" || !r.RunAt.Equal(at) || r.TimeZone != def.TimeZone || !r.FixedMessage || !r.PostToChannel || r.Message != def.Brief {
		t.Fatal("lost the committed reminder when the request failed", r)
	}
	if r := rows[second.ID]; r.Status != "scheduled" || r.FixedMessage || r.PostToChannel || r.Message != "" {
		t.Fatal("unexpected dynamic task details", r)
	}
	for _, mutate := range []func(*Session){
		func(s *Session) { s.OwnerID = NewID() },
		func(s *Session) { s.IMAccountID = NewID() },
		func(s *Session) { s.Gen = "other" },
		func(s *Session) { s.IMKind = "detached" },
	} {
		other := *sess
		mutate(&other)
		if rows, err := db.FollowupReceipts(ctx, &other, runs); err != nil || len(rows) != 0 {
			t.Fatal("receipt outside the source thread", rows, err)
		}
	}
	channel.Brief = "Private revision by the owner"
	check(db.SaveSchedule(ctx, &channel, a.Version, MaxTriggersPerOwner))
	if r := read()[first.ID]; r.Status != "scheduled" || r.Message != "" {
		t.Fatal("exposed a revised reminder as the original message", r)
	}
	check(db.DeleteSchedule(ctx, &channel))
	rows, err = db.FollowupReceipts(ctx, sess, []IMRun{*first})
	if err != nil || len(rows) != 1 || rows[first.ID].Status != "cancelled" || rows[first.ID].Message != "" {
		t.Fatal("expected only the requested run and its cancellation", rows, err)
	}

	due := at.Add(-time.Hour - time.Minute)
	def.RunAt = &due
	check(db.SaveSchedule(ctx, def, a.Version, MaxTriggersPerOwner))
	tick, _, err := db.EnqueueSchedule(ctx, def, due, "", imPauseKey)
	check(err)
	if r := read()[second.ID]; r.Status != "queued" || !r.RunAt.Equal(due) {
		t.Fatal("expected the revised time and current tick", r)
	}
	run := followupRun(a, tick, place)
	check(db.ClaimFollowup(ctx, tick, run))
	check(db.Settle(ctx, run.ID, "completed", "ok", []IMOutbound{{Kind: "reply", Text: "ok", Part: 1, Parts: 1}}))
	if r := read()[second.ID]; r.Status != "delivering" {
		t.Fatal("premature delivery confirmation", r)
	}
	send := func() *IMOutbound {
		t.Helper()
		posts, err := db.NextPosts(ctx, a.ID)
		check(err)
		if len(posts) != 1 {
			t.Fatal(posts)
		}
		check(db.Sending(ctx, &posts[0], a.Version))
		return &posts[0]
	}
	post := send()
	check(db.Receipt(ctx, post, "failed", "", "failed", 0))
	if r := read()[second.ID]; r.Status != "failed" {
		t.Fatal("lost the failed delivery", r)
	}
	check(db.ResolvePost(ctx, a, post.ID, post.Version+1, "retry", ""))
	check(db.Receipt(ctx, send(), "posted", "123.005", "", 0))
	if r := read()[second.ID]; r.Status != "posted" || r.Message != "" {
		t.Fatal("missing follow-up delivery receipt or exposed dynamic result", r)
	}
}

func TestIMFollowupRequesterScope(t *testing.T) {
	ctx := t.Context()
	st, a, def, place := followupFixture(t, false)
	db := st.IM
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	a.Members = StringList{"U1", "U2"}
	check(db.SaveAccount(ctx, a, "********"))
	check(db.Verify(ctx, a))
	in := &IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", TS: "123.002", ThreadTS: def.ThreadTS, ChannelID: def.ChannelID, UserID: "U1"}
	check(db.Receive(ctx, in))
	conv, err := db.Attach(ctx, in, place, "thread", "")
	check(err)
	run := &IMRun{ID: NewID(), InboundID: in.ID, AccountID: a.ID, AgentConfigID: a.AgentConfigID, PlaceID: place.ID, Version: a.Version,
		SessionID: conv.SessionID, SessionGen: conv.SessionGen, ChannelID: in.ChannelID, ThreadTS: in.ThreadTS, Source: "slack", Initiator: in.UserID, Destination: "thread"}
	check(db.Claim(ctx, run))
	at := time.Now().UTC().Truncate(time.Minute).Add(time.Hour)
	def.RunAt = &at
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			twin := *def
			if err := db.SaveRequestedFollowup(ctx, run, &twin); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	rows, err := db.RequestedFollowups(ctx, run)
	if err != nil || len(rows) != 1 || !rows[0].RunAt.Equal(at) || rows[0].Brief != "" {
		t.Fatal("duplicate or overexposed request", rows, err)
	}
	id := rows[0].ID
	for _, mutate := range []func(*IMRun){
		func(r *IMRun) { r.Initiator = "U2" },
		func(r *IMRun) { r.ThreadTS = "999.001" },
		func(r *IMRun) { r.SessionGen = "other" },
		func(r *IMRun) { r.AccountID = NewID() },
	} {
		other := *run
		mutate(&other)
		rows, err := db.RequestedFollowups(ctx, &other)
		if err != nil || len(rows) != 0 {
			t.Fatal("foreign request visible", rows, err)
		}
		if err := db.CancelRequestedFollowup(ctx, &other, id); err == nil {
			t.Fatal("foreign cancellation")
		}
	}
	different := *def
	different.PostToChannel = true
	if err := db.SaveRequestedFollowup(ctx, run, &different); !errors.Is(err, ErrIMConflict) {
		t.Fatal("replayed request changed destination", err)
	}
	different = *def
	different.Brief = "A second instruction"
	if err := db.SaveRequestedFollowup(ctx, run, &different); !errors.Is(err, ErrIMConflict) {
		t.Fatal("second request", err)
	}
	a.DMApprover, a.UnifiedApprovals = "U2", true
	for _, name := range []string{"schedule_followup", "cancel_followup"} {
		call := PendingToolCall{ToolName: name, Arguments: `{"brief":"sensitive"}`}
		if path, text, ok := run.DMReview(a, call); !ok || path != "" || text != "" {
			t.Fatal("expected private review without input", name, path, text, ok)
		}
		proactive := *run
		proactive.Proactive = true
		if _, _, ok := proactive.DMReview(a, call); ok {
			t.Fatal("offered review for an automatic turn")
		}
	}
	edited, err := db.GetSchedule(ctx, id)
	check(err)
	retargeted := *edited
	retargeted.PostToChannel = true
	if err := db.SaveSchedule(ctx, &retargeted, a.Version, MaxTriggersPerOwner); !errors.Is(err, ErrIMConflict) {
		t.Fatal("owner changed the delivery mode", err)
	}
	edited.Brief = "Owner's revised instruction"
	check(db.SaveSchedule(ctx, edited, a.Version, MaxTriggersPerOwner))
	if rows, err := db.RequestedFollowups(ctx, run); err != nil || len(rows) != 0 {
		t.Fatal("owner edit left member controls", rows, err)
	}
	if err := db.CancelRequestedFollowup(ctx, run, id); !errors.Is(err, ErrIMAccess) {
		t.Fatal("cancelled owner revision", err)
	}
	replay := *def
	if err := db.SaveRequestedFollowup(ctx, run, &replay); !errors.Is(err, ErrIMConflict) {
		t.Fatal("replayed owner revision", err)
	}
}

func TestIMFollowupTierLimits(t *testing.T) {
	ctx := t.Context()
	st, a, def, place := followupFixture(t, false)
	db := st.IM
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	a.TieredApprovals = true
	a.Members = StringList{"U1", "U2"}
	check(db.SaveAccount(ctx, a, "********"))
	check(db.Verify(ctx, a))
	at := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	def.RunAt = &at
	seq := 0
	var last IMSchedule
	add := func(member string, cancel, limited bool) {
		t.Helper()
		seq++
		in := &IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", TS: fmt.Sprintf("123.%03d", seq+1), ThreadTS: def.ThreadTS, ChannelID: def.ChannelID, UserID: member}
		check(db.Receive(ctx, in))
		conv, err := db.Attach(ctx, in, place, "thread", "")
		check(err)
		run := &IMRun{ID: NewID(), InboundID: in.ID, AccountID: a.ID, AgentConfigID: a.AgentConfigID, PlaceID: place.ID, Version: a.Version,
			SessionID: conv.SessionID, SessionGen: conv.SessionGen, ChannelID: in.ChannelID, ThreadTS: in.ThreadTS, Source: "slack", Initiator: member, Destination: "thread"}
		check(db.Claim(ctx, run))
		task := *def
		err = db.SaveRequestedFollowup(ctx, run, &task)
		if limited {
			if !errors.Is(err, ErrIMFollowupLimit) {
				t.Fatal("missing limit", seq, err)
			}
		} else {
			check(err)
			last = task
			twin := *def
			check(db.SaveRequestedFollowup(ctx, run, &twin))
			if cancel {
				check(db.CancelRequestedFollowup(ctx, run, task.ID))
			}
		}
		check(db.Settle(ctx, run.ID, "completed", "", nil))
	}
	for range 6 {
		add("U1", true, false)
	}
	for range 4 {
		add("U1", false, false)
	}
	add("U1", false, true)
	for range 5 {
		add("U2", false, false)
	}
	add("U2", false, true)
	// Workbench ownership releases the pending slot but not the hourly charge.
	for range 5 {
		last.Brief = "Owner's task"
		check(db.SaveSchedule(ctx, &last, a.Version, MaxTriggersPerOwner))
		add("U2", false, false)
	}
	last.Brief = "Owner's task"
	check(db.SaveSchedule(ctx, &last, a.Version, MaxTriggersPerOwner))
	add("U2", false, true)
}

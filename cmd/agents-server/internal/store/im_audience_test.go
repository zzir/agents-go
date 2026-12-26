package store

import (
	"errors"
	"testing"
	"time"
)

func TestIMAudienceChangeArchivesOnlyAffectedThreads(t *testing.T) {
	for _, tc := range []struct {
		name string
		dm   bool
		edit func(*IMAccount)
		keep bool
	}{
		{"response mode", false, func(a *IMAccount) { a.ResponseMode = "active" }, true},
		{"add member", false, func(a *IMAccount) { a.Members = append(a.Members, "U3") }, true},
		{"remove member", false, func(a *IMAccount) { a.Members = StringList{"U1"} }, false},
		{"remove channel", false, func(a *IMAccount) { a.Channels = StringList{"C2"} }, false},
		{"keep channel", false, func(a *IMAccount) { a.Channels = StringList{"C1"} }, true},
		{"keep DM", true, func(a *IMAccount) { a.Members = StringList{"U1"} }, true},
		{"remove DM", true, func(a *IMAccount) { a.Members = StringList{"U2"} }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			st, a, thread, place := followupFixture(t, tc.dm)
			db := st.IM
			save := func() {
				t.Helper()
				if err := db.SaveAccount(ctx, a, "mask"); err != nil {
					t.Fatal(err)
				}
				if err := db.Verify(ctx, a); err != nil {
					t.Fatal(err)
				}
			}
			a.Members = StringList{"U1", "U2"}
			a.Description = "Arithmetic"
			applyTestBehavior(t, db, a)
			save()
			post := &IMOutbound{ID: NewID(), AccountID: a.ID, ChannelID: place.ChannelID, ThreadTS: thread.ThreadTS,
				SessionID: thread.SessionID, Kind: "reply", Status: "posted", PostedTS: "123.002"}
			if _, err := db.db.NewInsert().Model(post).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			tc.edit(a)
			if a.ResponseMode == "active" {
				applyTestBehavior(t, db, a)
			}
			save()
			sess, err := st.Sessions.Get(ctx, thread.SessionID)
			if err != nil || sess.Detached() == tc.keep || sess.Hidden {
				t.Fatal("transcript access", sess, err)
			}
			replies, err := db.AttachedReplies(ctx, a.ID, place.ChannelID, thread.ThreadTS, []string{post.PostedTS})
			if err != nil || (len(replies) == 1) != tc.keep {
				t.Fatal("unexpected reply visibility", replies, err)
			}
			if tc.keep {
				return
			}
			if _, err := db.Conversation(ctx, thread.SessionID); !errors.Is(err, ErrNotFound) {
				t.Fatal("old thread still attached", err)
			}
			scopes, err := st.Memories.ChatMemoryScopes(ctx, a.OwnerID)
			if err != nil || len(scopes) != 1 || scopes[0].ID != place.ID || scopes[0].ChannelID != "" {
				t.Fatal("missing or still bound memory scope", scopes, err)
			}
			a.Channels, a.Members = nil, StringList{"U1", "U2"}
			save()
			in := &IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", TS: "123.003", ThreadTS: thread.ThreadTS, ChannelID: place.ChannelID, DM: tc.dm, UserID: "U1"}
			if err := db.Receive(ctx, in); err != nil {
				t.Fatal(err)
			}
			next := &IMPlace{AccountID: a.ID, ChannelID: place.ChannelID, DM: tc.dm, UserID: place.UserID}
			conv, err := db.Attach(ctx, in, next, "new thread", "")
			if err != nil || conv.SessionID == thread.SessionID || conv.PlaceID == place.ID {
				t.Fatal("restoring access revived prior context", conv, err)
			}
		})
	}
}

func TestIMLateScheduleReceiptAfterAudienceChange(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	db := st.IM
	def := &IMSchedule{OwnerID: a.OwnerID, AccountID: a.ID, Name: "Standup", Schedule: "0 9 * * *", Brief: "news", Enabled: true, ChannelID: "C1", AllowRelay: true}
	if err := db.SaveSchedule(ctx, def, a.Version, 50); err != nil {
		t.Fatal(err)
	}
	tick, queued, err := db.EnqueueSchedule(ctx, def, time.Now(), NewID(), "im_pause_proactive")
	if err != nil || !queued {
		t.Fatal(tick, err)
	}
	r, err := db.BeginSchedule(ctx, tick)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Settle(ctx, r.ID, "completed", "news", []IMOutbound{
		{Kind: "reply", Text: "news", Part: 1, Parts: 2},
		{Kind: "reply", Text: "details", Part: 2, Parts: 2},
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := db.NextPosts(ctx, a.ID)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	post := &rows[0]
	if err := db.Sending(ctx, post, a.Version); err != nil {
		t.Fatal(err)
	}
	a.Channels = StringList{"C2"}
	if err := db.SaveAccount(ctx, a, "mask"); err != nil {
		t.Fatal(err)
	}
	if err := db.Receipt(ctx, post, "posted", "123.001", "", 0); err != nil {
		t.Fatal(err)
	}
	if sess, err := st.Sessions.Get(ctx, r.SessionID); err != nil || sess.Hidden || !sess.Detached() {
		t.Fatal("late confirmation should preserve a read-only transcript", sess, err)
	}
	if _, err := db.Conversation(ctx, r.SessionID); !errors.Is(err, ErrNotFound) {
		t.Fatal("late confirmation revived a thread", err)
	}
	if current, err := db.GetScheduleRun(ctx, tick.ID); err != nil || current.Status != "abandoned" {
		t.Fatal("late receipt reopened the remaining fragments", current, err)
	}
}

func TestIMArchivedDeliveryIsolation(t *testing.T) {
	for _, phase := range []string{"pending", "failed", "unknown", "late failure", "late retry"} {
		t.Run(phase, func(t *testing.T) {
			ctx := t.Context()
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			st, a := testIMAccount(t)
			db := st.IM
			a.Members = StringList{"U1", "U2"}
			check(db.SaveAccount(ctx, a, "mask"))
			check(db.Verify(ctx, a))
			reply := func(ts, text string) *IMOutbound {
				t.Helper()
				in := &IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", UserID: "U1", ChannelID: "C1", TS: ts, ThreadTS: "3.001", Text: "question"}
				check(db.Receive(ctx, in))
				place := &IMPlace{AccountID: a.ID, ChannelID: "C1"}
				thread, err := db.Attach(ctx, in, place, "thread", "")
				check(err)
				r := &IMRun{ID: NewID(), AccountID: a.ID, Version: a.Version, AgentConfigID: a.AgentConfigID, SessionID: thread.SessionID, SessionGen: thread.SessionGen, PlaceID: place.ID,
					ChannelID: place.ChannelID, ThreadTS: thread.ThreadTS, InboundID: in.ID, Initiator: in.UserID, Source: "slack", Generation: in.Generation, Destination: "thread"}
				check(db.Claim(ctx, r))
				check(db.Settle(ctx, r.ID, "completed", text, []IMOutbound{{Kind: "reply", Text: text, Part: 1, Parts: 1}}))
				posts, err := db.NextPosts(ctx, a.ID)
				if err != nil || len(posts) != 1 || posts[0].Text != text {
					t.Fatal("unexpected thread head", posts, err)
				}
				return &posts[0]
			}
			p := reply("3.001", "previous audience")
			if phase != "pending" {
				check(db.Sending(ctx, p, a.Version))
			}
			if phase == "failed" || phase == "unknown" {
				check(db.Receipt(ctx, p, phase, "", "lost", 0))
			}
			a.Members = StringList{"U1"}
			check(db.SaveAccount(ctx, a, "mask"))
			check(db.Verify(ctx, a))
			switch phase {
			case "late failure":
				check(db.Receipt(ctx, p, "failed", "", "rejected", 0))
			case "late retry":
				check(db.Receipt(ctx, p, "pending", "", "rate limited", time.Second))
			}
			history, err := db.Deliveries(ctx, a.ID, p.SessionID)
			if err != nil || len(history) != 1 || !history[0].Archived {
				t.Fatal("missing archived receipt", history, err)
			}
			old := history[0]
			if phase == "unknown" && old.Status != "unknown" || phase != "unknown" && old.Status != "cancelled" {
				t.Fatal("unexpected archived status", old.Status)
			}
			if err := db.ResolvePost(ctx, a, old.ID, old.Version, "retry", ""); !errors.Is(err, ErrIMConflict) {
				t.Fatal("retry of archived reply", err)
			}
			if busy, err := db.ThreadBusy(ctx, a.ID, p.ChannelID, p.ThreadTS); err != nil || busy {
				t.Fatal("old receipt blocks new request", err)
			}
			if fresh := reply("3.003", "new audience"); fresh.SessionID == old.SessionID {
				t.Fatal("fresh request reused archived session")
			}
			if phase == "unknown" {
				check(db.ResolvePost(ctx, a, old.ID, old.Version, "posted", "3.002"))
			}
		})
	}
}

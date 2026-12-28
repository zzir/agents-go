package store

import (
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestIMApprovalClaimAndStaleClick(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	db := st.IM
	a.Approvers = StringList{"U2"}
	if err := db.SaveAccount(ctx, a, "********"); err != nil {
		t.Fatal(err)
	}
	if err := db.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	in := &IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", ChannelID: "C", ThreadTS: "100.001", TS: "100.001", UserID: "U1"}
	if err := db.Receive(ctx, in); err != nil {
		t.Fatal(err)
	}
	place := &IMPlace{AccountID: a.ID, ChannelID: in.ChannelID, Name: "public"}
	thread, err := db.Attach(ctx, in, place, "topic", "")
	if err != nil {
		t.Fatal(err)
	}
	run := &IMRun{ID: NewID(), SessionID: thread.SessionID, SessionGen: thread.SessionGen, AccountID: a.ID, PlaceID: place.ID,
		AgentConfigID: a.AgentConfigID, InboundID: in.ID, Source: "slack", Destination: "thread", Initiator: in.UserID, ChannelID: in.ChannelID, ThreadTS: in.ThreadTS, Version: a.Version}
	if err := db.Claim(ctx, run); err != nil {
		t.Fatal(err)
	}
	pause := func(ids ...string) (*IMRun, IMDecision) {
		t.Helper()
		version := NewID()
		var posts []IMOutbound
		var calls []PendingToolCall
		for i, id := range ids {
			calls = append(calls, PendingToolCall{ToolCallID: id, ToolName: "exec_command", ApprovalID: version})
			posts = append(posts, IMOutbound{Kind: "approval", Text: "run a command", Part: i + 1, Parts: len(ids), Approval: &IMApproval{ApprovalID: version, CallID: id, Buttons: true}})
		}
		raw, _ := json.Marshal(calls)
		if err := st.PendingApprovals.Save(ctx, &PendingApproval{RunID: run.ID, SessionID: run.SessionID, State: "{}", ToolCalls: raw}); err != nil {
			t.Fatal(err)
		}
		p, err := st.PendingApprovals.Get(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Settle(ctx, run.ID, "paused", "", posts); err != nil {
			t.Fatal(err)
		}
		r, err := db.GetRun(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r, IMDecision{Pending: p, Call: calls[0], Approve: true}
	}
	send := func(ts string) (*IMOutbound, *IMInbound) {
		t.Helper()
		posts, err := db.NextPosts(ctx, a.ID)
		if err != nil || len(posts) != 1 {
			t.Fatalf("posts %+v %v", posts, err)
		}
		p := &posts[0]
		token, err := db.ThreadApprovalToken(ctx, p)
		if err != nil || token == "" {
			t.Fatal("missing approval token", err)
		}
		if err := db.Sending(ctx, p, a.Version); err != nil {
			t.Fatal(err)
		}
		click := &IMInbound{AccountID: a.ID, Version: a.Version, EventType: "action", ActionID: "approve", ActionValue: token, MessageTS: ts, ThreadTS: run.ThreadTS, ChannelID: run.ChannelID, UserID: "U2", TS: "action:" + ts}
		if err := db.Receive(ctx, click); err != nil {
			t.Fatal(err)
		}
		return p, click
	}
	r, d := pause("same", "other")
	p, click := send("101.001")
	if _, err := db.ApprovalForClick(ctx, a, click); !errors.Is(err, ErrIMConflict) {
		t.Fatal("click before receipt", err)
	}
	if err := db.Receipt(ctx, p, "unknown", "", "lost", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ApprovalForClick(ctx, a, click); !errors.Is(err, ErrIMConflict) {
		t.Fatal("unknown send accepted", err)
	}
	p, err = getByID[IMOutbound](ctx, db.db, "post", p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Receipt(ctx, p, "posted", click.MessageTS, "verified", 0); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"team", "app", "version", "account", "approver", "thread", "channel", "message", "token"} {
		account, c := *a, *click
		switch field {
		case "team":
			account.TeamID = "other"
		case "app":
			account.AppID = "other"
		case "version":
			c.Version++
		case "account":
			c.AccountID = NewID()
		case "approver":
			c.UserID = "U1"
		case "thread":
			c.ThreadTS = "200.001"
		case "channel":
			c.ChannelID = "foreign"
		case "message":
			c.MessageTS = "102.001"
		case "token":
			c.ActionValue = "incorrect"
		}
		if _, err := db.ApprovalForClick(ctx, &account, &c); err == nil {
			t.Errorf("wrong %s accepted", field)
		}
	}
	card, err := db.ApprovalForClick(ctx, a, click)
	if err != nil || card.ApprovalID != d.Call.ApprovalID || card.CallID != d.Call.ToolCallID {
		t.Fatal(card, err)
	}
	sibling, second := send("101.002")
	if err := db.Receipt(ctx, sibling, "posted", second.MessageTS, "", 0); err != nil {
		t.Fatal(err)
	}
	expired := d
	expired.Click = click
	expired.ExpiresAt = time.Now().Add(-time.Second)
	if err := db.Resume(ctx, r, expired); !errors.Is(err, ErrNotFound) {
		t.Fatal("accepted expired approval", err)
	}
	wrong := d
	wrong.Approve = false
	wrong.Click = click
	if err := db.Resume(ctx, r, wrong); !errors.Is(err, ErrNotFound) {
		t.Fatal("mismatched action accepted", err)
	}
	var won atomic.Int32
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			attempt := d
			if i%2 == 0 {
				attempt.Click = click
			}
			if err := db.Resume(ctx, r, attempt); err == nil {
				won.Add(1)
			} else if !errors.Is(err, ErrNotFound) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Fatalf("%d claims won", won.Load())
	}
	if _, err := st.PendingApprovals.Get(ctx, r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("old state survived", err)
	}
	if _, err := db.ApprovalForClick(ctx, a, second); !errors.Is(err, ErrNotFound) {
		t.Fatal("sibling survived", err)
	}
	updates, err := db.CardUpdates(ctx, a)
	if err != nil || len(updates) != 2 {
		t.Fatal(updates, err)
	}
	for _, u := range updates {
		if (u.PostedTS == click.MessageTS && u.Status != "approved") || (u.PostedTS == second.MessageTS && u.Status != "replaced") {
			t.Fatal(u)
		}
		if err := db.CardUpdated(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	next, newDecision := pause("same")
	if next.Pause != r.Pause+1 {
		t.Fatal(next)
	}
	if err := db.Resume(ctx, next, d); !errors.Is(err, ErrNotFound) {
		t.Fatal("old workbench action took new pause", err)
	}
	newDecision.Click = click
	if err := db.Resume(ctx, next, newDecision); !errors.Is(err, ErrNotFound) {
		t.Fatal("old button took new pause", err)
	}
	post, third := send("101.003")
	if third.ActionValue == click.ActionValue {
		t.Fatal("token reused")
	}
	if err := db.Settle(ctx, run.ID, "expired", "", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Receipt(ctx, post, "posted", third.MessageTS, "", 0); err != nil {
		t.Fatal(err)
	}
	updates, err = db.CardUpdates(ctx, a)
	if err != nil || len(updates) != 1 || updates[0].Status != "expired" || updates[0].PostedTS != third.MessageTS {
		t.Fatal("receipt after expiry", updates, err)
	}
	if err := db.SweepIM(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if exists, err := db.db.NewSelect().Model((*IMInbound)(nil)).Where("id=?", in.ID).Exists(ctx); err != nil || exists {
		t.Fatal("retained expired inbound", err)
	}
	if history, err := db.History(ctx, run.SessionID); err != nil || len(history) != 1 || history[0].Status != "expired" {
		t.Fatal("approval expiry missing from run history", history, err)
	}
}

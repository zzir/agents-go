package store

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/uptrace/bun"
)

type dmApprovalCase struct {
	db       *IMStore
	account  *IMAccount
	run      *IMRun
	decision IMDecision
	dm       *IMOutbound
	click    *IMInbound
}

// U1 asks in D1. U2 can review only by DM. U3 can review only in shared conversations.
func dmApprovalFixture(t *testing.T, buttons bool) dmApprovalCase {
	t.Helper()
	ctx := t.Context()
	st, a := testIMAccount(t)
	db := st.IM
	a.Members, a.Approvers, a.DMApprover = StringList{"U1"}, StringList{"U3"}, " U2 "
	if err := db.SaveAccount(ctx, a, "mask"); err != nil {
		t.Fatal(err)
	}
	if err := db.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	a, err := db.CheckAccount(ctx, a.ID, a.Version)
	if err != nil || a.DMApprover != "U2" {
		t.Fatal("DM reviewer missing after reload", err)
	}
	in := &IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", DM: true, ChannelID: "D1", UserID: "U1", ThreadTS: "100.001", TS: "100.001"}
	if err := db.Receive(ctx, in); err != nil {
		t.Fatal(err)
	}
	place := &IMPlace{AccountID: a.ID, ChannelID: in.ChannelID, UserID: in.UserID, DM: true}
	thread, err := db.Attach(ctx, in, place, "topic", "")
	if err != nil {
		t.Fatal(err)
	}
	r := &IMRun{ID: NewID(), SessionID: thread.SessionID, SessionGen: thread.SessionGen, AccountID: a.ID, PlaceID: place.ID,
		AgentConfigID: a.AgentConfigID, InboundID: in.ID, Source: "slack", Destination: "thread", Initiator: in.UserID, ChannelID: in.ChannelID, ThreadTS: in.ThreadTS, Version: a.Version}
	if err := db.Claim(ctx, r); err != nil {
		t.Fatal(err)
	}
	call := PendingToolCall{ToolCallID: "one", ApprovalID: NewID(), ToolName: "memory_view"}
	raw, _ := json.Marshal([]PendingToolCall{call})
	if err := st.PendingApprovals.Save(ctx, &PendingApproval{RunID: r.ID, SessionID: r.SessionID, State: "{}", ToolCalls: raw}); err != nil {
		t.Fatal(err)
	}
	pending, err := st.PendingApprovals.Get(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	card := &IMApproval{ApprovalID: call.ApprovalID, CallID: call.ToolCallID, DMText: "review", DMButtons: buttons}
	if err := db.Settle(ctx, r.ID, "paused", "", []IMOutbound{{Kind: "approval", Text: "waiting", Approval: card}}); err != nil {
		t.Fatal(err)
	}
	r, err = db.GetRun(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	posts, err := db.NextPosts(ctx, a.ID)
	if err != nil || len(posts) != 2 {
		t.Fatal("expected independent deliveries", posts, err)
	}
	original, dm := &posts[0], &posts[1]
	if original.Kind == "approval_dm" {
		original, dm = dm, original
	}
	if original.Kind != "approval" || original.ChannelID != "D1" || original.Text != "waiting" ||
		dm.Kind != "approval_dm" || dm.UserID != "U2" || dm.ChannelID != "" || dm.ThreadTS != "" || dm.Text != "review" {
		t.Fatal("wrong audience", posts)
	}
	if err := db.Sending(ctx, original, a.Version); err != nil {
		t.Fatal(err)
	}
	if err := db.Receipt(ctx, original, "posted", "101.001", "", 0); err != nil {
		t.Fatal(err)
	}
	token, _, err := db.DMApprovalForPost(ctx, dm)
	if err != nil || (token != "") != buttons || token == card.Token {
		t.Fatal("invalid DM capability", err)
	}
	dm.ChannelID = "D2"
	if err := db.Sending(ctx, dm, a.Version); err != nil {
		t.Fatal(err)
	}
	click := &IMInbound{AccountID: a.ID, Version: a.Version, EventType: "action", ActionID: "approve", ActionValue: token,
		DM: true, ChannelID: dm.ChannelID, UserID: dm.UserID, ThreadTS: "102.001", MessageTS: "102.001", TS: "action:102.001"}
	return dmApprovalCase{db, a, r, IMDecision{Pending: pending, Call: call, Approve: true}, dm, click}
}

func TestIMApprovalDMRequiresOriginalPause(t *testing.T) {
	ctx := t.Context()
	f := dmApprovalFixture(t, true)
	replacement := f.decision.Call
	replacement.ApprovalID = NewID()
	raw, err := json.Marshal([]PendingToolCall{replacement})
	if err != nil {
		t.Fatal(err)
	}
	p := *f.decision.Pending
	p.ToolCalls = raw
	if err := NewPendingApprovalStore(f.db.db.(*bun.DB)).Save(ctx, &p); err != nil {
		t.Fatal(err)
	}
	if token, call, err := f.db.DMApprovalForPost(ctx, f.dm); !errors.Is(err, ErrNotFound) || token != "" || call != nil {
		t.Fatal("a replacement using the same call ID must not reach the old DM", err)
	}
}

func TestIMApprovalDMRevocation(t *testing.T) {
	ctx := t.Context()
	f := dmApprovalFixture(t, true)
	if err := f.db.Receipt(ctx, f.dm, "posted", f.click.MessageTS, "", 0); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*IMInbound){
		func(c *IMInbound) { c.UserID = "U1" },
		func(c *IMInbound) { c.UserID = "U3" },
		func(c *IMInbound) { c.ChannelID = "D1" },
		func(c *IMInbound) { c.ThreadTS = f.run.ThreadTS },
		func(c *IMInbound) { c.MessageTS, c.ThreadTS = "103.001", "103.001" },
	} {
		c := *f.click
		change(&c)
		if _, err := f.db.ApprovalForClick(ctx, f.account, &c); err == nil {
			t.Error("accepted forged DM click", c.UserID, c.ChannelID, c.ThreadTS)
		}
	}
	next := *f.account
	next.DMApprover = "U2,U3"
	if err := f.db.SaveAccount(ctx, &next, "mask"); !errors.Is(err, ErrIMAccess) {
		t.Fatal("accepted multiple DM reviewers", err)
	}
	if _, err := f.db.ApprovalForClick(ctx, f.account, f.click); err != nil {
		t.Fatal(err)
	}
	next.DMApprover = ""
	if err := f.db.SaveAccount(ctx, &next, "mask"); err != nil {
		t.Fatal(err)
	}
	if rows, err := f.db.IMAccounts(ctx); err != nil || len(rows) != 1 || rows[0].DMApprover != "" {
		t.Fatal("revoked reviewer still listed", err)
	}
	if _, err := f.db.ApprovalForClick(ctx, f.account, f.click); err == nil {
		t.Fatal("stale connection retained its reviewer")
	}
}

func TestIMApprovalDMOneDecision(t *testing.T) {
	ctx := t.Context()
	f := dmApprovalFixture(t, true)
	if err := f.db.Receipt(ctx, f.dm, "posted", f.click.MessageTS, "", 0); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Receive(ctx, f.click); err != nil {
		t.Fatal(err)
	}
	dm, owner := f.decision, f.decision
	dm.Click, owner.Approve = f.click, false
	result := make(chan error, 1)
	go func() { result <- f.db.Resume(ctx, f.run, dm) }()
	webErr := f.db.Resume(ctx, f.run, owner)
	dmErr := <-result
	status, actor := "approved", "U2"
	switch {
	case webErr == nil && errors.Is(dmErr, ErrNotFound):
		status, actor = "rejected", f.account.OwnerID
	case dmErr != nil || !errors.Is(webErr, ErrNotFound):
		t.Fatal("expected exactly one decision", webErr, dmErr)
	}
	var card IMApproval
	if err := f.db.db.NewSelect().Model(&card).Where("run_id=?", f.run.ID).Scan(ctx); err != nil || card.DecidedBy != actor {
		t.Fatal("wrong decision maker", card.DecidedBy, err)
	}
	if _, err := f.db.ApprovalForClick(ctx, f.account, f.click); !errors.Is(err, ErrNotFound) {
		t.Fatal("stale button after decision", err)
	}
	updates, err := f.db.CardUpdates(ctx, f.account)
	if err != nil || len(updates) != 2 {
		t.Fatal(updates, err)
	}
	for _, u := range updates {
		if u.Status != status || u.Direct != (u.ChannelID == "D2") || u.Direct != (u.PostedTS == f.click.MessageTS) {
			t.Fatal("inconsistent decision", u)
		}
		if err := f.db.CardUpdated(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	if left, err := f.db.CardUpdates(ctx, f.account); err != nil || len(left) != 0 {
		t.Fatal("unacknowledged edits", left, err)
	}
}

func TestIMApprovalDMRetry(t *testing.T) {
	ctx := t.Context()
	f := dmApprovalFixture(t, true)
	if err := f.db.Receipt(ctx, f.dm, "pending", "", "rate limited", 0); err != nil {
		t.Fatal(err)
	}
	posts, err := f.db.NextPosts(ctx, f.account.ID)
	if err != nil || len(posts) != 1 || posts[0].ID != f.dm.ID || posts[0].ChannelID != "D2" {
		t.Fatal("retry lost its audience", posts, err)
	}
	wrong := posts[0]
	wrong.ChannelID = "D3"
	if err := f.db.Sending(ctx, &wrong, f.account.Version); err == nil {
		t.Fatal("retry changed DM")
	}
	if err := f.db.Sending(ctx, &posts[0], f.account.Version); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Receipt(ctx, &posts[0], "posted", f.click.MessageTS, "", 0); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Receive(ctx, f.click); err != nil {
		t.Fatal(err)
	}
	f.decision.Click = f.click
	if err := f.db.Resume(ctx, f.run, f.decision); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Settle(ctx, f.run.ID, "completed", "answer", []IMOutbound{{Kind: "reply", Text: "answer"}}); err != nil {
		t.Fatal(err)
	}
	if out, err := f.db.NextPosts(ctx, f.account.ID); err != nil || len(out) != 1 || out[0].ChannelID != "D1" || out[0].ThreadTS != f.run.ThreadTS {
		t.Fatal("result should stay with the requester", out, err)
	}
}

func TestIMApprovalDMLateReceipt(t *testing.T) {
	ctx := t.Context()
	f := dmApprovalFixture(t, false)
	if err := f.db.Receipt(ctx, f.dm, "unknown", "", "timeout", 0); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Settle(ctx, f.run.ID, "expired", "", nil); err != nil {
		t.Fatal(err)
	}
	checks, err := f.db.ReceiptChecks(ctx, f.account.ID, "")
	if err != nil || len(checks) != 1 || checks[0].ID != f.dm.ID {
		t.Fatal("lost DM receipt", checks, err)
	}
	if err := f.db.Receipt(ctx, &checks[0], "posted", f.click.MessageTS, "verified", 0); err != nil {
		t.Fatal(err)
	}
	if err := NewSessionStore(f.db.db.(*bun.DB)).Delete(ctx, f.run.SessionID); err != nil {
		t.Fatal(err)
	}
	if edits, err := f.db.CardUpdates(ctx, f.account); err != nil || len(edits) != 2 || edits[0].Status != "expired" || edits[1].Status != "expired" {
		t.Fatal("late notice did not expire", edits, err)
	}
}

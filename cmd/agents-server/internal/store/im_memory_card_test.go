package store

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/agents/tasks"
)

func TestIMMemoryApprovalRace(t *testing.T) {
	ctx := t.Context()
	st, r := memoryReviewRun(t, "U1")
	db := st.IM
	a, err := db.CheckAccount(ctx, r.AccountID, r.Version)
	if err != nil || !a.UnifiedApprovals {
		t.Fatal("missing reviewer grant", err)
	}
	if err := db.ProposeMemory(ctx, r, "one", "memory_append", `{"path":"session/report","text":"new"}`); err != nil {
		t.Fatal(err)
	}
	if err := db.QueueMemoryReviews(ctx, a); err != nil {
		t.Fatal(err)
	}
	if posts, err := db.NextPosts(ctx, a.ID); err != nil || len(posts) != 0 {
		t.Fatal("early DM", err)
	}
	p := deliverMemoryReply(t, db, r)[0]
	for range 2 {
		if err := db.QueueMemoryReviews(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	posts, err := db.NextPosts(ctx, a.ID)
	if err != nil || len(posts) != 1 || posts[0].Kind != "approval_dm" {
		t.Fatal("missing review", err)
	}
	post := &posts[0]
	token, _, err := db.DMApprovalForPost(ctx, post)
	if err != nil || token == "" {
		t.Fatal("no button", err)
	}
	post.ChannelID = "D1"
	if err := db.Sending(ctx, post, a.Version); err != nil {
		t.Fatal(err)
	}
	click := &IMInbound{AccountID: a.ID, Version: a.Version, EventType: "action", DM: true, ActionID: "approve", ActionValue: token, MessageTS: "5.001", ChannelID: "D1", ThreadTS: "5.001", TS: "action:6.001", UserID: "U1"}
	if _, err := db.ApprovalForClick(ctx, a, click); !errors.Is(err, ErrIMConflict) {
		t.Fatal("accepted before receipt", err)
	}
	if err := db.Receipt(ctx, post, "posted", click.MessageTS, "", 0); err != nil {
		t.Fatal(err)
	}
	if err := db.Receive(ctx, click); err != nil {
		t.Fatal(err)
	}
	card, err := db.ApprovalForClick(ctx, a, click)
	if err != nil || card.ApprovalID != p.ID {
		t.Fatal("wrong proposal", err)
	}
	for _, mutate := range []func(*IMInbound){
		func(c *IMInbound) { c.ChannelID = "D2" }, func(c *IMInbound) { c.UserID = "U2" }, func(c *IMInbound) { c.MessageTS = "5.002" },
		func(c *IMInbound) { c.ActionValue = "different" }, func(c *IMInbound) { c.AccountID = NewID() }, func(c *IMInbound) { c.Version++ },
		func(c *IMInbound) { c.ID = NewID() }, func(c *IMInbound) { c.ThreadTS = "5.003" },
	} {
		c := *click
		mutate(&c)
		if err := db.DecideSlackMemory(ctx, a, card, &c, true); err == nil {
			t.Fatal("invalid decision accepted")
		}
	}
	if err := db.DecideSlackMemory(ctx, a, card, click, false); err == nil {
		t.Fatal("changed click meaning")
	}
	var wg sync.WaitGroup
	var winner atomic.Int32
	for i := range 6 {
		wg.Go(func() {
			var err error
			if i%2 == 0 {
				err = db.DecideSlackMemory(ctx, a, card, click, true)
			} else {
				err = db.DecideMemoryProposal(ctx, a.OwnerID, p.ID, false, "")
			}
			if err == nil {
				if !winner.CompareAndSwap(0, int32(i+1)) {
					t.Error("duplicate decision")
				}
			} else if !errors.Is(err, ErrNotFound) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if winner.Load() == 0 {
		t.Fatal("no decision")
	}
	approved := winner.Load()%2 == 1
	row, err := st.Memories.GetByKey(ctx, p.Scope, "report")
	if approved && (err != nil || row.Content != "new") || !approved && !errors.Is(err, ErrNotFound) {
		t.Fatal("wrong file state", err)
	}
	updates, err := db.CardUpdates(ctx, a)
	if err != nil || len(updates) != 1 || !updates[0].Memory || !updates[0].Direct || updates[0].Status != map[bool]string{true: "approved", false: "rejected"}[approved] {
		t.Fatal("wrong DM state", updates, err)
	}
	for _, sid := range []string{"", p.SessionID} {
		rows, err := db.Deliveries(ctx, a.ID, sid)
		if err != nil || len(rows) != 3 || rows[0].ApprovalStatus != updates[0].Status || rows[1].ApprovalStatus != "" {
			t.Fatal("decision missing from delivery list", err)
		}
	}
	if _, err := db.ApprovalForClick(ctx, a, click); err == nil {
		t.Fatal("replayed decision")
	}
}

func TestIMMemoryApprovalExpiry(t *testing.T) {
	ctx := t.Context()
	st, r := memoryReviewRun(t, "U1")
	db := st.IM
	a, err := db.GetAccount(ctx, r.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"one", "two"} {
		if err := db.ProposeMemory(ctx, r, id, "memory_write", `{"path":"session/notes","text":"example"}`); err != nil {
			t.Fatal(err)
		}
	}
	rows := deliverMemoryReply(t, db, r)
	if count, first, err := db.MemoryReviewSummary(ctx, a.OwnerID, a.ID); err != nil || count != 2 || first == nil || !first.Equal(rows[0].ExpiresAt) {
		t.Fatal("expected two independent decisions", count, first, err)
	}
	if err := db.QueueMemoryReviews(ctx, a); err != nil {
		t.Fatal(err)
	}
	posts, err := db.NextPosts(ctx, a.ID)
	if err != nil || len(posts) != 2 {
		t.Fatal("missing cards", err)
	}
	for _, post := range posts {
		proposal, err := db.MemoryReviewForPost(ctx, a, &post)
		if err != nil {
			t.Fatal(err)
		}
		if proposal.ID != rows[0].ID {
			continue
		}
		token, _, err := db.DMApprovalForPost(ctx, &post)
		if err != nil || token == "" {
			t.Fatal(err)
		}
		post.ChannelID = "D1"
		if err := db.Sending(ctx, &post, a.Version); err != nil {
			t.Fatal(err)
		}
		if err := db.Receipt(ctx, &post, "posted", "5.001", "", 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.DecideMemoryProposal(ctx, a.OwnerID, rows[1].ID, false, ""); err != nil {
		t.Fatal(err)
	}
	if posts, err := db.NextPosts(ctx, a.ID); err != nil || len(posts) != 0 {
		t.Fatal("sent a decided proposal", err)
	}
	if _, err := db.db.NewUpdate().Model(&rows[0]).WherePK().Set("expires_at=?", time.Now().UTC().Add(-time.Minute)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	updates, err := db.CardUpdates(ctx, a)
	if err != nil || len(updates) != 1 || updates[0].Status != "expired" {
		t.Fatal("stale card", updates, err)
	}
	if count, first, err := db.MemoryReviewSummary(ctx, a.OwnerID, a.ID); err != nil || count != 0 || first != nil {
		t.Fatal("expired proposal still counted", count, first, err)
	}
	if err := db.DecideMemoryProposal(ctx, a.OwnerID, rows[0].ID, true, ""); !errors.Is(err, ErrNotFound) {
		t.Fatal("expired proposal", err)
	}
}

func TestIMMemoryDMPreviewIsolation(t *testing.T) {
	p := IMMemoryProposal{ToolName: "memory_append", Scope: MemoryScope{Kind: "chat"},
		Change:  memory.Change{Key: "notes", Op: "append", Text: "added", Expected: []memory.Version{{Key: "notes", Version: "old"}}},
		Preview: MemoryPreview{Path: "chat/notes", Before: "private", After: "privateadded"}}
	if path, text, ok := p.SlackPreview(); !ok || text != "added" || path != "chat/notes" {
		t.Fatal("append disclosed previous content")
	}
	for _, mutate := range []func(*IMMemoryProposal){
		func(p *IMMemoryProposal) { p.Change.Expected = nil }, func(p *IMMemoryProposal) { p.Preview.Error = "failed" },
		func(p *IMMemoryProposal) {
			p.ToolName = "memory_write"
			p.Change.Op = "write"
			p.Preview.After = p.Change.Text
		},
		func(p *IMMemoryProposal) { p.ToolName = "memory_delete"; p.Change.Op = "delete" },
		func(p *IMMemoryProposal) {
			p.Change.Text = strings.Repeat("x", 1801)
			p.Preview.After = p.Preview.Before + p.Change.Text
		},
		func(p *IMMemoryProposal) {
			p.Change.Text = "new\u202ex"
			p.Preview.After = p.Preview.Before + p.Change.Text
		},
		func(p *IMMemoryProposal) { p.Preview.Path = "user/notes" },
	} {
		bad := p
		mutate(&bad)
		if path, text, ok := bad.SlackPreview(); ok || path != "" || text != "" {
			t.Fatal("sensitive proposal sent to Slack")
		}
	}
}

func pendingMemoryDM(t *testing.T) (*Stores, *IMRun, *IMAccount, IMMemoryProposal, *IMOutbound) {
	t.Helper()
	ctx := t.Context()
	st, r := memoryReviewRun(t, "U1")
	db := st.IM
	a, err := db.CheckAccount(ctx, r.AccountID, r.Version)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ProposeMemory(ctx, r, "one", "memory_write", `{"path":"chat/report","text":"draft"}`); err != nil {
		t.Fatal(err)
	}
	proposal := deliverMemoryReply(t, db, r)[0]
	if err := db.QueueMemoryReviews(ctx, a); err != nil {
		t.Fatal(err)
	}
	posts, err := db.NextPosts(ctx, a.ID)
	if err != nil || len(posts) != 1 || posts[0].Kind != "approval_dm" {
		t.Fatal("review not queued", err)
	}
	post := &posts[0]
	post.ChannelID = "D1"
	if err := db.Sending(ctx, post, a.Version); err != nil {
		t.Fatal(err)
	}
	return st, r, a, proposal, post
}

func TestIMPrivateReviewDoesNotBlockWork(t *testing.T) {
	for _, mode := range []string{"wake", "followup"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			st, root, a, _, p := pendingMemoryDM(t)
			db := st.IM
			check(db.Receipt(ctx, p, "failed", "", "delivery unavailable", 0))
			busy, err := db.ThreadBusy(ctx, a.ID, root.ChannelID, root.ThreadTS)
			check(err)
			if busy {
				t.Fatal("public thread busy")
			}
			if mode == "wake" {
				task := &Task{ID: NewID(), ParentRunID: root.ID, IMParentRunID: root.ID, ParentAgentConfigID: a.AgentConfigID, ParentSessionID: root.SessionID}
				debt := taskWakeup(task, tasks.StatusCompleted, "done", "result", NewID())
				fresh, err := st.Wakeups.Owe(ctx, debt)
				check(err)
				if !fresh {
					t.Fatal("missing wake")
				}
				wake := &IMRun{ID: NewID(), SessionID: root.SessionID, SessionGen: root.SessionGen, AccountID: a.ID, AgentConfigID: a.AgentConfigID, Version: a.Version, PlaceID: root.PlaceID, ParentID: root.ID, Source: "wake", Destination: "thread", Proactive: true, ChannelID: root.ChannelID, ThreadTS: root.ThreadTS, Initiator: root.Initiator, InputID: debt.ID, Input: debt.Payload}
				check(db.ClaimWake(ctx, wake, []Wakeup{*debt}))
			} else {
				def, err := db.FollowupTarget(ctx, a.OwnerID, root.SessionID)
				check(err)
				at := time.Now().UTC().Truncate(time.Minute).Add(-2 * time.Minute)
				def.RequestID, def.RunAt, def.TimeZone = NewID(), &at, "UTC"
				def.Enabled, def.Name, def.Brief = true, "Check", "Check status"
				check(db.SaveSchedule(ctx, def, a.Version, 1))
				tick, _, err := db.EnqueueSchedule(ctx, def, at, "", "im_pause_proactive")
				check(err)
				place, err := db.GetPlace(ctx, root.PlaceID)
				check(err)
				check(db.ClaimFollowup(ctx, tick, followupRun(a, tick, place)))
			}
			if n, _, err := db.MemoryReviewSummary(ctx, a.OwnerID, a.ID); err != nil || n != 1 {
				t.Fatal("the independent review should still be available", n, err)
			}
		})
	}
}

func TestIMCardEditSurvivesSessionDelete(t *testing.T) {
	for _, status := range []string{"rejected", "expired", "approved"} {
		t.Run(status, func(t *testing.T) {
			ctx := t.Context()
			st, r, a, proposal, post := pendingMemoryDM(t)
			db := st.IM
			if err := db.Receipt(ctx, post, "posted", "8.001", "", 0); err != nil {
				t.Fatal(err)
			}
			if status != "expired" {
				target := ""
				if status == "approved" {
					target = MemoryScopeChat
				}
				if err := db.DecideMemoryProposal(ctx, a.OwnerID, proposal.ID, status == "approved", target); err != nil {
					t.Fatal(err)
				}
			}
			if err := st.Sessions.Delete(ctx, r.SessionID); err != nil {
				t.Fatal(err)
			}
			if _, err := db.GetPost(ctx, post.ID); !errors.Is(err, ErrNotFound) {
				t.Fatal("delivery data survived deletion", err)
			}
			other := *a
			other.TeamID = "OTHER"
			if edits, err := db.CardUpdates(ctx, &other); err != nil || len(edits) != 0 {
				t.Fatal("edit escaped the installation", edits, err)
			}
			if err := db.RecoverIM(ctx); err != nil {
				t.Fatal(err)
			}
			edits, err := db.CardUpdates(ctx, a)
			if err != nil || len(edits) != 1 || edits[0].Status != status || edits[0].PostedTS != "8.001" || !edits[0].Memory || !edits[0].Direct {
				t.Fatal("lost pending edit", edits, err)
			}
			if err := db.CardUpdated(ctx, edits[0]); err != nil {
				t.Fatal(err)
			}
			if left, err := db.CardUpdates(ctx, a); err != nil || len(left) != 0 {
				t.Fatal("acknowledged edit still queued", left, err)
			}
		})
	}
}

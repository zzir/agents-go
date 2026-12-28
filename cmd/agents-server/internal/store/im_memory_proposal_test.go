package store

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zzir/agents-go/agents/memory"
)

func activeMemoryRun(t *testing.T) (*Stores, *IMRun) {
	t.Helper()
	return memoryReviewRun(t, "")
}

func memoryReviewRun(t *testing.T, reviewer string) (*Stores, *IMRun) {
	t.Helper()
	ctx := t.Context()
	st, a := testIMAccount(t)
	a.ResponseMode, a.Description = "active", "Summarize meetings"
	applyTestBehavior(t, st.IM, a)
	a.Members = StringList{"U1"}
	a.DMApprover, a.UnifiedApprovals = reviewer, reviewer != ""
	if err := st.IM.SaveAccount(ctx, a, "mask"); err != nil {
		t.Fatal(err)
	}
	if err := st.IM.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	in := &IMInbound{AccountID: a.ID, Version: a.Version, EventType: "candidate", UserID: "U1", ChannelID: "C1", TS: "3.001", ThreadTS: "3.001", Text: "meeting notes"}
	if err := st.IM.Receive(ctx, in); err != nil {
		t.Fatal(err)
	}
	if err := st.IM.PromoteCandidate(ctx, in); err != nil {
		t.Fatal(err)
	}
	in.EventType = "automatic"
	p := &IMPlace{AccountID: a.ID, ChannelID: in.ChannelID, Name: "team"}
	thread, err := st.IM.Attach(ctx, in, p, "thread", "")
	if err != nil {
		t.Fatal(err)
	}
	r := &IMRun{ID: NewID(), AccountID: a.ID, Version: a.Version, AgentConfigID: a.AgentConfigID, SessionID: thread.SessionID, SessionGen: thread.SessionGen, PlaceID: p.ID, ThreadTS: thread.ThreadTS, ChannelID: p.ChannelID, InboundID: in.ID, Initiator: in.UserID, Source: "slack", Proactive: true, Destination: "thread"}
	if err := st.IM.Claim(ctx, r); err != nil {
		t.Fatal(err)
	}
	return st, r
}

func deliverMemoryReply(t *testing.T, db *IMStore, r *IMRun) []IMMemoryProposal {
	t.Helper()
	ctx := t.Context()
	posts := []IMOutbound{{Kind: "reply", Text: "one", Part: 1, Parts: 2}, {Kind: "reply", Text: "two", Part: 2, Parts: 2}}
	if err := db.Settle(ctx, r.ID, "completed", "one two", posts); err != nil {
		t.Fatal(err)
	}
	for i := range posts {
		if rows, err := db.MemoryProposals(ctx, LocalUserID); err != nil || len(rows) != 0 {
			t.Fatal("review before final receipt", err)
		}
		next, err := db.NextPosts(ctx, r.AccountID)
		if err != nil || len(next) != 1 {
			t.Fatal("missing reply", err)
		}
		if err = db.Sending(ctx, &next[0], r.Version); err != nil {
			t.Fatal(err)
		}
		if err = db.Receipt(ctx, &next[0], "posted", fmt.Sprintf("3.00%d", i+2), "", 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.RecoverIM(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := db.MemoryProposals(ctx, LocalUserID)
	if err != nil || len(rows) == 0 {
		t.Fatal("lost proposals", err)
	}
	return rows
}

func TestIMMemoryProposalClaims(t *testing.T) {
	ctx := t.Context()
	st, r := activeMemoryRun(t)
	db := st.IM
	for _, path := range []string{"user/a", "global/a", "im_agent/a", "session/approved-plan.md", "session/checklist.md/a", "chat/../x"} {
		if err := db.ProposeMemory(ctx, r, "bad", "memory_write", fmt.Sprintf(`{"path":%q,"text":"x"}`, path)); err == nil {
			t.Fatalf("accepted %s", path)
		}
	}
	const args = `{"path":"session/report","text":"verified"}`
	if err := db.ProposeMemory(ctx, r, "one", "memory_append", args); err != nil {
		t.Fatal(err)
	}
	if err := db.ProposeMemory(ctx, r, "one", "memory_append", args); err == nil {
		t.Fatal("duplicate call")
	}
	p := deliverMemoryReply(t, db, r)[0]
	var wg sync.WaitGroup
	var wins atomic.Int32
	for range 6 {
		wg.Go(func() {
			err := db.DecideMemoryProposal(ctx, LocalUserID, p.ID, true, "")
			if err == nil {
				wins.Add(1)
			} else if !errors.Is(err, ErrNotFound) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	sc := MemoryScope{Kind: MemoryScopeSession, ID: r.SessionID, Gen: r.SessionGen}
	m, err := st.Memories.GetByKey(ctx, sc, "report")
	if err != nil || m.Content != "verified" || wins.Load() != 1 {
		t.Fatal("claim count or content", wins.Load(), m, err)
	}
}

func TestIMMemoryProposalVersions(t *testing.T) {
	ctx := t.Context()
	st, r := activeMemoryRun(t)
	sc := MemoryScope{Kind: MemoryScopeChat, ID: r.PlaceID}
	put := func(key, value string) {
		t.Helper()
		if err := st.Memories.Upsert(ctx, &Memory{ScopeKind: sc.Kind, ScopeID: sc.ID, Key: key, Content: value, WrittenBy: MemoryWrittenByUser, OwnerID: LocalUserID}, nil); err != nil {
			t.Fatal(err)
		}
	}
	put("draft", "old")
	put("notes/a", "first")
	for name, args := range map[string]string{
		"memory_edit":   `{"path":"chat/draft","old_text":"old","new_text":"new"}`,
		"memory_move":   `{"path":"chat/draft","to":"chat/final"}`,
		"memory_delete": `{"path":"chat/notes/"}`,
	} {
		if err := st.IM.ProposeMemory(ctx, r, name, name, args); err != nil {
			t.Fatal(err)
		}
	}
	rows := deliverMemoryReply(t, st.IM, r)
	if len(rows) != 3 {
		t.Fatal(len(rows))
	}
	put("draft", "changed")
	put("notes/b", "second")
	for _, p := range rows {
		if p.Preview.Alternative != nil {
			t.Fatal("destructive change offered another destination")
		}
		if err := st.IM.DecideMemoryProposal(ctx, LocalUserID, p.ID, true, "agent"); !errors.Is(err, ErrIMAccess) {
			t.Fatal("changed mutation audience", err)
		}
		if err := st.IM.DecideMemoryProposal(ctx, LocalUserID, p.ID, true, ""); !errors.Is(err, memory.ErrConflict) {
			t.Fatal(p.ToolName, err)
		}
		if err := st.IM.DecideMemoryProposal(ctx, LocalUserID, p.ID, false, ""); err != nil {
			t.Fatal(err)
		}
	}
	if files, err := st.Memories.ListScope(ctx, sc); err != nil || len(files) != 3 || files[0].Content != "changed" {
		t.Fatal(files, err)
	}
}

func TestIMMemoryProposalRevocation(t *testing.T) {
	for _, op := range []string{"pause", "disable", "delete", "expire", "generation"} {
		t.Run(op, func(t *testing.T) {
			ctx := t.Context()
			st, r := activeMemoryRun(t)
			db := st.IM
			if err := db.ProposeMemory(ctx, r, "one", "memory_write", `{"path":"chat/report","text":"summary"}`); err != nil {
				t.Fatal(err)
			}
			p := deliverMemoryReply(t, db, r)[0]
			var err error
			switch op {
			case "pause":
				err = st.Settings.Set(ctx, imPauseKey, "true")
			case "disable":
				err = db.Disable(ctx, r.AccountID)
			case "delete":
				err = st.Sessions.Delete(ctx, r.SessionID)
			case "expire":
				_, err = db.db.NewUpdate().Model(&p).Set("expires_at=?", time.Now().Add(-time.Minute)).WherePK().Exec(ctx)
			case "generation":
				_, err = db.db.NewUpdate().Model((*Session)(nil)).Set("gen=?", NewID()).Where("id=?", r.SessionID).Exec(ctx)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := db.DecideMemoryProposal(ctx, LocalUserID, p.ID, true, ""); !errors.Is(err, ErrNotFound) {
				t.Fatal(err)
			}
			if err := db.SweepIM(ctx, time.Now().Add(-7*24*time.Hour)); err != nil {
				t.Fatal(err)
			}
			if n, err := db.db.NewSelect().Model((*IMMemoryProposal)(nil)).Count(ctx); err != nil || op != "generation" && n != 0 {
				t.Fatal(n, err)
			}
			if files, err := st.Memories.ListScope(ctx, MemoryScope{Kind: "chat", ID: r.PlaceID}); err != nil || len(files) != 0 {
				t.Fatal(files, err)
			}
		})
	}
}

func TestIMMemoryDestination(t *testing.T) {
	ctx := t.Context()
	st, r := activeMemoryRun(t)
	chat := MemoryScope{Kind: MemoryScopeChat, ID: r.PlaceID}
	agent := MemoryScope{Kind: MemoryScopeIMAgent, ID: r.AccountID}
	for i, path := range []string{"agent/MEMORY.md", "chat/stale", "session/temp", "agent/only"} {
		if err := st.IM.ProposeMemory(ctx, r, fmt.Sprint(i), "memory_append", fmt.Sprintf(`{"path":%q,"text":"fact"}`, path)); err != nil {
			t.Fatal(err)
		}
	}
	rows := deliverMemoryReply(t, st.IM, r)
	if len(rows) != 4 {
		t.Fatal("missing proposals")
	}
	for _, p := range rows {
		switch p.Change.Key {
		case "MEMORY.md":
			if err := st.IM.DecideMemoryProposal(ctx, LocalUserID, p.ID, true, ""); !errors.Is(err, ErrIMAccess) {
				t.Fatal("implicit sharing", err)
			}
			if err := st.IM.DecideMemoryProposal(ctx, LocalUserID, p.ID, true, "chat"); err != nil {
				t.Fatal(err)
			}
			if _, err := st.Memories.GetByKey(ctx, agent, "MEMORY.md"); !errors.Is(err, ErrNotFound) {
				t.Fatal("wrote to agent", err)
			}
			if m, err := st.Memories.GetByKey(ctx, chat, "MEMORY.md"); err != nil || m.Content != "fact" {
				t.Fatal(m, err)
			}
		case "only":
			if err := st.IM.DecideMemoryProposal(ctx, LocalUserID, p.ID, true, "agent"); err != nil {
				t.Fatal(err)
			}
			if m, err := st.Memories.GetByKey(ctx, agent, "only"); err != nil || m.Content != "fact" {
				t.Fatal(m, err)
			}
		case "stale":
			if err := st.Memories.Upsert(ctx, &Memory{ScopeKind: agent.Kind, ScopeID: agent.ID, Key: "stale", Content: "changed", OwnerID: LocalUserID, WrittenBy: MemoryWrittenByUser}, nil); err != nil {
				t.Fatal(err)
			}
			if err := st.IM.DecideMemoryProposal(ctx, LocalUserID, p.ID, true, "agent"); !errors.Is(err, memory.ErrConflict) {
				t.Fatal("lost other change", err)
			}
			if err := st.IM.DecideMemoryProposal(ctx, LocalUserID, p.ID, true, "chat"); err != nil {
				t.Fatal("other target should remain available", err)
			}
		case "temp":
			if err := st.IM.DecideMemoryProposal(ctx, LocalUserID, p.ID, true, "agent"); !errors.Is(err, ErrIMAccess) {
				t.Fatal("shared thread notes", err)
			}
		}
	}
}

func TestIMAgentMemoryLifecycle(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	scope := MemoryScope{Kind: MemoryScopeIMAgent, ID: a.ID}
	write := func() {
		t.Helper()
		if err := st.Memories.ApplyAs(ctx, &Memory{ScopeKind: scope.Kind, ScopeID: a.ID, OwnerID: a.OwnerID, WrittenBy: MemoryWrittenByUser}, false, memory.Change{Op: "write", Key: "project", Text: "archivable"}); err != nil {
			t.Fatal(err)
		}
	}
	write()
	a.Channels = StringList{"C2"}
	if err := st.IM.SaveAccount(ctx, a, "mask"); err != nil {
		t.Fatal(err)
	}
	if files, err := st.Memories.ListInfo(ctx, scope); err != nil || len(files) != 0 {
		t.Fatal("connection still has old notes", err)
	}
	places, err := st.Memories.ChatMemoryScopes(ctx, a.OwnerID)
	if err != nil || len(places) != 1 || places[0].ChannelID != "" {
		t.Fatal(places, err)
	}
	archived := MemoryScope{Kind: MemoryScopeChat, ID: places[0].ID}
	if m, err := st.Memories.GetByKey(ctx, archived, "project"); err != nil || m.Content != "archivable" {
		t.Fatal(err)
	}
	write()
	if err := st.IM.Disable(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.IM.DeleteAccount(ctx, a.ID, a.OwnerID, a.Version+1); err != nil {
		t.Fatal(err)
	}
	for _, sc := range []MemoryScope{scope, archived} {
		if _, err := st.Memories.GetByKey(ctx, sc, "project"); !errors.Is(err, ErrNotFound) {
			t.Fatal("orphan files", sc, err)
		}
	}
}

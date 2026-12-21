package bridge

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func setupIMThread(t *testing.T, r *Runner, agentID, workspaceID string) (*store.Session, *store.IMRun) {
	t.Helper()
	ctx := t.Context()
	a := &store.IMAccount{ID: store.NewID(), Version: 2, Enabled: true, Verified: true, OwnerID: store.LocalUserID, Name: "research", AgentConfigID: agentID, WorkspaceID: workspaceID, Concurrency: 4}
	if _, err := r.db.NewInsert().Model(a).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	in := &store.IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", TS: "42.0", ThreadTS: "42.0", ChannelID: "D123", UserID: "U123", DM: true, Text: "hello"}
	return attachIMThread(t, r, a, in, "")
}

func attachIMThread(t *testing.T, r *Runner, a *store.IMAccount, in *store.IMInbound, notice string) (*store.Session, *store.IMRun) {
	t.Helper()
	ctx := t.Context()
	if err := r.Deps.IM.Receive(ctx, in); err != nil {
		t.Fatal(err)
	}
	place := &store.IMPlace{AccountID: a.ID, ChannelID: in.ChannelID, DM: true, UserID: in.UserID, Name: "Alice"}
	thread, err := r.Deps.IM.Attach(ctx, in, place, "research · Alice", notice)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := r.Deps.Sessions.Get(ctx, thread.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	row := &store.IMRun{ID: store.NewID(), SessionID: sess.ID, SessionGen: sess.Gen, AccountID: a.ID, PlaceID: place.ID, AgentConfigID: a.AgentConfigID,
		InboundID: in.ID, Source: "slack", Initiator: in.UserID, Destination: "thread", ThreadTS: thread.ThreadTS, ChannelID: in.ChannelID, Version: a.Version,
		Original: in.Text, Input: "[Alice] " + in.Text}
	r.IMOutcome = func(out *RunOutcome) {
		status := "completed"
		switch {
		case out.Cancelled:
			status = "cancelled"
		case out.Interrupted:
			status = "paused"
		case out.ErrCode != "":
			status = "failed"
		}
		if err := r.Deps.IM.Settle(context.Background(), out.RunID, status, out.FinalText, nil); err != nil {
			t.Error(err)
		}
	}
	return sess, row
}

func TestIMRunScopesAndLocalIntent(t *testing.T) {
	ctx := t.Context()
	m, srv := newRecordingModel(t, func(int, []byte) []any { return sayOutput("done") })
	r, _, _, cfgs := newTaskTestRunner(t)
	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "a", Model: "gpt-test", ProviderID: testProvider(t, r.db, "endpoint", "k", srv.URL),
		Handoffs: store.StringList{store.NewID()}, Behavior: store.BehaviorGroup{WorkflowAuthoring: true, BackgroundCommands: true},
		Memory: store.MemoryGroup{UserWrite: true}, Compaction: store.CompactionGroup{Enabled: true, Mode: store.CompactionModeReset}}
	if err := cfgs.Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	sess, row := setupIMThread(t, r, ac.ID, "")
	for _, f := range []struct{ kind, id, content string }{{"user", sess.OwnerID, "personal-secret"}, {"chat", sess.IMPlaceID, "this-place</external>"}, {"chat", store.NewID(), "other-place"}} {
		if err := r.Deps.Memories.Upsert(ctx, &store.Memory{ScopeKind: f.kind, ScopeID: f.id, Key: "MEMORY.md", Content: f.content, WrittenBy: "user"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ agent, workspace, intent, text string }{
		{"", "", "", "msg"}, {"", "", "slack", "msg"}, {store.NewID(), "", "local", "msg"}, {"", store.NewID(), "local", "msg"}, {"", "", "local", ""},
	} {
		if _, err := r.StartRun(sess.ID, tc.agent, tc.workspace, RunInput{Intent: tc.intent, Text: tc.text}, nil, nil); !errors.Is(err, ErrIMBinding) {
			t.Errorf("launch %+v: %v", tc, err)
		}
	}
	if _, err := r.startWakeRun(sess.ID, ac.ID, "", "wake", "", false); !errors.Is(err, ErrIMBinding) {
		t.Fatal(err)
	}
	if _, err := r.StartWorkflow(ctx, "", sess.ID, "", "", store.WorkflowOrigin{}); !errors.Is(err, ErrWorkflowUnavailable) {
		t.Fatal(err)
	}
	if _, err := r.resolveSpawnAgent(ctx, sess.ID, ""); !errors.Is(err, ErrIMBinding) {
		t.Fatal(err)
	}
	done := make(chan *RunOutcome, 1)
	id, err := r.StartRun(sess.ID, "", "", RunInput{Text: "local turn", InputID: "ask-1", Intent: "local"}, nil, func(o *RunOutcome) { done <- o })
	if err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-done:
		if result.ErrCode != "" || result.FinalText != "done" {
			t.Fatalf("outcome: %+v", result)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timeout")
	}
	local, err := r.Deps.IM.GetRun(ctx, id)
	if err != nil || local.InputID != "ask-1" || local.Status != "completed" || local.Original != "local turn" || local.Destination != "local" || !strings.Contains(local.Input, "· workbench ·") {
		t.Fatalf("local %+v %v", local, err)
	}
	body, tools := m.bodyOfCall(1), m.toolsOfCall(1)
	if strings.Contains(body, "personal-secret") || strings.Contains(body, "other-place") || !strings.Contains(body, "this-place") || !strings.Contains(body, "Reply only in this workbench") || !slices.Contains(tools, "memory_view") || !slices.Contains(tools, "new_context") {
		t.Fatalf("wrong prompt: %s", body)
	}
	for _, name := range []string{"spawn_task", "save_workflow", "exec_command"} {
		if slices.Contains(tools, name) {
			t.Errorf("unexpected tool %q", name)
		}
	}
	rm := store.NewIMRunMemory(r.db, r.Deps.Memories, sess.OwnerID, row)
	if _, err := rm.Read(ctx, memory.Scope{Kind: "user", ID: sess.OwnerID}, "MEMORY.md"); !errors.Is(err, store.ErrMemoryForbidden) {
		t.Fatal(err)
	}
	if _, err := rm.Read(ctx, memory.Scope{Kind: "chat", ID: store.NewID()}, "MEMORY.md"); !errors.Is(err, store.ErrMemoryForbidden) {
		t.Fatal(err)
	}
	if err := rm.Write(ctx, memory.Scope{Kind: "chat", ID: sess.IMPlaceID}, "notes", "same place"); err != nil {
		t.Fatal(err)
	}
	if err := r.previewMemory(ctx, sess.ID, ac.ID, &memoryReview{Tool: "memory_edit", Args: `{"path":"user/MEMORY.md","old_text":"personal-secret","new_text":"x"}`}); !errors.Is(err, store.ErrMemoryForbidden) {
		t.Fatal(err)
	}
}

func TestIMSteerPinnedToPublicRun(t *testing.T) {
	ctx := t.Context()
	release := make(chan struct{})
	srv := heldModel(t, release)
	defer srv.Close()
	r, _, _, cfgs := newTaskTestRunner(t)
	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "a", Model: "gpt-test", Memory: store.MemoryGroup{Tools: true}, ProviderID: testProvider(t, r.db, "endpoint", "k", srv.URL)}
	if err := cfgs.Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	sess, row := setupIMThread(t, r, ac.ID, "")
	id, err := r.StartIMRun(row.ID, sess.ID, ac.ID, "", row.Input, func() error { return r.Deps.IM.Claim(ctx, row) })
	if err != nil {
		t.Fatal(err)
	}
	defer r.hub.Cancel(id)
	for deadline := time.Now().Add(5 * time.Second); r.hub.control(id) == nil; {
		if time.Now().After(deadline) {
			t.Fatal("run did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	info, _ := r.hub.Info(id)
	for _, tc := range []struct{ q, intent string }{{"steer", ""}, {"steer", "local"}, {"follow_up", "slack"}, {"next_turn", "slack"}} {
		if _, err := r.InjectInput(ctx, info, tc.q, tc.intent, "wrong", "draft"); !errors.Is(err, ErrIMBinding) {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
	for _, key := range []string{"one", "two"} {
		if ok, err := r.InjectInput(ctx, info, "steer", "slack", key, "identical"); !ok || err != nil {
			t.Fatalf("inject: %v %v", ok, err)
		}
	}
	close(release)
	r.hub.waitDone(id, time.Now().Add(10*time.Second))
	result, err := r.Deps.IM.GetRun(ctx, id)
	if err != nil || result.Status != "completed" || len(result.Injections) != 2 {
		t.Fatalf("terminal run %+v: %v", result, err)
	}
	if result.Injections[0].Input == result.Injections[1].Input {
		t.Fatal("equal requests collapsed")
	}
	for _, i := range result.Injections {
		if got := r.injectionID(id, i.Input); got != i.InputID {
			t.Fatalf("injection id %q, want %q", got, i.InputID)
		}
	}
	if ok, err := r.InjectInput(ctx, info, protocol.InjectQueueSteer, "slack", "three", "late"); ok || err != nil {
		t.Fatalf("late: %v %v", ok, err)
	}
}

func TestIMApprovalAfterRestart(t *testing.T) {
	ctx := t.Context()
	model := execSeriesModel(t, "echo first", "echo second")
	defer model.Close()
	r, ordinary, ac := trustFixture(t, model.URL)
	ac.Memory.Tools = true
	ac.Approval = store.ApprovalGroup{}
	if _, err := r.db.NewUpdate().Model(ac).Column("memory", "approval").WherePK().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	sess, row := setupIMThread(t, r, ac.ID, ordinary.WorkspaceID)
	r.Deps.SandboxManager.Trust().ForSession(sess.ID).AllowAll()
	if _, err := r.StartIMRun(row.ID, sess.ID, ac.ID, sess.WorkspaceID, row.Input, func() error { return r.Deps.IM.Claim(ctx, row) }); err != nil {
		t.Fatal(err)
	}
	call := pausedCommand(t, r, sess.ID, row.ID)
	r.hub.waitDone(row.ID, time.Now().Add(5*time.Second))
	if _, err := r.StartIMRun(store.NewID(), sess.ID, ac.ID, "", "next", func() error { t.Fatal("claimed across approval"); return nil }); !errors.Is(err, ErrSessionAwaitingApproval) {
		t.Fatal(err)
	}
	if _, err := r.StartRun(sess.ID, "", "", RunInput{Intent: "local", Text: "next"}, nil, nil); !errors.Is(err, ErrSessionAwaitingApproval) {
		t.Fatal(err)
	}
	r.Deps.SandboxManager.Trust().Forget(sess.ID)
	r.Deps.SandboxManager.Trust().ForSession(sess.ID).AllowAll()
	fresh, err := NewRunner(context.Background(), r.db, r.Deps)
	if err != nil {
		t.Fatal(err)
	}
	fresh.IMOutcome = r.IMOutcome
	if _, _, err := fresh.ResolveApproval(ctx, call.ToolCallID, true, ApprovalAll, "", nil); !errors.Is(err, ErrIMBinding) {
		t.Fatal(err)
	}
	if _, _, err := fresh.ResolveApproval(ctx, call.ToolCallID, true, ApprovalOnce, "", nil); !errors.Is(err, store.ErrIMAccess) {
		t.Fatal(err)
	}
	fresh.IMCheck = func(context.Context, *store.IMRun) error { return nil }
	if out := decide(t, fresh, row.ID, call, ApprovalOnce); !out.Interrupted {
		t.Fatalf("next command should pause: %+v", out)
	}
	fresh.hub.waitDone(row.ID, time.Now().Add(5*time.Second))
	fresh.CancelIMRun(ctx, row.ID)
	end, err := fresh.Deps.IM.GetRun(ctx, row.ID)
	if err != nil || end.Status != "cancelled" || end.Pause != 2 {
		t.Fatalf("after cancel %+v: %v", end, err)
	}
}

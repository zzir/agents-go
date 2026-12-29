package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

type imStub struct {
	IMRuntime
	outcome func(*RunOutcome)
	check   func(context.Context, *store.IMRun) error
	images  func(context.Context, *store.IMRun) ([]IMImage, error)
	stop    func(string)
}

func (s *imStub) RecordOutcome(out *RunOutcome)                        { s.outcome(out) }
func (s *imStub) CheckRun(ctx context.Context, run *store.IMRun) error { return s.check(ctx, run) }
func (s *imStub) ReadImages(ctx context.Context, run *store.IMRun) ([]IMImage, error) {
	return s.images(ctx, run)
}
func (s *imStub) StopRelay(_ context.Context, id string) {
	if s.stop != nil {
		s.stop(id)
	}
}

func setupIMThread(t *testing.T, r *Runner, agentID, workspaceID string) (*store.Session, *store.IMRun) {
	t.Helper()
	ctx := t.Context()
	a := &store.IMAccount{Enabled: true, OwnerID: store.LocalUserID, Name: "research", AgentConfigID: agentID, WorkspaceID: workspaceID, Concurrency: 4}
	a.BotToken, a.AppToken = "bot", "app"
	if err := testdb.CreateIMAccount(ctx, r.Deps.IM, a, "mask"); err != nil {
		t.Fatal(err)
	}
	a.TeamID, a.AppID, a.BotID, a.BotUserID = "T1", "A1", "B1", "U1"
	if err := r.Deps.IM.Verify(ctx, a); err != nil {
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
	r.IM = &imStub{outcome: func(out *RunOutcome) {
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
	}}
	return sess, row
}

func TestIMAccessAfterPlaceArchived(t *testing.T) {
	ctx := t.Context()
	r, _, _, cfgs := newTaskTestRunner(t)
	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "a", Model: "gpt-test", Memory: store.MemoryGroup{Tools: true}}
	if err := cfgs.Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	sess, _ := setupIMThread(t, r, ac.ID, "")
	sess.IMKind = "derived"
	if _, err := r.imAccess(ctx, sess); err != nil {
		t.Fatal(err)
	}
	// A worker can still hold a session snapshot taken before archival.
	if _, err := r.db.NewUpdate().Model((*store.IMPlace)(nil)).Set("channel_id=NULL").Where("id=?", sess.IMPlaceID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"derived", "schedule", "thread"} {
		sess.IMKind = kind
		if _, err := r.imAccess(ctx, sess); !errors.Is(err, store.ErrIMAccess) {
			t.Fatalf("cached %s access after archival: %v", kind, err)
		}
	}
}

func TestIMRunStartedProactive(t *testing.T) {
	for _, automatic := range []bool{false, true} {
		im := &imExecution{run: &store.IMRun{Source: "slack", Destination: "thread", Proactive: automatic}, place: &store.IMPlace{ChannelID: "C"}}
		var started protocol.RunStarted
		im.announce(&started)
		raw, err := json.Marshal(started)
		if err != nil {
			t.Fatal(err)
		}
		var event map[string]any
		if err := json.Unmarshal(raw, &event); err != nil {
			t.Fatal(err)
		}
		flag, present := event["proactive"]
		if event["source"] != "slack" || present != automatic || (present && flag != true) {
			t.Fatalf("unexpected run.started payload %s", raw)
		}
	}
}

func TestIMRunScopesAndLocalIntent(t *testing.T) {
	ctx := t.Context()
	m, srv := newRecordingModel(t, func(int, []byte) []any { return sayOutput("done") })
	r, _, _, cfgs := newTaskTestRunner(t)
	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "a", Model: "gpt-test", ProviderID: testProvider(t, r.db, "endpoint", "k", srv.URL),
		Handoffs: store.StringList{store.NewID()}, Behavior: store.BehaviorGroup{WorkflowAuthoring: true, BackgroundCommands: true, Subagents: true},
		Memory: store.MemoryGroup{UserWrite: true}, Compaction: store.CompactionGroup{Enabled: true, Mode: store.CompactionModeReset}}
	if err := cfgs.Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	sess, row := setupIMThread(t, r, ac.ID, "")
	for _, f := range []struct{ kind, id, content string }{{"agent", ac.ID, "agent-marker"}, {"global", "", "global-marker"}, {"user", sess.OwnerID, "personal-secret"}, {"chat", sess.IMPlaceID, "this-place</external>"}, {"chat", store.NewID(), "other-place"}} {
		if err := r.Deps.Memories.Upsert(ctx, &store.Memory{ScopeKind: f.kind, ScopeID: f.id, Key: "MEMORY.md", Content: f.content, WrittenBy: "user"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ agent, workspace, intent, text string }{
		{"", "", "", "msg"}, {"", "", "slack", "msg"}, {store.NewID(), "", "local", "msg"}, {"", store.NewID(), "local", "msg"}, {"", "", "local", ""},
	} {
		if _, err := r.StartRun(sess.ID, tc.agent, tc.workspace, RunInput{Intent: tc.intent, Text: tc.text}, nil); !errors.Is(err, ErrIMBinding) {
			t.Errorf("launch %+v: %v", tc, err)
		}
	}
	if err := r.startWakeRun(ctx, sess.ID, store.Inherit{AgentConfigID: ac.ID}, nil, "wake", ""); !errors.Is(err, ErrIMBinding) {
		t.Fatal(err)
	}
	if _, err := r.StartWorkflow(ctx, "", sess.ID, "", "", store.WorkflowOrigin{}); !errors.Is(err, ErrWorkflowUnavailable) {
		t.Fatal(err)
	}
	if _, err := r.resolveSpawnAgent(ctx, sess.ID, ""); !errors.Is(err, ErrIMBinding) {
		t.Fatal(err)
	}
	done := make(chan *RunOutcome, 1)
	id, err := r.StartRun(sess.ID, "", "", RunInput{Text: "local turn", InputID: "ask-1", Intent: "local"}, func(o *RunOutcome) { done <- o })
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
	if strings.Contains(body, "agent-marker") || strings.Contains(body, "global-marker") || strings.Contains(body, "personal-secret") || strings.Contains(body, "other-place") || !strings.Contains(body, "this-place") || !strings.Contains(body, "Reply only in this workbench") || !slices.Contains(tools, "memory_view") || !slices.Contains(tools, "new_context") {
		t.Fatalf("wrong prompt: %s", body)
	}
	for _, name := range []string{"spawn_task", "save_workflow", "exec_command"} {
		if slices.Contains(tools, name) {
			t.Errorf("unexpected tool %q", name)
		}
	}
	rm := store.NewIMRunMemory(r.db, r.Deps.Memories, sess.OwnerID, row)
	for _, sc := range []memory.Scope{{Kind: "user", ID: sess.OwnerID}, {Kind: "chat", ID: store.NewID()}, {Kind: "global"}, {Kind: "agent", ID: ac.ID}, {Kind: "session", ID: store.NewID()}} {
		if _, err := rm.Read(ctx, sc, "MEMORY.md"); !errors.Is(err, store.ErrMemoryForbidden) {
			t.Fatal(sc.Kind, err)
		}
		if err := rm.Write(ctx, sc, "notes", "wrong place"); !errors.Is(err, store.ErrMemoryForbidden) {
			t.Fatal(sc.Kind, err)
		}
	}
	other := *row
	other.AccountID = store.NewID()
	wrong := store.NewIMRunMemory(r.db, r.Deps.Memories, sess.OwnerID, &other)
	if _, err := wrong.Read(ctx, memory.Scope{Kind: "chat", ID: sess.IMPlaceID}, "MEMORY.md"); !errors.Is(err, store.ErrNotFound) {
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

func TestIMRuntimeSkipsOrdinarySegments(t *testing.T) {
	model := execSeriesModel(t, "echo once")
	defer model.Close()
	r, sess, ac := trustFixture(t, model.URL)
	r.IM = &imStub{outcome: func(out *RunOutcome) {
		t.Errorf("ordinary segment reached IM delivery: %+v", out)
	}}
	id, err := r.StartRun(sess.ID, ac.ID, "", TextInput("run"), nil)
	if err != nil {
		t.Fatal(err)
	}
	call := pausedCommand(t, r, sess.ID, id)
	r.hub.waitDone(id, time.Now().Add(5*time.Second))
	if out := decide(t, r, id, call, ApprovalOnce); out.FinalText != "done" {
		t.Fatalf("ordinary resume failed: %+v", out)
	}
}

func TestIMStopAfterRestart(t *testing.T) {
	ctx := t.Context()
	r, sessions, _, cfgs := newTaskTestRunner(t)
	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "a", Model: "gpt-test", Memory: store.MemoryGroup{Tools: true}}
	if err := cfgs.Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	thread, row := setupIMThread(t, r, ac.ID, "")
	ordinary := &store.Session{ID: store.NewID(), OwnerID: store.LocalUserID, Name: "chat"}
	if err := sessions.Create(ctx, ordinary); err != nil {
		t.Fatal(err)
	}
	var settled []string
	r.IM = &imStub{outcome: func(out *RunOutcome) {
		if out.Cancelled && out.CancelReason == protocol.RunCancelStopped {
			settled = append(settled, out.RunID)
		}
	}}
	// Only persisted approvals survive the restart. There are no hub records.
	for _, p := range []store.PendingApproval{
		{RunID: row.ID, SessionID: thread.ID, State: "{}"},
		{RunID: store.NewID(), SessionID: ordinary.ID, State: "{}"},
	} {
		if err := r.Deps.PendingApprovals.Save(ctx, &p); err != nil {
			t.Fatal(err)
		}
		r.CancelRun(p.RunID)
		_, err := r.Deps.PendingApprovals.Get(ctx, p.RunID)
		var want error
		if p.RunID == row.ID {
			want = store.ErrNotFound
		}
		if !errors.Is(err, want) {
			t.Fatalf("approval after stop for %s: %v", p.SessionID, err)
		}
	}
	if !slices.Equal(settled, []string{row.ID}) {
		t.Fatalf("settled runs = %v, want only %s", settled, row.ID)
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
	r.Deps.SandboxManager.Trust().ForSession(sess.ID).AllowAll(testCommandScope(t, r, ac.ID, ordinary.WorkspaceID))
	if _, err := r.StartIMRun(row.ID, sess.ID, ac.ID, sess.WorkspaceID, row.Input, func() error { return r.Deps.IM.Claim(ctx, row) }); err != nil {
		t.Fatal(err)
	}
	call := pausedCommand(t, r, sess.ID, row.ID)
	r.hub.waitDone(row.ID, time.Now().Add(5*time.Second))
	if _, err := r.StartIMRun(store.NewID(), sess.ID, ac.ID, "", "next", func() error { t.Fatal("claimed across approval"); return nil }); !errors.Is(err, ErrSessionAwaitingApproval) {
		t.Fatal(err)
	}
	if _, err := r.StartRun(sess.ID, "", "", RunInput{Intent: "local", Text: "next"}, nil); !errors.Is(err, ErrSessionAwaitingApproval) {
		t.Fatal(err)
	}
	invalid := RunInput{Intent: "local", InputID: "replacement", AbandonRunID: row.ID, AttachmentIDs: []string{store.NewID()}}
	if id, err := r.StartRun(sess.ID, "", "", invalid, nil); id != "" || !errors.Is(err, ErrInvalidAttachment) {
		t.Fatalf("invalid local replacement: %q, %v", id, err)
	}
	r.Deps.SandboxManager.Trust().Forget(sess.ID)
	r.Deps.SandboxManager.Trust().ForSession(sess.ID).AllowAll(testCommandScope(t, r, ac.ID, ordinary.WorkspaceID))
	fresh, err := NewRunner(context.Background(), r.db, r.Deps)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := fresh.resolveTestCall(ctx, row.ID, call.ToolCallID, true, ApprovalAll, "", nil); !errors.Is(err, ErrIMBinding) {
		t.Fatal(err)
	}
	if _, _, err := fresh.resolveTestCall(ctx, row.ID, call.ToolCallID, true, ApprovalOnce, "", nil); !errors.Is(err, store.ErrIMAccess) {
		t.Fatal(err)
	}
	service := &imStub{check: func(context.Context, *store.IMRun) error { return nil }}
	service.outcome = func(out *RunOutcome) {
		if out.Interrupted {
			if active, _ := fresh.hub.ActiveRunForSession(sess.ID); active != row.ID {
				t.Error("session released before the resumed pause settled")
			}
		}
		r.IM.RecordOutcome(out)
	}
	fresh.IM = service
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

func TestIMAgentMemoryIsolation(t *testing.T) {
	ctx := t.Context()
	r, _, _, _ := newTaskTestRunner(t)
	st := r.Deps
	owner := store.LocalUserID
	agent := store.NewID()
	install := func(text string) *store.IMAccount {
		t.Helper()
		a := &store.IMAccount{ID: store.NewID(), OwnerID: owner, Name: text, AgentConfigID: agent}
		if _, err := r.db.NewInsert().Model(a).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := st.Memories.Upsert(ctx, &store.Memory{ScopeKind: store.MemoryScopeIMAgent, ScopeID: a.ID, OwnerID: owner, Key: "MEMORY.md", Content: text, WrittenBy: store.MemoryWrittenByUser}, nil); err != nil {
			t.Fatal(err)
		}
		return a
	}
	a, b := install("alpha</external>"), install("beta")
	for _, test := range []struct {
		connection            *store.IMAccount
		channel, want, forbid string
	}{
		{a, "C1", "alpha&lt;/external&gt;", "beta"}, {a, "C2", "alpha&lt;/external&gt;", "beta"}, {b, "C1", "beta", "alpha"}, {a, "D1", "", "alpha"},
	} {
		id := test.connection.ID
		place := &store.IMPlace{ID: store.NewID(), AccountID: id, ChannelID: test.channel, DM: test.channel == "D1"}
		if _, err := r.db.NewInsert().Model(place).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		run := &store.IMRun{AccountID: id, PlaceID: place.ID}
		im := &imExecution{account: test.connection, place: place, run: run}
		text, _, err := memoryInstructions(ctx, st.Memories, agent, owner, true, im)
		if err != nil || strings.Contains(text, test.forbid) || !strings.Contains(text, test.want) || (!place.DM && !strings.Contains(text, "### agent/MEMORY.md")) {
			t.Fatal(text, err)
		}
		rm := store.NewIMRunMemory(r.db, st.Memories, owner, run)
		for _, known := range []*store.IMAccount{a, b} {
			sc := memory.Scope{Kind: store.MemoryScopeIMAgent, ID: known.ID}
			file, err := rm.Read(ctx, sc, "MEMORY.md")
			if !place.DM && id == known.ID {
				if err != nil || file != known.Name {
					t.Fatal(file, err)
				}
			} else if !errors.Is(err, store.ErrMemoryForbidden) {
				t.Fatal("foreign memory visible", err)
			}
			if err := rm.Append(ctx, sc, "MEMORY.md", "no approval"); !errors.Is(err, store.ErrMemoryForbidden) {
				t.Fatal("unreviewed write", err)
			}
		}
	}
	if text, _, err := memoryInstructions(ctx, st.Memories, agent, owner, true, nil); err != nil || strings.Contains(text, "alpha") || strings.Contains(text, "beta") {
		t.Fatal("ordinary workbench inherited IM data", err)
	}
}

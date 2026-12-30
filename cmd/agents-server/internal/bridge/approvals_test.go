package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestAutomaticStartRequiresUnpausedSession(t *testing.T) {
	ctx := t.Context()
	r, _, _, _ := newTaskTestRunner(t)
	for _, kind := range []string{"", store.ApprovalKindStep} {
		p := &store.PendingApproval{RunID: store.NewID(), SessionID: store.NewID(), Kind: kind, State: "{}"}
		if err := r.Deps.PendingApprovals.Save(ctx, p); err != nil {
			t.Fatal(err)
		}
		if err := r.sessionIdle(ctx, p.SessionID); !errors.Is(err, ErrSessionAwaitingApproval) || r.canWake(ctx, p.SessionID) {
			t.Fatalf("ignored %q pause: %v", kind, err)
		}
	}
	id := store.NewID()
	if err := r.sessionIdle(ctx, id); err != nil || !r.canWake(ctx, id) {
		t.Fatalf("unrelated session blocked: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := r.sessionIdle(cancelled, id); !errors.Is(err, context.Canceled) || r.canWake(cancelled, id) {
		t.Fatalf("failed check must block launch: %v", err)
	}
}

// TestResolveApprovalBusyKeepsPending locks the claim/restore semantics: when
// the session already has a live run, resolving an approval must fail with
// ErrSessionBusy AND leave the pending row in place so the decision can be
// retried — losing the row would strand the paused run forever.
func TestResolveApprovalBusyKeepsPending(t *testing.T) {
	pausedRun := store.NewID()
	ctx := context.Background()
	db := testdb.New(t)

	agentConfigs := store.NewAgentConfigStore(db)
	approvals := store.NewPendingApprovalStore(db)
	sessions := store.NewSessionStore(db)

	// The agent config the registry is rebuilt from; its Name must match the
	// serialized state's current agent.
	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "approver", Model: "gpt-test"}
	if err := agentConfigs.Create(ctx, ac); err != nil {
		t.Fatalf("create agent config: %v", err)
	}
	sess := &store.Session{OwnerID: store.LocalUserID, ID: store.NewID(), Name: "s"}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatalf("create session: %v", err)
	}

	runner := testRunner(ctx, t, db)

	// Serialize a real interrupted RunState so ResolveApproval exercises the
	// genuine restore path. Raw must be a valid output item — the state
	// serializer round-trips its wire JSON.
	var rawCall agents.OutputItem
	if err := json.Unmarshal([]byte(`{"type":"function_call","call_id":"call-busy-1","name":"shell","arguments":"{}"}`), &rawCall); err != nil {
		t.Fatalf("unmarshal raw call: %v", err)
	}
	state := &agents.RunState{
		CurrentAgent: &agents.Agent{Name: "approver"},
		Approvals:    agents.NewApprovalStore(),
		Interruptions: []*agents.ToolApprovalItem{{
			Agent:    &agents.Agent{Name: "approver"},
			ToolName: "shell",
			CallID:   "call-busy-1",
			Raw:      rawCall,
		}},
	}
	stateJSON, err := marshalTestPause(state, ac.ID)
	if err != nil {
		t.Fatalf("marshal run state: %v", err)
	}
	calls, _ := json.Marshal([]store.PendingToolCall{{ToolCallID: "call-busy-1", ToolName: "shell"}})
	if err := approvals.Save(ctx, &store.PendingApproval{
		RunID:         pausedRun,
		SessionID:     sess.ID,
		AgentConfigID: ac.ID,
		State:         string(stateJSON),
		ToolCalls:     calls,
	}); err != nil {
		t.Fatalf("save pending: %v", err)
	}

	// Occupy the session with a live run so ResumeRun must fail busy.
	if _, _, err := runner.hub.register("blocker-run", sess.ID, "", ac.ID, "", nil); err != nil {
		t.Fatalf("register blocker: %v", err)
	}

	_, _, err = runner.resolveTestCall(ctx, pausedRun, "call-busy-1", true, ApprovalOnce, "", nil)
	if _, ok := errors.AsType[ErrSessionBusy](err); !ok {
		t.Fatalf("want ErrSessionBusy, got %v", err)
	}
	if _, err := approvals.Get(ctx, pausedRun); err != nil {
		t.Fatalf("pending row must survive a busy failure, got %v", err)
	}

	// Once the session frees up, the same decision goes through and consumes
	// the row.
	runner.hub.finish("blocker-run", false)
	runID, _, err := runner.resolveTestCall(ctx, pausedRun, "call-busy-1", true, ApprovalOnce, "", nil)
	if err != nil {
		t.Fatalf("resolve after free: %v", err)
	}
	if runID == "" {
		t.Fatal("expected a continuation run id")
	}
	if _, err := approvals.Get(ctx, pausedRun); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("pending row should be consumed, got %v", err)
	}

	// A second decision for the same call is not found (single execution).
	if _, _, err := runner.resolveTestCall(ctx, pausedRun, "call-busy-1", true, ApprovalOnce, "", nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second resolve: want ErrNotFound, got %v", err)
	}
}

// A decision on a session whose delete cascade has begun is refused without
// restoring the claimed row: the cascade removes the approvals, and a row
// written back after it would be an orphan nothing can reach.
func TestResolveApprovalDeletingSessionDoesNotRestore(t *testing.T) {
	pausedRun := store.NewID()
	ctx := context.Background()
	db := testdb.New(t)

	agentConfigs := store.NewAgentConfigStore(db)
	approvals := store.NewPendingApprovalStore(db)
	sessions := store.NewSessionStore(db)
	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "approver", Model: "gpt-test"}
	if err := agentConfigs.Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	sess := &store.Session{OwnerID: store.LocalUserID, ID: store.NewID(), Name: "s"}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatal(err)
	}
	runner := testRunner(ctx, t, db)
	var rawCall agents.OutputItem
	if err := json.Unmarshal([]byte(`{"type":"function_call","call_id":"call-del-1","name":"shell","arguments":"{}"}`), &rawCall); err != nil {
		t.Fatal(err)
	}
	state := &agents.RunState{
		CurrentAgent: &agents.Agent{Name: "approver"},
		Approvals:    agents.NewApprovalStore(),
		Interruptions: []*agents.ToolApprovalItem{{
			Agent: &agents.Agent{Name: "approver"}, ToolName: "shell", CallID: "call-del-1", Raw: rawCall,
		}},
	}
	stateJSON, err := marshalTestPause(state, ac.ID)
	if err != nil {
		t.Fatal(err)
	}
	calls, _ := json.Marshal([]store.PendingToolCall{{ToolCallID: "call-del-1", ToolName: "shell"}})
	if err := approvals.Save(ctx, &store.PendingApproval{
		RunID: pausedRun, SessionID: sess.ID, AgentConfigID: ac.ID, State: string(stateJSON), ToolCalls: calls,
	}); err != nil {
		t.Fatal(err)
	}

	runner.hub.markSessionDeleting(sess.ID)
	_, _, err = runner.resolveTestCall(ctx, pausedRun, "call-del-1", true, ApprovalOnce, "", nil)
	if _, ok := errors.AsType[ErrSessionDeleting](err); !ok {
		t.Fatalf("want ErrSessionDeleting, got %v", err)
	}
	if _, err := approvals.Get(ctx, pausedRun); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the claimed row must not be restored on a deleting session, got %v", err)
	}
}

// A schema mismatch releases the session without resuming the pending run.
func TestResolveApprovalStaleSchemaDiscarded(t *testing.T) {
	pausedRun := store.NewID()
	ctx := context.Background()
	db := testdb.New(t)

	agentConfigs := store.NewAgentConfigStore(db)
	approvals := store.NewPendingApprovalStore(db)
	sessions := store.NewSessionStore(db)

	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "approver", Model: "gpt-test"}
	if err := agentConfigs.Create(ctx, ac); err != nil {
		t.Fatalf("create agent config: %v", err)
	}
	sess := &store.Session{OwnerID: store.LocalUserID, ID: store.NewID(), Name: "s"}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatalf("create session: %v", err)
	}
	runner := testRunner(ctx, t, db)

	staleState := `{"schema_version":"1.11","current_agent":"approver","interruptions":[]}`
	calls, _ := json.Marshal([]store.PendingToolCall{{ToolCallID: "call-old", ToolName: "shell"}})
	if err := approvals.Save(ctx, &store.PendingApproval{
		RunID:         pausedRun,
		SessionID:     sess.ID,
		AgentConfigID: ac.ID,
		State:         staleState,
		ToolCalls:     calls,
	}); err != nil {
		t.Fatalf("save pending: %v", err)
	}

	_, _, err := runner.resolveTestCall(ctx, pausedRun, "call-old", true, ApprovalOnce, "", nil)
	var stale *StaleApprovalStateError
	if !errors.As(err, &stale) {
		t.Fatalf("want *StaleApprovalStateError, got %v", err)
	}
	if stale.HaveVersion != "1.11" || stale.WantVersion != agents.RunStateSchemaVersion {
		t.Errorf("unexpected schema mismatch: %v", stale)
	}
	if _, err := approvals.Get(ctx, pausedRun); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("stale pending row should be discarded, got %v", err)
	}
}

func TestStaleApprovalCancelsOnlyItsTaskAttempt(t *testing.T) {
	ctx := t.Context()
	r := testRunner(ctx, t, testdb.New(t))
	for _, tc := range []struct {
		name, status, want string
	}{
		{"paused", protocol.TaskInputRequired, protocol.TaskCancelled},
		{"retried", protocol.TaskWorking, protocol.TaskWorking},
	} {
		t.Run(tc.name, func(t *testing.T) {
			child := &store.Session{ID: store.NewID(), OwnerID: store.LocalUserID, Hidden: true}
			if err := r.Deps.Sessions.Create(ctx, child); err != nil {
				t.Fatal(err)
			}
			p := &store.PendingApproval{
				RunID: store.NewID(), SessionID: child.ID, AgentConfigID: store.NewID(),
				State:     `{"schema_version":"1.11"}`,
				ToolCalls: json.RawMessage(`[{"tool_call_id":"old","tool_name":"shell","approval_id":"pause"}]`),
			}
			task := &store.Task{ID: store.NewID(), ParentSessionID: store.NewID(), ChildSessionID: child.ID, RunID: p.RunID, Status: tc.status}
			if tc.status == protocol.TaskWorking {
				task.RunID = store.NewID()
			}
			if err := r.Deps.Tasks.Create(ctx, task); err != nil {
				t.Fatal(err)
			}
			if err := r.Deps.PendingApprovals.Save(ctx, p); err != nil {
				t.Fatal(err)
			}
			_, _, err := r.resolveTestCall(ctx, p.RunID, "old", true, ApprovalOnce, "", nil)
			if _, ok := errors.AsType[*StaleApprovalStateError](err); !ok {
				t.Fatalf("resolving incompatible pause: %v", err)
			}
			if _, err := r.Deps.PendingApprovals.Get(ctx, p.RunID); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("stale approval survived: %v", err)
			}
			got, err := r.Deps.Tasks.Get(ctx, task.ID)
			if err != nil || got.RunID != task.RunID || got.Status != tc.want {
				t.Fatalf("task after stale approval: %+v, %v, want %s on %s", got, err, tc.want, task.RunID)
			}
		})
	}
}

// A decodable state without a configuration ID registry cannot identify the reviewed agent.
func TestApprovalRequiresConfigIDRegistry(t *testing.T) {
	pausedRun := store.NewID()
	ctx := context.Background()
	db := testdb.New(t)

	agentConfigs := store.NewAgentConfigStore(db)
	approvals := store.NewPendingApprovalStore(db)
	sessions := store.NewSessionStore(db)

	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "approver", Model: "gpt-test"}
	if err := agentConfigs.Create(ctx, ac); err != nil {
		t.Fatalf("create agent config: %v", err)
	}
	sess := &store.Session{OwnerID: store.LocalUserID, ID: store.NewID(), Name: "s"}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatalf("create session: %v", err)
	}
	runner := testRunner(ctx, t, db)

	state := `{"schema_version":"` + agents.RunStateSchemaVersion + `","current_agent":"` + ac.ID + `"}`
	calls, _ := json.Marshal([]store.PendingToolCall{{ToolCallID: "call-15", ToolName: "shell"}})
	if err := approvals.Save(ctx, &store.PendingApproval{
		RunID:         pausedRun,
		SessionID:     sess.ID,
		AgentConfigID: ac.ID,
		State:         state,
		ToolCalls:     calls,
	}); err != nil {
		t.Fatalf("save pending: %v", err)
	}

	if _, _, err := runner.resolveTestCall(ctx, pausedRun, "call-15", true, ApprovalOnce, "", nil); !errors.Is(err, ErrApprovalAgentConflict) {
		t.Fatalf("missing registry: %v", err)
	}
	if _, err := approvals.Get(ctx, pausedRun); err != nil {
		t.Errorf("the unresolved pause must remain pending, got %v", err)
	}
}

// TestResolveApprovalTaskNotYetInputRequiredKeepsPending: a task approval
// that lands while the row is still "working" (before postRun marks it
// input_required) restores the pending row with a retryable ApprovalNotReadyError.
func TestResolveApprovalTaskNotYetInputRequiredKeepsPending(t *testing.T) {
	pausedRun := store.NewID()
	ctx := context.Background()
	db := testdb.New(t)

	agentConfigs := store.NewAgentConfigStore(db)
	approvals := store.NewPendingApprovalStore(db)
	sessions := store.NewSessionStore(db)
	tasks := store.NewTaskStore(db)

	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "approver", Model: "gpt-test"}
	if err := agentConfigs.Create(ctx, ac); err != nil {
		t.Fatalf("create agent config: %v", err)
	}
	// The task's hidden child session (pending.SessionID points here).
	child := &store.Session{OwnerID: store.LocalUserID, ID: store.NewID(), Name: "task"}
	if err := sessions.Create(ctx, child); err != nil {
		t.Fatalf("create child session: %v", err)
	}
	// A task still recorded as "working": its run interrupted and persisted the
	// approval, but postRun has not yet flipped it to input_required.
	task := &store.Task{
		ID: store.NewID(), RunID: pausedRun, ParentSessionID: store.NewID(),
		ChildSessionID: child.ID, Label: "audit", Status: protocol.TaskWorking,
	}
	if err := tasks.Create(ctx, task); err != nil {
		t.Fatalf("create task: %v", err)
	}

	runner := testRunner(ctx, t, db)

	var rawCall agents.OutputItem
	if err := json.Unmarshal([]byte(`{"type":"function_call","call_id":"call-race-1","name":"shell","arguments":"{}"}`), &rawCall); err != nil {
		t.Fatalf("unmarshal raw call: %v", err)
	}
	state := &agents.RunState{
		CurrentAgent: &agents.Agent{Name: "approver"},
		Approvals:    agents.NewApprovalStore(),
		Interruptions: []*agents.ToolApprovalItem{{
			Agent:    &agents.Agent{Name: "approver"},
			ToolName: "shell",
			CallID:   "call-race-1",
			Raw:      rawCall,
		}},
	}
	stateJSON, err := marshalTestPause(state, ac.ID)
	if err != nil {
		t.Fatalf("marshal run state: %v", err)
	}
	calls, _ := json.Marshal([]store.PendingToolCall{{ToolCallID: "call-race-1", ToolName: "shell"}})
	if err := approvals.Save(ctx, &store.PendingApproval{
		RunID:         task.RunID,
		SessionID:     child.ID,
		AgentConfigID: ac.ID,
		State:         string(stateJSON),
		ToolCalls:     calls,
	}); err != nil {
		t.Fatalf("save pending: %v", err)
	}

	_, _, err = runner.resolveTestCall(ctx, pausedRun, "call-race-1", true, ApprovalOnce, "", nil)
	if _, ok := errors.AsType[*ApprovalNotReadyError](err); !ok {
		t.Fatalf("want *ApprovalNotReadyError (retryable), got %v", err)
	}
	// The pending row MUST survive so the decision can be retried once postRun
	// marks the task input_required — losing it would strand the paused run.
	if _, err := approvals.Get(ctx, task.RunID); err != nil {
		t.Fatalf("pending row must survive a not-ready claim, got %v", err)
	}
	// The task row is untouched (still working, not spuriously terminal).
	if got, _ := tasks.Get(ctx, task.ID); got.Status != protocol.TaskWorking {
		t.Fatalf("task status = %q, want still working", got.Status)
	}

	// Once postRun marks it input_required, the same decision goes through.
	if err := tasks.MarkInputRequired(ctx, task.ID, task.RunID); err != nil {
		t.Fatalf("mark input_required: %v", err)
	}
	if _, _, err := runner.resolveTestCall(ctx, pausedRun, "call-race-1", true, ApprovalOnce, "", nil); err != nil {
		t.Fatalf("resolve after input_required: %v", err)
	}
	if _, err := approvals.Get(ctx, task.RunID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("pending row should be consumed after a successful resolve, got %v", err)
	}
}

// Single-agent fixtures use the same agent for the run and each interruption.
func marshalTestPause(state *agents.RunState, id string) ([]byte, error) {
	state.Extra = map[string]json.RawMessage{agentRegistryKey: json.RawMessage(configIDRegistry)}
	for _, item := range state.Interruptions {
		item.Agent = state.CurrentAgent
	}
	return state.MarshalJSONWithAgentKeys(map[*agents.Agent]string{state.CurrentAgent: id})
}

func (r *Runner) resolveTestCall(ctx context.Context, runID, callID string, approve bool, scope ApprovalScope, reason string, onDone func(*RunOutcome)) (string, string, error) {
	pending, call, err := r.Deps.PendingApprovals.FindCall(ctx, runID, callID)
	if err != nil {
		return "", "", err
	}
	return r.ResolveOwnedCall(ctx, pending, call, approve, scope, reason, onDone)
}

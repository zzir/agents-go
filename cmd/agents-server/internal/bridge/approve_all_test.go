package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/sandboxes"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
	"github.com/zzir/agents-go/sandbox"
)

// pausedOn writes a pause of the session's run on the given exec_command
// calls (plus any extra interruptions), as the runner would have.
func pausedOn(t *testing.T, runner *Runner, sess *store.Session, ac *store.AgentConfig, ws *store.Workspace, callIDs []string, extra ...*agents.ToolApprovalItem) ApprovalBatch {
	t.Helper()
	args := `{"cmd":"echo ok","timeout_seconds":0,"workdir":"","session_id":""}`
	var items []*agents.ToolApprovalItem
	batch := ApprovalBatch{RunID: store.NewID(), ApprovalID: store.NewID(), ToolCallIDs: callIDs}
	var calls []store.PendingToolCall
	for _, id := range callIDs {
		var raw agents.OutputItem
		if err := json.Unmarshal([]byte(`{"type":"function_call","call_id":"`+id+`","name":"exec_command","arguments":`+strconv.Quote(args)+`}`), &raw); err != nil {
			t.Fatal(err)
		}
		items = append(items, &agents.ToolApprovalItem{Agent: &agents.Agent{Name: ac.Name}, ToolName: "exec_command", CallID: id, Raw: raw})
		calls = append(calls, store.PendingToolCall{ApprovalID: batch.ApprovalID, ToolCallID: id, ToolName: "exec_command", Arguments: args})
	}
	for _, it := range extra {
		items = append(items, it)
		calls = append(calls, store.PendingToolCall{ApprovalID: batch.ApprovalID, ToolCallID: it.CallID, ToolName: it.ToolName, Arguments: "{}"})
	}
	state := &agents.RunState{
		CurrentAgent:  &agents.Agent{Name: ac.Name},
		Approvals:     agents.NewApprovalStore(),
		UserInput:     userInputItems(t, `{"role":"user","content":"run it"}`),
		Interruptions: items,
	}
	stateJSON, err := state.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	callsJSON, _ := json.Marshal(calls)
	if err := runner.Deps.PendingApprovals.Save(context.Background(), &store.PendingApproval{
		RunID: batch.RunID, SessionID: sess.ID, AgentConfigID: ac.ID, WorkspaceID: ws.ID, State: string(stateJSON), ToolCalls: callsJSON,
	}); err != nil {
		t.Fatal(err)
	}
	return batch
}

// One Approve all on a pause of several calls resumes the run once, with
// every call approved; a call a person confirms one by one (a workflow) is left
// out, and a pause made only of those is refused before anything is claimed.
func TestApproveAllResumesOnce(t *testing.T) {
	ctx := context.Background()
	db := testdb.New(t)
	var modelCalls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		modelCalls.Add(1)
		send := sseWriter(w)
		sseCreated(send)
		send("response.completed", map[string]any{
			"type": "response.completed", "sequence_number": 1,
			"response": map[string]any{
				"id": "resp_1", "object": "response", "created_at": 0, "status": "completed", "model": "gpt-test",
				"output": []any{map[string]any{
					"type": "message", "id": "msg_1", "status": "completed", "role": "assistant",
					"content": []any{map[string]any{"type": "output_text", "text": "done", "annotations": []any{}}},
				}},
				"usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2},
			},
		})
	}))
	defer srv.Close()
	oldTransport := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	defer func() { http.DefaultTransport = oldTransport }()

	agentConfigs := store.NewAgentConfigStore(db)
	sessions := store.NewSessionStore(db)
	users := store.NewUserStore(db)
	if _, err := users.EnsureLocalUser(ctx); err != nil {
		t.Fatal(err)
	}
	targets := store.NewSandboxStore(db)
	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "approver", Model: "gpt-test", ProviderID: testProvider(t, db, "p", "sk-x", srv.URL)}
	if err := agentConfigs.Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	tg := &store.Sandbox{ID: store.NewID(), Name: "L", Type: "docker", Config: []byte(`{"image":"i"}`)}
	if err := targets.Create(ctx, tg); err != nil {
		t.Fatal(err)
	}
	mgr := sandboxes.NewManager()
	mgr.SetBuildOverride(func(sandboxes.Spec) (sandbox.Sandbox, error) { return &sandbox.LocalSandbox{}, nil })
	runner := testRunner(ctx, t, db, func(d *AgentDeps) { d.SandboxManager = mgr })
	ws := &store.Workspace{OwnerID: store.LocalUserID, SandboxID: tg.ID, Name: "p"}
	if err := runner.Deps.Workspaces.Create(ctx, ws); err != nil {
		t.Fatal(err)
	}
	sess := &store.Session{OwnerID: store.LocalUserID, ID: store.NewID(), Name: "s", WorkspaceID: ws.ID}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatal(err)
	}

	// No pause: nothing to approve.
	if _, _, err := runner.ApproveAll(ctx, sess.ID, ApprovalBatch{}, nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("approve-all with no pause: err = %v, want ErrNotFound", err)
	}

	// An older planning pause cannot resume with unrestricted tools.
	var legacyCall agents.OutputItem
	if err := json.Unmarshal([]byte(`{"type":"function_call","call_id":"retired","name":"submit_plan","arguments":"{}"}`), &legacyCall); err != nil {
		t.Fatal(err)
	}
	legacy := pausedOn(t, runner, sess, ac, ws, nil, &agents.ToolApprovalItem{Agent: &agents.Agent{Name: ac.Name}, ToolName: "submit_plan", CallID: "retired", Raw: legacyCall})
	if _, _, err := runner.ResolveApproval(ctx, "retired", true, ApprovalOnce, "", nil); !errors.Is(err, ErrRetiredPlan) {
		t.Fatalf("legacy plan resume: %v", err)
	}
	if err := runner.Deps.PendingApprovals.Delete(ctx, legacy.RunID); err != nil {
		t.Fatal(err)
	}

	// A pause made only of a workflow: refused, the row kept.
	var workflowRaw agents.OutputItem
	if err := json.Unmarshal([]byte(`{"type":"function_call","call_id":"call-workflow","name":"`+WorkflowSaveToolName+`","arguments":"{}"}`), &workflowRaw); err != nil {
		t.Fatal(err)
	}
	workflowPause := pausedOn(t, runner, sess, ac, ws, nil, &agents.ToolApprovalItem{Agent: &agents.Agent{Name: ac.Name}, ToolName: WorkflowSaveToolName, CallID: "call-workflow", Raw: workflowRaw})
	if _, _, err := runner.ApproveAll(ctx, sess.ID, workflowPause, nil); !errors.Is(err, ErrNothingToApproveAll) {
		t.Fatalf("approve-all on a workflow-only pause: err = %v, want ErrNothingToApproveAll", err)
	}
	if rows, _ := runner.Deps.PendingApprovals.ListBySession(ctx, sess.ID); len(rows) != 1 {
		t.Fatalf("the refused pause was claimed: %d rows left", len(rows))
	}
	if err := runner.Deps.PendingApprovals.Delete(ctx, workflowPause.RunID); err != nil {
		t.Fatal(err)
	}

	// A client can address the child session directly, but still has to
	// answer its task's calls individually.
	child := &store.Session{OwnerID: sess.OwnerID, ID: store.NewID(), Name: "task", Hidden: true}
	if err := sessions.Create(ctx, child); err != nil {
		t.Fatal(err)
	}
	taskBatch := pausedOn(t, runner, child, ac, ws, []string{"task-a", "task-b"})
	task := &store.Task{ID: store.NewID(), RunID: taskBatch.RunID, ParentSessionID: sess.ID, ChildSessionID: child.ID, Status: "input_required"}
	if err := runner.Deps.Tasks.Create(ctx, task); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runner.ApproveAll(ctx, child.ID, taskBatch, nil); !errors.Is(err, ErrApprovalChanged) {
		t.Fatalf("task batch: %v, want ErrApprovalChanged", err)
	}
	if _, err := runner.Deps.PendingApprovals.Get(ctx, taskBatch.RunID); err != nil {
		t.Fatalf("missing child approval: %v", err)
	}

	batch := pausedOn(t, runner, sess, ac, ws, []string{"call-a", "call-b"})
	// Corrupt the displayed projection only. It cannot authorize the hidden
	// second command still present in the SDK state.
	pause, err := runner.Deps.PendingApprovals.Get(ctx, batch.RunID)
	if err != nil {
		t.Fatal(err)
	}
	incomplete := *pause
	incomplete.ToolCalls, _ = json.Marshal(pause.ParsedToolCalls()[:1])
	if err := runner.Deps.PendingApprovals.Save(ctx, &incomplete); err != nil {
		t.Fatal(err)
	}
	partial := batch
	partial.ToolCallIDs = partial.ToolCallIDs[:1]
	if _, _, err := runner.ApproveAll(ctx, sess.ID, partial, nil); !errors.Is(err, ErrApprovalChanged) {
		t.Fatalf("hidden command: %v, want ErrApprovalChanged", err)
	}
	if err := runner.Deps.PendingApprovals.Save(ctx, pause); err != nil {
		t.Fatal(err)
	}
	for name, stale := range map[string]ApprovalBatch{
		"different run":                         {store.NewID(), batch.ApprovalID, batch.ToolCallIDs},
		"same run and call IDs, previous pause": {batch.RunID, store.NewID(), batch.ToolCallIDs},
		"no version":                            {batch.RunID, "", batch.ToolCallIDs},
		"partial":                               {batch.RunID, batch.ApprovalID, []string{"call-a"}},
		"extra":                                 {batch.RunID, batch.ApprovalID, []string{"call-a", "call-b", "call-c"}},
		"substituted":                           {batch.RunID, batch.ApprovalID, []string{"call-a", "call-c"}},
		"repeated":                              {batch.RunID, batch.ApprovalID, []string{"call-a", "call-a"}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := runner.ApproveAll(ctx, sess.ID, stale, nil); !errors.Is(err, ErrApprovalChanged) {
				t.Fatalf("stale batch: %v, want ErrApprovalChanged", err)
			}
			if _, err := runner.Deps.PendingApprovals.Get(ctx, batch.RunID); err != nil || modelCalls.Load() != 0 {
				t.Fatalf("stale decision disturbed the pending run: %v, model calls %d", err, modelCalls.Load())
			}
		})
	}

	// Order does not matter. Both commands are approved in one resume.
	batch.ToolCallIDs = []string{"call-b", "call-a"}
	done := make(chan *RunOutcome, 1)
	runID, n, err := runner.ApproveAll(ctx, sess.ID, batch, func(res *RunOutcome) { done <- res })
	if err != nil {
		t.Fatalf("approve-all: %v", err)
	}
	if n != 2 || runID != batch.RunID {
		t.Fatalf("approve-all approved %d calls on run %q, want 2 on the resumed run", n, runID)
	}
	var res *RunOutcome
	select {
	case res = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("the resumed run did not finish")
	}
	if res.ErrCode != "" || res.FinalText != "done" {
		t.Fatalf("resumed run = %q %q / %q, want completed with the answer", res.ErrCode, res.ErrMessage, res.FinalText)
	}
	if got := modelCalls.Load(); got != 1 {
		t.Fatalf("the model was called %d times after one approve-all, want 1", got)
	}
	if rows, _ := runner.Deps.PendingApprovals.ListBySession(ctx, sess.ID); len(rows) != 0 {
		t.Fatalf("%d pauses left after the resume", len(rows))
	}
	// A second approve-all finds nothing: the one claim was the resume's.
	if _, _, err := runner.ApproveAll(ctx, sess.ID, batch, nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("approve-all after the resume: err = %v, want ErrNotFound", err)
	}
}

func TestApprovalBatchRejectsAnIDSharedWithAnIndividualDecision(t *testing.T) {
	batch := ApprovalBatch{RunID: store.NewID(), ApprovalID: store.NewID(), ToolCallIDs: []string{"same"}}
	calls, _ := json.Marshal([]store.PendingToolCall{
		{ToolCallID: "same", ApprovalID: batch.ApprovalID, ToolName: "exec_command"},
		{ToolCallID: "same", ApprovalID: batch.ApprovalID, ToolName: "memory_write"},
	})
	p := &store.PendingApproval{RunID: batch.RunID, ToolCalls: calls}
	if _, err := batch.match(p); !errors.Is(err, ErrApprovalChanged) {
		t.Fatalf("ambiguous ID: %v, want ErrApprovalChanged", err)
	}
}

func markLegacyPlanning(t *testing.T, r *Runner, sess *store.Session) {
	t.Helper()
	ctx := t.Context()
	if _, err := r.db.ExecContext(ctx, "ALTER TABLE sessions ADD COLUMN planning BOOLEAN"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.db.ExecContext(ctx, "UPDATE sessions SET planning = TRUE WHERE id = ?", sess.ID); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyPlanReadApproval(t *testing.T) {
	ctx := t.Context()
	r, sess, ac := systemFixture(t, func(int, []byte) []any { return sayOutput("done") })
	markLegacyPlanning(t, r, sess)
	// Older planning runs could pause for a named read before submitting a plan.
	var raw agents.OutputItem
	if err := json.Unmarshal([]byte(`{"type":"function_call","call_id":"legacy-read","name":"read_skill","arguments":"{\"name\":\"format\"}"}`), &raw); err != nil {
		t.Fatal(err)
	}
	batch := pausedOn(t, r, sess, ac, &store.Workspace{}, nil, &agents.ToolApprovalItem{
		Agent: &agents.Agent{Name: ac.Name}, ToolName: "read_skill", CallID: "legacy-read", Raw: raw,
	})
	batch.ToolCallIDs = []string{"legacy-read"}
	if _, _, err := r.ApproveAll(ctx, sess.ID, batch, nil); !errors.Is(err, ErrRetiredPlan) {
		t.Fatalf("bulk resume of a planning read: %v", err)
	}
	for _, approve := range []bool{true, false} {
		if _, _, err := r.ResolveApproval(ctx, "legacy-read", approve, ApprovalOnce, "", nil); !errors.Is(err, ErrRetiredPlan) {
			t.Fatalf("planning read decision %v: %v", approve, err)
		}
	}
	if _, err := r.Deps.PendingApprovals.Get(ctx, batch.RunID); err != nil {
		t.Fatalf("legacy pause must remain cancellable: %v", err)
	}
}

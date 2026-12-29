package bridge

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestIMTaskApprovalAndWake(t *testing.T) {
	for _, mode := range []string{"public", "local", "workflow", "disabled", "command"} {
		t.Run(mode, func(t *testing.T) { runIMTaskTest(t, mode) })
	}
}

func runIMTaskTest(t *testing.T, mode string) {
	t.Helper()
	ctx := t.Context()
	m, srv := newRecordingModel(t, func(call int, body []byte) []any {
		text := string(body)
		if strings.Contains(text, "personal-only") || strings.Contains(text, "unlisted-agent") {
			t.Error("private data or an unlisted agent reached the model")
		}
		if call == 1 {
			if mode == "command" {
				return callOutput("spawn", "exec_command", `{"cmd":"sleep 0.3; echo inspected","background":true}`)
			}
			args := `{"agent_name":"assistant","input":"brief","label":"inspection","workflow":""}`
			if mode == "workflow" {
				args = `{"workflow":"review","input":"brief","label":"","agent_name":""}`
			}
			return callOutput("spawn", "spawn_task", args)
		}
		if strings.Contains(text, "child-instructions") {
			if strings.Contains(text, "spawn_task") || strings.Contains(text, "memory_write") {
				t.Error("task received foreground tools")
			}
			if mode != "workflow" && !strings.Contains(text, "function_call_output") {
				return callOutput("child-cmd", "exec_command", `{"cmd":"echo inspected","timeout_seconds":0,"workdir":"","session_id":""}`)
			}
			return sayOutput("inspection finished")
		}
		return sayOutput("reported")
	})
	defer srv.Close()
	r, ordinary, ac := trustFixture(t, srv.URL)
	ac.Memory.Tools = true
	ac.Behavior.Subagents = true
	ac.Behavior.BackgroundCommands = mode == "command"
	if _, err := r.db.NewUpdate().Model(ac).Column("memory", "behavior").WherePK().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	worker := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "assistant", Model: "gpt-test", Instructions: "child-instructions", ProviderID: ac.ProviderID, Memory: store.MemoryGroup{Tools: true}}
	if err := r.Deps.AgentConfigs.Create(ctx, worker); err != nil {
		t.Fatal(err)
	}
	unlisted := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "unlisted-agent", Model: "gpt-test", ProviderID: ac.ProviderID, Memory: store.MemoryGroup{Tools: true}}
	if err := r.Deps.AgentConfigs.Create(ctx, unlisted); err != nil {
		t.Fatal(err)
	}
	if err := r.Deps.Memories.Upsert(ctx, &store.Memory{ScopeKind: "user", ScopeID: store.LocalUserID, Key: "MEMORY.md", Content: "personal-only", WrittenBy: "user"}, nil); err != nil {
		t.Fatal(err)
	}
	wf := &store.Workflow{OwnerID: store.LocalUserID, Name: "review", Description: "check work", Steps: store.WorkflowSteps{
		{Name: "first", AgentConfigID: worker.ID, Prompt: "inspect", PauseBefore: true},
		{Name: "next", AgentConfigID: worker.ID, Prompt: "verify"},
	}}
	if err := store.NormalizeWorkflow(wf); err != nil {
		t.Fatal(err)
	}
	if err := r.Deps.Workflows.Create(ctx, wf); err != nil {
		t.Fatal(err)
	}
	sess, row := setupIMThread(t, r, ac.ID, ordinary.WorkspaceID)
	r.Deps.SandboxManager.Trust().ForSession(sess.ID).AllowAll(testCommandScope(t, r, ac.ID, ordinary.WorkspaceID))
	a, err := r.Deps.IM.GetAccount(ctx, row.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	a.TaskAgents = store.StringList{worker.ID}
	a.TaskWorkflows = store.StringList{wf.ID}
	a.TaskCommands = mode == "command"
	if _, err := r.db.NewUpdate().Model(a).Column("task_agents", "task_workflows", "task_commands").WherePK().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	service := r.IM.(*imStub)
	base := service.outcome
	service.outcome = func(out *RunOutcome) {
		if out.SessionID == sess.ID {
			base(out)
		}
	}
	service.check = func(_ context.Context, root *store.IMRun) error {
		if root.ID != row.ID || root.Initiator != "U123" || root.ThreadTS != "42.0" {
			return store.ErrIMAccess
		}
		return nil
	}
	id := row.ID
	dest := "thread"
	if mode == "local" {
		dest = "local"
		id, err = r.StartRun(sess.ID, "", "", RunInput{Text: "check", Intent: "local"}, nil)
	} else {
		_, err = r.StartIMRun(id, sess.ID, ac.ID, sess.WorkspaceID, row.Input, func() error { return r.Deps.IM.Claim(ctx, row) })
	}
	if err != nil {
		t.Fatal(err)
	}
	if status := awaitRunSettled(t, r, id); status != RunInterrupted {
		t.Fatalf("parent status %s, tools: %v", status, m.toolsOfCall(1))
	}
	p, call, err := r.Deps.PendingApprovals.FindCall(ctx, id, "spawn")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.ResolveOwnedCall(ctx, p, call, true, ApprovalOnce, "", nil); err != nil {
		t.Fatal(err)
	}
	if status := awaitRunSettled(t, r, id); status != RunCompleted {
		t.Fatal(status)
	}
	var task *store.Task
	for deadline := time.Now().Add(5 * time.Second); ; {
		rows, err := r.Deps.Tasks.ListByParent(ctx, sess.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 1 && (rows[0].Status == protocol.TaskInputRequired || mode == "command") {
			task = &rows[0]
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("waiting for child approval. rows %+v, model %s", rows, m.bodyOfCall(2))
		}
		time.Sleep(10 * time.Millisecond)
	}
	child, err := r.Deps.Sessions.Get(ctx, task.ChildSessionID)
	if err != nil || !child.IsIM() || !child.Hidden || child.IMKind != "task" || child.IMPlaceID != sess.IMPlaceID || task.IMParentRunID != id {
		t.Fatalf("lost authority: %+v %+v %v", task, child, err)
	}
	if _, err := r.StartRun(child.ID, "", "", RunInput{Text: "manual", Intent: "local"}, nil); !errors.Is(err, ErrIMBinding) {
		t.Fatal("direct child launch", err)
	}
	if mode == "command" {
		if task.Kind != store.TaskKindCommand {
			t.Fatal("missing background command")
		}
		awaitIMWake(t, r, task, dest, "inspected")
		return
	}
	if err := r.Deps.Sessions.Delete(ctx, sess.ID); !errors.Is(err, store.ErrIMConflict) {
		t.Fatal("deleted parent while awaiting approval", err)
	}
	p, err = r.Deps.PendingApprovals.Get(ctx, task.RunID)
	if err != nil {
		t.Fatal(err)
	}
	decision := p.ParsedToolCalls()[0]
	if decision.ApprovalID == "" || decision.ApprovalID == call.ApprovalID {
		t.Fatal("missing child approval id")
	}
	if mode == "disabled" {
		if err := r.Deps.IM.Disable(ctx, a.ID); err != nil {
			t.Fatal(err)
		}
		if _, _, err := r.ResolveOwnedCall(ctx, p, &decision, true, ApprovalOnce, "", nil); err == nil {
			t.Fatal("resumed a disabled account")
		}
		r.CancelIMTasks(ctx, a.ID)
		ended, err := r.Deps.Tasks.Get(ctx, task.ID)
		if err != nil || ended.Status != protocol.TaskCancelled {
			t.Fatal(ended, err)
		}
		return
	}
	if _, _, err := r.ResolveOwnedCall(ctx, p, &decision, true, ApprovalAll, "", nil); !errors.Is(err, ErrIMBinding) {
		t.Fatal(err)
	}
	if _, _, err := r.ResolveOwnedCall(ctx, p, &decision, true, ApprovalOnce, "", nil); err != nil {
		t.Fatal(err)
	}
	awaitIMWake(t, r, task, dest, "inspection finished")
	if !slices.Contains(m.toolsOfCall(1), "spawn_task") {
		t.Fatal("missing authorized targets")
	}
}

func awaitIMWake(t *testing.T, r *Runner, task *store.Task, dest, expected string) {
	t.Helper()
	ctx := t.Context()
	for deadline := time.Now().Add(6 * time.Second); ; {
		history, err := r.Deps.IM.History(ctx, task.ParentSessionID)
		if err != nil {
			t.Fatal(err)
		}
		if len(history) >= 2 && history[0].Status == "completed" {
			wake := history[0]
			if len(history) != 2 || wake.Source != "wake" || wake.Destination != dest || wake.ParentID != task.IMParentRunID ||
				!strings.Contains(wake.Input, expected) || wake.Initiator != history[1].Initiator {
				t.Fatalf("wrong wake %+v", history)
			}
			r.hub.waitDone(wake.ID, time.Now().Add(time.Second))
			break
		}
		if time.Now().After(deadline) {
			debts, _ := r.Deps.Wakeups.Pending(ctx, task.ParentSessionID)
			current, _ := r.Deps.Tasks.Get(ctx, task.ID)
			t.Fatalf("missing wake history=%+v debts=%+v task=%+v", history, debts, current)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

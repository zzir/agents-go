package bridge

import (
	"context"
	"encoding/json"
	"slices"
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

// Check actual requests and the persisted Context panel under each policy.
func TestWorkspaceToolsByApproval(t *testing.T) {
	for _, tc := range []struct {
		name      string
		approval  store.ApprovalGroup
		execution []string
	}{
		{"default", store.ApprovalGroup{}, []string{"exec_command", "apply_patch"}},
		{"changes", store.ApprovalGroup{Mode: "on_change"}, []string{"exec_command", "apply_patch", "read_file", "list_files"}},
		{"always", store.ApprovalGroup{Mode: "always"}, []string{"exec_command", "apply_patch", "read_file", "list_files"}},
		{"command", store.ApprovalGroup{ApproveTools: store.StringList{"exec_command"}}, []string{"exec_command", "apply_patch", "read_file", "list_files"}},
		{"named read", store.ApprovalGroup{ApproveTools: store.StringList{"read_file"}}, []string{"exec_command", "apply_patch", "read_file"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			model, srv := newRecordingModel(t, func(_ int, _ []byte) []any {
				return sayOutput("done")
			})
			r, sessions, _, configs := newTaskTestRunner(t)
			ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "coder", Model: "gpt-test",
				ProviderID: testProvider(t, r.db, "model", "k", srv.URL), Approval: tc.approval}
			if err := configs.Create(ctx, ac); err != nil {
				t.Fatal(err)
			}
			id := store.NewID()
			createSandbox(t, r, id)
			sess := &store.Session{OwnerID: store.LocalUserID, ID: store.NewID(), Name: "chat", WorkspaceID: createWorkspace(t, r, "work", id)}
			if err := sessions.Create(ctx, sess); err != nil {
				t.Fatal(err)
			}
			r.Deps.SandboxManager.SetBuildOverride(func(sandboxes.Spec) (sandbox.Sandbox, error) { return &sandbox.LocalSandbox{}, nil })
			if out := runChat(t, r, sess, ac, "Inspect the workspace"); out.ErrCode != "" || out.Interrupted {
				t.Fatalf("run: %+v", out)
			}
			if got := model.toolsOfCall(1); !slices.Equal(got, tc.execution) {
				t.Fatalf("tools = %v, want %v", got, tc.execution)
			}
			profile, err := r.Deps.ContextProfiles.Get(ctx, sess.ID)
			if err != nil || profile == nil {
				t.Fatalf("profile: %v, %v", profile, err)
			}
			bucket := store.ToolBucket{Source: store.ToolSourceSandbox}
			for _, tool := range sandboxes.ToolSurface() {
				if slices.Contains(tc.execution, tool.Name) {
					bucket.Count++
					bucket.Chars += store.ToolChars(tool)
				}
			}
			if !slices.Contains(profile.Tools, bucket) {
				t.Errorf("profile: %v missing %+v", profile.Tools, bucket)
			}
		})
	}
}

// The rebuilt agent is the one the SDK re-runs on approval, so the
// registry MUST carry the run's sandbox-backed tools: built with an empty
// workspace id, the approved call fails with "tool not found on agent".
func TestBuildAgentRegistryIncludesSandboxTools(t *testing.T) {
	ctx := context.Background()
	db := testdb.New(t)

	agentConfigs := store.NewAgentConfigStore(db)
	targets := store.NewSandboxStore(db)

	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "coder", Model: "gpt-test", ProviderID: testProvider(t, db, "p", "sk-x", "")}
	if err := agentConfigs.Create(ctx, ac); err != nil {
		t.Fatalf("create agent: %v", err)
	}
	// Building tools never contacts the daemon, so a plain docker pair works.
	tg := &store.Sandbox{ID: store.NewID(), Name: "L", Type: "docker", Config: []byte(`{"image":"i"}`)}
	if err := targets.Create(ctx, tg); err != nil {
		t.Fatalf("create target: %v", err)
	}

	runner := testRunner(ctx, t, db)
	ws := &store.Workspace{OwnerID: store.LocalUserID, SandboxID: tg.ID, Name: "p"}
	if err := runner.Deps.Workspaces.Create(ctx, ws); err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	hasExec := func(reg map[string]*agents.Agent) bool {
		a := reg[ac.ID]
		if a == nil {
			t.Fatal("registry missing the agent")
		}
		for _, tool := range a.Tools {
			if tool.Name == "exec_command" {
				return true
			}
		}
		return false
	}

	// With the workspace id: the resolved agent must carry exec_command.
	withSb, err := runner.buildForRun(ctx, ac.ID, ws.ID, false, "", nil)
	if err != nil {
		t.Fatalf("buildForRun(workspace, false): %v", err)
	}
	defer withSb.Release()
	if !hasExec(withSb.approvalRegistry()) {
		t.Error("registry built with a workspace id is missing exec_command")
	}

	// Without it, exec_command is absent — this is exactly the state that
	// stranded approvals, so the fix is that ResolveApproval passes the id.
	noSb, err := runner.buildForRun(ctx, ac.ID, "", false, "", nil)
	if err != nil {
		t.Fatalf("buildForRun(none, false): %v", err)
	}
	defer noSb.Release()
	if hasExec(noSb.approvalRegistry()) {
		t.Error("registry built with no workspace id unexpectedly has exec_command")
	}
}

// A resumed run executes on the agent the approval path rebuilt: one sandbox
// acquire per decision, not one for the registry and a second for the segment.
func TestResumeBuildsTheAgentOnce(t *testing.T) {
	ctx := context.Background()
	db := testdb.New(t)
	var tools []string
	srv := recordToolsModel(t, &tools)
	defer srv.Close()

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
	// Every Acquire ends in exactly one release, and a release reads the idle
	// window before anything else — so the window provider counts holders.
	var releases atomic.Int32
	mgr.SetIdleTimeout(func() time.Duration { releases.Add(1); return 0 })

	runner := testRunner(ctx, t, db, func(d *AgentDeps) { d.SandboxManager = mgr })
	ws := &store.Workspace{OwnerID: store.LocalUserID, SandboxID: tg.ID, Name: "p"}
	if err := runner.Deps.Workspaces.Create(ctx, ws); err != nil {
		t.Fatal(err)
	}
	sess := &store.Session{OwnerID: store.LocalUserID, ID: store.NewID(), Name: "s", WorkspaceID: ws.ID}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatal(err)
	}

	args := `{"cmd":"echo ok","timeout_seconds":0,"workdir":"","session_id":""}`
	var rawCall agents.OutputItem
	if err := json.Unmarshal([]byte(`{"type":"function_call","call_id":"call-once-1","name":"exec_command","arguments":`+strconv.Quote(args)+`}`), &rawCall); err != nil {
		t.Fatal(err)
	}
	state := &agents.RunState{
		CurrentAgent: &agents.Agent{Name: "approver"},
		Approvals:    agents.NewApprovalStore(),
		UserInput:    userInputItems(t, `{"role":"user","content":"run it"}`),
		Interruptions: []*agents.ToolApprovalItem{{
			Agent: &agents.Agent{Name: "approver"}, ToolName: "exec_command", CallID: "call-once-1", Raw: rawCall,
		}},
	}
	stateJSON, err := marshalTestPause(state, ac.ID)
	if err != nil {
		t.Fatal(err)
	}
	calls, _ := json.Marshal([]store.PendingToolCall{{ToolCallID: "call-once-1", ToolName: "exec_command", Arguments: args}})
	pausedRun := store.NewID()
	if err := runner.Deps.PendingApprovals.Save(ctx, &store.PendingApproval{
		RunID: pausedRun, SessionID: sess.ID, AgentConfigID: ac.ID, WorkspaceID: ws.ID, State: string(stateJSON), ToolCalls: calls,
	}); err != nil {
		t.Fatal(err)
	}

	done := make(chan *RunOutcome, 1)
	if _, _, err := runner.resolveTestCall(ctx, pausedRun, "call-once-1", true, ApprovalOnce, "", func(res *RunOutcome) { done <- res }); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	var res *RunOutcome
	select {
	case res = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("the resumed run did not finish")
	}
	if res.ErrCode != "" || res.FinalText != "done" {
		t.Fatalf("resumed run = %q %q / %q, want it completed with the model's answer", res.ErrCode, res.ErrMessage, res.FinalText)
	}
	if got := releases.Load(); got != 1 {
		t.Fatalf("the sandbox was acquired %d times over one resume, want 1", got)
	}
}

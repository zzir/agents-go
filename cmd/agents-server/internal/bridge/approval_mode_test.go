package bridge

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/sandboxes"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
	"github.com/zzir/agents-go/sandbox"
)

// The mode is an enum refused at save, and "*" cannot ride beside a mode
// that asks: it would route exec_command around its per-command gate.
func TestDecodeAgentSpecApprovalMode(t *testing.T) {
	for _, mode := range []string{"", store.ApprovalModeNever, store.ApprovalModeOnChange, store.ApprovalModeAlways} {
		ac := &store.AgentConfig{Name: "a", Model: "m", Approval: store.ApprovalGroup{Mode: mode, ApproveTools: store.StringList{"apply_patch"}}}
		if _, err := DecodeAgentSpec(ac); err != nil {
			t.Fatalf("mode %q: %v", mode, err)
		}
	}
	if _, err := DecodeAgentSpec(&store.AgentConfig{Name: "a", Model: "m", Approval: store.ApprovalGroup{Mode: "sometimes"}}); err == nil || !strings.Contains(err.Error(), "approval mode") {
		t.Fatalf("an unknown mode: %v", err)
	}
	for _, mode := range []string{"", store.ApprovalModeNever} {
		if _, err := DecodeAgentSpec(&store.AgentConfig{Name: "a", Model: "m", Approval: store.ApprovalGroup{Mode: mode, ApproveTools: store.StringList{"*"}}}); err == nil {
			t.Fatalf("accepted \"*\" under mode %q: %v", mode, err)
		}
	}
	if _, err := DecodeAgentSpec(&store.AgentConfig{Name: "a", Model: "m", Approval: store.ApprovalGroup{Mode: store.ApprovalModeOnChange, ApproveTools: store.StringList{"*"}}}); err == nil || !strings.Contains(err.Error(), `"*"`) {
		t.Fatalf("\"*\" beside on_change: %v", err)
	}
}

// asks reports what a tool's own predicate answers for one call (the agent
// list is not consulted: the mode must stand on the predicates alone).
func asks(t *testing.T, tool *agents.Tool, rc *agents.RunContext) bool {
	t.Helper()
	if tool.NeedsApprovalFunc == nil {
		return tool.NeedsApproval
	}
	need, err := tool.NeedsApprovalFunc(context.Background(), rc, `{"cmd":"true","timeout_seconds":0,"workdir":"","session_id":""}`, "c1")
	if err != nil {
		t.Fatalf("%s: predicate: %v", tool.Name, err)
	}
	return need
}

// approvalModeRunner is a runner over a workspace with a local sandbox and an
// entry agent that hands off to a target, both in the given mode.
func approvalModeRunner(t *testing.T, mode string, approveTools ...string) (*Runner, *store.AgentConfig, *store.Workspace) {
	t.Helper()
	ctx := context.Background()
	db := testdb.New(t)
	agentConfigs := store.NewAgentConfigStore(db)
	targets := store.NewSandboxStore(db)
	tg := &store.Sandbox{ID: store.NewID(), Name: "L", Type: "docker", Config: []byte(`{"image":"i"}`)}
	if err := targets.Create(ctx, tg); err != nil {
		t.Fatal(err)
	}
	pid := testProvider(t, db, "p", "sk-x", "")
	approval := store.ApprovalGroup{Mode: mode, ApproveTools: approveTools}
	target := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "target", Model: "gpt-test", ProviderID: pid, Approval: approval}
	if err := agentConfigs.Create(ctx, target); err != nil {
		t.Fatal(err)
	}
	entry := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "entry", Model: "gpt-test", ProviderID: pid, Approval: approval,
		Behavior: store.BehaviorGroup{Checklist: true, Subagents: true}, Handoffs: []string{target.ID}}
	if err := agentConfigs.Create(ctx, entry); err != nil {
		t.Fatal(err)
	}
	mgr := sandboxes.NewManager()
	mgr.SetBuildOverride(func(sandboxes.Spec) (sandbox.Sandbox, error) { return &sandbox.LocalSandbox{}, nil })
	runner := testRunner(ctx, t, db, func(d *AgentDeps) { d.SandboxManager = mgr })
	ws := &store.Workspace{OwnerID: store.LocalUserID, SandboxID: tg.ID, Name: "p"}
	if err := runner.Deps.Workspaces.Create(ctx, ws); err != nil {
		t.Fatal(err)
	}
	return runner, entry, ws
}

// The same read-only classification applies across the full agent graph.
func TestApprovalModeOnChangeCoversEntryHandoffAndBackground(t *testing.T) {
	runner, entry, ws := approvalModeRunner(t, store.ApprovalModeOnChange)
	built, err := runner.buildFullAgent(context.Background(), entry.ID, ws.ID, false, store.LocalUserID)
	if err != nil {
		t.Fatal(err)
	}
	defer built.Release()
	compare := func(name string, agent *agents.Agent, wantAsked ...string) {
		t.Helper()
		var asked []string
		for _, tool := range agent.Tools {
			if asks(t, tool, nil) {
				asked = append(asked, tool.Name)
			}
		}
		// The sets are what the surface promises: writes in, reads out.
		for _, want := range append([]string{"apply_patch", execCommandToolName}, wantAsked...) {
			if !slices.Contains(asked, want) {
				t.Errorf("%s: %s is not asked about", name, want)
			}
		}
		for _, read := range []string{"read_file", "list_files", "task_status"} {
			if slices.Contains(asked, read) {
				t.Errorf("%s: %s is asked about", name, read)
			}
		}
	}
	compare("entry", built.Agent, ChecklistToolName, SpawnToolName)
	var target *agents.Agent
	for _, h := range built.Agent.Handoffs {
		target = h.Target
	}
	if target == nil {
		t.Fatal("the entry agent has no handoff target")
	}
	compare("target", target)
	bg, err := runner.buildFullAgent(context.Background(), entry.ID, ws.ID, true, store.LocalUserID)
	if err != nil {
		t.Fatal(err)
	}
	defer bg.Release()
	compare("background", bg.Agent, ChecklistToolName)
}

// An MCP tool is a change unless the server's config names it, whatever the
// server says about it; the comparison holds through the listing wrapper.
func TestApprovalModeOnChangeFollowsTheMCPAllowList(t *testing.T) {
	hinted := noopTool("docs__hinted")
	hinted.ReadOnly = true // the server's readOnlyHint
	srv := fakeMCPServer{name: "docs", tools: []*agents.Tool{noopTool("docs__search"), hinted, noopTool("docs__write")}}
	build := func() *BuildResult {
		return &BuildResult{
			Agent:       &agents.Agent{Name: "a", MCPServers: []agents.MCPServer{srv}},
			readOnlyMCP: map[string]bool{"docs__search": true},
			Config:      store.AgentConfig{Approval: store.ApprovalGroup{Mode: store.ApprovalModeOnChange}},
		}
	}
	r := build()
	applyApprovalMode(r)
	listed, err := r.Agent.MCPServers[0].ListTools(t.Context(), nil, r.Agent)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listed {
		if got, want := asks(t, tool, nil), tool.Name != "docs__search"; got != want {
			t.Errorf("%s: asked=%v want=%v", tool.Name, got, want)
		}
	}
}

func TestApprovalModeAlwaysOverridesCommandTrust(t *testing.T) {
	runner, entry, ws := approvalModeRunner(t, store.ApprovalModeAlways)
	built, err := runner.buildFullAgent(context.Background(), entry.ID, ws.ID, true, store.LocalUserID)
	if err != nil {
		t.Fatal(err)
	}
	defer built.Release()
	if slices.Contains(built.Agent.ApproveTools, "*") {
		t.Fatal(`always was written as ApproveTools ["*"]`)
	}
	for _, name := range []string{"read_file", "list_files", "apply_patch"} {
		if tool := toolNamed(t, built.Agent.Tools, name); !asks(t, tool, nil) {
			t.Errorf("%s is not asked about under always", name)
		}
	}
	exec := toolNamed(t, built.Agent.Tools, execCommandToolName)
	if !asks(t, exec, &agents.RunContext{Context: "s1"}) {
		t.Fatal("an untrusted command is not asked about")
	}
	runner.Deps.SandboxManager.Trust().ForSession("s1").AllowAll(built.commandScopes[entry.ID])
	if !asks(t, exec, &agents.RunContext{Context: "s1"}) {
		t.Fatal("always reused a command grant")
	}
}

// An empty mode (a row from before the field) and never behave alike: only
// the list asks, exec_command's listing is the per-command gate, and no
// predicate is installed anywhere else.
func TestEmptyModeKeepsLegacyBehavior(t *testing.T) {
	for _, mode := range []string{"", store.ApprovalModeNever} {
		runner, entry, ws := approvalModeRunner(t, mode, "apply_patch", execCommandToolName)
		built, err := runner.buildFullAgent(context.Background(), entry.ID, ws.ID, true, store.LocalUserID)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(built.Agent.ApproveTools, []string{"apply_patch"}) {
			t.Fatalf("mode %q: ApproveTools = %v, want the list minus exec_command", mode, built.Agent.ApproveTools)
		}
		for _, name := range []string{"apply_patch", "read_file", "list_files"} {
			if tool := toolNamed(t, built.Agent.Tools, name); tool.NeedsApprovalFunc != nil || tool.NeedsApproval {
				t.Errorf("mode %q: %s carries a predicate", mode, name)
			}
		}
		if exec := toolNamed(t, built.Agent.Tools, execCommandToolName); exec.NeedsApprovalFunc == nil {
			t.Errorf("mode %q: the listed exec_command has no per-command gate", mode)
		}
		built.Release()
	}
	// With nothing listed, never installs nothing at all.
	runner, entry, ws := approvalModeRunner(t, store.ApprovalModeNever)
	built, err := runner.buildFullAgent(context.Background(), entry.ID, ws.ID, true, store.LocalUserID)
	if err != nil {
		t.Fatal(err)
	}
	defer built.Release()
	if exec := toolNamed(t, built.Agent.Tools, execCommandToolName); exec.NeedsApprovalFunc != nil {
		t.Error("never with an empty list gates exec_command")
	}
}

func noopTool(name string) *agents.Tool {
	return agents.NewTool(name, "test tool", func(context.Context, *agents.ToolContext, struct{}) (string, error) { return "ok", nil })
}

type fakeMCPServer struct {
	name  string
	tools []*agents.Tool
}

func (f fakeMCPServer) Name() string { return f.name }
func (f fakeMCPServer) Close() error { return nil }
func (f fakeMCPServer) ListTools(context.Context, *agents.RunContext, *agents.Agent) ([]*agents.Tool, error) {
	return slices.Clone(f.tools), nil
}

func TestReadOnlyTrustDependsOnToolSource(t *testing.T) {
	b := &BuildResult{readOnlyMCP: map[string]bool{"docs__search": true}}
	for _, name := range []string{"read_file", "list_files", "task_status", "docs__search"} {
		if b.ToolReadOnly(&agents.Tool{Name: name}, false) {
			t.Errorf("name alone granted local read access to %s", name)
		}
	}
	tool := &agents.Tool{Name: "task_status", ReadOnly: true}
	if !b.ToolReadOnly(tool, false) || b.ToolReadOnly(tool, true) {
		t.Fatal("only local tool declarations should be trusted")
	}
}

func TestReadOnlyMCPNamesComeFromServerConfig(t *testing.T) {
	got := readOnlyMCPNames([]attachedMCP{
		{name: "docs", readOnly: []string{"search", "", "fetch"}},
		{name: "db"},
		{name: "git", readOnly: []string{"log"}},
	})
	want := map[string]bool{"docs__search": true, "docs__fetch": true, "git__log": true}
	if !maps.Equal(got, want) {
		t.Fatalf("readOnlyMCPNames = %v, want %v", got, want)
	}
	if got := readOnlyMCPNames(nil); len(got) != 0 {
		t.Fatalf("no servers list %v", got)
	}
}

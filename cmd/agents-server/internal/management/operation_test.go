package management

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/authz"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func fixture(t *testing.T, grants authz.Grants) (Services, *store.ManagementBinding, *store.AgentConfig) {
	t.Helper()
	ctx := t.Context()
	db := testdb.New(t)
	st := store.NewStores(db)
	u, err := st.Users.EnsureLocalUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p := &store.Provider{Name: "local", Scope: store.ScopePrivate, OwnerID: u.ID, APIKey: "sentinel-secret"}
	if err := st.Providers.Create(ctx, p); err != nil {
		t.Fatal(err)
	}
	grants.Enabled = true
	a := &store.AgentConfig{Name: "manager", OwnerID: u.ID, ProviderID: p.ID, Scope: store.ScopePrivate, Model: "local", Skills: store.StringList{}, Behavior: store.BehaviorGroup{Management: &grants}}
	if err := st.AgentConfigs.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	sess := &store.Session{ID: store.NewID(), OwnerID: u.ID, AgentConfigID: a.ID, Name: "test"}
	if err := st.Sessions.Create(ctx, sess); err != nil {
		t.Fatal(err)
	}
	b, err := store.BindManagement(ctx, db, sess.ID, u.ID, a, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	return Services{DB: db}, b, a
}
func TestPGManagementOperations(t *testing.T) {
	if os.Getenv("AGENTS_PG_TEST_DSN") == "" {
		t.Skip("PostgreSQL not configured")
	}
	t.Run("recovery", TestRecovery)
	t.Run("workflow", TestFrozenChange)
	t.Run("resources", TestResources)
	t.Run("dependencies", TestTransitiveManagementDependencies)
	t.Run("member", TestMemberResources)
	t.Run("queries", TestProjection)
	t.Run("discovery", TestManagementDiscoveryBoundaries)
	t.Run("sandbox", TestSandboxReview)
	t.Run("slack grants", TestWorkflowGrant)
	t.Run("demotion", TestManagementDemotion)
	t.Run("race", TestConcurrentDecision)
	t.Run("disabled MCP", TestDisabledMCP)
}

func approve(t *testing.T, s Services, b *store.ManagementBinding, r *Review) string {
	t.Helper()
	r.ApprovalID = store.NewID()
	run := store.NewID()
	if _, err := s.DB.NewInsert().Model(r.Operation(b, run, "call", true)).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	return run
}

func TestSiblingCannotRefreshDeadline(t *testing.T) {
	var review Review
	first := time.Now().UTC()
	review.LimitDeadline(first, time.Minute)
	raw, err := json.Marshal(review)
	var resumed Review
	if err != nil || json.Unmarshal(raw, &resumed) != nil {
		t.Fatal("review serialization failed")
	}
	resumed.LimitDeadline(first.Add(45*time.Second), time.Hour)
	resumed.LimitDeadline(first.Add(time.Minute), 0)
	if !resumed.Deadline.Equal(first.Add(time.Minute)) {
		t.Fatal("extended deadline", resumed.Deadline)
	}
	resumed.LimitDeadline(first.Add(time.Minute), 30*time.Second)
	if !resumed.Deadline.Equal(first.Add(30 * time.Second)) {
		t.Fatal("shorter deadline ignored")
	}
}

func TestRecovery(t *testing.T) {
	ctx := t.Context()
	s, b, _ := fixture(t, authz.Grants{Workflows: []authz.Action{authz.Create}})
	a := &store.AgentConfig{Name: "step", Scope: store.ScopeGlobal, OwnerID: b.Owner, Model: "local"}
	if err := store.NewAgentConfigStore(s.DB).Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	args := fmt.Sprintf(`{"operation":"create","config":{"name":"w","description":"one","steps":[{"agent_config_id":"%s","prompt":"start"}]}}`, a.ID)
	review, err := s.Preview(ctx, b, "workflows", "configure_workflow", args)
	if err != nil {
		t.Fatal(err)
	}
	run := approve(t, s, b, review)
	if err := s.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Commit(ctx, b, run, "call", review); err == nil {
		t.Fatal("replayed after crash")
	}
	review, err = s.Preview(ctx, b, "workflows", "configure_workflow", args)
	if err != nil {
		t.Fatal(err)
	}
	run = approve(t, s, b, review)
	if _, err := s.Commit(ctx, b, run, "different-call", review); err == nil {
		t.Fatal("wrong sibling accepted")
	}
	altered := *review
	altered.Preview.Scope = "site"
	if _, err := s.Commit(ctx, b, run, "call", &altered); err == nil {
		t.Fatal("committed a different preview")
	}
	for range 2 {
		got, err := s.Commit(ctx, b, run, "call", review)
		if err != nil || got.ID == "" {
			t.Fatal(got, err)
		}
		if err := s.Recover(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if count, err := s.DB.NewSelect().Model((*store.Workflow)(nil)).Count(ctx); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if _, err := s.Preview(ctx, b, "workflows", "configure_workflow", args); err == nil {
		t.Fatal("create overwrote existing")
	}
	if _, err := s.Query(ctx, b, "workbench_list", `{"resource":"workflows"}`); err == nil {
		t.Fatal("write implies list")
	}
	if err := store.NewWorkflowStore(s.DB).SetScope(ctx, review.Preview.ID, store.ScopeGlobal, b.Owner); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Commit(ctx, b, run, "call", review); err == nil {
		t.Fatal("receipt returned for a published target")
	}
}
func TestManagementDiscoveryBoundaries(t *testing.T) {
	ctx := t.Context()
	s, b, a := fixture(t, authz.Grants{Providers: []authz.Action{authz.Read}, Agents: []authz.Action{authz.List}})
	st := store.NewStores(s.DB)
	if all, err := st.Sessions.List(ctx, store.EveryOwner); err != nil || len(all) > 0 {
		t.Fatal("admin list exposed a protected session", err)
	}
	for _, page := range []store.SessionPage{{}, {Query: "test"}, {IDs: []string{b.SessionID}}} {
		rows, err := st.Sessions.ListPage(ctx, store.EveryOwner, page)
		if err != nil || len(rows) != 0 {
			t.Fatal("protected session in cross-owner search", len(rows), err)
		}
		rows, err = st.Sessions.ListPage(ctx, b.Owner, page)
		if err != nil || len(rows) != 1 {
			t.Fatal("missing owner session", err)
		}
	}
	if _, err := st.Sessions.ListPage(ctx, store.EveryOwner, store.SessionPage{Before: b.SessionID}); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("protected cursor", err)
	}
	for _, tc := range []struct {
		tool, args string
		ok         bool
	}{
		{"workbench_list", `{"resource":"providers"}`, false},
		{"workbench_get", fmt.Sprintf(`{"resource":"providers","id":"%s"}`, a.ProviderID), true},
		{"workbench_list", `{"resource":"agents"}`, true},
		{"workbench_get", fmt.Sprintf(`{"resource":"agents","id":"%s"}`, a.ID), false},
		{"workbench_inspect", fmt.Sprintf(`{"resource":"agents","id":"%s"}`, a.ID), false},
	} {
		data, err := s.Query(ctx, b, tc.tool, tc.args)
		if (err == nil) != tc.ok || strings.Contains(data, "sentinel-secret") {
			t.Fatal(tc.tool, tc.args, err)
		}
	}
	if err := st.Sessions.Delete(ctx, b.SessionID); err != nil || store.Protected(ctx, s.DB, b.SessionID) {
		t.Fatal("orphaned marker", err)
	}
}

func TestManagementDemotion(t *testing.T) {
	ctx := t.Context()
	s, b, a := fixture(t, everyGrant())
	st := store.NewStores(s.DB)
	other := &store.User{Email: "second@example.test", Role: store.RoleAdmin}
	if _, err := s.DB.NewInsert().Model(other).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	args := `{"operation":"create","config":{"path":"global/plan.md","content":"authorized"}}`
	rev, err := s.Preview(ctx, b, "memory", "configure_memory", args)
	if err != nil {
		t.Fatal(err)
	}
	run := approve(t, s, b, rev)
	for _, role := range []string{store.RoleMember, store.RoleAdmin} {
		if err := st.Users.Patch(ctx, b.Owner, store.UserPatch{Role: &role}); err != nil {
			t.Fatal(err)
		}
		ac, err := st.AgentConfigs.Get(ctx, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		g := ac.Behavior.Management
		if g.Allows("memory", authz.Create) || g.Allows("guardrails", authz.Read) || !g.Allows("guardrails", authz.List) || !g.Allows("agents", authz.List) {
			t.Fatal("incorrect role limits", g)
		}
	}
	if _, err := s.Commit(ctx, b, run, "call", rev); err == nil {
		t.Fatal("revived a stale approval")
	}
	if _, err := st.Memories.GetByKey(ctx, store.MemoryScope{Kind: store.MemoryScopeGlobal}, "plan.md"); err == nil {
		t.Fatal("wrote revoked memory")
	}
}

func TestConcurrentDecision(t *testing.T) {
	ctx := t.Context()
	s, b, _ := fixture(t, everyGrant())
	args := `{"operation":"create","config":{"name":"single","type":"chat_completions","base_url":"https://local.invalid"}}`
	rev, err := s.Preview(ctx, b, "providers", "configure_provider", args)
	if err != nil {
		t.Fatal(err)
	}
	rev.ApprovalID = store.NewID()
	st := store.NewStores(s.DB)
	calls, err := json.Marshal([]store.PendingToolCall{{ToolCallID: "call", ToolName: rev.Tool, Arguments: args, ApprovalID: rev.ApprovalID, ManagementPreview: &rev.Preview}})
	if err != nil {
		t.Fatal(err)
	}
	p := &store.PendingApproval{SessionID: b.SessionID, AgentConfigID: b.Agent, RunID: store.NewID(), State: "{}", ToolCalls: calls}
	if err := st.PendingApprovals.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	p, err = st.PendingApprovals.Get(ctx, p.RunID)
	if err != nil {
		t.Fatal(err)
	}
	mismatch := rev.Operation(b, p.RunID, "wrong", true)
	if err := st.PendingApprovals.Decide(ctx, p, mismatch); !errors.Is(err, store.ErrManagementAccess) {
		t.Fatal("decision claimed another call", err)
	}
	different := *p
	different.State = `{"changed":true}`
	if err := st.PendingApprovals.Decide(ctx, &different, rev.Operation(b, p.RunID, "call", true)); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("stale state claimed a pause", err)
	}
	claim := make(chan error, 2)
	for range 2 {
		go func() { claim <- st.PendingApprovals.Decide(ctx, p, rev.Operation(b, p.RunID, "call", true)) }()
	}
	first, second := <-claim, <-claim
	if first != nil && second != nil || first == nil && second == nil {
		t.Fatal(first, second)
	}
	result := make(chan error, 2)
	for range 2 {
		go func() { _, err := s.Commit(ctx, b, p.RunID, "call", rev); result <- err }()
	}
	for range 2 {
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	}
	if n, err := s.DB.NewSelect().Model((*store.Provider)(nil)).Where("name=?", "single").Count(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := s.DB.NewSelect().Model((*store.AuditEvent)(nil)).Where("detail LIKE ?", "%operation="+rev.Preview.ID+"%outcome=committed%").Count(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestDisabledMCP(t *testing.T) {
	ctx := t.Context()
	s, b, _ := fixture(t, everyGrant())
	st := store.NewMcpServerStore(s.DB)
	row := &store.McpServerConfig{Scope: store.ScopePrivate, OwnerID: b.Owner, Name: "connector", Config: []byte(`{"endpoint":"https://example.test/mcp","enabled_tools":["old"],"read_only_tools":["old"],"extension":"keep","headers":{"Authorization":"sentinel-secret"}}`)}
	if err := st.Create(ctx, row); err != nil {
		t.Fatal(err)
	}
	edit := func(changes string) string {
		return fmt.Sprintf(`{"operation":"update","id":"%s","changes":%s}`, row.ID, changes)
	}
	args := edit(`{"enabled_tools":["new"]}`)
	rev, err := s.Preview(ctx, b, "mcp", "configure_mcp", args)
	if err != nil || !strings.Contains(string(rev.Preview.Before), "old") || !strings.Contains(string(rev.Preview.After), "new") {
		t.Fatal("unstable diff", err)
	}
	apply(t, s, b, "configure_mcp", args)
	saved, err := st.Get(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	var cfg store.HTTPMcpConfig
	if json.Unmarshal(saved.Config, &cfg) != nil || len(cfg.ReadOnlyTools) != 0 || cfg.Headers["Authorization"] != "sentinel-secret" || !strings.Contains(string(saved.Config), "keep") {
		t.Fatal("credentials, extension or trust changed incorrectly")
	}
	if _, err := s.Preview(ctx, b, "mcp", "configure_mcp", edit(`{"endpoint":"https://other.test/mcp"}`)); err == nil {
		t.Fatal("redirected an existing credential")
	}
	saved.Enabled = true
	if err := st.Update(ctx, row.ID, saved, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Preview(ctx, b, "mcp", "configure_mcp", args); err == nil {
		t.Fatal("live update")
	}
}

func TestWorkflowGrant(t *testing.T) {
	ctx := t.Context()
	s, b, a := fixture(t, everyGrant())
	st := store.NewStores(s.DB)
	worker := &store.AgentConfig{Name: "worker", OwnerID: b.Owner, Scope: store.ScopePrivate, Model: "local", ProviderID: a.ProviderID, Memory: store.MemoryGroup{Tools: true}}
	if err := st.AgentConfigs.Create(ctx, worker); err != nil {
		t.Fatal(err)
	}
	wf := &store.Workflow{Name: "work", Scope: store.ScopePrivate, OwnerID: b.Owner, Description: "review", Steps: store.WorkflowSteps{{ID: "step", AgentConfigID: worker.ID, Prompt: "first"}}}
	if err := st.Workflows.Create(ctx, wf); err != nil {
		t.Fatal(err)
	}
	edit := fmt.Sprintf(`{"operation":"update","id":"%s","changes":{"description":"new"}}`, wf.ID)
	rev, err := s.Preview(ctx, b, "workflows", "configure_workflow", edit)
	if err != nil {
		t.Fatal(err)
	}
	bot := &store.IMAccount{ID: store.NewID(), Name: "bot", OwnerID: b.Owner, AgentConfigID: worker.ID, Enabled: true, Version: 1, TaskAgents: store.StringList{worker.ID}, TaskWorkflows: store.StringList{wf.ID}}
	if _, err := s.DB.NewInsert().Model(bot).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Commit(ctx, b, approve(t, s, b, rev), "call", rev); !errors.Is(err, ErrStale) {
		t.Fatalf("new grant during review: %v", err)
	}
	apply(t, s, b, "configure_workflow", edit)
	wf.Steps[0].AgentConfigID = a.ID
	if err := st.Workflows.Update(ctx, wf.ID, wf, nil); !errors.Is(err, store.ErrReferenced) {
		t.Fatalf("changed task agents: %v", err)
	}
	if err := st.Workflows.DeleteOwnedBy(ctx, wf.ID, b.Owner); !errors.Is(err, store.ErrReferenced) {
		t.Fatalf("deleted active grant: %v", err)
	}
	saved, err := st.Workflows.Get(ctx, wf.ID)
	if err != nil || saved.Description != "new" || saved.Steps[0].AgentConfigID != worker.ID {
		t.Fatal(saved, err)
	}
}

func TestFrozenChange(t *testing.T) {
	ctx := t.Context()
	s, b, a := fixture(t, authz.Grants{Workflows: authz.Actions})
	wf := &store.Workflow{Name: "plan", Scope: store.ScopePrivate, OwnerID: b.Owner, Description: "sensitive", Steps: store.WorkflowSteps{{ID: "entry", AgentConfigID: a.ID, Prompt: "start"}}}
	workflows := store.NewWorkflowStore(s.DB)
	if err := workflows.Create(ctx, wf); err != nil {
		t.Fatal(err)
	}
	summary, err := s.Query(ctx, b, "workbench_list", `{"resource":"workflows"}`)
	if err != nil || strings.Contains(summary, "sensitive") || !strings.Contains(summary, wf.ID) {
		t.Fatal(summary, err)
	}
	args := fmt.Sprintf(`{"operation":"update","id":"%s","changes":{"name":"renamed"}}`, wf.ID)
	rev, err := s.Preview(ctx, b, "workflows", "configure_workflow", args)
	if err != nil {
		t.Fatal(err)
	}
	run := approve(t, s, b, rev)
	wf.Description = "changed"
	if err := workflows.Update(ctx, wf.ID, wf, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Commit(ctx, b, run, "call", rev); err == nil {
		t.Fatal("stale commit")
	}
	rev, err = s.Preview(ctx, b, "workflows", "configure_workflow", args)
	if err != nil {
		t.Fatal(err)
	}
	run = approve(t, s, b, rev)
	if _, err = s.Commit(ctx, b, run, "call", rev); err != nil {
		t.Fatal(err)
	}
	cur, err := workflows.Get(ctx, wf.ID)
	if err != nil || cur.Name != "renamed" || cur.Description != "changed" || cur.Steps[0].ID != "entry" {
		t.Fatal(cur, err)
	}
	rename := fmt.Sprintf(`{"operation":"update","id":"%s","changes":{"steps":[{"name":"new name","agent_config_id":"%s","prompt":"continue"}]}}`, wf.ID, a.ID)
	if _, err := s.Preview(ctx, b, "workflows", "configure_workflow", rename); err == nil {
		t.Fatal("implicit step replacement")
	}
	apply(t, s, b, "configure_workflow", strings.Replace(rename, `"name":"new name"`, `"name":"new name","id":"entry"`, 1))
	cur, err = workflows.Get(ctx, wf.ID)
	if err != nil || cur.Steps[0].ID != "entry" || cur.Steps[0].Name != "new name" {
		t.Fatal("lost stable step", err)
	}
	cfg := store.NewAgentConfigStore(s.DB)
	original := a.Behavior.Management
	a.Behavior.Management = nil
	if err := cfg.Update(ctx, a.ID, a, nil); err != nil {
		t.Fatal(err)
	}
	a.Behavior.Management = original
	if err := cfg.Update(ctx, a.ID, a, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Verify(ctx, s.DB); err == nil {
		t.Fatal("grant restored previous authorization")
	}
}
func TestReadAndList(t *testing.T) {
	for _, op := range []authz.Action{authz.Read, authz.List} {
		s, b, a := fixture(t, authz.Grants{Workflows: []authz.Action{op}})
		ctx := t.Context()
		w := store.Workflow{Scope: store.ScopePrivate, OwnerID: a.OwnerID, Name: "w", Description: "hidden", Steps: store.WorkflowSteps{{ID: "a", AgentConfigID: a.ID, Prompt: "draft"}}}
		if err := store.NewWorkflowStore(s.DB).Create(ctx, &w); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(Lookup{"workflows", w.ID})
		_, err := s.Query(ctx, b, "workbench_get", string(raw))
		if (err == nil) != (op == authz.Read) {
			t.Fatal(op, err)
		}
		_, err = s.Query(ctx, b, "workbench_list", `{"resource":"workflows"}`)
		if (err == nil) != (op == authz.List) {
			t.Fatal(op, err)
		}
	}
}

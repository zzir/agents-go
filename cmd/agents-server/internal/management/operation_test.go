package management

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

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
	t.Run("queries", TestProjection)
	t.Run("sandbox", TestSandboxReview)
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

func TestRecovery(t *testing.T) {
	ctx := t.Context()
	s, b, a := fixture(t, authz.Grants{Workflows: []authz.Action{authz.Create}})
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

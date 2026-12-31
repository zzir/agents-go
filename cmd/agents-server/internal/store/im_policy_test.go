package store

import (
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
)

func TestPGMemberIMPolicy(t *testing.T) {
	if os.Getenv("AGENTS_PG_TEST_DSN") == "" {
		t.Skip("PostgreSQL not configured")
	}
	t.Run("quota", TestIMSiteControls)
	t.Run("release", TestIMReleaseDisabledMember)
}

func TestIMSiteControls(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	s := st.IM
	member := &User{Email: "worker@example.test", Role: RoleMember}
	if _, err := s.db.NewInsert().Model(member).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	pv := &Provider{Name: "Shared", OwnerID: LocalUserID, Scope: ScopeGlobal}
	if err := st.Providers.Create(ctx, pv); err != nil {
		t.Fatal(err)
	}
	saved, err := st.Providers.Get(ctx, pv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveProvider(ctx, member.ID, *saved); !errors.Is(err, ErrIMAccess) {
		t.Fatal(err)
	}
	p := IMSitePolicy{Hours: 1, Limit: 3, Providers: StringList{pv.ID}}
	if _, err := s.SetPolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetPolicy(ctx, p); !errors.Is(err, ErrIMConflict) {
		t.Fatalf("stale policy: %v", err)
	}
	var requests atomic.Int64
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if err := s.ReserveProvider(ctx, member.ID, *saved); err == nil {
				requests.Add(1)
			} else if !errors.Is(err, ErrIMAccess) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	current, left, err := s.Policy(ctx, member.ID)
	if err != nil || current.Version != 1 || requests.Load() != 3 || left != 0 {
		t.Fatalf("allowed %d, left %d: %v", requests.Load(), left, err)
	}
	if err := s.Intervene(ctx, a.ID, a.Version, "suspend"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Credentials(ctx, a.ID, a.Version); !errors.Is(err, ErrIMAccess) {
		t.Fatal(err)
	}
	if err := s.DeleteAccount(ctx, a.ID, a.OwnerID, a.Version+1); err != nil {
		t.Fatal(err)
	}
	next, err := s.CreateConnection(ctx, a.OwnerID, "New", a.DefinitionID, a.DefinitionVersion)
	if err != nil {
		t.Fatal(err)
	}
	next.Enabled, next.BotToken, next.AppToken = true, "new", "app"
	if err := s.SaveAccount(ctx, next, "masked"); err != nil {
		t.Fatal(err)
	}
	next.TeamID, next.AppID, next.BotID, next.BotUserID = a.TeamID, a.AppID, a.BotID, a.BotUserID
	if err := s.Verify(ctx, next); !errors.Is(err, ErrIMAccess) {
		t.Fatal("suspension bypass", err)
	}
	if err := s.Intervene(ctx, a.ID, a.Version, "lift"); err != nil {
		t.Fatal(err)
	}
	if err := s.Verify(ctx, next); err != nil {
		t.Fatal(err)
	}
}

func TestIMReleaseDisabledMember(t *testing.T) {
	ctx := t.Context()
	st := NewStores(newTestDB(t))
	db := st.IM
	member := &User{Email: "former@example.test", Role: RoleMember}
	if _, err := db.db.NewInsert().Model(member).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	ac := &AgentConfig{OwnerID: member.ID, Name: "helper", Memory: MemoryGroup{Tools: true}}
	if err := st.AgentConfigs.Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	def := &IMDefinition{OwnerID: member.ID, Name: "Chat", AgentConfigID: ac.ID}
	if err := db.CreateDefinition(ctx, def); err != nil {
		t.Fatal(err)
	}
	a, err := db.CreateConnection(ctx, member.ID, "Chat", def.ID, def.Version)
	if err != nil {
		t.Fatal(err)
	}
	a.Enabled, a.BotToken, a.AppToken = true, "sample", "app"
	if err := db.SaveAccount(ctx, a, "mask"); err != nil {
		t.Fatal(err)
	}
	a.TeamID, a.AppID, a.BotID, a.BotUserID = "T1", "A1", "B1", "U1"
	if err := db.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := st.Users.Patch(ctx, member.ID, UserPatch{Role: &member.Role}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CheckAccount(ctx, a.ID, a.Version); err != nil {
		t.Fatal(err)
	}
	ids, err := db.SetPolicy(ctx, IMSitePolicy{Hours: 24, Teams: StringList{"T2"}})
	if err != nil || len(ids) != 1 {
		t.Fatal(ids, err)
	}
	if err := db.Intervene(ctx, a.ID, a.Version+1, "release"); !errors.Is(err, ErrIMConflict) {
		t.Fatal(err)
	}
	if err := st.Users.Patch(ctx, member.ID, UserPatch{Disabled: new(true)}); err != nil {
		t.Fatal(err)
	}
	if err := db.Intervene(ctx, a.ID, a.Version+2, "release"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetAccount(ctx, a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestIMSlackApprovalBoundary(t *testing.T) {
	for _, name := range []string{"exec_command", "apply_patch", "unknown_action"} {
		if (PendingToolCall{ToolName: name}).SlackReviewable() {
			t.Fatal(name)
		}
	}
}

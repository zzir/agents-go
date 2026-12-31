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
	t.Run("last admin", TestConcurrentAdminRemoval)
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
	if _, err := s.SetPolicy(ctx, member.ID, p); !errors.Is(err, ErrIMAccess) {
		t.Fatal("member changed site policy", err)
	}
	if err := s.Intervene(ctx, member.ID, a.ID, a.Version, "suspend"); !errors.Is(err, ErrIMAccess) {
		t.Fatal("member suspended a connection", err)
	}
	if _, err := s.SetPolicy(ctx, LocalUserID, p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetPolicy(ctx, LocalUserID, p); !errors.Is(err, ErrIMConflict) {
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
	if err := s.ReserveProvider(ctx, LocalUserID, *saved); err != nil {
		t.Fatal(err)
	}
	saved.BaseURL = "https://new.example.test"
	if err := st.Providers.Update(ctx, pv.ID, saved, nil); err != nil {
		t.Fatal(err)
	}
	current, _, err = s.Policy(ctx, member.ID)
	if err != nil || current.Version != 2 || len(current.Providers) != 0 {
		t.Fatal("approval followed a different endpoint", current, err)
	}
	p.Version = current.Version
	if _, err := s.SetPolicy(ctx, LocalUserID, p); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Providers.DemoteToPrivate(ctx, pv.ID, pv.OwnerID); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveProvider(ctx, LocalUserID, *saved); !errors.Is(err, ErrIMAccess) {
		t.Fatal("admin retained stale provider", err)
	}
	if err := st.Providers.SetScope(ctx, pv.ID, ScopeGlobal, LocalUserID); err != nil {
		t.Fatal(err)
	}
	current, _, err = s.Policy(ctx, member.ID)
	if err != nil || len(current.Providers) != 0 {
		t.Fatal("republication revived IM access", err)
	}
	p.Version = current.Version
	if _, err := s.SetPolicy(ctx, LocalUserID, p); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Providers.TransferOwner(ctx, pv.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	current, _, err = s.Policy(ctx, member.ID)
	if err != nil || len(current.Providers) != 0 {
		t.Fatal("shared provider grant survived transfer", err)
	}
	if err := s.Intervene(ctx, LocalUserID, a.ID, a.Version, "suspend"); err != nil {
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
	if err := s.Intervene(ctx, LocalUserID, a.ID, a.Version, "lift"); err != nil {
		t.Fatal(err)
	}
	if err := s.Verify(ctx, next); !errors.Is(err, ErrIMAccess) {
		t.Fatal("lifting a suspension revived a denied connection", err)
	}
	fresh, err := s.GetAccount(ctx, next.ID)
	if err != nil || fresh.Enabled || fresh.Verified || fresh.Version <= next.Version {
		t.Fatal("denied connection was not fenced", err)
	}
	fresh.Enabled, fresh.BotToken, fresh.AppToken = true, "masked", "masked"
	if err := s.SaveAccount(ctx, fresh, "masked"); err != nil {
		t.Fatal(err)
	}
	fresh.TeamID, fresh.AppID, fresh.BotID, fresh.BotUserID = a.TeamID, a.AppID, a.BotID, a.BotUserID
	if err := s.Verify(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	if err := s.Verify(ctx, next); !errors.Is(err, ErrIMAccess) {
		t.Fatal(err)
	}
	if _, err := s.CheckAccount(ctx, fresh.ID, fresh.Version); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentAdminRemoval(t *testing.T) {
	ctx := t.Context()
	st := NewStores(newTestDB(t))
	a, b := &User{Email: "admin-a@example.test", Role: RoleAdmin}, &User{Email: "admin-b@example.test", Role: RoleAdmin}
	for _, u := range []*User{a, b} {
		if _, err := st.Users.db.NewInsert().Model(u).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	results := make(chan error, 2)
	start := make(chan struct{})
	go func() { <-start; results <- st.Users.Patch(ctx, a.ID, UserPatch{Disabled: new(true)}) }()
	go func() { <-start; results <- st.Users.Patch(ctx, b.ID, UserPatch{Role: new(RoleMember)}) }()
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, ErrLastAdmin) {
		t.Fatalf("expected exactly one denial: %v, %v", first, second)
	}
}

func TestIMReleaseDisabledMember(t *testing.T) {
	ctx := t.Context()
	st := NewStores(newTestDB(t))
	db := st.IM
	if _, err := st.Users.EnsureLocalUser(ctx); err != nil {
		t.Fatal(err)
	}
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
	if _, err := db.SetPolicy(ctx, LocalUserID, IMSitePolicy{Hours: 24, Teams: StringList{"T2"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.Verify(ctx, a); !errors.Is(err, ErrIMAccess) {
		t.Fatal(err)
	}
	if _, err := db.SetPolicy(ctx, LocalUserID, IMSitePolicy{Version: 1, Hours: 24}); err != nil {
		t.Fatal(err)
	}
	if err := db.Verify(ctx, a); !errors.Is(err, ErrIMAccess) {
		t.Fatal("team policy change revived an old socket", err)
	}
	a, err = db.GetAccount(ctx, a.ID)
	if err != nil || a.Enabled || a.Verified {
		t.Fatal("denied installation still enabled", err)
	}
	a.Enabled, a.BotToken, a.AppToken = true, "mask", "mask"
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
	ids, err := db.SetPolicy(ctx, LocalUserID, IMSitePolicy{Version: 2, Hours: 24, Teams: StringList{"T2"}})
	if err != nil || len(ids) != 1 {
		t.Fatal(ids, err)
	}
	if err := db.Intervene(ctx, LocalUserID, a.ID, a.Version+1, "release"); !errors.Is(err, ErrIMConflict) {
		t.Fatal(err)
	}
	if err := st.Users.Patch(ctx, member.ID, UserPatch{Disabled: new(true)}); err != nil {
		t.Fatal(err)
	}
	if err := db.Intervene(ctx, LocalUserID, a.ID, a.Version+2, "release"); err != nil {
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

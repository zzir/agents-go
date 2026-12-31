package store

import (
	"errors"
	"slices"
	"testing"
)

func TestIMConnectionPinsOnlyBehavior(t *testing.T) {
	ctx := t.Context()
	st := NewStores(newTestDB(t))
	db := st.IM
	withTestBox(t)
	first, err := st.Users.EnsureLocalUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second := &User{Email: "peer@example.test", Role: RoleMember}
	if _, err := db.db.NewInsert().Model(second).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	agent := &AgentConfig{OwnerID: first.ID, Name: "Helper", Scope: ScopeGlobal, Memory: MemoryGroup{Tools: true}}
	if err := st.AgentConfigs.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	def := &IMDefinition{OwnerID: first.ID, AgentConfigID: agent.ID, Name: "Draft", Description: "Arithmetic"}
	if err := db.CreateDefinition(ctx, def); err != nil {
		t.Fatal(err)
	}
	if err := db.SetDefinitionScope(ctx, def, ScopeGlobal); err != nil {
		t.Fatal(err)
	}
	install := func(owner, member string) *IMAccount {
		t.Helper()
		a, err := db.CreateConnection(ctx, owner, "Local", def.ID, def.Version)
		if err != nil {
			t.Fatal(err)
		}
		if a.OwnerID != owner || a.Enabled || a.Verified || a.BotToken != "" || a.AppToken != "" || len(a.Channels)+len(a.Members)+len(a.MCPServers)+len(a.Peers) > 0 || a.Instructions != "" || a.DefinitionVersion != def.Version || a.Access != "listed" {
			t.Fatal("installation inherited private state")
		}
		a.Enabled, a.BotToken, a.AppToken = true, "bot-"+member, "app-"+member
		a.Members, a.Channels, a.Instructions = StringList{member}, StringList{"C1"}, "notes-"+member
		if err := db.SaveAccount(ctx, a, "mask"); err != nil {
			t.Fatal(err)
		}
		if a.BotToken == "bot-"+member || a.AppToken == "app-"+member {
			t.Fatal("tokens stored in plaintext")
		}
		return a
	}
	one, two := install(first.ID, "U1"), install(second.ID, "U2")
	def.Name, def.Description, def.ResponseMode = "New", "Math and unit conversion", "active"
	if err := db.UpdateDefinition(ctx, def); err != nil {
		t.Fatal(err)
	}
	apply := func(owner string, version, rev int) error {
		return db.ApplyDefinition(ctx, owner, two.ID, version, rev)
	}
	if err := apply(first.ID, two.Version, def.Version); !errors.Is(err, ErrNotFound) {
		t.Fatal("foreign apply", err)
	}
	if err := apply(second.ID, two.Version-1, def.Version); !errors.Is(err, ErrIMConflict) {
		t.Fatal("stale connection", err)
	}
	if err := apply(second.ID, two.Version, def.Version-1); !errors.Is(err, ErrIMConflict) {
		t.Fatal("stale definition", err)
	}
	edit := *two
	edit.ResponseMode = "active"
	if err := db.SaveAccount(ctx, &edit, "mask"); !errors.Is(err, ErrIMAccess) {
		t.Fatal("policy changed snapshot", err)
	}
	if err := apply(second.ID, two.Version, def.Version); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetAccount(ctx, two.ID)
	if err != nil || got.DefinitionVersion != def.Version || got.DefinitionName != def.Name || got.Name != "Local" || got.ResponseMode != "active" || got.Description != def.Description || got.BotToken != two.BotToken || got.AppToken != two.AppToken || !slices.Equal(got.Members, two.Members) || !slices.Equal(got.Channels, two.Channels) || got.Instructions != two.Instructions {
		t.Fatal("update changed private connection settings or failed to apply", err)
	}
	if err := db.SetDefinitionScope(ctx, def, ScopePrivate); err != nil {
		t.Fatal(err)
	}
	if err := apply(second.ID, got.Version, def.Version); !errors.Is(err, ErrNotFound) {
		t.Fatal("unpublished revision available", err)
	}
	if err := db.DeleteDefinition(ctx, def); err != nil {
		t.Fatal(err)
	}
	for _, a := range []*IMAccount{one, got} {
		live, err := db.Credentials(ctx, a.ID, a.Version)
		if err != nil || live.BotToken != "bot-"+a.Members[0] || live.AppToken != "app-"+a.Members[0] || !live.sameDefinition(a) {
			t.Fatal("pinned behavior or credentials lost after source removal", err)
		}
	}
}

func TestIMConnectionAgentChangeDetachesHistory(t *testing.T) {
	ctx := t.Context()
	st, a, thread, place := followupFixture(t, false)
	db := st.IM
	d, err := db.Definitions().Get(ctx, a.DefinitionID)
	if err != nil {
		t.Fatal(err)
	}
	next := &AgentConfig{OwnerID: a.OwnerID, Name: "Replacement", Memory: MemoryGroup{Tools: true}}
	if err := st.AgentConfigs.Create(ctx, next); err != nil {
		t.Fatal(err)
	}
	d.AgentConfigID = next.ID
	if err := db.UpdateDefinition(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyDefinition(ctx, a.OwnerID, a.ID, a.Version, d.Version); !errors.Is(err, ErrIMAccess) {
		t.Fatal("agent switch while enabled", err)
	}
	if err := db.Disable(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyDefinition(ctx, a.OwnerID, a.ID, a.Version+1, d.Version); err != nil {
		t.Fatal(err)
	}
	session, err := st.Sessions.Get(ctx, thread.SessionID)
	if err != nil || !session.Detached() || session.OwnerID != a.OwnerID {
		t.Fatal("old transcript still attached", err)
	}
	if active, err := st.Memories.ActiveChat(ctx, a.OwnerID, a.ID, place.ID); err != nil || active {
		t.Fatal("old chat memory still active", err)
	}
	if _, err := db.Conversation(ctx, thread.SessionID); !errors.Is(err, ErrNotFound) {
		t.Fatal("old conversation still attached", err)
	}
	updated, err := db.GetAccount(ctx, a.ID)
	if err != nil || updated.Enabled || updated.Verified || updated.AgentConfigID != next.ID {
		t.Fatal("unexpected activation", err)
	}
}

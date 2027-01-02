package store

import (
	"errors"
	"testing"
)

func TestIMDefinitionRevision(t *testing.T) {
	ctx := t.Context()
	st := NewStores(newTestDB(t))
	admin, err := st.Users.EnsureLocalUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	agent := &AgentConfig{Name: "Shared", OwnerID: admin.ID, Scope: ScopeGlobal, Memory: MemoryGroup{Tools: true}}
	if err := st.AgentConfigs.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	d := IMDefinition{OwnerID: NewID(), Name: "Writer", AgentConfigID: agent.ID, Scope: ScopeGlobal}
	if err := st.IM.CreateDefinition(ctx, &d); err != nil {
		t.Fatal(err)
	}
	if d.Scope != ScopePrivate {
		t.Fatal("creation bypassed publication")
	}
	if _, err := st.IM.CreateConnection(ctx, admin.ID, "Review", d.ID, d.Version); !errors.Is(err, ErrNotFound) {
		t.Fatal("admins can inspect but cannot install another user's private definition", err)
	}

	start := make(chan struct{})
	results := make(chan error, 2)
	for _, name := range []string{"Editor", "Reviewer"} {
		next := d
		next.Name = name
		go func() {
			<-start
			results <- st.IM.UpdateDefinition(ctx, &next)
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, ErrIMConflict) {
		t.Fatal("expected exactly one writer to win", a, b)
	}
	if err := st.IM.SetDefinitionScope(ctx, &d, ScopeGlobal); !errors.Is(err, ErrIMConflict) {
		t.Fatal("published unseen changes", err)
	}
	if err := st.IM.DeleteDefinition(ctx, &d); !errors.Is(err, ErrIMConflict) {
		t.Fatal("deleted unseen changes", err)
	}
	current, err := st.IM.Definitions().Get(ctx, d.ID)
	if err != nil || current.Version != 2 || current.Name == d.Name {
		t.Fatal("invalid result of conflicting edits", current, err)
	}
	if err := st.IM.SetDefinitionScope(ctx, current, ScopeGlobal); err != nil {
		t.Fatal(err)
	}
	if _, err := st.IM.CreateConnection(ctx, admin.ID, "Review", d.ID, d.Version); !errors.Is(err, ErrIMConflict) {
		t.Fatal("installed unseen changes", err)
	}
}

func TestIMDefinitionAgentRevoked(t *testing.T) {
	for _, reason := range []string{"delete", "memory disabled", "privatize", "transfer private"} {
		t.Run(reason, func(t *testing.T) {
			ctx := t.Context()
			st := NewStores(newTestDB(t))
			owner, err := st.Users.EnsureLocalUser(ctx)
			if err != nil {
				t.Fatal(err)
			}
			other := &User{Email: "second@example.test", Role: RoleAdmin}
			if _, err := st.IM.db.NewInsert().Model(other).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			agent := &AgentConfig{Name: "Team", OwnerID: owner.ID, Scope: ScopeGlobal, Memory: MemoryGroup{Tools: true}}
			if reason == "transfer private" {
				agent.OwnerID, agent.Scope = other.ID, ScopePrivate
			}
			if err := st.AgentConfigs.Create(ctx, agent); err != nil {
				t.Fatal(err)
			}
			d := &IMDefinition{OwnerID: other.ID, Name: "Support", AgentConfigID: agent.ID}
			if err := st.IM.CreateDefinition(ctx, d); err != nil {
				t.Fatal(err)
			}
			if agent.Scope == ScopeGlobal {
				if err := st.IM.SetDefinitionScope(ctx, d, ScopeGlobal); err != nil {
					t.Fatal(err)
				}
			}
			conn, err := st.IM.CreateConnection(ctx, other.ID, "Bot", d.ID, d.Version)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.IM.db.NewUpdate().Model(conn).Set("enabled=TRUE").Set("verified=TRUE").WherePK().Exec(ctx); err != nil {
				t.Fatal(err)
			}
			switch reason {
			case "delete":
				err = st.AgentConfigs.DeleteOwnedBy(ctx, agent.ID, agent.OwnerID)
			case "memory disabled":
				agent.Memory.Tools = false
				err = st.AgentConfigs.Update(ctx, agent.ID, agent, nil)
			case "privatize":
				own := &IMDefinition{Name: "Own", OwnerID: owner.ID, AgentConfigID: agent.ID}
				if err := st.IM.CreateDefinition(ctx, own); err != nil {
					t.Fatal(err)
				}
				local, err := st.IM.CreateConnection(ctx, owner.ID, "Mine", own.ID, own.Version)
				if err != nil {
					t.Fatal(err)
				}
				if err := st.AgentConfigs.SetScope(ctx, agent.ID, ScopePrivate, agent.OwnerID); err != nil {
					t.Fatal(err)
				}
				if same, err := st.IM.Definitions().Get(ctx, own.ID); err != nil || same.Version != own.Version || same.AgentConfigID != agent.ID {
					t.Fatal("owner's private definition lost access", same, err)
				}
				if same, err := st.IM.GetAccount(ctx, local.ID); err != nil || same.Version != local.Version || same.AgentConfigID != agent.ID {
					t.Fatal("owner's installation lost access", err)
				}
			case "transfer private":
				err = st.AgentConfigs.TransferOwner(ctx, agent.ID, owner.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			retracted, err := st.IM.Definitions().Get(ctx, d.ID)
			if err != nil || retracted.Version != d.Version+1 || retracted.Scope != ScopePrivate || retracted.AgentConfigID != "" {
				t.Fatal("lost dependency still available on definition", retracted, err)
			}
			if _, err := st.IM.CreateConnection(ctx, other.ID, "Another", d.ID, retracted.Version); !errors.Is(err, ErrIMAccess) {
				t.Fatal("installed unavailable agent", err)
			}
			disabled, err := st.IM.GetAccount(ctx, conn.ID)
			if err != nil || disabled.Version != conn.Version+1 || disabled.Enabled || disabled.Verified || disabled.AgentConfigID != "" {
				t.Fatal("connection did not revoke access", err)
			}

			replacement := &AgentConfig{Name: "Replacement", OwnerID: other.ID, Scope: ScopePrivate, Memory: MemoryGroup{Tools: true}}
			if err := st.AgentConfigs.Create(ctx, replacement); err != nil {
				t.Fatal(err)
			}
			retracted.AgentConfigID = replacement.ID
			if err := st.IM.UpdateDefinition(ctx, retracted); err != nil {
				t.Fatal(err)
			}
			if err := st.IM.ApplyDefinition(ctx, other.ID, conn.ID, disabled.Version, retracted.Version); err != nil {
				t.Fatal(err)
			}
			if fixed, err := st.IM.GetAccount(ctx, conn.ID); err != nil || fixed.AgentConfigID != replacement.ID || fixed.Enabled || fixed.Verified {
				t.Fatal("reviewed agent replacement failed", err)
			}
		})
	}
}

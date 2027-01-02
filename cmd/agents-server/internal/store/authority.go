package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/uptrace/bun"
	"github.com/zzir/agents-go/cmd/agents-server/internal/authz"
)

// ErrManagementAccess rejects unauthorized grants or private operations.
var ErrManagementAccess = errors.New("workbench management requires an active owner, a private runnable agent, explicit skills and trusted providers. Disable management before publishing or transferring")

type authorityVersion struct {
	bun.BaseModel `bun:"table:authority_versions,alias:authority_versions"`
	Kind          string `bun:",pk"`
	Target        string `bun:",pk"`
	Version       int64
}

func bumpAuthority(ctx context.Context, tx bun.Tx, kind, id string) error {
	_, err := tx.NewInsert().Model(&authorityVersion{Kind: kind, Target: id, Version: 1}).On("CONFLICT (kind,target) DO UPDATE").Set("version=authority_versions.version+1").Exec(ctx)
	return err
}
func authority(ctx context.Context, db bun.IDB, kind, id string) (int64, error) {
	var ver authorityVersion
	err := db.NewSelect().Model(&ver).Where("kind=? AND target=?", kind, id).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return ver.Version, err
}

func demoteGrants(ctx context.Context, tx bun.Tx, owner string) error {
	var list []AgentConfig
	if err := rowLock(tx.NewSelect().Model(&list).Column("id", "behavior", "edit_version").Where("owner_id=? AND behavior LIKE ?", owner, "%management%"), "UPDATE").Scan(ctx); err != nil {
		return err
	}
	for _, a := range list {
		if a.Behavior.Management == nil {
			continue
		}
		a.Behavior.Management.Demote()
		a.EditVersion++
		if _, err := tx.NewUpdate().Model(&a).Column("behavior", "updated_at", "edit_version").WherePK().Exec(ctx); err != nil {
			return err
		}
		if err := bumpAuthority(ctx, tx, "agent", a.ID); err != nil {
			return err
		}
	}
	return nil
}

func managementActor(ctx context.Context, db bun.IDB, id string) (authz.Actor, error) {
	var u User
	if err := rowLock(db.NewSelect().Model(&u).Where("id=?", id), "SHARE").Scan(ctx); err != nil || !activeOwner(&u) {
		return authz.Actor{}, ErrManagementAccess
	}
	return authz.Actor{ID: id, Role: u.Role}, nil
}

func trustedProvider(ctx context.Context, db bun.IDB, id, owner string) error {
	var p Provider
	if !IsID(id) || rowLock(db.NewSelect().Model(&p).Column("owner_id", "scope").Where("id=?", id), "SHARE").Scan(ctx) != nil {
		return ErrManagementAccess
	}
	if p.OwnerID == owner {
		return nil
	}
	a, err := managementActor(ctx, db, p.OwnerID)
	if err != nil || p.Scope != ScopeGlobal || !a.Admin() {
		return ErrManagementAccess
	}
	return nil
}

func checkManagement(ctx context.Context, db bun.IDB, ac *AgentConfig) error {
	g := ac.Behavior.Management
	if g == nil || !g.Enabled {
		ac.Behavior.Management = nil
		return nil
	}
	actor, err := managementActor(ctx, db, ac.OwnerID)
	if err != nil || ac.IsDecision() || ac.Scope != ScopePrivate || ac.Skills == nil || g.Validate(actor) != nil {
		return ErrManagementAccess
	}
	for _, fallback := range ac.Resilience.FallbackModels {
		if err := trustedProvider(ctx, db, fallback.ProviderID, ac.OwnerID); err != nil {
			return err
		}
	}
	return trustedProvider(ctx, db, ac.ProviderID, ac.OwnerID)
}

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"github.com/zzir/agents-go/cmd/agents-server/internal/authz"
)

// IMSitePolicy controls Slack installations and shared model requests for members.
type IMSitePolicy struct {
	Instance      string `bun:"type:uuid,notnull" json:"-"`
	bun.BaseModel `bun:"table:im_site_policy" json:"-"`
	ID            int        `bun:",pk" json:"-"`
	Version       int        `json:"-"`
	Revision      string     `bun:"-" json:"revision"`
	Teams         StringList `bun:"type:text" json:"teams"`
	Providers     StringList `bun:"type:text" json:"providers"`
	Limit         int        `json:"limit"`
	Hours         int        `json:"hours"`
}

// IMSuspension survives deletion and a change of installation owner.
type IMSuspension struct {
	bun.BaseModel `bun:"table:im_suspensions" json:"-"`
	AccountID     string `bun:",pk,type:uuid" json:"account_id"`
	TeamID        string `json:"-"`
	AppID         string `json:"-"`
	Version       int    `json:"-"`
	Revision      string `bun:"-" json:"revision"`
}

type imBudget struct {
	bun.BaseModel `bun:"table:im_budgets,alias:im_budgets"`
	OwnerID       string `bun:",pk,type:uuid"`
	Started       int64
	Used          int
}

func activeOwner(u *User) bool {
	return u.DisabledAt.IsZero() && (authz.Actor{ID: u.ID, Role: u.Role}).Active()
}

func imPolicy(ctx context.Context, db bun.IDB) (IMSitePolicy, error) {
	var p IMSitePolicy
	err := db.NewSelect().Model(&p).Where("id=1").Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return IMSitePolicy{ID: 1, Hours: 24}, nil
	}
	p.Revision = Revision{p.Instance, int64(p.Version) + 1}.String()
	return p, err
}

// Policy returns the current member policy and the owner's remaining requests.
func (s *IMStore) Policy(ctx context.Context, owner string) (IMSitePolicy, int, error) {
	p, err := imPolicy(ctx, s.db)
	if err != nil || p.Limit == 0 {
		return p, 0, err
	}
	var b imBudget
	err = s.db.NewSelect().Model(&b).Where("owner_id=?", owner).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return p, p.Limit, nil
	}
	if b.Started+int64(p.Hours)*3600 <= time.Now().Unix() {
		b.Used = 0
	}
	return p, max(p.Limit-b.Used, 0), err
}

// Suspensions lists opaque references for admin intervention, without Slack identities.
func (s *IMStore) Suspensions(ctx context.Context) ([]IMSuspension, error) {
	var rows []IMSuspension
	err := s.db.NewSelect().Model(&rows).Order("account_id").Scan(ctx)
	for i := range rows {
		rows[i].Revision = Revision{rows[i].AccountID, int64(rows[i].Version)}.String()
	}
	return rows, err
}

func installationAccess(ctx context.Context, db bun.IDB, a *IMAccount) error {
	var u User
	if !IsID(a.OwnerID) {
		return ErrIMAccess
	}
	if err := db.NewSelect().Model(&u).Where("id=?", a.OwnerID).Scan(ctx); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrIMAccess
		}
		return err
	}
	if !activeOwner(&u) {
		return ErrIMAccess
	}
	held, err := db.NewSelect().Model((*IMSuspension)(nil)).Where("account_id=? OR (app_id <> '' AND team_id=? AND app_id=?)", a.ID, a.TeamID, a.AppID).Exists(ctx)
	if err != nil {
		return err
	}
	if held {
		return ErrIMAccess
	}
	if u.Role == RoleMember && a.TeamID != "" {
		p, err := imPolicy(ctx, db)
		if err != nil {
			return err
		}
		if len(p.Teams) > 0 && !slices.Contains(p.Teams, a.TeamID) {
			return ErrIMAccess
		}
	}
	return nil
}

func requireIMAdmin(ctx context.Context, tx bun.Tx, id string) error {
	var u User
	if !IsID(id) || shareRow(ctx, tx, &u, "id=?", id) != nil || !activeOwner(&u) || u.Role != RoleAdmin {
		return ErrIMAccess
	}
	return nil
}

// A shared provider grant belongs to the owner and route that the admin reviewed.
func revokeIMProvider(ctx context.Context, tx bun.Tx, id string) error {
	var p IMSitePolicy
	if err := lockRow(ctx, tx, &p, "id=?", 1); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	}
	if !slices.Contains(p.Providers, id) {
		return nil
	}
	p.Providers = slices.DeleteFunc(p.Providers, func(v string) bool { return v == id })
	p.Version++
	_, err := tx.NewUpdate().Model(&p).Column("providers", "version").WherePK().Exec(ctx)
	return err
}

// SetPolicy fences already verified installations that no longer qualify.
func (s *IMStore) SetPolicy(ctx context.Context, admin string, p IMSitePolicy) ([]string, error) {
	if p.Hours < 1 || p.Hours > 8760 || p.Limit < 0 || p.Limit > 100000000 || len(p.Providers) > 0 && p.Limit == 0 {
		return nil, ErrIMAccess
	}
	for _, team := range p.Teams {
		if !strings.HasPrefix(team, "T") || strings.TrimSpace(team) != team || len(team) < 2 {
			return nil, ErrIMAccess
		}
	}
	var stopped []string
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := requireIMAdmin(ctx, tx, admin); err != nil {
			return err
		}
		for _, id := range p.Providers {
			var pv Provider
			if !IsID(id) || shareRow(ctx, tx, &pv, "id=?", id) != nil || pv.Scope != ScopeGlobal {
				return ErrIMAccess
			}
		}
		var current IMSitePolicy
		if err := lockRow(ctx, tx, &current, "id=?", 1); err != nil {
			return err
		}
		if err := checkReview(ctx, current.Instance, int64(current.Version)+1, ""); err != nil {
			return err
		}
		if current.Version != p.Version {
			return ErrIMConflict
		}
		p.Instance = current.Instance
		p.ID = 1
		p.Version++
		res, err := tx.NewInsert().Model(&p).On("CONFLICT (id) DO UPDATE").Set("version=EXCLUDED.version,teams=EXCLUDED.teams,providers=EXCLUDED.providers,hours=EXCLUDED.hours,?=EXCLUDED.?", bun.Ident("limit"), bun.Ident("limit")).Where("im_site_policy.version=?", p.Version-1).Exec(ctx)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrIMConflict
		}
		var accounts []IMAccount
		// An owner can be enabling a disabled row against the previous policy.
		if err := rowLock(tx.NewSelect().Model(&accounts).Column("id", "owner_id", "enabled", "team_id", "app_id").Order("id"), "UPDATE").Scan(ctx); err != nil {
			return err
		}
		for _, a := range accounts {
			if !a.Enabled {
				continue
			}
			err := installationAccess(ctx, tx, &a)
			if errors.Is(err, ErrIMAccess) {
				if err := disableConnection(ctx, tx, a.ID); err != nil {
					return err
				}
				stopped = append(stopped, a.ID)
			} else if err != nil {
				return err
			}
		}
		return nil
	})
	return stopped, err
}

// ReserveProvider charges each member request before any network I/O, including retries.
func (s *IMStore) ReserveProvider(ctx context.Context, owner string, pv Provider) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var u User
		if err := shareRow(ctx, tx, &u, "id=?", owner); err != nil {
			return err
		}
		if !activeOwner(&u) {
			return ErrIMAccess
		}
		var current Provider
		if err := shareRow(ctx, tx, &current, "id=?", pv.ID); err != nil {
			return err
		}
		if current.OwnerID != pv.OwnerID || current.Scope != pv.Scope || !current.UpdatedAt.Equal(pv.UpdatedAt) {
			return ErrIMAccess
		}
		if current.Scope == ScopePrivate && current.OwnerID == owner {
			return nil
		}
		if current.Scope != ScopeGlobal {
			return ErrIMAccess
		}
		if u.Role == RoleAdmin {
			return nil
		}
		var p IMSitePolicy
		if err := shareRow(ctx, tx, &p, "id=?", 1); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if !slices.Contains(p.Providers, pv.ID) || p.Limit <= 0 {
			return fmt.Errorf("%w: shared provider is not enabled for member bots", ErrIMAccess)
		}
		b := imBudget{OwnerID: owner, Started: time.Now().Unix(), Used: 1}
		cutoff := b.Started - int64(p.Hours)*3600
		res, err := tx.NewInsert().Model(&b).On("CONFLICT (owner_id) DO UPDATE").
			Set("used=CASE WHEN im_budgets.started<=? THEN 1 ELSE im_budgets.used+1 END", cutoff).
			Set("started=CASE WHEN im_budgets.started<=? THEN EXCLUDED.started ELSE im_budgets.started END", cutoff).
			Where("im_budgets.started<=? OR im_budgets.used<?", cutoff, p.Limit).Exec(ctx)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return fmt.Errorf("%w: member bot request limit reached", ErrIMAccess)
		}
		return nil
	})
}

// Intervene pins an administrator's decision to the reviewed record.
func (s *IMStore) Intervene(ctx context.Context, admin, id string, version int, action string) error {
	if !IsID(id) || version < 1 {
		return ErrIMConflict
	}
	if action == "release" {
		return s.removeConnection(ctx, id, admin, version, true)
	}
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := requireIMAdmin(ctx, tx, admin); err != nil {
			return err
		}
		if action == "lift" {
			res, err := tx.NewDelete().Model((*IMSuspension)(nil)).Where("account_id=? AND version=?", id, version).Exec(ctx)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return ErrIMConflict
			}
			return nil
		}
		if action != "suspend" {
			return ErrIMAccess
		}
		var a IMAccount
		if err := lockRow(ctx, tx, &a, "id=?", id); err != nil {
			return err
		}
		if a.Version != version {
			return ErrIMConflict
		}
		hold := IMSuspension{AccountID: id, Version: version, TeamID: a.TeamID, AppID: a.AppID}
		if _, err := tx.NewInsert().Model(&hold).Exec(ctx); err != nil {
			return err
		}
		return disableConnection(ctx, tx, id)
	})
}

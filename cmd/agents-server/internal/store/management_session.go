package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/uptrace/bun"
	"github.com/zzir/agents-go/cmd/agents-server/internal/authz"
)

// ManagementBinding is server-created proof of a direct, owner-initiated request.
type ManagementBinding struct {
	SessionID, Gen, Owner, Agent string
	UserVersion, AgentVersion    int64
	Grants                       authz.Grants
}

type managementSession struct {
	bun.BaseModel `bun:"table:management_sessions"`
	SessionID     string `bun:",pk,type:uuid"`
	Gen           string `bun:",pk"`
	Proof         string `bun:"type:text"`
}

type managementRead struct {
	bun.BaseModel `bun:"table:management_reads"`
	SessionID     string       `bun:",pk,type:uuid"`
	Gen           string       `bun:",pk"`
	Resource      string       `bun:",pk"`
	Target        string       `bun:",pk"`
	Action        authz.Action `bun:",pk"`
}

// ErrPrivateContext protects a conversation from an unauthorized continuation.
var ErrPrivateContext = errors.New("protected management conversation. Start a new chat with your current agent")

// Protected fails closed even if a marker lookup fails.
func Protected(ctx context.Context, db bun.IDB, id string) bool {
	ok, err := db.NewSelect().Model((*managementSession)(nil)).Where("session_id=?", id).Exists(ctx)
	return err != nil || ok
}

func (b *ManagementBinding) current(ctx context.Context, db bun.IDB) (authz.Actor, error) {
	var s Session
	if err := rowLock(db.NewSelect().Model(&s).Where("id=?", b.SessionID), "SHARE").Scan(ctx); err != nil || s.Gen != b.Gen || s.IsIM() || s.Hidden || s.DerivedFrom != "" || s.OwnerID != b.Owner || s.AgentConfigID != "" && s.AgentConfigID != b.Agent {
		return authz.Actor{}, ErrPrivateContext
	}
	var a AgentConfig
	if err := rowLock(db.NewSelect().Model(&a).Where("id=?", b.Agent), "SHARE").Scan(ctx); err != nil || a.OwnerID != b.Owner || a.Behavior.Management == nil || !reflect.DeepEqual(&b.Grants, a.Behavior.Management) || checkManagement(ctx, db, &a) != nil {
		return authz.Actor{}, ErrPrivateContext
	}
	uv, err := authority(ctx, db, "user", b.Owner)
	if err != nil || uv != b.UserVersion {
		return authz.Actor{}, ErrPrivateContext
	}
	av, err := authority(ctx, db, "agent", b.Agent)
	if err != nil || av != b.AgentVersion {
		return authz.Actor{}, ErrPrivateContext
	}
	return managementActor(ctx, db, b.Owner)
}

// BindManagement locks the conversation before personal history is opened.
// A resumed segment must present the exact proof saved on its first segment.
func BindManagement(ctx context.Context, db *bun.DB, sid, owner string, a *AgentConfig, direct bool, saved *ManagementBinding) (*ManagementBinding, error) {
	if !direct && saved == nil || a.Behavior.Management == nil {
		if saved != nil || Protected(ctx, db, sid) {
			return nil, ErrPrivateContext
		}
		return nil, nil
	}
	var binding *ManagementBinding
	err := db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var s Session
		if err := lockRow(ctx, tx, &s, "id=?", sid); err != nil {
			return err
		}
		if s.DeleteClaim != "" {
			return ErrPrivateContext
		}
		uv, err := authority(ctx, tx, "user", owner)
		if err != nil {
			return err
		}
		av, err := authority(ctx, tx, "agent", a.ID)
		if err != nil {
			return err
		}
		b := ManagementBinding{sid, s.Gen, owner, a.ID, uv, av, *a.Behavior.Management}
		if saved != nil && !reflect.DeepEqual(saved, &b) {
			return ErrPrivateContext
		}
		if _, err := b.current(ctx, tx); err != nil {
			return err
		}
		data, err := json.Marshal(b)
		if err != nil {
			return err
		}
		mark := managementSession{SessionID: sid, Gen: s.Gen}
		err = tx.NewSelect().Model(&mark).WherePK().Scan(ctx)
		if errors.Is(err, sql.ErrNoRows) && saved == nil {
			mark.Proof = string(data)
			if _, err := tx.NewInsert().Model(&mark).Exec(ctx); err != nil {
				return err
			}
			if err := cancelSessionOrders(ctx, tx, sid); err != nil {
				return err
			}
		} else if err != nil || mark.Proof != string(data) {
			return ErrPrivateContext
		}
		binding = &b
		return nil
	})
	return binding, err
}

// Verify rechecks the binding and every projection used in this transcript.
func (b *ManagementBinding) Verify(ctx context.Context, db bun.IDB) (authz.Actor, error) {
	actor, err := b.current(ctx, db)
	if err != nil {
		return authz.Actor{}, err
	}
	proof, _ := json.Marshal(b)
	ok, err := db.NewSelect().Model((*managementSession)(nil)).Where("session_id=? AND gen=? AND proof=?", b.SessionID, b.Gen, string(proof)).Exists(ctx)
	if err != nil || !ok {
		return authz.Actor{}, ErrPrivateContext
	}
	var reads []managementRead
	if err := db.NewSelect().Model(&reads).Where("session_id=? AND gen=?", b.SessionID, b.Gen).Scan(ctx); err != nil {
		return authz.Actor{}, err
	}
	for _, r := range reads {
		if !b.Grants.Allows(r.Resource, r.Action) || !AccessStillValid(ctx, db, actor, r.Resource, r.Action, r.Target) {
			return authz.Actor{}, ErrPrivateContext
		}
	}
	return actor, nil
}

// Remember records one authorized projection before it reaches model history.
func (b *ManagementBinding) Remember(ctx context.Context, db bun.IDB, resource string, op authz.Action, id string) error {
	_, err := db.NewInsert().Model(&managementRead{SessionID: b.SessionID, Gen: b.Gen, Resource: resource, Action: op, Target: id}).On("CONFLICT DO NOTHING").Exec(ctx)
	return err
}

// Provider revalidates the actual destination before every request.
func (b *ManagementBinding) Provider(ctx context.Context, db bun.IDB, p Provider) error {
	if _, err := b.Verify(ctx, db); err != nil {
		return err
	}
	if err := trustedProvider(ctx, db, p.ID, b.Owner); err != nil {
		return err
	}
	var cur Provider
	if err := db.NewSelect().Model(&cur).Column("owner_id", "scope", "updated_at").Where("id=?", p.ID).Scan(ctx); err != nil || cur.OwnerID != p.OwnerID || cur.Scope != p.Scope || !cur.UpdatedAt.Equal(p.UpdatedAt) {
		return ErrPrivateContext
	}
	return nil
}

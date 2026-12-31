package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/agents/session"
)

// SessionOrder is a single local instruction, never a Slack delivery.
type SessionOrder struct {
	bun.BaseModel `bun:"table:session_orders,alias:so"`
	ID            string `bun:"id,pk,type:uuid"`
	SessionID     string `bun:"session_id,type:uuid"`
	SessionGen    string
	ParentID      string `bun:"parent_id,type:uuid"`
	ParentGen     string
	RootID        string `bun:"root_id,type:uuid"`
	OwnerID       string `bun:"owner_id,type:uuid"`
	AgentID       string `bun:"agent_id,type:uuid"`
	Version       int
	Text          string
	CreatedAt     time.Time
}

var errSessionOrder = errors.New("session instruction outside the permitted scope or quota")

// CanReadSession scopes history before opening the target generation.
func (s *Session) CanReadSession(other *Session) bool {
	if s.Hidden || other.Hidden || s.Detached() || other.Detached() || s.OwnerID == "" || s.OwnerID != other.OwnerID || s.IsIM() != other.IsIM() {
		return false
	}
	if !s.IsIM() {
		return true
	}
	allowed := func(k string) bool { return k == "thread" || k == "derived" }
	return allowed(s.IMKind) && allowed(other.IMKind) && s.IMAccountID != "" && s.IMPlaceID != "" && s.IMAccountID == other.IMAccountID && s.IMPlaceID == other.IMPlaceID
}

// CanDirect limits writes to a direct, live child using the original binding.
func (s *Session) CanDirect(other *Session) bool {
	return s.CanReadSession(other) && s.DerivedFrom == "" && other.DerivedFrom == s.ID && s.Gen != "" && other.DerivedGen == s.Gen && s.ID != other.ID && s.AgentConfigID == other.AgentConfigID && s.WorkspaceID == other.WorkspaceID && (!s.IsIM() || other.IMKind == "derived")
}

func orderParent(ctx context.Context, tx bun.Tx, o *SessionOrder) (*Session, error) {
	// Take the installation lock before the session, as SaveAccount does.
	// The unlocked probe chooses the lock only. Verify the binding below.
	probe, err := getByID[Session](ctx, tx, "session", o.ParentID)
	if err != nil {
		return nil, err
	}
	if probe.IsIM() {
		a, err := lockInstallation(ctx, tx, probe.IMAccountID, o.Version)
		if err != nil {
			return nil, err
		}
		if a.OwnerID != o.OwnerID || a.AgentConfigID != o.AgentID {
			return nil, errSessionOrder
		}
		if err := a.checkReferences(ctx, tx); err != nil {
			return nil, err
		}
	}
	var agent AgentConfig
	if err := shareRow(ctx, tx, &agent, "id=?", o.AgentID); err != nil {
		return nil, err
	}
	if !agent.Session.SessionTools || !Visible(agent.Scope, agent.OwnerID, o.OwnerID, false) {
		return nil, errSessionOrder
	}
	var src Session
	if err := lockRow(ctx, tx, &src, "id=?", o.ParentID); err != nil {
		return nil, err
	}
	if !src.IsIM() && src.AgentConfigID == "" {
		src.AgentConfigID = o.AgentID
	}
	if src.IsIM() != probe.IsIM() || src.IMAccountID != probe.IMAccountID ||
		src.Gen != o.ParentGen || src.OwnerID != o.OwnerID || src.AgentConfigID != o.AgentID ||
		src.DerivedFrom != "" || !src.CanReadSession(&src) || Protected(ctx, tx, src.ID) {
		return nil, errSessionOrder
	}
	return &src, nil
}

// Changing either endpoint's authority invalidates pending instructions,
// even if the old grant is later restored.
func cancelSessionOrders(ctx context.Context, tx bun.Tx, id string) error {
	_, err := tx.NewDelete().Model((*SessionOrder)(nil)).Where("parent_id=? OR session_id=?", id, id).Exec(ctx)
	return err
}

func cancelAgentOrders(ctx context.Context, tx bun.Tx, id string) error {
	_, err := tx.NewDelete().Model((*SessionOrder)(nil)).Where("agent_id=?", id).Exec(ctx)
	return err
}

// QueueOrder creates a local session when the caller supplied no target.
// The generation check and per-parent bounds are serialized by the source row.
func (s *SessionStore) QueueOrder(ctx context.Context, o *SessionOrder, name string) error {
	if strings.TrimSpace(o.Text) == "" || len(o.Text) > 64<<10 || !IsID(o.RootID) {
		return errSessionOrder
	}
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		src, err := orderParent(ctx, tx, o)
		if err != nil {
			return err
		}
		n, err := tx.NewSelect().Model((*SessionOrder)(nil)).Where("parent_id=?", src.ID).Count(ctx)
		if err != nil {
			return err
		}
		if n >= 16 {
			return errSessionOrder
		}
		o.ID = NewID()
		o.CreatedAt = time.Now().UTC()
		var dst Session
		if o.SessionID == "" {
			count, err := tx.NewSelect().Model((*Session)(nil)).Where("derived_from=? AND derived_gen=?", src.ID, src.Gen).Count(ctx)
			if err != nil {
				return err
			}
			if count >= 16 {
				return errSessionOrder
			}
			count, err = tx.NewSelect().Model((*Session)(nil)).Where("derived_root=?", o.RootID).Count(ctx)
			if err != nil {
				return err
			}
			if count >= 4 {
				return errSessionOrder
			}
			gen, err := session.NewGeneration()
			if err != nil {
				return err
			}
			dst = Session{ID: NewID(), Gen: gen, Name: ClipName(name), DerivedFrom: src.ID, DerivedGen: src.Gen, DerivedRoot: o.RootID, OwnerID: src.OwnerID, AgentConfigID: o.AgentID, WorkspaceID: src.WorkspaceID, CreatedAt: o.CreatedAt, UpdatedAt: o.CreatedAt}
			if src.IsIM() {
				dst.Origin = "im"
				dst.IMKind = "derived"
				dst.IMAccountID = src.IMAccountID
				dst.IMPlaceID = src.IMPlaceID
			}
			if _, err := tx.NewInsert().Model(&dst).Exec(ctx); err != nil {
				return err
			}
		} else {
			if err := shareRow(ctx, tx, &dst, "id=?", o.SessionID); err != nil {
				return err
			}
			if !src.CanDirect(&dst) || Protected(ctx, tx, dst.ID) {
				return errSessionOrder
			}
		}
		o.SessionID, o.SessionGen = dst.ID, dst.Gen
		_, err = tx.NewInsert().Model(o).Exec(ctx)
		return err
	})
}

// Orders returns the oldest instruction for one session. Only the startup
// sweep passes an empty ID to read every session's head in FIFO order.
func (s *SessionStore) Orders(ctx context.Context, sessionID string) ([]SessionOrder, error) {
	var rows []SessionOrder
	q := s.db.NewSelect().Model(&rows).OrderExpr("created_at, id")
	if sessionID != "" {
		q = q.Where("session_id = ?", sessionID).Limit(1)
	} else {
		older := s.db.NewSelect().TableExpr("session_orders AS prev").ColumnExpr("1").
			Where("prev.session_id = so.session_id").
			Where("(prev.created_at, prev.id) < (so.created_at, so.id)")
		q = q.Where("NOT EXISTS (?)", older)
	}
	err := q.Scan(ctx)
	return rows, err
}

// TakeOrder consumes exactly one instruction under the reserved hub slot.
func (s *SessionStore) TakeOrder(ctx context.Context, o *SessionOrder, runID string) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		src, err := orderParent(ctx, tx, o)
		if err != nil {
			return err
		}
		var dst Session
		if err := shareRow(ctx, tx, &dst, "id=?", o.SessionID); err != nil {
			return err
		}
		if dst.Gen != o.SessionGen || !src.CanDirect(&dst) {
			return errSessionOrder
		}
		res, err := tx.NewDelete().Model(o).WherePK().Where("parent_id=? AND session_id=?", src.ID, dst.ID).Exec(ctx)
		if err != nil {
			return err
		}
		if err := requireRows(res); err != nil {
			return err
		}
		if dst.IsIM() {
			root, err := getByID[IMRun](ctx, tx, "source run", o.RootID)
			if err != nil {
				return err
			}
			if root.AccountID != src.IMAccountID || root.SessionID != src.ID || root.SessionGen != src.Gen ||
				root.Version != o.Version || root.PlaceID != src.IMPlaceID || root.AgentConfigID != o.AgentID {
				return ErrIMAccess
			}
			now := time.Now().UTC()
			run := &IMRun{ID: runID, SessionID: dst.ID, SessionGen: dst.Gen, AccountID: dst.IMAccountID, PlaceID: dst.IMPlaceID, AgentConfigID: o.AgentID, Source: "session", ParentID: o.RootID, InputID: o.ID, Initiator: root.Initiator, Generation: root.Generation, Original: o.Text, Input: o.Text, Status: "running", Destination: "local", Version: o.Version, CreatedAt: now, UpdatedAt: now}
			_, err = tx.NewInsert().Model(run).Exec(ctx)
			return err
		}
		return nil
	})
}

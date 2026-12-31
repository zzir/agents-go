package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"
)

// ManagementOperation is the decision journal and the unique mutation receipt.
// Input and preview are bound by Digest, never copied to the audit log.
type ManagementOperation struct {
	bun.BaseModel                                            `bun:"table:management_operations"`
	ID                                                       string `bun:",pk,type:uuid"`
	Owner, SessionID, Gen, Agent, RunID, ApprovalID, CallID  string
	Action, Resource, Target, Digest, Status, Revision, Sync string
	CreatedAt                                                time.Time
}

// ManagementPreview is owner-only. Never include it in model output.
type ManagementPreview struct {
	Credential string          `json:"credential,omitempty"`
	ID         string          `json:"id"`
	Action     string          `json:"action"`
	Resource   string          `json:"resource"`
	Target     string          `json:"target,omitempty"`
	Scope      string          `json:"scope"`
	Before     json.RawMessage `json:"before,omitempty" swaggertype:"object"`
	After      json.RawMessage `json:"after,omitempty" swaggertype:"object"`
	Effects    []string        `json:"effects,omitempty"`
}

// Audit records the outcome without tool input or credentials.
func (o *ManagementOperation) Audit(ctx context.Context, tx bun.Tx) error {
	e := AuditEvent{ID: NewTimeID(), CreatedAt: time.Now().UTC(), ActorID: o.Owner, Action: "management." + o.Resource + "." + o.Action, Resource: o.Target, Detail: fmt.Sprintf("operation=%s agent=%s run=%s outcome=%s", o.ID, o.Agent, o.RunID, o.Status)}
	_, err := tx.NewInsert().Model(&e).Exec(ctx)
	return err
}

// Decide claims the matching pause and records its decision atomically.
func (s *PendingApprovalStore) Decide(ctx context.Context, p *PendingApproval, op *ManagementOperation) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := claimPending(ctx, tx, p); err != nil {
			return err
		}
		call, err := p.findCall(op.CallID)
		if err != nil || call.ApprovalID == "" || call.ApprovalID != op.ApprovalID || op.Digest == "" || (op.Status != "approved" && op.Status != "rejected") {
			return ErrManagementAccess
		}
		view := call.ManagementPreview
		if view == nil || view.ID != op.ID || view.Action != op.Action || view.Resource != op.Resource || view.Target != op.Target {
			return ErrManagementAccess
		}
		if op.SessionID != p.SessionID || op.RunID != p.RunID || op.Agent != p.AgentConfigID {
			return ErrManagementAccess
		}
		op.CreatedAt = time.Now().UTC()
		if _, err := tx.NewInsert().Model(op).Exec(ctx); err != nil {
			return err
		}
		return op.Audit(ctx, tx)
	})
}

// Discard claims an abandoned pause and ends every uncommitted decision in it.
// A sibling already applied before a second pause retains its receipt.
func (s *PendingApprovalStore) Discard(ctx context.Context, p *PendingApproval, status string, ops []*ManagementOperation) error {
	if len(ops) == 0 {
		return s.Claim(ctx, p)
	}
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := claimPending(ctx, tx, p); err != nil {
			return err
		}
		for _, op := range ops {
			if op.SessionID != p.SessionID || op.RunID != p.RunID || op.Agent != p.AgentConfigID {
				return ErrManagementAccess
			}
			op.Status = status
			op.CreatedAt = time.Now().UTC()
			res, err := tx.NewInsert().Model(op).On("CONFLICT (id) DO NOTHING").Exec(ctx)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n == 0 {
				res, err = tx.NewUpdate().Model(op).Column("status").WherePK().Where("run_id=? AND digest=? AND status=?", p.RunID, op.Digest, "approved").Exec(ctx)
				if err != nil {
					return err
				}
				n, err = res.RowsAffected()
				if err != nil {
					return err
				}
			}
			if n != 0 {
				if err := op.Audit(ctx, tx); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// Invalidate stops uncommitted work after an executor failure. A committed receipt is immutable.
func Invalidate(ctx context.Context, db *bun.DB, id, status string) error {
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var rows []ManagementOperation
		q := tx.NewSelect().Model(&rows).Where("status=?", "approved")
		if id != "" {
			q = q.Where("id=?", id)
		}
		if err := rowLock(q, "UPDATE").Scan(ctx); err != nil {
			return err
		}
		for _, row := range rows {
			row.Status = status
			if _, err := tx.NewUpdate().Model(&row).Column("status").WherePK().Exec(ctx); err != nil {
				return err
			}
			if err := row.Audit(ctx, tx); err != nil {
				return err
			}
		}
		return nil
	})
}

// Lock reads the receipt or the only decision that may commit.
func (o *ManagementOperation) Lock(ctx context.Context, tx bun.Tx) error {
	if err := lockRow(ctx, tx, o, "id=?", o.ID); err != nil {
		return err
	}
	if o.Status != "approved" && o.Status != "committed" {
		return errors.New("this decision has ended")
	}
	return nil
}

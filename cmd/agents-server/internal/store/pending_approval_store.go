package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"
)

// PendingApprovalStore persists runs paused for human-in-the-loop approval.
type PendingApprovalStore struct {
	db *bun.DB
}

// NewPendingApprovalStore returns a store backed by db.
func NewPendingApprovalStore(db *bun.DB) *PendingApprovalStore {
	return &PendingApprovalStore{db: db}
}

// Save inserts or replaces the pending approval for its run id.
func (s *PendingApprovalStore) Save(ctx context.Context, p *PendingApproval) error {
	if err := savePendingApproval(ctx, s.db, p); err != nil {
		return fmt.Errorf("saving pending approval %s: %w", p.RunID, err)
	}
	return nil
}

// savePendingApproval is the upsert behind Save, on db or the transaction
// that pauses the task it belongs to.
func savePendingApproval(ctx context.Context, db bun.IDB, p *PendingApproval) error {
	if p.CreatedAt.IsZero() {
		p.CreatedAt = time.Now().UTC()
	}
	_, err := db.NewInsert().Model(p).
		On("CONFLICT (run_id) DO UPDATE").
		Set("state = EXCLUDED.state").
		Set("tool_calls = EXCLUDED.tool_calls").
		Exec(ctx)
	return err
}

// SlackPauses returns the claim and interrupted turn without loading the runner state.
func (s *PendingApprovalStore) SlackPauses(ctx context.Context) ([]PendingApproval, error) {
	var rows []PendingApproval
	err := s.db.NewSelect().Model(&rows).
		ColumnExpr("pa.run_id,pa.session_id,pa.created_at,pa.user_input,pa.tool_calls").
		Join("JOIN im_runs AS ir ON ir.id=pa.run_id AND ir.session_id=pa.session_id").
		Where("ir.status='paused' AND ir.source='slack' AND NOT ir.proactive").Scan(ctx)
	return rows, err
}

// Get returns the pending approval for runID, or an ErrNotFound-wrapping error.
func (s *PendingApprovalStore) Get(ctx context.Context, runID string) (*PendingApproval, error) {
	p := new(PendingApproval)
	if err := s.db.NewSelect().Model(p).Where("run_id = ?", runID).Scan(ctx); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = ErrNotFound
		}
		return nil, fmt.Errorf("getting pending approval %s: %w", runID, err)
	}
	return p, nil
}

// HasForSession checks for a pause without loading the saved run or tool calls.
func (s *PendingApprovalStore) HasForSession(ctx context.Context, sessionID string) (bool, error) {
	return s.db.NewSelect().Model((*PendingApproval)(nil)).Where("session_id = ?", sessionID).Exists(ctx)
}

// ListBySession returns the pending approvals for a session, oldest first.
func (s *PendingApprovalStore) ListBySession(ctx context.Context, sessionID string) ([]PendingApproval, error) {
	var out []PendingApproval
	if err := s.db.NewSelect().Model(&out).
		Where("session_id = ?", sessionID).
		OrderExpr("created_at ASC").
		Scan(ctx); err != nil {
		return nil, fmt.Errorf("listing pending approvals for session %s: %w", sessionID, err)
	}
	return out, nil
}

// TaskApproval is a pending approval inside a background task's child
// session, tagged with the owning task.
type TaskApproval struct {
	PendingApproval
	TaskID    string `bun:"task_id"    json:"task_id"`
	TaskLabel string `bun:"task_label" json:"task_label,omitempty"`
}

// ListByParentTasks returns the pending approvals of every background task
// spawned from the given chat session, in one join.
func (s *PendingApprovalStore) ListByParentTasks(ctx context.Context, parentSessionID string) ([]TaskApproval, error) {
	var out []TaskApproval
	if err := s.db.NewSelect().Model((*PendingApproval)(nil)).
		ColumnExpr("pa.*").
		ColumnExpr("t.id AS task_id").
		ColumnExpr("t.label AS task_label").
		Join("JOIN tasks AS t ON t.child_session_id = pa.session_id").
		Where("t.parent_session_id = ?", parentSessionID).
		OrderExpr("pa.created_at ASC").
		Scan(ctx, &out); err != nil {
		return nil, fmt.Errorf("listing task approvals for session %s: %w", parentSessionID, err)
	}
	return out, nil
}

// FindCall looks up a unique call within the reviewed run.
func (s *PendingApprovalStore) FindCall(ctx context.Context, runID, toolCallID string) (*PendingApproval, *PendingToolCall, error) {
	if !IsID(runID) || toolCallID == "" {
		return nil, nil, ErrNotFound
	}
	p, err := s.Get(ctx, runID)
	if err != nil {
		return nil, nil, err
	}
	call, err := p.findCall(toolCallID)
	if err != nil {
		return nil, nil, err
	}
	return p, call, nil
}

func (p *PendingApproval) findCall(toolCallID string) (*PendingToolCall, error) {
	var call *PendingToolCall
	for _, tc := range p.ParsedToolCalls() {
		if tc.ToolCallID == toolCallID {
			if call != nil {
				return nil, ErrNotFound
			}
			call = &tc
		}
	}
	if call == nil {
		return nil, ErrNotFound
	}
	return call, nil
}

// Claim removes only the pause the caller actually inspected. A later pause
// on the same run is another decision.
func (s *PendingApprovalStore) Claim(ctx context.Context, p *PendingApproval) error {
	return writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error { return claimPending(ctx, tx, p) })
}

func claimPending(ctx context.Context, db bun.IDB, p *PendingApproval) error {
	q := db.NewDelete().Model((*PendingApproval)(nil)).
		Where("run_id=? AND session_id=? AND created_at=?", p.RunID, p.SessionID, p.CreatedAt)
		// An upsert keeps created_at and may replace the state or displayed calls.
	if p.State != "" {
		q = q.Where("state=?", p.State)
	}
	if len(p.ToolCalls) != 0 {
		q = q.Where("tool_calls = ?", string(p.ToolCalls))
	}
	res, err := q.Exec(ctx)
	if err != nil {
		return err
	}
	return requireRows(res)
}

// Delete removes the pending approval for runID, ErrNotFound when no row was
// deleted: deleting doubles as the exclusive claim on the approval.
func (s *PendingApprovalStore) Delete(ctx context.Context, runID string) error {
	res, err := s.db.NewDelete().Model((*PendingApproval)(nil)).
		Where("run_id = ?", runID).
		Exec(ctx)
	if err == nil {
		err = requireRows(res)
	}
	if err != nil {
		return fmt.Errorf("deleting pending approval %s: %w", runID, err)
	}
	return nil
}

// ListOlderThan returns the approvals filed before cutoff, the reaper's
// candidates; this read claims nothing (TaskStore.ClaimApprovalCancelled does).
func (s *PendingApprovalStore) ListOlderThan(ctx context.Context, cutoff time.Time) ([]PendingApproval, error) {
	var out []PendingApproval
	if err := s.db.NewSelect().Model(&out).Where("created_at < ?", cutoff).OrderExpr("created_at ASC").Scan(ctx); err != nil {
		return nil, fmt.Errorf("listing expired approvals: %w", err)
	}
	return out, nil
}

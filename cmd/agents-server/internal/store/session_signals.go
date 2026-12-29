package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
)

// OpenApproval is a pending approval with the conversation a person opens to
// answer it: the session it was filed on, or the parent of the task it paused.
type OpenApproval struct {
	RunID               string          `bun:"run_id"`
	SessionID           string          `bun:"session_id"`
	Kind                string          `bun:"kind"`
	ToolCalls           json.RawMessage `bun:"tool_calls"`
	CreatedAt           time.Time       `bun:"created_at"`
	Gen                 string          `bun:"gen"`
	IMScheduleAccountID string          `bun:"im_schedule_account_id"`
	TaskID              string          `bun:"task_id"`
	TaskLabel           string          `bun:"task_label"`
}

// Calls decodes the approval's pending tool calls, nil on malformed data.
func (a *OpenApproval) Calls() []PendingToolCall {
	p := PendingApproval{ToolCalls: a.ToolCalls}
	return p.ParsedToolCalls()
}

// ofSessions narrows q to sessions (alias) of ownerID, among ids when given.
func ofSessions(q *bun.SelectQuery, alias, ownerID string, ids []string) *bun.SelectQuery {
	if ownerID != EveryOwner {
		q = q.Where("?.owner_id = ?", bun.Ident(alias), ownerID)
	} else if ids == nil {
		// The admin listing excludes IM. Explicit IDs also serve owner broadcasts.
		q = q.Where("?.origin <> 'im'", bun.Ident(alias))
	}
	if ids != nil {
		q = q.Where("?.id IN (?)", bun.Ident(alias), bun.List(ids))
	}
	return q
}

// Before a first Slack post the owner reviews approvals on the hidden schedule
// session. A task still opens through its parent, never its own transcript.
func ofApprovalSessions(q *bun.SelectQuery, alias, ownerID string, ids []string) *bun.SelectQuery {
	q = ofSessions(q, alias, ownerID, ids)
	a := bun.Ident(alias)
	if ownerID == EveryOwner && ids == nil {
		return q.Where("NOT ?.hidden", a)
	}
	return q.Where("NOT ?.hidden OR (?.origin = 'im' AND ?.im_kind = 'schedule')", a, a, a).
		ColumnExpr("CASE WHEN ?.hidden THEN ?.im_account_id END AS im_schedule_account_id", a, a)
}

// ListOpen returns the approvals the owner's conversations wait on, oldest
// first: each conversation's own pause, then those of its tasks merged in.
func (s *PendingApprovalStore) ListOpen(ctx context.Context, ownerID string, ids []string) ([]OpenApproval, error) {
	if ownerID == "" {
		return nil, errListNoOwner
	}
	if ids != nil && len(ids) == 0 {
		return nil, nil
	}
	const cols = "pa.run_id, pa.kind, pa.tool_calls, pa.created_at"
	var own []OpenApproval
	if err := ofApprovalSessions(s.db.NewSelect().Model((*PendingApproval)(nil)).
		ColumnExpr(cols).
		ColumnExpr("s.id AS session_id, s.gen").
		Join("JOIN sessions AS s ON s.id = pa.session_id"), "s", ownerID, ids).
		Scan(ctx, &own); err != nil {
		return nil, fmt.Errorf("listing open approvals: %w", err)
	}
	own, err := s.onBranch(ctx, own)
	if err != nil {
		return nil, err
	}
	var ofTasks []OpenApproval
	if err := ofApprovalSessions(s.db.NewSelect().Model((*PendingApproval)(nil)).
		ColumnExpr(cols).
		ColumnExpr("ps.id AS session_id, ps.gen").
		ColumnExpr("t.id AS task_id").
		ColumnExpr("t.label AS task_label").
		Join("JOIN tasks AS t ON t.child_session_id = pa.session_id").
		Join("JOIN sessions AS ps ON ps.id = t.parent_session_id").
		Where(liveParent), "ps", ownerID, ids).
		Scan(ctx, &ofTasks); err != nil {
		return nil, fmt.Errorf("listing open task approvals: %w", err)
	}
	out := slices.Concat(own, ofTasks)
	slices.SortStableFunc(out, func(a, b OpenApproval) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return out, nil
}

// TaskSignal is one live task's status under its visible parent conversation.
type TaskSignal struct {
	ParentSessionID string `bun:"parent_session_id"`
	Status          string `bun:"status"`
}

// LiveSignals returns the working and input_required tasks of the owner's
// conversations, one row per (conversation, status).
func (s *TaskStore) LiveSignals(ctx context.Context, ownerID string, ids []string) ([]TaskSignal, error) {
	if ownerID == "" {
		return nil, errListNoOwner
	}
	if ids != nil && len(ids) == 0 {
		return nil, nil
	}
	var out []TaskSignal
	if err := ofSessions(s.db.NewSelect().Model((*Task)(nil)).
		Distinct().
		ColumnExpr("t.parent_session_id, t.status").
		Join("JOIN sessions AS ps ON ps.id = t.parent_session_id").
		Where("NOT ps.hidden").
		Where(liveParent).
		Where("t.status IN (?)", bun.List([]string{taskWorking, taskInputRequired})), "ps", ownerID, ids).
		Scan(ctx, &out); err != nil {
		return nil, fmt.Errorf("listing live task statuses: %w", err)
	}
	return out, nil
}

// EndedInError returns the owner's conversations whose newest run-written
// entry is an error notice: the body is read for annotation rows alone.
func (s *SessionStore) EndedInError(ctx context.Context, ownerID string, ids []string) (map[string]bool, error) {
	if ownerID == "" {
		return nil, errListNoOwner
	}
	if ids != nil && len(ids) == 0 {
		return nil, nil
	}
	last := s.db.NewSelect().TableExpr("entries AS e2").
		Column("e2.id").
		Where("e2.session_id = s.id").Where("e2.gen = s.gen").
		Where("e2.run_id IS NOT NULL").
		OrderExpr("e2.seq DESC").Limit(1)
	tips := ofSessions(s.db.NewSelect().TableExpr("sessions AS s").
		Where("NOT s.hidden").
		ColumnExpr("s.id AS session_id").
		ColumnExpr("(?) AS last_id", last), "s", ownerID, ids)
	var rows []struct {
		SessionID string `bun:"session_id"`
		Entry     string `bun:"entry"`
	}
	if err := s.db.NewSelect().TableExpr("(?) AS t", tips).
		ColumnExpr("t.session_id, e.entry").
		Join("JOIN entries AS e ON e.id = t.last_id").
		Where("e.kind = ?", string(session.EntryKindAnnotation)).
		Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("reading the sessions' last entries: %w", err)
	}
	out := make(map[string]bool, len(rows))
	for _, r := range rows {
		var e session.Entry
		if json.Unmarshal([]byte(r.Entry), &e) == nil && e.Display != nil && e.Display.Kind == agents.DisplayError {
			out[r.SessionID] = true
		}
	}
	return out, nil
}

// A foreground pause stays visible until any entry of its run falls off the
// active path. Read just the generations selected for the owner — invariant 19.
func (s *PendingApprovalStore) onBranch(ctx context.Context, own []OpenApproval) ([]OpenApproval, error) {
	if len(own) == 0 {
		return nil, nil
	}
	refs := make([][2]string, len(own))
	visible := make(map[string]string, len(own))
	for i, a := range own {
		refs[i] = [2]string{a.SessionID, a.Gen}
		visible[a.RunID] = a.SessionID
	}
	var rows []entryRow
	if err := selectBranchRows(s.db).Column("session_id", "run_id").
		Where("(session_id, gen) IN ?", bun.Tuple(refs)).
		OrderExpr("session_id").Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("reading approval branches: %w", err)
	}
	for len(rows) > 0 {
		n := 1
		for n < len(rows) && rows[n].SessionID == rows[0].SessionID {
			n++
		}
		on, err := storedPath(rows[:n])
		if err != nil {
			return nil, err
		}
		// A fork can carry the same run ID in a different session.
		for i := range n {
			row := &rows[i]
			if visible[row.RunID] == row.SessionID && !on[row.EntryID] {
				delete(visible, row.RunID)
			}
		}
		rows = rows[n:]
	}
	return slices.DeleteFunc(own, func(a OpenApproval) bool { return visible[a.RunID] == "" }), nil
}

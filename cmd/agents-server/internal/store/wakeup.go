package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"
)

// A wake-up's lifecycle. Delivered and cancelled are both terminal,
// distinguished only for the reader.
const (
	WakePending   = "pending"
	wakeStarting  = "starting"
	WakeDelivered = "delivered"
	WakeCancelled = "cancelled"
)

// What owes a debt: a finished task its result, or a trigger a delivery (a
// tick, a webhook call) that is waiting to start.
const (
	WakeKindTask    = "task"
	WakeKindTrigger = "trigger"
)

// Wakeup is one debt: a session is owed a turn carrying Payload, drained
// when the session can take it — invariant 32.
type Wakeup struct {
	bun.BaseModel `bun:"table:wakeups,alias:wku"`

	ID string `bun:"id,pk,type:uuid" json:"id"`
	// SessionID is who is owed the turn; the session delete cascade removes the row.
	SessionID string `bun:"session_id,notnull,type:uuid" json:"session_id"`
	// Kind and SourceID name what owes it: a task, or a trigger.
	Kind     string `bun:"kind,notnull" json:"kind"`
	SourceID string `bun:"source_id,nullzero,type:uuid" json:"source_id,omitempty"`
	// Inherit pins a task's run configuration or a trigger's delivery target.
	Inherit string `bun:"inherit,nullzero" json:"-"`
	// ParentRunID is the run whose tool call started the work; the wake-up's trace nests under it.
	ParentRunID string `bun:"parent_run_id,nullzero,type:uuid" json:"parent_run_id,omitempty"`
	// Payload is the text the turn carries; a trigger's is the delivery's body alone.
	Payload string `bun:"payload" json:"payload"`
	// Attempt binds the debt to the try that owes it: a task's run, or a trigger's delivery key, unique per trigger.
	Attempt string `bun:"attempt" json:"attempt,omitempty"`
	State   string `bun:"state,notnull" json:"state"`

	CreatedAt time.Time `bun:"created_at,notnull" json:"created_at"`
}

var _ bun.BeforeAppendModelHook = (*Wakeup)(nil)

// BeforeAppendModel fills the id and timestamp on insert.
func (w *Wakeup) BeforeAppendModel(_ context.Context, query bun.Query) error {
	if _, ok := query.(*bun.InsertQuery); ok {
		if w.ID == "" {
			w.ID = NewID()
		}
		if w.CreatedAt.IsZero() {
			w.CreatedAt = time.Now().UTC()
		}
		if w.State == "" {
			w.State = WakePending
		}
	}
	return nil
}

// WakeupStore persists wake-up debts.
type WakeupStore struct {
	db *bun.DB
}

// NewWakeupStore returns a WakeupStore backed by db.
func NewWakeupStore(db *bun.DB) *WakeupStore {
	return &WakeupStore{db: db}
}

// Pending returns the session's outstanding debts, oldest first — one drain
// pays them all, so a session that piled up three results is woken once.
func (s *WakeupStore) Pending(ctx context.Context, sessionID string) ([]Wakeup, error) {
	var out []Wakeup
	if err := s.db.NewSelect().Model(&out).
		Where("session_id = ?", sessionID).
		Where("state = ?", WakePending).
		OrderExpr("created_at ASC").Scan(ctx); err != nil {
		return nil, fmt.Errorf("listing wake-ups for session %s: %w", sessionID, err)
	}
	return out, nil
}

// PendingSessions returns every session owed something — the restart sweep.
func (s *WakeupStore) PendingSessions(ctx context.Context) ([]string, error) {
	var out []string
	if err := s.db.NewSelect().Model((*Wakeup)(nil)).
		ColumnExpr("DISTINCT session_id").
		Where("state = ?", WakePending).
		Scan(ctx, &out); err != nil {
		return nil, fmt.Errorf("listing sessions owed a wake-up: %w", err)
	}
	return out, nil
}

// Settle moves a debt out of pending, bound to the attempt that owed it,
// reporting whether this caller was the one that moved it.
func (s *WakeupStore) Settle(ctx context.Context, id, attempt, state string) (bool, error) {
	res, err := s.db.NewUpdate().Model((*Wakeup)(nil)).
		Set("state = ?", state).
		Where("id = ?", id).
		Where("attempt = ?", attempt).
		Where("state = ?", WakePending).
		Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("settling wake-up %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	return err == nil && n > 0, nil
}

// StaleWakeup identifies the result that invalidated a batch before launch.
type StaleWakeup struct{ ID string }

func (e StaleWakeup) Error() string { return "wake-up no longer pending: " + e.ID }

// ClaimTaskBatch reserves an ordinary turn's results together under the session slot.
// IM turns claim their results with the durable IM run instead.
func (s *WakeupStore) ClaimTaskBatch(ctx context.Context, sessionID string, batch []Wakeup) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		return claimTaskBatch(ctx, tx, sessionID, "", batch)
	})
}

// A stale attempt rolls back the whole batch. Only an IM run can confirm
// delivery in this transaction (invariant 32).
func claimTaskBatch(ctx context.Context, tx bun.Tx, sessionID, imParentID string, batch []Wakeup) error {
	state := wakeStarting
	if imParentID != "" {
		state = WakeDelivered
	}
	for i := range batch {
		w := &batch[i]
		q := tx.NewUpdate().Model((*Wakeup)(nil)).Set("state = ?", state).
			Where("session_id = ? AND kind = ? AND inherit = ?", sessionID, WakeKindTask, batch[0].Inherit).
			Where("id = ? AND attempt = ? AND state = ?", w.ID, w.Attempt, WakePending)
		if imParentID != "" {
			q = q.Where("parent_run_id = ?", imParentID)
		}
		res, err := q.Exec(ctx)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return StaleWakeup{ID: w.ID}
		}
	}
	return nil
}

// DeliverTaskBatch settles only this launch, leaving any intervening cancellation intact.
func (s *WakeupStore) DeliverTaskBatch(ctx context.Context, batch []Wakeup) error {
	ids := make([]string, len(batch))
	for i := range batch {
		ids[i] = batch[i].ID
	}
	_, err := s.db.NewUpdate().Model((*Wakeup)(nil)).Set("state = ?", WakeDelivered).
		Where("id IN (?) AND state = ?", bun.List(ids), wakeStarting).Exec(ctx)
	return err
}

// Owe records a debt once. Trigger admission goes through QueueDelivery.
func (s *WakeupStore) Owe(ctx context.Context, w *Wakeup) (bool, error) {
	return insertWakeup(ctx, s.db, w)
}

func insertWakeup(ctx context.Context, db bun.IDB, w *Wakeup) (bool, error) {
	res, err := db.NewInsert().Model(w).On("CONFLICT DO NOTHING").Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("recording a delivery of trigger %s: %w", w.SourceID, err)
	}
	n, err := res.RowsAffected()
	return err == nil && n > 0, nil
}

// PendingFor returns what one source still owes, oldest first — a trigger's backlog.
func (s *WakeupStore) PendingFor(ctx context.Context, kind, sourceID string) ([]Wakeup, error) {
	return pendingFor(ctx, s.db, kind, sourceID)
}

func pendingFor(ctx context.Context, db bun.IDB, kind, sourceID string) ([]Wakeup, error) {
	var out []Wakeup
	if err := db.NewSelect().Model(&out).
		Where("kind = ?", kind).
		Where("source_id = ?", sourceID).
		Where("state = ?", WakePending).
		OrderExpr("created_at ASC").Scan(ctx); err != nil {
		return nil, fmt.Errorf("listing what %s %s owes: %w", kind, sourceID, err)
	}
	return out, nil
}

var (
	// ErrDeliveryReplayed marks a key the trigger has already accepted.
	ErrDeliveryReplayed = errors.New("replayed delivery: this timestamp and body were already accepted")
	// ErrTriggerBacklog marks a trigger at its pending delivery limit.
	ErrTriggerBacklog = errors.New("the trigger's backlog is full: its session has not taken the deliveries before this one")
)

// QueueDelivery checks the verified destination and returns the trigger
// snapshot read under the settings lock, including any intervening brief edit.
// A tick folded into an earlier tick has no new delivery ID.
func (s *TriggerStore) QueueDelivery(ctx context.Context, t *Trigger, payload, key string, limit int) (*Trigger, []Wakeup, string, error) {
	var current Trigger
	var owed []Wakeup
	var id string
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockRow(ctx, tx, &current, "id = ?", t.ID); err != nil {
			return err
		}
		if err := openTrigger(&current); err != nil {
			return err
		}
		w := Wakeup{SessionID: t.SessionID, Kind: WakeKindTrigger, SourceID: t.ID, Inherit: t.deliveryTarget(), Payload: payload, Attempt: key}
		if !current.AcceptsDelivery(&w) || current.Secret != t.Secret {
			return ErrRevisionConflict
		}
		rows, err := pendingFor(ctx, tx, WakeKindTrigger, t.ID)
		if err != nil {
			return err
		}
		for i := range rows {
			if current.AcceptsDelivery(&rows[i]) {
				owed = append(owed, rows[i])
			}
		}
		if current.Kind == TriggerKindCron && len(owed) > 0 {
			return nil
		}
		if len(owed) >= limit {
			return ErrTriggerBacklog
		}
		created, err := insertWakeup(ctx, tx, &w)
		if err != nil {
			return err
		}
		if !created {
			return ErrDeliveryReplayed
		}
		id = w.ID
		owed = append(owed, w)
		return nil
	})
	return &current, owed, id, err
}

// ReleaseDelivery returns a failed claim to pending only while its binding survives.
func (s *WakeupStore) ReleaseDelivery(ctx context.Context, id, state string) error {
	if _, err := s.db.NewUpdate().Model((*Wakeup)(nil)).
		Set("state = CASE WHEN inherit IS NULL THEN ? ELSE ? END", WakeCancelled, state).
		Where("id = ? AND kind = ?", id, WakeKindTrigger).
		Where("state = ?", WakeDelivered).
		Exec(ctx); err != nil {
		return fmt.Errorf("releasing delivery %s: %w", id, err)
	}
	return nil
}

// Forget removes a debt as if it was never owed, so the same delivery may be
// sent again.
func (s *WakeupStore) Forget(ctx context.Context, id string) error {
	if _, err := s.db.NewDelete().Model((*Wakeup)(nil)).
		Where("id = ? AND kind = ? AND inherit IS NOT NULL AND state <> ?", id, WakeKindTrigger, WakeDelivered).Exec(ctx); err != nil {
		return fmt.Errorf("forgetting wake-up %s: %w", id, err)
	}
	return nil
}

// CancelFor drops what a source still owes for ONE attempt (its result
// reached the session another way); a retry's fresh debt is untouched.
func (s *WakeupStore) CancelFor(ctx context.Context, kind, sourceID, attempt string) error {
	if _, err := s.db.NewUpdate().Model((*Wakeup)(nil)).
		Set("state = ?", WakeCancelled).
		Where("kind = ?", kind).
		Where("source_id = ?", sourceID).
		Where("attempt = ?", attempt).
		Where("state = ?", WakePending).
		Exec(ctx); err != nil {
		return fmt.Errorf("cancelling wake-ups for %s %s: %w", kind, sourceID, err)
	}
	return nil
}

// DeleteSettledBefore removes delivered and cancelled wake-ups created before
// cutoff.
func (s *WakeupStore) DeleteSettledBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	n, err := deleteInBatches(ctx, s.db, (*Wakeup)(nil), func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("state IN (?, ?) AND created_at < ?", WakeDelivered, WakeCancelled, cutoff)
	})
	if err != nil {
		return n, fmt.Errorf("pruning settled wake-ups: %w", err)
	}
	return n, nil
}

package store

import (
	"context"
	"database/sql/driver"

	"github.com/uptrace/bun"
)

// IMInjection identifies workbench guidance queued on a specific run. The
// request and the model's receipt are distinct: the run might finish first.
type IMInjection struct {
	ID        string `json:"id"`
	InputID   string `json:"input_id"`
	Queue     string `json:"queue"`
	Initiator string `json:"initiator"`
	Input     string `json:"input"`
	Original  string `json:"original"`
}

// IMInjections keeps the run's original guidance across pauses.
type IMInjections []IMInjection

// Value implements driver.Valuer.
func (l IMInjections) Value() (driver.Value, error) { return jsonColumnValue(l) }

// Scan implements sql.Scanner.
func (l *IMInjections) Scan(src any) error { return jsonColumnScan(l, src) }

// RecordInjection pins the segment before queueing an input. A stale request
// cannot be forwarded onto a different pause of the same run.
func (s *IMStore) RecordInjection(ctx context.Context, run *IMRun, in IMInjection) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var current IMRun
		if err := lockRow(ctx, tx, &current, "id = ?", run.ID); err != nil {
			return err
		}
		if current.Pause != run.Pause || current.Version != run.Version || current.Status != "running" {
			return ErrIMConflict
		}
		for _, old := range current.Injections {
			if old.InputID == in.InputID {
				return ErrIMConflict
			}
		}
		current.Injections = append(current.Injections, in)
		_, err := tx.NewUpdate().Model(&current).Column("injections").WherePK().Exec(ctx)
		return err
	})
}

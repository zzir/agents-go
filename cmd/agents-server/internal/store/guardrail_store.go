package store

import (
	"context"

	"github.com/uptrace/bun"
)

// Built-in rules have stable names and no database row to lock.
const (
	BuiltinContentFilter = "content_filter"
	BuiltinMaxInput      = "max_input_length"
	BuiltinMaxOutput     = "max_output_length"
)

// GuardrailStore manages guardrail definitions.
type GuardrailStore struct {
	*CrudStore[Guardrail]
}

// NewGuardrailStore returns a GuardrailStore backed by db. Names are unique
// (idx_guardrails_name); a duplicate is a UNIQUE error.
func NewGuardrailStore(db bun.IDB) *GuardrailStore {
	return &GuardrailStore{NewCrudStore[Guardrail](db, "guardrail")}
}

// Create inserts the guardrail.
func (s *GuardrailStore) Create(ctx context.Context, g *Guardrail) error { return s.create(ctx, g) }

// Update overwrites the guardrail; ErrNotFound when absent.
func (s *GuardrailStore) Update(ctx context.Context, id string, g *Guardrail) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, guardTx bun.Tx) error {
		return s.updateFrom(ctx, guardTx, id, g, func(old *Guardrail) error {
			if g.Name != old.Name {
				return checkRemoval(ctx, guardTx, "guardrails", old.Name)
			}
			return nil
		})
	})
}

// Delete removes the guardrail; ErrNotFound when absent.
func (s *GuardrailStore) Delete(ctx context.Context, id string) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var old Guardrail
		if err := lockRow(ctx, tx, &old, "id=?", id); err != nil {
			return err
		}
		if err := checkEdited(ctx, id, &old); err != nil {
			return err
		}
		if err := checkRemoval(ctx, tx, "guardrails", old.Name); err != nil {
			return err
		}
		_, err := tx.NewDelete().Model(&old).WherePK().Exec(ctx)
		return err
	})
}

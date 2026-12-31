package store

import (
	"context"
	"errors"
	"slices"

	"github.com/uptrace/bun"
)

// ErrReferenced hides names and counts of dependencies outside the caller's scope.
var ErrReferenced = errors.New("configuration is still in use. Remove its references first")

// ReferencingAgents resolves explicit configuration references without using model input for SQL.
func ReferencingAgents(ctx context.Context, db bun.IDB, kind, id string) ([]AgentConfig, error) {
	var rows []AgentConfig
	if err := db.NewSelect().Model(&rows).Order("id").Scan(ctx); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(rows, func(a AgentConfig) bool {
		switch kind {
		case "agents":
			return !slices.Contains(a.Handoffs, id)
		case "skills":
			return !slices.Contains(a.Skills, id)
		case "mcp":
			return !slices.Contains(a.Tools, id)
		case "guardrails":
			return !slices.Contains(a.Guardrails.Guardrails, id)
		case "providers":
			return a.ProviderID != id && !slices.ContainsFunc(a.Resilience.FallbackModels, func(f FallbackModel) bool { return f.ProviderID == id })
		}
		return true
	}), nil
}

func checkRemoval(ctx context.Context, tx bun.Tx, resource, id string) error {
	refs, err := ReferencingAgents(ctx, tx, resource, id)
	if err != nil {
		return err
	}
	if len(refs) > 0 {
		return ErrReferenced
	}
	switch resource {
	case "agents":
		var workflows []Workflow
		if err := tx.NewSelect().Model(&workflows).Column("steps").Scan(ctx); err != nil {
			return err
		}
		for _, wf := range workflows {
			for _, step := range wf.Steps {
				if step.AgentConfigID == id {
					return ErrReferenced
				}
			}
		}
		used, err := tx.NewSelect().Model((*Setting)(nil)).Where("value=?", id).Exists(ctx)
		if err != nil {
			return err
		}
		if used {
			return ErrReferenced
		}
	case "mcp":
		var accounts []IMAccount
		if err := tx.NewSelect().Model(&accounts).Column("mcp_servers").Scan(ctx); err != nil {
			return err
		}
		for _, a := range accounts {
			if slices.Contains(a.MCPServers, id) {
				return ErrReferenced
			}
		}
	}
	return nil
}

func removeUnreferenced[T any](ctx context.Context, s *CrudStore[T], resource, id, owner string) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockRow(ctx, tx, new(T), "id=?", id); err != nil {
			return err
		}
		if err := checkRemoval(ctx, tx, resource, id); err != nil {
			return err
		}
		return deleteOwnedBy[T](ctx, tx, s.label, id, owner)
	})
}

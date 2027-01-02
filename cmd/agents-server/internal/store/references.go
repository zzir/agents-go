package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/uptrace/bun"
)

// ErrReferenced hides names and counts of dependencies outside the caller's scope.
var ErrReferenced = errors.New("configuration is still in use. Remove its references first")

// ReferencingAgents resolves explicit configuration references without using model input for SQL.
func ReferencingAgents(ctx context.Context, db bun.IDB, kind, id string) ([]AgentConfig, error) {
	return referencingAgents(ctx, db, kind, id, false)
}

// AffectedAgents includes every caller reachable through one or more handoffs.
func AffectedAgents(ctx context.Context, db bun.IDB, kind, id string) ([]AgentConfig, error) {
	return referencingAgents(ctx, db, kind, id, true)
}

func referencingAgents(ctx context.Context, db bun.IDB, kind, id string, transitive bool) ([]AgentConfig, error) {
	var rows []AgentConfig
	if err := db.NewSelect().Model(&rows).Order("id").Scan(ctx); err != nil {
		return nil, err
	}
	callers := map[string][]string{}
	seen := map[string]bool{}
	var queue []string
	for _, a := range rows {
		if transitive {
			for _, target := range a.Handoffs {
				callers[target] = append(callers[target], a.ID)
			}
		}
		var used bool
		switch kind {
		case "agents":
			used = slices.Contains(a.Handoffs, id)
		case "skills":
			used = slices.Contains(a.Skills, id)
		case "mcp":
			used = slices.Contains(a.Tools, id)
		case "guardrails":
			used = slices.Contains(a.Guardrails.Guardrails, id)
		case "providers":
			used = a.ProviderID == id || slices.ContainsFunc(a.Resilience.FallbackModels, func(f FallbackModel) bool { return f.ProviderID == id })
		}
		if used {
			seen[a.ID] = true
			queue = append(queue, a.ID)
		}
	}
	for i := 0; i < len(queue); i++ {
		for _, caller := range callers[queue[i]] {
			if !seen[caller] {
				seen[caller] = true
				queue = append(queue, caller)
			}
		}
	}
	return slices.DeleteFunc(rows, func(a AgentConfig) bool { return !seen[a.ID] }), nil
}

// Human edits and proposals lock the same referenced rows as their removers.
func checkAgentLinks(ctx context.Context, tx bun.Tx, ac *AgentConfig) error {
	for _, name := range ac.Guardrails.Guardrails {
		switch name {
		case BuiltinContentFilter, BuiltinMaxInput, BuiltinMaxOutput:
			continue
		}
		var guard Guardrail
		if err := shareRow(ctx, tx, &guard, "name=?", name); err != nil {
			return linkError(err)
		}
	}
	for _, selection := range []struct {
		ids    StringList
		target any
	}{
		{ac.Tools, (*McpServerConfig)(nil)}, {ac.Skills, (*Skill)(nil)},
	} {
		for _, id := range selection.ids {
			// Legacy non-UUID entries never resolve to a stored row.
			if !IsID(id) && ac.Behavior.Management == nil {
				continue
			}
			if !IsID(id) {
				return ErrRevisionConflict
			}
			var scope, owner string
			if err := rowLock(tx.NewSelect().Model(selection.target).Column("scope", "owner_id").Where("id=?", id), "SHARE").Scan(ctx, &scope, &owner); err != nil {
				return linkError(err)
			}
			if !RefVisible(scope, owner, ac.Scope, ac.OwnerID) {
				return ErrRevisionConflict
			}
		}
	}
	for _, id := range ac.Handoffs {
		if !IsID(id) && ac.Behavior.Management == nil {
			continue
		}
		if err := checkAgentLink(ctx, tx, id, ac.Scope, ac.OwnerID); err != nil {
			return err
		}
	}
	return nil
}

func linkError(err error) error {
	if errors.Is(err, ErrNotFound) || errors.Is(err, sql.ErrNoRows) {
		return ErrRevisionConflict
	}
	return err
}

func checkAgentLink(ctx context.Context, tx bun.Tx, id, scope, owner string) error {
	if !IsID(id) {
		return ErrRevisionConflict
	}
	var a AgentConfig
	if err := shareRow(ctx, tx, &a, "id=?", id); err != nil {
		return linkError(err)
	}
	if a.IsDecision() || !RefVisible(a.Scope, a.OwnerID, scope, owner) {
		return ErrRevisionConflict
	}
	return nil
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
		var accounts []IMAccount
		if err := tx.NewSelect().Model(&accounts).Column("task_agents").Scan(ctx); err != nil {
			return err
		}
		for _, a := range accounts {
			if slices.Contains(a.TaskAgents, id) {
				return ErrReferenced
			}
		}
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
		row := new(T)
		if err := lockRow(ctx, tx, row, "id=?", id); err != nil {
			return err
		}
		if err := checkEdited(ctx, id, row); err != nil {
			return err
		}
		if err := checkRemoval(ctx, tx, resource, id); err != nil {
			return err
		}
		return deleteOwnedBy[T](ctx, tx, s.label, id, owner)
	})
}

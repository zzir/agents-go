// Package store is the persistence layer (bun ORM; SQLite or PostgreSQL) for
// sessions, configuration entities, tasks, traces and audit events.
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"
)

// AgentConfigStore persists agent configurations.
type AgentConfigStore struct {
	*CrudStore[AgentConfig]
	db bun.IDB
}

// NewAgentConfigStore returns an AgentConfigStore backed by db. Names are
// unique per scope (partial indexes, decisions §5.29); a duplicate is a UNIQUE error.
func NewAgentConfigStore(db bun.IDB) *AgentConfigStore {
	return &AgentConfigStore{CrudStore: NewCrudStore[AgentConfig](db, "agent config"), db: db}
}

// Database returns the connection used to revalidate outbound model routes.
func (s *AgentConfigStore) Database() bun.IDB { return s.db }

// Create writes the agent in the provider-guarded transaction: a provider
// deleted or re-scoped since validation is refused (ErrProviderRef / ErrProviderScope).
func (s *AgentConfigStore) Create(ctx context.Context, ac *AgentConfig) error {
	return writeReferencingProvider(ctx, s.db, ac.ProviderID, func(ctx context.Context, tx bun.Tx, pv *Provider) error {
		if err := refProviderScope(pv, ac.Scope, ac.OwnerID); err != nil {
			return err
		}
		if err := checkFallbackRefs(ctx, tx, ac.Resilience.FallbackModels, ac.Scope, ac.OwnerID); err != nil {
			return err
		}
		if err := checkManagement(ctx, tx, ac); err != nil {
			return err
		}
		if err := checkAgentLinks(ctx, tx, ac); err != nil {
			return err
		}
		_, err := tx.NewInsert().Model(ac).Exec(ctx)
		return err
	})
}

// Update overwrites the agent config under the same provider guard as
// Create. The stored row is read in the same transaction and handed to
// prepare (nil to skip). Returns an ErrNotFound-wrapping error when absent.
func (s *AgentConfigStore) Update(ctx context.Context, id string, m *AgentConfig, prepare func(prev *AgentConfig) error) error {
	err := writeReferencingProvider(ctx, s.db, m.ProviderID, func(ctx context.Context, tx bun.Tx, pv *Provider) error {
		return s.updateFrom(ctx, tx, id, m, func(prev *AgentConfig) error {
			if prepare != nil {
				if err := prepare(prev); err != nil {
					return err
				}
			}
			// prepare restored m's scope/owner from prev; check with the
			// values the row will actually hold.
			if err := refProviderScope(pv, m.Scope, m.OwnerID); err != nil {
				return err
			}
			if err := checkManagement(ctx, tx, m); err != nil {
				return err
			}
			if err := checkAgentLinks(ctx, tx, m); err != nil {
				return err
			}
			if prev.Behavior.Management != nil || m.Behavior.Management != nil {
				if err := bumpAuthority(ctx, tx, "agent", id); err != nil {
					return err
				}
			}
			if prev.Behavior.Vision && (!m.Behavior.Vision || prev.ProviderID != m.ProviderID || prev.Model != m.Model) {
				if err := revokeModelImages(ctx, tx, "agent_config_id", id); err != nil {
					return err
				}
			}
			if prev.Session.SessionTools && !m.Session.SessionTools {
				if err := cancelAgentOrders(ctx, tx, id); err != nil {
					return err
				}
			}
			if prev.SupportsIM() && !m.SupportsIM() {
				if err := revokeIM(ctx, tx, "agent_config_id", id); err != nil {
					return err
				}
			}
			return checkFallbackRefs(ctx, tx, m.Resilience.FallbackModels, m.Scope, m.OwnerID)
		})
	})
	if err != nil {
		return fmt.Errorf("updating agent config %s: %w", id, err)
	}
	return nil
}

// DeleteOwnedBy removes the agent, while it still belongs to expectOwner,
// with its memory and the triggers that fire it, in one transaction.
func (s *AgentConfigStore) DeleteOwnedBy(ctx context.Context, id, expectOwner string) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var current AgentConfig
		if err := lockRow(ctx, tx, &current, "id=?", id); err != nil {
			return err
		}
		if err := checkEdited(ctx, id, &current); err != nil {
			return err
		}
		if err := checkRemoval(ctx, tx, "agents", id); err != nil {
			return err
		}
		if err := deleteOwnedBy[AgentConfig](ctx, tx, s.label, id, expectOwner); err != nil {
			return err
		}
		if _, err := tx.NewDelete().Model((*Trigger)(nil)).Where("agent_config_id = ?", id).Exec(ctx); err != nil {
			return fmt.Errorf("deleting triggers of agent config %s: %w", id, err)
		}
		if err := revokeIM(ctx, tx, "agent_config_id", id); err != nil {
			return err
		}
		if err := cancelAgentOrders(ctx, tx, id); err != nil {
			return err
		}
		return deleteMemoriesOf(ctx, tx, MemoryScopeAgent, id)
	})
}

// TransferOwner rechecks references for the new owner under lock.
func (s *AgentConfigStore) TransferOwner(ctx context.Context, id, newOwner string) error {
	err := s.rewriteScopeOrOwner(ctx, id, "", func(ac *AgentConfig) (string, string) {
		return ac.Scope, newOwner
	}, func(ctx context.Context, tx bun.Tx) error {
		return requireUser(ctx, tx, newOwner)
	})
	if err != nil {
		return fmt.Errorf("transferring agent config %s: %w", id, err)
	}
	return nil
}

// SetScope checks the authorized owner and references for the target scope.
func (s *AgentConfigStore) SetScope(ctx context.Context, id, scope, expectOwner string) error {
	if expectOwner == "" {
		return ErrOwnershipChanged
	}
	err := s.rewriteScopeOrOwner(ctx, id, expectOwner, func(ac *AgentConfig) (string, string) {
		if ac.Scope == scope {
			return "", "" // caller's same-scope check, settled here too
		}
		return scope, ac.OwnerID
	}, nil)
	if err != nil {
		return fmt.Errorf("setting agent config %s scope: %w", id, err)
	}
	return nil
}

// rewriteScopeOrOwner locks the PROVIDER first and the agent second (the order
// every agent write uses), re-checks the reference rule, then writes what want
// returns.
func (s *AgentConfigStore) rewriteScopeOrOwner(ctx context.Context, id, expectOwner string, want func(*AgentConfig) (string, string), pre func(context.Context, bun.Tx) error) error {
	// Read unlocked only to know WHICH provider row to lock first; re-checked below.
	probe, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	return writeReferencingProvider(ctx, s.db, probe.ProviderID, func(ctx context.Context, tx bun.Tx, pv *Provider) error {
		if pre != nil {
			if err := pre(ctx, tx); err != nil {
				return err
			}
		}
		ac := new(AgentConfig)
		if err := lockRow(ctx, tx, ac, "id = ?", id); err != nil {
			return err
		}
		if err := checkEdited(ctx, id, ac); err != nil {
			return err
		}
		if ac.ProviderID != probe.ProviderID || expectOwner != "" && ac.OwnerID != expectOwner {
			// Re-pointed between the probe and the lock: the caller retries
			// (lock order).
			return ErrOwnershipChanged
		}
		if ac.Behavior.Management != nil {
			return ErrManagementAccess
		}
		if err := bumpAuthority(ctx, tx, "agent", id); err != nil {
			return err
		}
		scope, owner := want(ac)
		if scope == "" {
			return ErrSameScope
		}
		if err := refProviderScope(pv, scope, owner); err != nil {
			return err
		}
		if err := checkFallbackRefs(ctx, tx, ac.Resilience.FallbackModels, scope, owner); err != nil {
			return err
		}
		ac.Scope, ac.OwnerID = scope, owner
		if err := checkAgentLinks(ctx, tx, ac); err != nil {
			return err
		}
		if scope == ScopePrivate {
			if err := revokeIMExcept(ctx, tx, "agent_config_id", id, owner); err != nil {
				return err
			}
		}
		if err := cancelAgentOrders(ctx, tx, id); err != nil {
			return err
		}
		res, err := tx.NewUpdate().Model((*AgentConfig)(nil)).
			Set("edit_version=edit_version+1").Set("scope = ?", scope).
			Set("owner_id = ?", owner).
			Set("updated_at = ?", time.Now().UTC()).
			Where("id = ?", id).
			Exec(ctx)
		if err == nil {
			err = requireRows(res)
		}
		return err
	})
}

// checkFallbackRefs reads each fallback provider under the lock the primary
// takes: gone is ErrProviderRef, out of the row's reach is ErrProviderScope.
func checkFallbackRefs(ctx context.Context, tx bun.Tx, entries FallbackModels, holderScope, holderOwner string) error {
	for _, e := range entries {
		if e.ProviderID == "" {
			return ErrProviderRef
		}
		pv := new(Provider)
		if err := shareRow(ctx, tx, pv, "id = ?", e.ProviderID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return ErrProviderRef
			}
			return err
		}
		if err := refProviderScope(pv, holderScope, holderOwner); err != nil {
			return err
		}
	}
	return nil
}

// IsDecision identifies a native reviewer, which cannot run a conversation.
func (a AgentConfig) IsDecision() bool { return a.Behavior.Purpose == "decision" }

// Runnable excludes reviewer IDs from execution and task references.
func (s *AgentConfigStore) Runnable(ctx context.Context, id string) (*AgentConfig, error) {
	a, err := s.Get(ctx, id)
	if err == nil && a.Behavior.Purpose != "" {
		return nil, ErrNotFound
	}
	return a, err
}

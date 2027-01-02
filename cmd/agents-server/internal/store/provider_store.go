package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/uptrace/bun"
)

// AuthModeChatGPTLogin is the one provider auth mode beyond a plain API key
// (a column's vocabulary; the bridge aliases it).
const AuthModeChatGPTLogin = "chatgpt_login"

// ErrProviderRef marks a write refused because the provider it references is
// gone. Handlers map it to 400.
var ErrProviderRef = errors.New("provider_id names no provider")

// ErrProviderScope marks a write refused because the provider it references
// sits outside the holder's reach (decisions §5.29). Handlers map it to 400.
var ErrProviderScope = errors.New("provider_id names a provider outside the agent's scope")

// writeReferencingProvider runs write in ONE transaction that first reads (on
// PostgreSQL share-locks) the provider row the write references; write
// receives it, nil when providerID is empty.
func writeReferencingProvider(ctx context.Context, db bun.IDB, providerID string, write func(ctx context.Context, tx bun.Tx, pv *Provider) error) error {
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var pv *Provider
		if providerID != "" {
			pv = new(Provider)
			if err := shareRow(ctx, tx, pv, "id = ?", providerID); err != nil {
				if errors.Is(err, ErrNotFound) {
					return ErrProviderRef
				}
				return err
			}
		}
		return write(ctx, tx, pv)
	})
}

// refProviderScope is the in-transaction half of the reference rule
// (decisions §5.29): the holder must be able to SEE the provider it names.
func refProviderScope(pv *Provider, holderScope, holderOwner string) error {
	if pv != nil && !RefVisible(pv.Scope, pv.OwnerID, holderScope, holderOwner) {
		return ErrProviderScope
	}
	return nil
}

// ProviderStore persists provider endpoints and their credentials.
type ProviderStore struct {
	*CrudStore[Provider]
	db bun.IDB
}

// NewProviderStore returns a ProviderStore backed by db. Names are unique per
// scope (partial indexes, decisions §5.29); a duplicate is a UNIQUE error.
func NewProviderStore(db bun.IDB) *ProviderStore {
	return &ProviderStore{CrudStore: NewCrudStore[Provider](db, "provider").withSecrets(sealProvider, openProvider), db: db}
}

// Create inserts the provider, its credentials sealed.
func (s *ProviderStore) Create(ctx context.Context, p *Provider) error { return s.create(ctx, p) }

// SetScope moves the provider between global and private; expectOwner is the
// owner the caller authorized against.
func (s *ProviderStore) SetScope(ctx context.Context, id, scope, expectOwner string) error {
	if scope == ScopePrivate {
		n, err := s.DemoteToPrivate(ctx, id, expectOwner)
		if n > 0 && err == nil {
			return ErrReferenced
		}
		return err
	}
	return setScopeOf(ctx, s.CrudStore, id, scope, expectOwner)
}

// Update overwrites the provider in one transaction that first reads the
// stored row (locked) and hands it to prepare, nil to skip. A chatgpt_login
// provider keeps its chatgpt_token; any other mode clears it.
func (s *ProviderStore) Update(ctx context.Context, id string, p *Provider, prepare func(prev *Provider) error) error {
	p.ID = id
	var keep []string
	if p.AuthMode == AuthModeChatGPTLogin {
		keep = []string{"chatgpt_token"}
	} else {
		p.ChatGPTToken = ""
	}
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := s.updateFrom(ctx, tx, id, p, func(prev *Provider) error {
			if prepare != nil {
				if err := prepare(prev); err != nil {
					return err
				}
			}
			if prev.Scope == ScopeGlobal && (prev.Type != p.Type || prev.BaseURL != p.BaseURL || prev.AuthMode != p.AuthMode || prev.OwnerID != p.OwnerID || p.Scope != ScopeGlobal) {
				return revokeIMProvider(ctx, tx, id)
			}
			return nil
		}, keep...); err != nil {
			return err
		}
		return revokeModelImages(ctx, tx, "provider_id", id)
	})
	if err != nil {
		return fmt.Errorf("updating provider %s: %w", id, err)
	}
	return nil
}

// SaveChatGPTToken persists the serialized OAuth token, updating only that
// column; the token belongs to the ENDPOINT.
func (s *ProviderStore) SaveChatGPTToken(ctx context.Context, id, tokenJSON string) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var pv Provider
		if err := lockRow(ctx, tx, &pv, "id=?", id); err != nil {
			return err
		}
		if err := checkEdited(ctx, id, &pv); err != nil {
			return err
		}
		_, err := tx.NewUpdate().Model((*Provider)(nil)).Set("chatgpt_token=?", sealSecret(labelProviderChatGPTToken, tokenJSON)).Set("edit_version=edit_version+1").Where("id=?", id).Exec(ctx)
		return err
	})
}

// RefreshChatGPTToken rotates only credentials still attached to the same login.
func (s *ProviderStore) RefreshChatGPTToken(ctx context.Context, id string, version int64, token string) error {
	res, err := s.db.NewUpdate().Model((*Provider)(nil)).Set("chatgpt_token=?", sealSecret(labelProviderChatGPTToken, token)).Where("id=? AND edit_version=?", id, version).Exec(ctx)
	if err != nil {
		return err
	}
	if err := requireRows(res); err != nil {
		return ErrRevisionConflict
	}
	return nil
}

// ClearChatGPTToken removes the stored OAuth token.
func (s *ProviderStore) ClearChatGPTToken(ctx context.Context, id string) error {
	return s.SaveChatGPTToken(ctx, id, "")
}

// agentReferencesProvider matches an agent that names the provider as its
// primary or in a resilience.fallback_models entry (the group is JSON text).
const agentReferencesProvider = `(provider_id = ? OR resilience LIKE '%' || ? || '%')`

// DeleteIfUnreferenced deletes the provider only while nothing references it,
// under the row lock every referencing write shares. It returns how many
// references blocked the delete: 0 with a nil error means deleted; a missing
// provider is ErrNotFound.
func (s *ProviderStore) DeleteIfUnreferenced(ctx context.Context, id, expectOwner string) (refs int, err error) {
	err = s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		pv := new(Provider)
		if err := lockRow(ctx, tx, pv, "id = ?", id); err != nil {
			return err
		}
		if err := checkEdited(ctx, id, pv); err != nil {
			return err
		}
		if pv.OwnerID != expectOwner { // the pair the caller was authorized against
			return ErrOwnershipChanged
		}
		n, err := countRows(ctx, tx.NewSelect().Model((*AgentConfig)(nil)).Where(agentReferencesProvider, id, id))
		if err != nil || n > 0 {
			refs = n
			return err
		}
		if pv.Scope == ScopeGlobal {
			if err := revokeIMProvider(ctx, tx, id); err != nil {
				return err
			}
		}
		_, err = tx.NewDelete().Model((*Provider)(nil)).Where("id = ?", id).Exec(ctx)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("deleting provider %s: %w", id, err)
	}
	return refs, nil
}

// NormalizeProvider trims the fields whose spelling is noise and fills the
// defaults; the type and auth mode are the handler's to validate (the registry
// lives in bridge).
func NormalizeProvider(p *Provider) error {
	p.Name = strings.TrimSpace(p.Name)
	p.Type = strings.TrimSpace(p.Type)
	p.AuthMode = strings.TrimSpace(p.AuthMode)
	p.APIKey = strings.TrimSpace(p.APIKey)
	// A trailing slash must not make an identical endpoint compare unequal (a
	// masked key's restore).
	p.BaseURL = strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if p.Name == "" {
		return fmt.Errorf("name is required")
	}
	return nil
}

// DemoteToPrivate flips the provider back to private unless agents would be
// stranded, returning their count (non-zero = not flipped) — decisions §5.29.
func (s *ProviderStore) DemoteToPrivate(ctx context.Context, id, expectOwner string) (int, error) {
	var refs int
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		pv := new(Provider)
		if err := lockRow(ctx, tx, pv, "id = ?", id); err != nil {
			return err
		}
		if err := checkEdited(ctx, id, pv); err != nil {
			return err
		}
		if pv.OwnerID != expectOwner {
			return ErrOwnershipChanged
		}
		if pv.Scope != ScopeGlobal {
			return ErrSameScope // a second racing demote must not flip twice
		}
		n, err := countStrandedRefs(ctx, tx, id, pv.OwnerID)
		if err != nil {
			return err
		}
		if n > 0 {
			refs = n
			return nil
		}
		if err := revokeIMProvider(ctx, tx, id); err != nil {
			return err
		}
		res, err := tx.NewUpdate().Model((*Provider)(nil)).
			Set("scope = ?", ScopePrivate).
			Set("edit_version=edit_version+1").Set("updated_at = ?", time.Now().UTC()).
			Where("id = ?", id).
			Exec(ctx)
		if err == nil {
			err = requireRows(res)
		}
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("demoting provider %s: %w", id, err)
	}
	return refs, nil
}

// countStrandedRefs counts the agents that would lose this provider were it
// private to owner (RefVisible as a query).
func countStrandedRefs(ctx context.Context, tx bun.Tx, providerID, owner string) (int, error) {
	return countRows(ctx, tx.NewSelect().Model((*AgentConfig)(nil)).
		Where(agentReferencesProvider, providerID, providerID).
		Where("(scope = ? OR owner_id != ?)", ScopeGlobal, owner))
}

// TransferOwner hands the provider, credential included, to newOwner; a
// non-zero stranded count means nothing moved (decisions §5.29).
func (s *ProviderStore) TransferOwner(ctx context.Context, id, newOwner string) (int, error) {
	var refs int
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := requireUser(ctx, tx, newOwner); err != nil {
			return err
		}
		pv := new(Provider)
		if err := lockRow(ctx, tx, pv, "id = ?", id); err != nil {
			return err
		}
		if err := checkEdited(ctx, id, pv); err != nil {
			return err
		}
		if pv.Scope == ScopePrivate {
			n, err := countStrandedRefs(ctx, tx, id, newOwner)
			if err != nil {
				return err
			}
			if n > 0 {
				refs = n
				return nil
			}
		}
		if pv.OwnerID != newOwner {
			if err := revokeIMProvider(ctx, tx, id); err != nil {
				return err
			}
		}
		res, err := tx.NewUpdate().Model((*Provider)(nil)).
			Set("owner_id = ?", newOwner).
			Set("edit_version=edit_version+1").Set("updated_at = ?", time.Now().UTC()).
			Where("id = ?", id).
			Exec(ctx)
		if err == nil {
			err = requireRows(res)
		}
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("transferring provider %s: %w", id, err)
	}
	return refs, nil
}

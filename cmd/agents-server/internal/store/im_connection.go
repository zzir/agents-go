package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/uptrace/bun"
)

// The connection keeps its applied revision even when the source is removed.
// The installed alias is independent of the definition's display name.
type imConnectionSnapshot struct {
	bun.BaseModel     `bun:"table:im_connection_snapshots"`
	AccountID         string `bun:"account_id,pk,type:uuid"`
	DefinitionID      string `bun:"definition_id,type:uuid"`
	DefinitionVersion int
	DefinitionName    string
	ResponseMode      string
}

func (a *IMAccount) sameDefinition(b *IMAccount) bool {
	return a.DefinitionID == b.DefinitionID && a.DefinitionVersion == b.DefinitionVersion &&
		a.DefinitionName == b.DefinitionName && a.AgentConfigID == b.AgentConfigID &&
		a.Description == b.Description && a.ResponseMode == b.ResponseMode
}

func lockConnection(ctx context.Context, tx bun.Tx, id, owner string, version int) (*IMAccount, error) {
	var a IMAccount
	if err := lockRow(ctx, tx, &a, "id=?", id); err != nil {
		return nil, err
	}
	if a.OwnerID != owner {
		return nil, ErrNotFound
	}
	if a.Version != version {
		return nil, errIMRevision
	}
	if !a.ValidAccess() {
		return nil, ErrIMAccess
	}
	var snap imConnectionSnapshot
	err := tx.NewSelect().Model(&snap).Where("account_id=?", id).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: create a connection from a definition", ErrIMAccess)
	}
	if err != nil {
		return nil, err
	}
	a.DefinitionID, a.DefinitionName = snap.DefinitionID, snap.DefinitionName
	a.DefinitionVersion, a.ResponseMode = snap.DefinitionVersion, snap.ResponseMode
	return &a, nil
}

func pinDefinition(ctx context.Context, tx bun.Tx, a *IMAccount, d *IMDefinition) error {
	a.DefinitionID, a.DefinitionVersion, a.DefinitionName = d.ID, d.Version, d.Name
	a.Description, a.ResponseMode, a.AgentConfigID = d.Description, d.ResponseMode, d.AgentConfigID
	if a.AgentConfigID == "" {
		return fmt.Errorf("%w: assign an agent to the definition first", ErrIMAccess)
	}
	if err := validateIMBehavior(a.Name, a.Description, a.ResponseMode); err != nil {
		return err
	}
	if err := a.checkReferences(ctx, tx); err != nil {
		return err
	}
	return a.checkTaskTargets(ctx, tx)
}

func (a *IMAccount) snapshot() *imConnectionSnapshot {
	return &imConnectionSnapshot{AccountID: a.ID, DefinitionID: a.DefinitionID, DefinitionName: a.DefinitionName,
		DefinitionVersion: a.DefinitionVersion, ResponseMode: a.ResponseMode}
}

// CreateConnection starts disabled. Only the definition's public behavior
// can cross the boundary between the author and the installation owner.
func (s *IMStore) CreateConnection(ctx context.Context, owner, name, definition string, revision int) (*IMAccount, error) {
	if !IsID(definition) || revision < 1 {
		return nil, ErrIMAccess
	}
	now := time.Now().UTC()
	a := &IMAccount{ID: NewID(), OwnerID: owner, Name: strings.TrimSpace(name), Access: "listed",
		Version: 1, Concurrency: 4, CreatedAt: now, UpdatedAt: now}
	err := writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		d, err := lockIMDefinition(ctx, tx, definition, revision, owner)
		if err != nil {
			return err
		}
		if err := pinDefinition(ctx, tx, a, d); err != nil {
			return err
		}
		if _, err := tx.NewInsert().Model(a).Exec(ctx); err != nil {
			return err
		}
		_, err = tx.NewInsert().Model(a.snapshot()).Exec(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return a, nil
}

// ApplyDefinition checks both revisions and writes only the reviewed fields.
// Credentials are never opened or replaced when applying a revision.
func (s *IMStore) ApplyDefinition(ctx context.Context, owner, id string, version, revision int) error {
	current, err := s.GetAccount(ctx, id)
	if err != nil {
		return err
	}
	if current.OwnerID != owner {
		return ErrNotFound
	}
	if version != current.Version {
		return errIMRevision
	}
	if revision <= current.DefinitionVersion {
		return ErrIMConflict
	}
	if !IsID(current.DefinitionID) {
		return ErrIMAccess
	}
	return writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		d, err := lockIMDefinition(ctx, tx, current.DefinitionID, revision, owner)
		if err != nil {
			return err
		}
		prev, err := lockConnection(ctx, tx, id, owner, version)
		if err != nil {
			return err
		}
		if !prev.sameDefinition(current) {
			return errIMRevision
		}
		if err := pinDefinition(ctx, tx, current, d); err != nil {
			return err
		}
		if prev.AgentConfigID != current.AgentConfigID {
			if prev.Enabled {
				return fmt.Errorf("%w: disable this connection before changing its agent", ErrIMAccess)
			}
			if _, err := tx.NewDelete().Model((*imImageBinding)(nil)).Where("account_id=?", id).Exec(ctx); err != nil {
				return err
			}
		}
		if _, err := tx.NewUpdate().Model(current).
			Set("description = ?", current.Description).Set("agent_config_id = ?", current.AgentConfigID).
			Set("version = version + 1").Set("verified = FALSE").Set("updated_at = ?", time.Now().UTC()).WherePK().Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.NewUpdate().Model(current.snapshot()).WherePK().Exec(ctx); err != nil {
			return err
		}
		if err := fenceIMVersion(ctx, tx, id); err != nil {
			return err
		}
		return archiveRestrictedPlaces(ctx, tx, prev, current)
	})
}

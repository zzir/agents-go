package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/cmd/agents-server/internal/imlimits"
)

// IMDefinition describes reusable bot behavior. Connections keep a copy of a
// reviewed revision and have their own Slack installation and access policy.
type IMDefinition struct {
	bun.BaseModel `bun:"table:im_definitions,alias:imd"`

	ID           string `bun:"id,pk,type:uuid" json:"id"`
	OwnerID      string `bun:"owner_id,type:uuid,notnull" json:"owner_id"`
	Scope        string `bun:"scope,notnull" json:"scope" enums:"private,global"`
	Version      int    `bun:"version,notnull" json:"-"`
	Revision     string `bun:"-" json:"revision"`
	Name         string `bun:"name,notnull" json:"name" minLength:"1" maxLength:"35"`
	Description  string `bun:"description,notnull" json:"description" maxLength:"300"`
	ResponseMode string `bun:"response_mode,notnull" json:"response_mode" enums:"passive,active"`
	// An empty ID means that the definition needs a new agent before it can be used.
	AgentConfigID string    `bun:"agent_config_id,type:uuid,nullzero" json:"agent_config_id"`
	CreatedAt     time.Time `bun:"created_at,notnull" json:"created_at"`
	UpdatedAt     time.Time `bun:"updated_at,notnull" json:"updated_at"`
}

// AfterScanRow keeps a read consistent with the original UTC response.
func (d *IMDefinition) AfterScanRow(context.Context) error {
	d.Revision = Revision{d.ID, int64(d.Version)}.String()
	d.CreatedAt, d.UpdatedAt = d.CreatedAt.UTC(), d.UpdatedAt.UTC()
	return nil
}

// Definitions supplies the same scoped reads as workflow definitions.
func (s *IMStore) Definitions() *CrudStore[IMDefinition] {
	return NewCrudStore[IMDefinition](s.db, "IM definition")
}

func validateIMBehavior(name, description, mode string) error {
	if mode != "passive" && mode != "active" {
		return fmt.Errorf("%w: select passive or active response mode for a channel connection", ErrIMAccess)
	}
	if name == "" || utf8.RuneCountInString(name) > imlimits.MaxNameChars {
		return fmt.Errorf("%w: app name must be 1–%d characters", ErrIMAccess, imlimits.MaxNameChars)
	}
	if utf8.RuneCountInString(description) > imlimits.MaxDescriptionChars {
		return fmt.Errorf("%w: limit the public description to %d characters", ErrIMAccess, imlimits.MaxDescriptionChars)
	}
	if mode == "active" && description == "" {
		return fmt.Errorf("%w: describe the agent's responsibilities before enabling active replies", ErrIMAccess)
	}
	return nil
}

func (d *IMDefinition) checkAgent(ctx context.Context, tx bun.Tx) error {
	var agent AgentConfig
	unavailable := fmt.Errorf("%w: choose a visible agent with memory tools enabled", ErrIMAccess)
	if !IsID(d.AgentConfigID) {
		return unavailable
	}
	if err := shareRow(ctx, tx, &agent, "id=?", d.AgentConfigID); err != nil {
		if errors.Is(err, ErrNotFound) {
			return unavailable
		}
		return err
	}
	if !allowsIMAgent(d.OwnerID, &agent) {
		return unavailable
	}
	if d.Scope == ScopeGlobal && agent.Scope != ScopeGlobal {
		return fmt.Errorf("%w: a global IM definition requires a global agent", ErrIMAccess)
	}
	return nil
}

// CreateDefinition always starts a private revision in the author's namespace.
func (s *IMStore) CreateDefinition(ctx context.Context, d *IMDefinition) error {
	if !IsID(d.OwnerID) {
		return ErrIMAccess
	}
	d.ID, d.Scope, d.Version = NewID(), ScopePrivate, 1
	d.Revision = Revision{d.ID, int64(d.Version)}.String()
	return s.writeDefinition(ctx, d, true)
}

// UpdateDefinition preserves ownership and scope at the reviewed revision.
func (s *IMStore) UpdateDefinition(ctx context.Context, d *IMDefinition) error {
	return s.writeDefinition(ctx, d, false)
}

func (s *IMStore) writeDefinition(ctx context.Context, d *IMDefinition, create bool) error {
	d.Name = strings.TrimSpace(d.Name)
	d.Description = strings.TrimSpace(d.Description)
	if d.ResponseMode == "" {
		d.ResponseMode = "passive"
	}
	if err := validateIMBehavior(d.Name, d.Description, d.ResponseMode); err != nil {
		return err
	}
	return writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		if err := d.checkAgent(ctx, tx); err != nil {
			return err
		}
		d.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)
		if create {
			d.CreatedAt = d.UpdatedAt
			_, err := tx.NewInsert().Model(d).Exec(ctx)
			return err
		}
		q := tx.NewUpdate().Model(d).Set("name=?", d.Name).Set("description=?", d.Description).
			Set("response_mode=?", d.ResponseMode).Set("agent_config_id=?", d.AgentConfigID).Set("updated_at=?", d.UpdatedAt)
		return d.advance(ctx, q)
	})
}

// SetDefinitionScope changes only the definition. Existing snapshots stay private.
func (s *IMStore) SetDefinitionScope(ctx context.Context, d *IMDefinition, scope string) error {
	if scope != ScopePrivate && scope != ScopeGlobal {
		return ErrIMAccess
	}
	if d.Scope == scope {
		return ErrSameScope
	}
	next := *d
	next.Scope = scope
	err := writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		if err := next.checkAgent(ctx, tx); err != nil {
			return err
		}
		d.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)
		q := tx.NewUpdate().Model(d).Set("scope=?", scope).Set("updated_at=?", d.UpdatedAt).
			Where("agent_config_id=?", d.AgentConfigID)
		return d.advance(ctx, q)
	})
	if err == nil {
		d.Scope = scope
	}
	return err
}

// The version also fences scope or agent changes since the handler authorized this row.
func (d *IMDefinition) advance(ctx context.Context, q *bun.UpdateQuery) error {
	res, err := q.Set("version=version+1").Where("id=? AND version=? AND owner_id=? AND scope=?", d.ID, d.Version, d.OwnerID, d.Scope).Exec(ctx)
	if err != nil {
		return err
	}
	if err := requireRows(res); err != nil {
		return errIMRevision
	}
	d.Version++
	d.Revision = Revision{d.ID, int64(d.Version)}.String()
	return nil
}

// DeleteDefinition removes the source only if it is still the reviewed revision.
func (s *IMStore) DeleteDefinition(ctx context.Context, d *IMDefinition) error {
	return writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		res, err := tx.NewDelete().Model(d).Where("id=? AND version=? AND owner_id=? AND scope=?", d.ID, d.Version, d.OwnerID, d.Scope).Exec(ctx)
		if err != nil {
			return err
		}
		if err := requireRows(res); err != nil {
			return errIMRevision
		}
		return nil
	})
}

// Agent writes may retire the reference, so lock the agent before the definition.
// Admin inspection never grants permission to run another author's private definition.
func lockIMDefinition(ctx context.Context, tx bun.Tx, id string, version int, owner string) (*IMDefinition, error) {
	d, err := getByID[IMDefinition](ctx, tx, "IM definition", id)
	if err != nil {
		return nil, err
	}
	if !Visible(d.Scope, d.OwnerID, owner, false) {
		return nil, ErrNotFound
	}
	if d.Version != version {
		return nil, errIMRevision
	}
	if err := d.checkAgent(ctx, tx); err != nil {
		return nil, err
	}
	var current IMDefinition
	if err := shareRow(ctx, tx, &current, "id=?", id); err != nil {
		return nil, err
	}
	if !Visible(current.Scope, current.OwnerID, owner, false) {
		return nil, ErrNotFound
	}
	if current.Version != version {
		return nil, errIMRevision
	}
	return &current, nil
}

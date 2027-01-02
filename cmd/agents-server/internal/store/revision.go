package store

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/uptrace/bun"
)

// Revision identifies a reviewed incarnation. Format it as one string so a
// JavaScript client never rounds the database counter.
type Revision struct {
	ID      string
	Counter int64
}

func (r Revision) String() string {
	if r.ID == "" || r.Counter < 1 {
		return ""
	}
	return r.ID + "." + strconv.FormatInt(r.Counter, 10)
}

// ErrInvalidRevision rejects absent, duplicate or noncanonical input.
var ErrInvalidRevision = errors.New("expected one canonical revision")

// ParseRevision validates all values of one Expected-Revision header.
func ParseRevision(values []string) (Revision, error) {
	if len(values) != 1 {
		return Revision{}, ErrInvalidRevision
	}
	id, version, ok := strings.Cut(values[0], ".")
	n, err := strconv.ParseInt(version, 10, 64)
	r := Revision{id, n}
	if !ok || err != nil || n < 1 || !IsID(id) || id == "00000000-0000-0000-0000-000000000000" || r.String() != values[0] {
		return Revision{}, ErrInvalidRevision
	}
	return r, nil
}

type reviewKey struct{}

// Review travels with the transaction, including nested store calls. It
// grants no access. The target's owner and scope are checked separately.
type Review struct {
	Target Revision
	Set    string
}

// WithReview binds the caller’s precondition to an operation.
func WithReview(ctx context.Context, r Review) context.Context {
	return context.WithValue(ctx, reviewKey{}, r)
}

// Check rejects stale targets and changed cascade membership.
func (r Review) Check(id string, counter int64, set string) error {
	if r.Target.ID != id || r.Target.Counter != counter || r.Set != "" && r.Set != set {
		return ErrRevisionConflict
	}
	return nil
}

func checkReview(ctx context.Context, id string, counter int64, set string) error {
	if r, ok := ctx.Value(reviewKey{}).(Review); ok {
		return r.Check(id, counter, set)
	}
	return nil
}

// EditState is embedded by UUID-keyed configuration rows. The counter is
// persisted and the public string is derived from the same SELECT.
type EditState struct {
	EditVersion int64  `bun:"edit_version,notnull,default:1" json:"-"`
	Revision    string `bun:"-" json:"revision"`
}

type editable interface{ edit() *EditState }

func (m *EditState) edit() *EditState { return m }

func (m *EditState) stamp(q bun.Query, id string) {
	if _, ok := q.(*bun.InsertQuery); ok {
		m.EditVersion = 1
	}
	m.Revision = Revision{id, m.EditVersion}.String()
}

func checkEdited(ctx context.Context, id string, model any) error {
	if row, ok := model.(editable); ok {
		set := ""
		if a, ok := model.(*AgentConfig); ok {
			set = a.SetRevision
		}
		return checkReview(ctx, id, row.edit().EditVersion, set)
	}
	return nil
}

func changeScoped[T any](ctx context.Context, s *CrudStore[T], id string, write func(*CrudStore[T]) error) error {
	row := new(T)
	if _, ok := any(row).(editable); !ok {
		return write(s)
	}
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockRow(ctx, tx, row, "id=?", id); err != nil {
			return err
		}
		if err := checkEdited(ctx, id, row); err != nil {
			return err
		}
		if _, err := tx.NewUpdate().Model((*T)(nil)).Set("edit_version=edit_version+1").Where("id=?", id).Exec(ctx); err != nil {
			return err
		}
		copyStore := *s
		copyStore.db = tx
		return write(&copyStore)
	})
}

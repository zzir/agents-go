package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/uptrace/bun"
)

// SessionSummary is a display-only snapshot. It never changes model history.
type SessionSummary struct {
	bun.BaseModel `bun:"table:session_summaries,alias:ss"`
	SessionID     string    `bun:"session_id,pk,type:uuid" json:"-"`
	OwnerID       string    `bun:"owner_id,notnull,type:uuid" json:"-"`
	Gen           string    `bun:"gen,notnull" json:"-"`
	Leaf          string    `bun:"leaf,notnull" json:"-"`
	Text          string    `bun:"body,notnull" json:"text"`
	UpdatedAt     time.Time `bun:"updated_at,notnull" json:"updated_at"`
	Stale         bool      `bun:"-" json:"stale"`
}

// ErrSessionChanged indicates a stale session snapshot.
var ErrSessionChanged = errors.New("session changed, refresh and try again")

// Summary returns the last summary visible on the active branch.
func (s *SessionStore) Summary(ctx context.Context, sess *Session) (*SessionSummary, error) {
	var row SessionSummary
	err := s.db.NewSelect().Model(&row).Where("session_id=? AND gen=? AND owner_id=?", sess.ID, sess.Gen, sess.OwnerID).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	es := NewEntryStoreFor(s.db, sess.Ref())
	leaf, err := es.Leaf(ctx)
	if err != nil {
		return nil, err
	}
	if leaf != row.Leaf {
		var rows []entryRow
		if err := es.scoped(s.db.NewSelect().Model(&rows).Column("entry_id", "parent_id")).Scan(ctx); err != nil {
			return nil, err
		}
		if !onPath(rows, leaf)[row.Leaf] {
			return nil, nil
		}
		row.Stale = true
	}
	return &row, nil
}

// SaveSummary writes a summary while the selected conversation is unchanged.
func (s *SessionStore) SaveSummary(ctx context.Context, sess *Session, leaf, text string) (*SessionSummary, error) {
	row := &SessionSummary{SessionID: sess.ID, Gen: sess.Gen, OwnerID: sess.OwnerID, Leaf: leaf, Text: text, UpdatedAt: time.Now().UTC()}
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockSnapshot(ctx, tx, sess, leaf); err != nil {
			return err
		}
		_, err := tx.NewInsert().Model(row).On("CONFLICT (session_id) DO UPDATE").
			Set("gen=EXCLUDED.gen, owner_id=EXCLUDED.owner_id, leaf=EXCLUDED.leaf, body=EXCLUDED.body, updated_at=EXCLUDED.updated_at").Exec(ctx)
		return err
	})
	return row, err
}

func lockSnapshot(ctx context.Context, tx bun.Tx, sess *Session, leaf string) error {
	var current Session
	if err := lockRow(ctx, tx, &current, "id = ?", sess.ID); err != nil {
		return err
	}
	if current.Gen != sess.Gen || current.OwnerID != sess.OwnerID || current.AgentConfigID != sess.AgentConfigID || current.Hidden || current.IsIM() {
		return ErrSessionChanged
	}
	es := &EntryStore{ref: sess.Ref()}
	at, err := es.appendPointIn(ctx, tx)
	if err != nil {
		return err
	}
	if at.Leaf != leaf {
		return ErrSessionChanged
	}
	return nil
}

package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/agents/memory"
)

// SessionNotesKey is the only file the manual curator may propose changing.
const SessionNotesKey = "notes.md"

// SessionNoteProposal stores exactly what the owner can accept. Neither the
// model nor the confirmation request selects a scope, operation or path.
type SessionNoteProposal struct {
	bun.BaseModel `bun:"table:session_note_proposals,alias:snp"`
	ID            string           `bun:"id,notnull,type:uuid" json:"id"`
	SessionID     string           `bun:"session_id,pk,type:uuid" json:"-"`
	Gen           string           `bun:"gen,notnull" json:"-"`
	OwnerID       string           `bun:"owner_id,notnull,type:uuid" json:"-"`
	Leaf          string           `bun:"leaf,notnull" json:"-"`
	AgentID       string           `bun:"agent_id,notnull" json:"-"`
	ExpiresAt     time.Time        `bun:"expires_at,notnull" json:"expires_at"`
	Preview       MemoryPreview    `bun:"preview,type:text" json:"preview"`
	Expected      []memory.Version `bun:"expected,type:text" json:"-"`
}

// NoteProposal hides stale previews after a branch change or transfer.
func (s *MemoryStore) NoteProposal(ctx context.Context, sess *Session) (*SessionNoteProposal, error) {
	var row SessionNoteProposal
	err := s.db.NewSelect().Model(&row).Where("session_id=? AND gen=? AND owner_id=? AND agent_id=? AND expires_at>?", sess.ID, sess.Gen, sess.OwnerID, sess.AgentConfigID, time.Now().UTC()).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	leaf, err := NewEntryStoreFor(s.db, sess.Ref()).Leaf(ctx)
	if err != nil || leaf != row.Leaf {
		return nil, err
	}
	return &row, nil
}

// ProposeNotes freezes the diff against the exact input file version.
func (s *MemoryStore) ProposeNotes(ctx context.Context, sess *Session, leaf, version, text string) (*SessionNoteProposal, error) {
	row := &SessionNoteProposal{ID: NewID(), SessionID: sess.ID, Gen: sess.Gen, OwnerID: sess.OwnerID, AgentID: sess.AgentConfigID, Leaf: leaf, ExpiresAt: time.Now().UTC().Add(30 * time.Minute)}
	change := memory.Change{Op: "write", Key: SessionNotesKey, Text: text}
	if err := s.PreviewChange(ctx, SessionMemoryScope(sess.Ref()), &change, &row.Preview); err != nil {
		return nil, err
	}
	var expected []memory.Version
	if version != "" {
		expected = []memory.Version{{Key: SessionNotesKey, Version: version}}
	}
	if !slices.Equal(change.Expected, expected) {
		return nil, memory.ErrConflict
	}
	row.Expected = change.Expected
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockSnapshot(ctx, tx, sess, leaf); err != nil {
			return err
		}
		if _, err := tx.NewDelete().Model((*SessionNoteProposal)(nil)).Where("session_id=?", sess.ID).Exec(ctx); err != nil {
			return err
		}
		_, err := tx.NewInsert().Model(row).Exec(ctx)
		return err
	})
	return row, err
}

// DecideNotes consumes one proposal atomically with its version-checked write.
func (s *MemoryStore) DecideNotes(ctx context.Context, sess *Session, id string, accept bool) error {
	p, err := s.NoteProposal(ctx, sess)
	if err != nil {
		return err
	}
	if p == nil || p.ID != id {
		return ErrSessionChanged
	}
	claim := func(ctx context.Context, tx bun.Tx) error {
		if err := lockSnapshot(ctx, tx, sess, p.Leaf); err != nil {
			return err
		}
		result, err := tx.NewDelete().Model((*SessionNoteProposal)(nil)).Where("session_id=? AND id=? AND expires_at>?", sess.ID, p.ID, time.Now().UTC()).Exec(ctx)
		if err != nil {
			return err
		}
		if err := requireRows(result); err != nil {
			return ErrSessionChanged
		}
		return nil
	}
	if !accept {
		return s.db.RunInTx(ctx, nil, claim)
	}
	if p.Expected == nil {
		return memory.ErrConflict
	}
	m := &Memory{ScopeKind: MemoryScopeSession, ScopeID: sess.ID, Gen: sess.Gen, OwnerID: sess.OwnerID, WrittenBy: MemoryWrittenByModel}
	return s.applyAs(ctx, m, false, memory.Change{Op: "write", Key: SessionNotesKey, Text: p.Preview.After, Expected: p.Expected}, claim)
}

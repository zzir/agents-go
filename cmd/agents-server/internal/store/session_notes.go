package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/agents/memory"
)

// The curator has one fixed destination per scope.
const (
	SessionNotesKey  = "notes.md"
	PersonalNotesKey = "MEMORY.md"
)

// NoteTarget resolves a user selection without accepting a path or owner ID.
func NoteTarget(sess *Session, scope string) (MemoryScope, string, error) {
	switch scope {
	case MemoryScopeSession:
		return SessionMemoryScope(sess.Ref()), SessionNotesKey, nil
	case MemoryScopeUser:
		return MemoryScope{Kind: scope, ID: sess.OwnerID}, PersonalNotesKey, nil
	}
	return MemoryScope{}, "", ErrMemoryScope
}

// AllowsPersonalNotes follows the entry agent's ordinary memory tool grant.
func (a *AgentConfig) AllowsPersonalNotes(owner string) bool {
	return owner != "" && a.Behavior.Purpose == "" && Visible(a.Scope, a.OwnerID, owner, false) &&
		a.Memory.UserWrite && (a.Memory.Tools || (a.Compaction.Enabled && a.Compaction.ResetMode()))
}

func checkNoteGrant(ctx context.Context, tx bun.Tx, sess *Session, scope string) error {
	if scope == MemoryScopeUser {
		var a AgentConfig
		if err := shareRow(ctx, tx, &a, "id = ?", sess.AgentConfigID); err != nil {
			return err
		}
		if !a.AllowsPersonalNotes(sess.OwnerID) {
			return ErrMemoryForbidden
		}
	}
	return nil
}

type noteProgress struct {
	bun.BaseModel `bun:"table:session_note_progress"`
	SessionID     string `bun:"session_id,pk,type:uuid"`
	Scope         string `bun:"scope,pk"`
	OwnerID       string `bun:"owner_id,notnull,type:uuid"`
	Gen           string `bun:"gen,notnull"`
	AgentID       string `bun:"agent_id,notnull"`
	Through       string `bun:"through,notnull"`
}

// NoteCursor identifies the last reviewed message, independent of edits to the file.
func (s *MemoryStore) NoteCursor(ctx context.Context, sess *Session, scope string) (string, error) {
	return noteCursor(ctx, s.db, sess, scope)
}

func noteCursor(ctx context.Context, db bun.IDB, sess *Session, scope string) (string, error) {
	var p noteProgress
	err := db.NewSelect().Model(&p).Where("session_id=? AND scope=? AND gen=? AND owner_id=? AND agent_id=?", sess.ID, scope, sess.Gen, sess.OwnerID, sess.AgentConfigID).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return p.Through, err
}

func advanceNotes(ctx context.Context, tx bun.Tx, sess *Session, scope, through string) error {
	p := noteProgress{SessionID: sess.ID, Scope: scope, Gen: sess.Gen, OwnerID: sess.OwnerID, AgentID: sess.AgentConfigID, Through: through}
	_, err := tx.NewInsert().Model(&p).On("CONFLICT (session_id, scope) DO UPDATE").
		Set("gen=EXCLUDED.gen, owner_id=EXCLUDED.owner_id, agent_id=EXCLUDED.agent_id, through=EXCLUDED.through").Exec(ctx)
	return err
}

// NotePreview keeps batch coverage with the exact diff the owner reviews.
type NotePreview struct {
	MemoryPreview
	Through  string `json:"through,omitempty"`
	More     bool   `json:"more,omitempty"`
	Replaces bool   `json:"replaces,omitempty"`
}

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
	Preview       NotePreview      `bun:"preview,type:text" json:"preview"`
	Stale         bool             `bun:"-" json:"stale,omitempty"`
	Expected      []memory.Version `bun:"expected,type:text" json:"-"`
}

// NoteProposal hides stale previews after a branch change or transfer.
func (s *MemoryStore) NoteProposal(ctx context.Context, sess *Session) (*SessionNoteProposal, error) {
	leaf, err := NewEntryStoreFor(s.db, sess.Ref()).Leaf(ctx)
	if err != nil {
		return nil, err
	}
	return currentNoteProposal(ctx, s.db, sess, leaf)
}

func currentNoteProposal(ctx context.Context, db bun.IDB, sess *Session, leaf string) (*SessionNoteProposal, error) {
	var row SessionNoteProposal
	err := db.NewSelect().Model(&row).
		Where("session_id=? AND gen=? AND owner_id=?", sess.ID, sess.Gen, sess.OwnerID).
		Where("agent_id=? AND leaf=? AND expires_at>?", sess.AgentConfigID, leaf, time.Now().UTC()).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// CheckNoteVersion detects changes from another session before displaying a preview.
func (s *MemoryStore) CheckNoteVersion(ctx context.Context, sess *Session, p *SessionNoteProposal) error {
	sc, key, err := NoteTarget(sess, p.Scope())
	if err != nil {
		return err
	}
	version, err := noteFileVersion(ctx, s.db, sc, key)
	if err != nil {
		return err
	}
	p.Stale = !matchesNoteVersion(p.Expected, key, version)
	return nil
}

func noteFileVersion(ctx context.Context, db bun.IDB, sc MemoryScope, key string) (string, error) {
	var file Memory
	err := scopedMemories(db.NewSelect().Model(&file).Column("id", "edit_version"), sc).Where("mem.key=?", key).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return file.Version(), nil
}

func matchesNoteVersion(expected []memory.Version, key, version string) bool {
	if version == "" {
		return len(expected) == 0
	}
	return len(expected) == 1 && expected[0] == (memory.Version{Key: key, Version: version})
}

// Scope recognizes only previews made for the two fixed files.
func (p *SessionNoteProposal) Scope() string {
	switch p.Preview.Path {
	case MemoryScopeSession + "/" + SessionNotesKey:
		return MemoryScopeSession
	case MemoryScopeUser + "/" + PersonalNotesKey:
		return MemoryScopeUser
	}
	return ""
}

// NoteBatch pins the inputs observed before the model call.
type NoteBatch struct {
	Scope, Leaf, Cursor, Through, Version, PreviousID string
	More, Replaces                                    bool
}

// ProposeNotes freezes a diff or advances the cursor on a successful no-change.
func (s *MemoryStore) ProposeNotes(ctx context.Context, sess *Session, batch NoteBatch, text string) (*SessionNoteProposal, error) {
	sc, key, err := NoteTarget(sess, batch.Scope)
	if err != nil {
		return nil, err
	}
	var row *SessionNoteProposal
	if text != "" {
		row = &SessionNoteProposal{ID: NewID(), SessionID: sess.ID, Gen: sess.Gen, OwnerID: sess.OwnerID, AgentID: sess.AgentConfigID, Leaf: batch.Leaf, ExpiresAt: time.Now().UTC().Add(30 * time.Minute)}
		row.Preview = NotePreview{Through: batch.Through, More: batch.More, Replaces: batch.Replaces}
		change := memory.Change{Op: "write", Key: key, Text: text}
		if err := s.PreviewChange(ctx, sc, &change, &row.Preview.MemoryPreview); err != nil {
			return nil, err
		}
		if !matchesNoteVersion(change.Expected, key, batch.Version) {
			return nil, memory.ErrConflict
		}
		row.Expected = change.Expected
	}
	err = s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockSnapshot(ctx, tx, sess, batch.Leaf); err != nil {
			return err
		}
		if err := checkNoteGrant(ctx, tx, sess, batch.Scope); err != nil {
			return err
		}
		cursor, err := noteCursor(ctx, tx, sess, batch.Scope)
		if err != nil {
			return err
		}
		if cursor != batch.Cursor {
			return ErrSessionChanged
		}
		prior, err := currentNoteProposal(ctx, tx, sess, batch.Leaf)
		if err != nil {
			return err
		}
		if prior == nil && batch.PreviousID != "" || prior != nil && (prior.ID != batch.PreviousID || prior.Scope() != batch.Scope) {
			return ErrSessionChanged
		}
		if _, err := tx.NewDelete().Model((*SessionNoteProposal)(nil)).Where("session_id=?", sess.ID).Exec(ctx); err != nil {
			return err
		}
		version, err := noteFileVersion(ctx, tx, sc, key)
		if err != nil {
			return err
		}
		if version != batch.Version {
			return memory.ErrConflict
		}
		if row == nil {
			return advanceNotes(ctx, tx, sess, batch.Scope, batch.Through)
		}
		_, err = tx.NewInsert().Model(row).Exec(ctx)
		return err
	})
	return row, err
}

// DecideNotes consumes one proposal atomically with its version-checked write.
func (s *MemoryStore) DecideNotes(ctx context.Context, sess *Session, id, scope string, accept bool) error {
	p, err := s.NoteProposal(ctx, sess)
	if err != nil {
		return err
	}
	if p == nil || p.ID != id || (accept && p.Scope() != scope) {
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
		if !accept {
			return nil
		}
		if err := checkNoteGrant(ctx, tx, sess, scope); err != nil {
			return err
		}
		return advanceNotes(ctx, tx, sess, scope, p.Preview.Through)
	}
	if !accept {
		return s.db.RunInTx(ctx, nil, claim)
	}
	if p.Expected == nil {
		return memory.ErrConflict
	}
	sc, key, err := NoteTarget(sess, scope)
	if err != nil {
		return err
	}
	m := &Memory{ScopeKind: sc.Kind, ScopeID: sc.ID, Gen: sc.Gen, OwnerID: sess.OwnerID, WrittenBy: MemoryWrittenByModel}
	return s.applyAs(ctx, m, false, memory.Change{Op: "write", Key: key, Text: p.Preview.After, Expected: p.Expected}, claim)
}

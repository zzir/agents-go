// Package sessions provides SQL-backed session.Storage implementations (SQLite
// and PostgreSQL) on uptrace/bun. Each row stores a complete entry as JSON
// in one column so new entry kinds can introduce fields without schema changes.
package sessions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"github.com/uptrace/bun/driver/sqliteshim"

	"github.com/zzir/agents-go/agents/session"
)

// entry is the row model: EntryID, ParentID and Kind are lifted out of the
// JSON for indexed lookups; everything else stays in the blob (open set).
type entry struct {
	bun.BaseModel `bun:"table:agent_entries,alias:e"`

	ID        int64  `bun:"id,pk,autoincrement"`
	SessionID string `bun:"session_id,notnull"`
	// Gen is the session generation these entries belong to (session.Ref);
	// empty is the direct scope, a scope like any other, not a wildcard.
	Gen string `bun:"gen,notnull"`
	// Seq is the entry's cursor position (session.PrepareAppend), session-local
	// so it survives an export between stores.
	Seq      int64  `bun:"seq,notnull"`
	EntryID  string `bun:"entry_id,notnull"`
	ParentID string `bun:"parent_id"`
	Kind     string `bun:"kind,notnull"`
	Entry    string `bun:"entry,notnull"` // JSON of session.Entry
}

// A cleared session has no tail row to carry its last sequence (spec §2.5e2).
type sequenceFloor struct {
	bun.BaseModel `bun:"table:agent_session_floors"`

	SessionID string `bun:"session_id,pk"`
	Gen       string `bun:"gen,pk"`
	LastSeq   int64  `bun:"last_seq,notnull"`
}

// sessionRow records a session's existence and metadata, so a repo can list
// sessions with no entries yet and "hidden" is a session property.
type sessionRow struct {
	bun.BaseModel `bun:"table:agent_sessions,alias:s"`

	ID string `bun:"id,pk"`
	// Gen names which generation of this id owns the session's entries.
	Gen       string    `bun:"gen,notnull"`
	Title     string    `bun:"title"`
	Hidden    bool      `bun:"hidden"`
	CreatedAt time.Time `bun:"created_at,notnull"`
	UpdatedAt time.Time `bun:"updated_at,notnull"`
}

// Session is a bun-backed session.Storage scoped to one session ID. Multiple
// Sessions may share a *bun.DB with different IDs.
type Session struct {
	db  *bun.DB
	ref session.Ref
}

// New wraps a *bun.DB (OpenSQLite, OpenPostgres, or the caller's own) as a
// Session for the given session ID. The caller owns the db's lifecycle; on
// SQLite the pool is capped at one connection (spec §2.5e2). Call CreateSchema
// once before first use.
func New(db *bun.DB, sessionID string) *Session {
	capSQLitePool(db)
	return &Session{db: db, ref: session.Direct(sessionID)}
}

// capSQLitePool caps a SQLite pool at one connection so a transaction owns it
// (spec §2.5e2): a second writer's SQLITE_BUSY is indistinguishable from a lost CAS.
func capSQLitePool(db *bun.DB) {
	if db.Dialect().Name() == dialect.SQLite {
		db.SetMaxOpenConns(1)
	}
}

// forRef is New for a repo-created session, addressed by one generation of an
// id. Every query goes through scoped, so no path can reach another one's rows.
func forRef(db *bun.DB, ref session.Ref) *Session {
	return &Session{db: db, ref: ref}
}

// scoped narrows a query to this session's (id, gen); reads and writes both go
// through it.
func (s *Session) scoped(q *bun.SelectQuery) *bun.SelectQuery {
	return q.Where("session_id = ?", s.ref.ID).Where("gen = ?", s.ref.Gen)
}

// OpenSQLite opens a SQLite database at dsn (e.g. "file:agents.db?cache=shared",
// or "file::memory:?cache=shared") on the pure-Go modernc driver — no CGO —
// with its pool capped at one connection (spec §2.5e2). The caller closes it.
// It does not create the schema; call CreateSchema.
func OpenSQLite(dsn string) (*bun.DB, error) {
	sqldb, err := sql.Open(sqliteshim.ShimName, dsn)
	if err != nil {
		return nil, err
	}
	db := bun.NewDB(sqldb, sqlitedialect.New())
	capSQLitePool(db)
	// One connection, so the per-connection pragma reaches the one every query
	// uses; both are best-effort.
	for _, pragma := range []string{
		"PRAGMA journal_mode = WAL",
		"PRAGMA busy_timeout = 5000",
	} {
		_, _ = sqldb.Exec(pragma)
	}
	return db, nil
}

// OpenPostgres wraps an existing PostgreSQL *sql.DB as a *bun.DB. The caller
// owns the underlying connection pool.
func OpenPostgres(sqldb *sql.DB) *bun.DB {
	return bun.NewDB(sqldb, pgdialect.New())
}

// CreateSchema creates the tables and indexes if absent; safe to call repeatedly.
// The entry indexes are UNIQUE: a sequence number or entry id handed out twice
// is a failed write (spec §2.5e2). No migrations ship (decisions §5.59).
func CreateSchema(ctx context.Context, db *bun.DB) error {
	// The task table comes with it (and CreateTaskSchema creates the session
	// table), so either entry point leaves a consistent schema.
	if err := CreateTaskSchema(ctx, db); err != nil {
		return err
	}
	for _, model := range []any{(*entry)(nil), (*sequenceFloor)(nil)} {
		if _, err := db.NewCreateTable().Model(model).IfNotExists().Exec(ctx); err != nil {
			return err
		}
	}
	if _, err := db.NewCreateIndex().
		Model((*entry)(nil)).
		Index("idx_agent_entries_session").
		Unique().
		Column("session_id", "gen", "seq").
		IfNotExists().
		Exec(ctx); err != nil {
		return err
	}
	// Point lookups by entry id (Entry).
	if _, err := db.NewCreateIndex().
		Model((*entry)(nil)).
		Index("idx_agent_entries_entry_id").
		Unique().
		Column("session_id", "gen", "entry_id").
		IfNotExists().
		Exec(ctx); err != nil {
		return err
	}
	// Repo.List: newest first among the visible sessions, without a scan.
	_, err := db.NewCreateIndex().
		Model((*sessionRow)(nil)).
		Index("idx_agent_sessions_listing").
		Column("hidden").
		ColumnExpr("updated_at DESC").
		IfNotExists().
		Exec(ctx)
	return err
}

// Entries implements session.Storage, paginating by cursor.
func (s *Session) Entries(ctx context.Context, cur session.Cursor) ([]session.Entry, error) {
	var rows []entry
	q := s.scoped(s.db.NewSelect().Model(&rows))
	if cur.AfterSeq > 0 {
		q = q.Where("seq > ?", cur.AfterSeq)
	}
	// A negative limit means "the most recent N": read in reverse and flip below,
	// far cheaper than reading the whole session to slice its tail.
	limit := int64(cur.Limit)
	if limit < 0 {
		q = q.Order("seq DESC").Limit(-limit)
	} else {
		q = q.Order("seq ASC")
		if limit > 0 {
			q = q.Limit(limit)
		}
	}
	if err := q.Scan(ctx); err != nil {
		return nil, err
	}
	if limit < 0 {
		slices.Reverse(rows) // most-recent-first -> oldest-first
	}
	out := make([]session.Entry, 0, len(rows))
	for _, r := range rows {
		e, err := decodeEntry(r)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

// beginWrite serializes changes to (id, gen). SQLite uses a one-connection pool.
func (s *Session) beginWrite(ctx context.Context, tx bun.Tx) error {
	if s.db.Dialect().Name() == dialect.PG {
		if _, err := tx.ExecContext(ctx,
			"SELECT pg_advisory_xact_lock(hashtext(?), hashtext(?))", s.ref.ID, s.ref.Gen); err != nil {
			return fmt.Errorf("locking session for write: %w", err)
		}
	}

	// Touch the session before entries or floors, in the same order as Repo.Delete.
	// A missing repo session rolls back the write (spec §2.5e2).
	res, err := tx.NewUpdate().Model((*sessionRow)(nil)).
		Set("updated_at = ?", time.Now().UTC()).
		Where("id = ?", s.ref.ID).Where("gen = ?", s.ref.Gen).
		Exec(ctx)
	if err != nil {
		return err
	}
	if s.ref.Gen == "" {
		return nil
	}
	if n, aerr := res.RowsAffected(); aerr == nil && n == 0 {
		return fmt.Errorf("session %s: %w", s.ref.ID, session.ErrNotFound)
	}
	return nil
}

// Append implements session.Storage. The append point is read inside the
// same transaction as the insert.
func (s *Session) Append(ctx context.Context, entries ...session.Entry) error {
	if len(entries) == 0 {
		return nil
	}
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := s.beginWrite(ctx, tx); err != nil {
			return err
		}
		at, err := s.takeAppendPoint(ctx, tx)
		if err != nil {
			return err
		}
		rows, err := s.encodeEntries(entries, at)
		if err != nil {
			return err
		}
		_, err = tx.NewInsert().Model(&rows).Exec(ctx)
		return err
	})
}

// Clear removes all entries. It keeps the last sequence number for this
// session generation so existing cursors still see the next append.
func (s *Session) Clear(ctx context.Context) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := s.beginWrite(ctx, tx); err != nil {
			return err
		}
		// A repeated clear selects no row and leaves the previous floor intact.
		if _, err := tx.ExecContext(ctx, `INSERT INTO agent_session_floors (session_id, gen, last_seq)
			SELECT session_id, gen, seq FROM agent_entries
			WHERE session_id = ? AND gen = ? ORDER BY seq DESC LIMIT 1`, s.ref.ID, s.ref.Gen); err != nil {
			return err
		}
		_, err := tx.NewDelete().Model((*entry)(nil)).
			Where("session_id = ?", s.ref.ID).Where("gen = ?", s.ref.Gen).Exec(ctx)
		return err
	})
}

// encodeEntries prepares entries for insertion, filling in the store-owned
// fields; a caller-supplied id is kept.
func (s *Session) encodeEntries(entries []session.Entry, at session.AppendPoint) ([]entry, error) {
	prepared := session.PrepareAppend(entries, at)
	rows := make([]entry, 0, len(prepared))
	for _, e := range prepared {
		data, err := json.Marshal(e)
		if err != nil {
			return nil, fmt.Errorf("encoding session entry: %w", err)
		}
		rows = append(rows, entry{
			SessionID: s.ref.ID,
			Gen:       s.ref.Gen,
			Seq:       e.Seq,
			EntryID:   e.ID,
			ParentID:  e.ParentID,
			Kind:      string(e.Kind),
			Entry:     string(data),
		})
	}
	return rows, nil
}

// The next entry takes over the floor in this transaction. A failed append
// restores it, and a cleared session starts a new root.
func (s *Session) takeAppendPoint(ctx context.Context, tx bun.Tx) (session.AppendPoint, error) {
	var row entry
	err := s.scoped(tx.NewSelect().Model(&row)).
		Order("seq DESC").Limit(1).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		var at session.AppendPoint
		err := tx.NewDelete().Model((*sequenceFloor)(nil)).
			Where("session_id = ?", s.ref.ID).Where("gen = ?", s.ref.Gen).
			Returning("last_seq").Scan(ctx, &at.LastSeq)
		if errors.Is(err, sql.ErrNoRows) {
			return session.AppendPoint{}, nil
		}
		return at, err
	}
	if err != nil {
		return session.AppendPoint{}, err
	}
	e, derr := decodeEntry(row)
	if derr != nil {
		return session.AppendPoint{}, derr
	}
	return session.AppendPoint{
		Leaf:    session.LeafOf([]session.Entry{e}),
		LastSeq: row.Seq,
	}, nil
}

func decodeEntry(r entry) (session.Entry, error) {
	var e session.Entry
	if err := json.Unmarshal([]byte(r.Entry), &e); err != nil {
		return session.Entry{}, fmt.Errorf("decoding session entry %d: %w", r.ID, err)
	}
	return e, nil
}

var _ session.Storage = (*Session)(nil)

// Metadata implements session.Storage. It counts rather than loading, and
// merges in the session row when one exists (a session created through a repo).
func (s *Session) Metadata(ctx context.Context) (session.Metadata, error) {
	n, err := s.scoped(s.db.NewSelect().Model((*entry)(nil))).Count(ctx)
	if err != nil {
		return session.Metadata{}, err
	}
	if n > math.MaxInt {
		return session.Metadata{}, fmt.Errorf("entry count %d overflows int", n)
	}
	md := session.Metadata{ID: s.ref.ID, EntryCount: int(n)}

	var row sessionRow
	err = s.db.NewSelect().Model(&row).
		Where("id = ?", s.ref.ID).Where("gen = ?", s.ref.Gen).Limit(1).Scan(ctx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// A session used directly, without a repo: entries are all there is.
		return md, nil
	case err != nil:
		return md, err
	}
	md.Title, md.Hidden = row.Title, row.Hidden
	md.CreatedAt, md.UpdatedAt = row.CreatedAt, row.UpdatedAt
	return md, nil
}

// Entry implements session.Storage with an indexed lookup rather than a
// scan of the session.
func (s *Session) Entry(ctx context.Context, id string) (*session.Entry, error) {
	var row entry
	err := s.scoped(s.db.NewSelect().Model(&row)).
		Where("entry_id = ?", id).
		Limit(1).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	e, derr := decodeEntry(row)
	if derr != nil {
		return nil, derr
	}
	return &e, nil
}

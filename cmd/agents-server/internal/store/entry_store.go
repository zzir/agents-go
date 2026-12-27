package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/compaction"
	"github.com/zzir/agents-go/agents/session"
)

// storedEntry keeps the workbench's provider id outside the SDK item. Older
// entries carry only source_model on the row.
type storedEntry struct {
	session.Entry
	SourceProviderID string `json:"source_provider_id,omitempty"`
}

// entryRow is one session entry: the whole entry as JSON, with only the
// columns the queries need lifted out.
type entryRow struct {
	bun.BaseModel `bun:"table:entries,alias:e"`

	ID        string `bun:"id,pk,type:uuid"     json:"id"`
	SessionID string `bun:"session_id,notnull,type:uuid" json:"session_id"`
	// Gen is the session generation these entries belong to; see
	// session.Ref. Empty is the direct scope, not a wildcard.
	Gen string `bun:"gen,notnull" json:"-"`
	// Seq is the entry's session-local cursor position, allocated by
	// session.PrepareAppend — not the row id.
	Seq      int64  `bun:"seq,notnull" json:"-"`
	EntryID  string `bun:"entry_id,notnull"    json:"entry_id"`
	ParentID string `bun:"parent_id"           json:"parent_id,omitempty"`
	Kind     string `bun:"kind,notnull"        json:"kind"`
	RunID    string `bun:"run_id,nullzero,type:uuid" json:"run_id,omitempty"`
	// Entry is the JSON of an session.Entry.
	Entry string `bun:"entry,type:text,notnull" json:"-"`
	// SourceModel records which model produced the entry (replay adapts across models).
	SourceModel string `bun:"source_model" json:"-"`
	// Usage (RequestUsage as JSON) and EstTokens (compaction.EstimateTokens' size) are
	// lifted out: a session is sized without reading bodies.
	Usage     string `bun:"usage,nullzero" json:"-"`
	EstTokens int    `bun:"est_tokens"     json:"-"`
	// Compacted marks a row some pass folded: the model's read skips its body
	// unless the active branch still reads it. It decides no fold itself.
	Compacted bool      `bun:"compacted"          json:"compacted,omitempty"`
	CreatedAt time.Time `bun:"created_at,notnull" json:"created_at"`
}

// BeforeAppendModel mints the id on insert; bun invokes it on insert and update.
func (r *entryRow) BeforeAppendModel(_ context.Context, q bun.Query) error {
	if _, ok := q.(*bun.InsertQuery); ok && r.ID == "" {
		r.ID = NewTimeID() // append-heavy table: time-ordered ids (see NewTimeID)
	}
	return nil
}

// appendPointRow is where one session stands: the branch tip and the highest
// sequence number it holds, written by every path that moves either — invariant 59.
type appendPointRow struct {
	bun.BaseModel `bun:"table:append_points,alias:ap"`

	SessionID string `bun:"session_id,pk,type:uuid"`
	// Gen is the generation this point belongs to; part of the key (see
	// EntryStore.scoped).
	Gen string `bun:"gen,pk"`
	// LeafEntryID is the tip the next append links to; empty starts a root.
	LeafEntryID string `bun:"leaf_entry_id,notnull"`
	// LastSeq is the highest sequence number the session HOLDS (a removal
	// lowers it; SeqFor takes the clock over this floor).
	LastSeq int64 `bun:"last_seq,notnull"`
}

// EntryStore persists ONE session's entries, display and provenance included,
// and serves them to the SDK as a session.Storage — invariant 106.
type EntryStore struct {
	db    *bun.DB
	ref   session.Ref
	runID string
	// The run's replay target (invariant 88). A model name can occur on several providers.
	model, providerID string
}

// NewEntryStoreFor returns storage addressed by ref; the generation is never
// resolved a second time.
func NewEntryStoreFor(db *bun.DB, ref session.Ref) *EntryStore {
	return &EntryStore{db: db, ref: ref}
}

// scoped narrows a query to this session; every read and write of entry rows
// goes through it, so the generation is part of the address.
func (s *EntryStore) scoped(q *bun.SelectQuery) *bun.SelectQuery {
	return q.Where("session_id = ?", s.ref.ID).Where("gen = ?", s.ref.Gen)
}

// SessionIsPlanning reports whether the session should START its next run in
// the planning phase: one read of Session.Planning, addressed by (id, generation).
func (s *EntryStore) SessionIsPlanning(ctx context.Context) (bool, error) {
	var planning bool
	err := s.db.NewSelect().Model((*Session)(nil)).Column("planning").
		Where("id = ?", s.ref.ID).Where("gen = ?", s.ref.Gen).Scan(ctx, &planning)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil // a session that no longer exists plans for nobody
		}
		return false, fmt.Errorf("reading plan phase for session %s: %w", s.ref.ID, err)
	}
	return planning, nil
}

// SetSessionPlanning writes the session's plan phase; last write wins (see
// armPlanUnlock). A replacement generation under the same id is not this session.
func (s *EntryStore) SetSessionPlanning(ctx context.Context, planning bool) error {
	_, err := s.db.NewUpdate().Model((*Session)(nil)).
		Set("planning = ?", planning).
		Set("updated_at = ?", time.Now().UTC()).
		Where("id = ?", s.ref.ID).Where("gen = ?", s.ref.Gen).Exec(ctx)
	if err != nil {
		return fmt.Errorf("writing plan phase for session %s: %w", s.ref.ID, err)
	}
	return nil
}

// RunHasItems reports whether the run persisted any replayable item entry.
func (s *EntryStore) RunHasItems(ctx context.Context, runID string) (bool, error) {
	exists, err := s.scoped(s.db.NewSelect().Model((*entryRow)(nil))).
		Where("run_id = ?", runID).
		Where("kind = ?", string(session.EntryKindItem)).
		Exists(ctx)
	if err != nil {
		return false, fmt.Errorf("checking run %s for persisted items: %w", runID, err)
	}
	return exists, nil
}

// RunEndsWithUserInputs reports whether the run's newest item entries are user
// messages carrying texts, in order — what a write that closed on them leaves.
func (s *EntryStore) RunEndsWithUserInputs(ctx context.Context, runID string, texts []string) (bool, error) {
	var rows []entryRow
	err := s.scoped(s.db.NewSelect().Model(&rows)).
		Column("entry").
		Where("run_id = ?", runID).
		Where("kind = ?", string(session.EntryKindItem)).
		OrderExpr("seq DESC").
		Limit(int64(len(texts))).
		Scan(ctx)
	if err != nil {
		return false, fmt.Errorf("reading run %s's last entries: %w", runID, err)
	}
	if len(rows) != len(texts) {
		return false, nil
	}
	for i, want := range texts {
		var e session.Entry
		if err := json.Unmarshal([]byte(rows[len(rows)-1-i].Entry), &e); err != nil {
			return false, fmt.Errorf("decoding run %s's last entries: %w", runID, err)
		}
		if e.Source.Type != agents.SourceUser || itemTextJSON(e.Item) != want {
			return false, nil
		}
	}
	return true, nil
}

// RefFor resolves the generation currently answering to a session id. Only
// "no such session" is absence; a failure to look is an error (spec §2.5e2).
func RefFor(ctx context.Context, db bun.IDB, sessionID string) (session.Ref, error) {
	var row Session
	err := db.NewSelect().Model(&row).Column("gen").
		Where("id = ?", sessionID).Limit(1).Scan(ctx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return session.Ref{}, fmt.Errorf("session %s: %w", sessionID, ErrNotFound)
	case err != nil:
		return session.Ref{}, fmt.Errorf("resolving session %s: %w", sessionID, err)
	}
	return session.Ref{ID: sessionID, Gen: row.Gen}, nil
}

// SetRunID stamps subsequent writes with the run that produced them.
func (s *EntryStore) SetRunID(runID string) { s.runID = runID }

// SetModel records the model this run targets; another model's history is
// adapted on load.
func (s *EntryStore) SetModel(model string) { s.model = model }

// SetProviderID distinguishes providers that serve the same model name.
func (s *EntryStore) SetProviderID(id string) { s.providerID = id }

// Append implements session.Storage. The append point is read and written
// under the session row's lock (lockSessionIn) — spec §2.5e2.
func (s *EntryStore) Append(ctx context.Context, entries ...session.Entry) error {
	if len(entries) == 0 {
		return nil
	}
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		return s.appendTo(ctx, tx, entries...)
	})
}

// appendTo is Append against a specific handle (compaction's one transaction).
func (s *EntryStore) appendTo(ctx context.Context, db bun.IDB, entries ...session.Entry) error {
	if len(entries) == 0 {
		return nil
	}
	if err := s.lockSessionIn(ctx, db); err != nil {
		return err
	}
	at, err := s.appendPointIn(ctx, db)
	if err != nil {
		return err
	}
	prepared := session.PrepareAppend(entries, at)

	rows := make([]entryRow, 0, len(prepared))
	for i := range prepared {
		entry := storedEntry{Entry: prepared[i]}
		if entry.Kind == session.EntryKindItem {
			entry.SourceProviderID = s.providerID
		}
		raw, err := json.Marshal(entry)
		if err != nil {
			return fmt.Errorf("encoding entry %q: %w", prepared[i].ID, err)
		}
		usage, size, err := liftedFields(prepared[i])
		if err != nil {
			return fmt.Errorf("entry %q: %w", prepared[i].ID, err)
		}
		rows = append(rows, entryRow{
			SessionID:   s.ref.ID,
			Gen:         s.ref.Gen,
			Seq:         prepared[i].Seq,
			SourceModel: s.model,
			EntryID:     prepared[i].ID,
			ParentID:    prepared[i].ParentID,
			Kind:        string(prepared[i].Kind),
			RunID:       s.runID,
			Entry:       string(raw),
			Usage:       usage,
			EstTokens:   size,
			CreatedAt:   prepared[i].CreatedAt,
		})
	}
	if _, err := db.NewInsert().Model(&rows).Exec(ctx); err != nil {
		return fmt.Errorf("appending %d entries: %w", len(rows), err)
	}
	if err := writeAppendPoint(ctx, db, s.ref, appendPointAfter(at, prepared)); err != nil {
		return err
	}
	return s.touchSessionIn(ctx, db)
}

// liftedFields are what an entry carries in columns beside its body: its usage
// as JSON (empty when it carries none) and compaction.EstimateTokens' size for it.
func liftedFields(e session.Entry) (usageJSON string, estTokens int, err error) {
	if e.Usage != nil {
		raw, err := json.Marshal(e.Usage)
		if err != nil {
			return "", 0, fmt.Errorf("encoding usage: %w", err)
		}
		usageJSON = string(raw)
	}
	return usageJSON, compaction.EstimateTokens(e), nil
}

// appendPointAfter reports where the session stands once prepared is written (a
// leaf moves the tip to its target, anything else becomes the tip), seeded with
// the previous point.
func appendPointAfter(at session.AppendPoint, prepared []session.Entry) session.AppendPoint {
	for _, e := range prepared {
		at.LastSeq = max(at.LastSeq, e.Seq)
		if e.Kind == session.EntryKindLeaf {
			if p, err := e.LeafPayload(); err == nil {
				at.Leaf = p.TargetID
			}
			continue
		}
		at.Leaf = e.ID
	}
	return at
}

// lockSessionIn takes the session row's lock FIRST, the order every
// append-point write and deleteSessionRows share (PostgreSQL only); a gone row
// fails the write (spec §2.5e2).
func (s *EntryStore) lockSessionIn(ctx context.Context, db bun.IDB) error {
	if s.ref.Gen == "" || db.Dialect().Name() != dialect.PG {
		return nil
	}
	err := db.NewSelect().Model((*Session)(nil)).Column("id").
		Where("id = ?", s.ref.ID).Where("gen = ?", s.ref.Gen).
		For("UPDATE").Scan(ctx, new(string))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("session %s: %w", s.ref.ID, session.ErrNotFound)
	case err != nil:
		return fmt.Errorf("locking session %s: %w", s.ref.ID, err)
	}
	return nil
}

// touchSessionIn records that the session changed (a listing sorts by that),
// on the same handle as the change. No session row is nothing to record.
func (s *EntryStore) touchSessionIn(ctx context.Context, db bun.IDB) error {
	// Gen is part of the match: a handle held across a delete-and-recreate
	// touches nothing.
	res, err := db.NewUpdate().Model((*Session)(nil)).
		Set("updated_at = ?", time.Now().UTC()).
		Where("id = ?", s.ref.ID).Where("gen = ?", s.ref.Gen).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("recording session change: %w", err)
	}
	if s.ref.Gen == "" {
		// A store used outside the repo has no session row to touch.
		return nil
	}
	// For a repo session the touch doubles as the existence check: zero rows
	// fails the write (spec §2.5e2).
	if n, aerr := res.RowsAffected(); aerr == nil && n == 0 {
		return fmt.Errorf("session %s: %w", s.ref.ID, session.ErrNotFound)
	}
	return nil
}

// appendPointIn reads where the session stands: one indexed row, else the fold.
func (s *EntryStore) appendPointIn(ctx context.Context, db bun.IDB) (session.AppendPoint, error) {
	row := new(appendPointRow)
	err := s.scoped(db.NewSelect().Model(row)).Scan(ctx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return s.foldAppendPointIn(ctx, db)
	case err != nil:
		return session.AppendPoint{}, fmt.Errorf("reading the append point: %w", err)
	}
	return session.AppendPoint{Leaf: row.LeafEntryID, LastSeq: row.LastSeq}, nil
}

// foldAppendPointIn computes the append point the long way, from the rows —
// the definition the stored point must agree with (invariant 59).
func (s *EntryStore) foldAppendPointIn(ctx context.Context, db bun.IDB) (session.AppendPoint, error) {
	// Cross-model adaptation OFF, folded rows included: the tip may well be a
	// folded row.
	bare := *s
	bare.model = ""
	entries, err := bare.loadIn(ctx, db, true, false)
	if err != nil {
		return session.AppendPoint{}, err
	}
	at := session.AppendPoint{Leaf: session.LeafOf(entries)}
	// A MAX over every row, compacted ones included: a folded entry still
	// consumed its position.
	if err := s.scoped(db.NewSelect().Model((*entryRow)(nil))).
		ColumnExpr("COALESCE(MAX(seq), 0)").
		Scan(ctx, &at.LastSeq); err != nil {
		return session.AppendPoint{}, fmt.Errorf("reading the last sequence number: %w", err)
	}
	return at, nil
}

// refreshAppendPointIn refolds the session and stores where it now stands, on
// the handle that moved it.
func (s *EntryStore) refreshAppendPointIn(ctx context.Context, db bun.IDB) error {
	at, err := s.foldAppendPointIn(ctx, db)
	if err != nil {
		return err
	}
	return writeAppendPoint(ctx, db, s.ref, at)
}

// writeAppendPoint records where a session stands, on the handle that carried
// the change.
func writeAppendPoint(ctx context.Context, db bun.IDB, ref session.Ref, at session.AppendPoint) error {
	row := &appendPointRow{
		SessionID:   ref.ID,
		Gen:         ref.Gen,
		LeafEntryID: at.Leaf,
		LastSeq:     at.LastSeq,
	}
	if _, err := db.NewInsert().Model(row).
		On("CONFLICT (session_id, gen) DO UPDATE").
		Set("leaf_entry_id = EXCLUDED.leaf_entry_id").
		Set("last_seq = EXCLUDED.last_seq").
		Exec(ctx); err != nil {
		return fmt.Errorf("recording the append point: %w", err)
	}
	return nil
}

// load reads the session's entries in append order; the RUN's view leaves out
// what the active branch folded, the UI's includes it — invariant 108.
func (s *EntryStore) load(ctx context.Context, includeCompacted bool) ([]session.Entry, error) {
	return s.loadIn(ctx, s.db, includeCompacted, false)
}

func (s *EntryStore) loadIn(ctx context.Context, db bun.IDB, includeCompacted, strict bool) ([]session.Entry, error) {
	var rows []entryRow
	q := s.scoped(db.NewSelect().Model(&rows)).
		OrderExpr("seq ASC")
	if !includeCompacted {
		// A compacted row comes back without its body, a checkpoint excepted:
		// its payload is what names a fold.
		q = q.ColumnExpr("id, entry_id, parent_id, kind, compacted, CASE WHEN compacted AND kind <> ? THEN '' ELSE entry END AS entry, source_model",
			string(session.EntryKindCompaction))
	}
	if err := q.Scan(ctx); err != nil {
		return nil, fmt.Errorf("loading entries: %w", err)
	}
	var dropped map[string]bool
	if !includeCompacted {
		var err error
		if dropped, err = s.dropFoldedIn(ctx, db, rows); err != nil {
			return nil, err
		}
	}
	// Parents precede children. Map each skipped id straight to its nearest
	// visible ancestor, including when a leaf move targets it.
	skipped := map[string]string{}
	resolve := func(id string) string {
		if target, ok := skipped[id]; ok {
			return target
		}
		return id
	}

	out := make([]session.Entry, 0, len(rows))
	for i := range rows {
		if dropped[rows[i].EntryID] {
			// Out of the model's view, its parent link closed over it.
			skipped[rows[i].EntryID] = resolve(rows[i].ParentID)
			continue
		}
		var stored storedEntry
		if err := json.Unmarshal([]byte(rows[i].Entry), &stored); err != nil {
			if strict {
				// A REMOVAL cannot be decided on a view with a hole in it.
				return nil, fmt.Errorf("entry %q cannot be decoded: %w", rows[i].EntryID, err)
			}
			// One unreadable row must not make the whole session unloadable.
			skipped[rows[i].EntryID] = resolve(rows[i].ParentID)
			continue
		}
		e := stored.Entry
		foreignProvider := s.providerID != "" && stored.SourceProviderID != "" && stored.SourceProviderID != s.providerID
		foreignModel := rows[i].SourceModel != "" && rows[i].SourceModel != s.model
		if e.Kind == session.EntryKindItem && s.model != "" && (foreignModel || foreignProvider) {
			adapted := adaptForeignItemJSON(e.Item)
			if adapted == nil {
				skipped[e.ID] = resolve(e.ParentID)
				continue
			}
			e.Item = adapted
		}
		e.ParentID = resolve(e.ParentID)
		remapLeafTarget(&e, skipped)
		out = append(out, e)
	}
	return out, nil
}

// A branch move names its target in the payload rather than ParentID.
func remapLeafTarget(e *session.Entry, remap map[string]string) {
	if e.Kind != session.EntryKindLeaf {
		return
	}
	if p, err := e.LeafPayload(); err == nil {
		if target, ok := remap[p.TargetID]; ok {
			leaf, _ := session.NewLeafEntry(target)
			e.Payload = leaf.Payload
		}
	}
}

// dropFoldedIn names the rows the model's view leaves out, and reads back the
// body of a compacted row the active branch still reads — invariant 108.
func (s *EntryStore) dropFoldedIn(ctx context.Context, db bun.IDB, rows []entryRow) (map[string]bool, error) {
	// The tip of the rows in hand, not the stored one: one read, one tree.
	on := onPath(rows, tipOfRows(rows))
	var checkpoints []session.Entry
	for i := range rows {
		if rows[i].Kind != string(session.EntryKindCompaction) || !on[rows[i].EntryID] {
			continue
		}
		var e session.Entry
		if json.Unmarshal([]byte(rows[i].Entry), &e) == nil {
			checkpoints = append(checkpoints, e)
		}
	}
	dropped := session.FoldedEntryIDs(checkpoints)
	if dropped == nil {
		dropped = map[string]bool{}
	}
	var unread []string
	for i := range rows {
		if !rows[i].Compacted || dropped[rows[i].EntryID] {
			continue
		}
		if !on[rows[i].EntryID] {
			dropped[rows[i].EntryID] = true
		} else if rows[i].Entry == "" {
			unread = append(unread, rows[i].ID)
		}
	}
	if len(unread) == 0 {
		return dropped, nil
	}
	var bodies []entryRow
	if err := s.scoped(db.NewSelect().Model(&bodies)).
		Column("id", "entry").
		Where("id IN (?)", bun.List(unread)).Scan(ctx); err != nil {
		return nil, fmt.Errorf("loading the entries the branch reads again: %w", err)
	}
	body := make(map[string]string, len(bodies))
	for i := range bodies {
		body[bodies[i].ID] = bodies[i].Entry
	}
	for i := range rows {
		if b, ok := body[rows[i].ID]; ok {
			rows[i].Entry = b
		}
	}
	return dropped, nil
}

// tipOfRows is session.LeafOf over rows whose leaf entries carry their bodies.
func tipOfRows(rows []entryRow) string {
	tip := ""
	for i := range rows {
		if rows[i].Kind != string(session.EntryKindLeaf) {
			tip = rows[i].EntryID
			continue
		}
		var e session.Entry
		if json.Unmarshal([]byte(rows[i].Entry), &e) != nil {
			continue
		}
		if p, err := e.LeafPayload(); err == nil {
			tip = p.TargetID
		}
	}
	return tip
}

// foldedOn names the entries the checkpoints on a branch fold, for rows read
// without bodies; a fold applies only where its checkpoint is — invariant 108.
func (s *EntryStore) foldedOn(ctx context.Context, rows []entryRow, on map[string]bool) (map[string]bool, error) {
	var ids []string
	for i := range rows {
		if rows[i].Kind == string(session.EntryKindCompaction) && on[rows[i].EntryID] {
			ids = append(ids, rows[i].ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	bodies, err := s.entryBodies(ctx, ids)
	if err != nil {
		return nil, err
	}
	return session.FoldedEntryIDs(slices.Collect(maps.Values(bodies))), nil
}

// Entries implements session.Storage.
func (s *EntryStore) Entries(ctx context.Context, cur session.Cursor) ([]session.Entry, error) {
	entries, err := s.load(ctx, false)
	if err != nil {
		return nil, err
	}
	return session.PageEntries(entries, cur), nil
}

// Entry implements session.Storage. Only "no such entry" is absence; a
// failure to look is an error (spec §2.5e2, "absence").
func (s *EntryStore) Entry(ctx context.Context, id string) (*session.Entry, error) {
	row := new(entryRow)
	err := s.scoped(s.db.NewSelect().Model(row)).
		Where("entry_id = ?", id).
		Scan(ctx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("loading entry %q: %w", id, err)
	}
	var e session.Entry
	if err := json.Unmarshal([]byte(row.Entry), &e); err != nil {
		return nil, fmt.Errorf("decoding entry %q: %w", id, err)
	}
	return &e, nil
}

// Metadata implements session.Storage, merging the session row (spec §2.5e2,
// "the change record").
func (s *EntryStore) Metadata(ctx context.Context) (session.Metadata, error) {
	n, err := countRows(ctx, s.scoped(s.db.NewSelect().Model((*entryRow)(nil))))
	if err != nil {
		return session.Metadata{}, err
	}
	md := session.Metadata{ID: s.ref.ID, EntryCount: n}
	var row Session
	err = s.db.NewSelect().Model(&row).
		Where("id = ?", s.ref.ID).Where("gen = ?", s.ref.Gen).Limit(1).Scan(ctx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// No session row (outside the repo, or deleted): the entries are all there is.
		return md, nil
	case err != nil:
		return md, err
	}
	md.Title, md.Hidden = row.Name, row.Hidden
	md.CreatedAt, md.UpdatedAt = row.CreatedAt, row.UpdatedAt
	return md, nil
}

// Clear implements session.Storage; it moves the session in a listing like any change.
func (s *EntryStore) Clear(ctx context.Context) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := s.lockSessionIn(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.NewDelete().Model((*entryRow)(nil)).
			Where("session_id = ?", s.ref.ID).Where("gen = ?", s.ref.Gen).Exec(ctx); err != nil {
			return err
		}
		// Back where an empty session starts (SeqFor's clock keeps the next
		// number past them).
		if err := writeAppendPoint(ctx, tx, s.ref, session.AppendPoint{}); err != nil {
			return err
		}
		return s.touchSessionIn(ctx, tx)
	})
}

var _ session.Storage = (*EntryStore)(nil)

// EntryView is the REST shape of one entry: the stored entry plus its row id.
// Nothing is re-derived.
type EntryView struct {
	ID       string `json:"id"`
	EntryID  string `json:"entry_id"`
	ParentID string `json:"parent_id,omitempty"`
	Kind     string `json:"kind"`
	RunID    string `json:"run_id,omitempty"`
	// Role is who produced the entry, from its recorded provenance rather than
	// re-parsed from the item.
	Role string `json:"role"`
	// Content is the readable text, for a renderer that wants one string.
	Content     string               `json:"content"`
	Display     *agents.ItemDisplay  `json:"display,omitempty"`
	Usage       *agents.RequestUsage `json:"usage,omitempty"`
	Diagnostics []agents.Diagnostic  `json:"diagnostics,omitempty"`
	Compacted   bool                 `json:"compacted,omitempty"`
	// OnPath reports whether this entry is on the session's ACTIVE branch; an
	// off-path entry is an abandoned attempt.
	OnPath bool `json:"on_path"`
	// Attachments are the entry's image attachments, resolved from the
	// sentinel refs its item carries; URL is filled by the handler.
	Attachments []EntryAttachment `json:"attachments,omitempty"`
	// Compaction is present on a checkpoint: what the pass folded away, so a
	// reader can collapse those entries under it and offer them back.
	Compaction *CompactionInfo `json:"compaction,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
}

// EntryAttachment is one image attachment on an entry. Key is internal — the
// handler turns it into URL against the current public base.
type EntryAttachment struct {
	ID  string `json:"id"`
	Key string `json:"-"`
	URL string `json:"url"`
}

// entryAttachmentIDs pulls the attachment sentinel ids out of an item's wire
// JSON; nil for the vast majority of items, rejected by a byte scan first.
func entryAttachmentIDs(item json.RawMessage) []string {
	if !bytes.Contains(item, []byte(AttachmentScheme)) {
		return nil
	}
	var probe struct {
		Content []struct {
			ImageURL string `json:"image_url"`
		} `json:"content"`
	}
	if json.Unmarshal(item, &probe) != nil {
		return nil
	}
	var ids []string
	for _, p := range probe.Content {
		if id := AttachmentSentinelID(p.ImageURL); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// attachEntryAttachments fills views' Attachments from the sentinel ids their
// items carry, with one batch read; a deleted row simply drops off the view.
func (s *EntryStore) attachEntryAttachments(ctx context.Context, views []EntryView, perView [][]string) {
	byID, err := attachmentsByID(ctx, s.db, slices.Concat(perView...))
	if err != nil {
		return // a panel nicety, never worth failing the page
	}
	for i, ids := range perView {
		views[i].Attachments = entryAttachments(byID, ids)
	}
}

// CompactionInfo is a checkpoint's payload minus the retained tail, which is
// already in the session as ordinary entries.
type CompactionInfo struct {
	// ExcludedIDs are the entries this checkpoint folded away — still in the
	// session, marked compacted, so a reader can collapse them under it.
	ExcludedIDs  []string `json:"excluded_ids,omitempty"`
	TokensBefore int      `json:"tokens_before,omitempty"`
	TokensAfter  int      `json:"tokens_after,omitempty"`
	// Reset marks a pass that folded the conversation carrying the session
	// memory rather than a summary.
	Reset bool `json:"reset,omitempty"`
}

// GetEntries returns all of the session's entries, oldest first, with update
// entries folded into their targets — every call reads every row.
func (s *EntryStore) GetEntries(ctx context.Context) ([]EntryView, error) {
	return s.entriesFrom(ctx, "")
}

// NoteEntries reads from the last curated message. An abandoned branch
// needs a fresh projection, including any earlier ancestors.
func (s *EntryStore) NoteEntries(ctx context.Context, cursor string) ([]EntryView, error) {
	views, err := s.entriesFrom(ctx, cursor)
	if err == nil && cursor != "" && (len(views) == 0 || views[0].EntryID != cursor || !views[0].OnPath) {
		return s.GetEntries(ctx)
	}
	return views, err
}

func (s *EntryStore) entriesFrom(ctx context.Context, cursor string) ([]EntryView, error) {
	var rows []entryRow
	q := s.scoped(s.db.NewSelect().Model(&rows))
	if cursor != "" {
		at := s.scoped(s.db.NewSelect().Model((*entryRow)(nil)).Column("seq")).Where("entry_id=?", cursor)
		q = q.Where("seq >= (?)", at)
	}
	if err := q.OrderExpr("seq ASC").Scan(ctx); err != nil {
		return nil, fmt.Errorf("getting entries: %w", err)
	}

	entries := make([]session.Entry, 0, len(rows))
	meta := make(map[string]entryRow, len(rows))
	for i := range rows {
		var e session.Entry
		if err := json.Unmarshal([]byte(rows[i].Entry), &e); err != nil {
			continue
		}
		meta[e.ID] = rows[i]
		entries = append(entries, e)
	}

	on := onPath(rows, session.LeafOf(entries))
	folded := session.FoldUpdates(entries)
	views := make([]EntryView, 0, len(folded))
	attIDs := make([][]string, 0, len(folded))
	for _, e := range folded {
		row := meta[e.ID]
		attIDs = append(attIDs, entryAttachmentIDs(e.Item))
		views = append(views, EntryView{
			ID:          row.ID,
			EntryID:     e.ID,
			ParentID:    e.ParentID,
			Kind:        string(e.Kind),
			RunID:       row.RunID,
			Role:        roleOf(e),
			Content:     contentOf(e),
			Display:     e.Display,
			Usage:       e.Usage,
			Diagnostics: e.Diagnostics,
			Compacted:   row.Compacted,
			OnPath:      on[e.ID],
			Compaction:  compactionInfoOf(e),
			CreatedAt:   e.CreatedAt,
		})
	}
	s.attachEntryAttachments(ctx, views, attIDs)
	return views, nil
}

// roleOf maps an entry's provenance to the role a renderer groups by.
func roleOf(e session.Entry) string {
	switch e.Source.Type {
	case agents.SourceUser:
		return "user"
	case agents.SourceTool:
		return "tool"
	case agents.SourceHandoff:
		return "handoff"
	case agents.SourceCompaction:
		return "compaction"
	case agents.SourceErrorHandler, agents.SourceGuardrail, agents.SourceHost:
		return "system"
	case agents.SourceModel:
		// The zero source is the model's own output (savePartialTurn's annotations).
		return "assistant"
	}
	if e.Kind == session.EntryKindAnnotation {
		return "system"
	}
	return "assistant"
}

// contentOf returns the entry's readable text: the display's if the runner
// produced one, otherwise the entry's own.
func contentOf(e session.Entry) string {
	if e.Display != nil && e.Display.Text != "" {
		return e.Display.Text
	}
	// A checkpoint with no display shows its summary.
	if e.Kind == session.EntryKindCompaction {
		if p, err := e.CompactionPayload(); err == nil {
			return p.Summary
		}
		return ""
	}
	if e.Kind != session.EntryKindItem || len(e.Item) == 0 {
		return ""
	}
	return itemTextJSON(e.Item)
}

// compactionInfoOf reports what a checkpoint folded away, or nil for any
// other entry; the kept entries are not part of it.
func compactionInfoOf(e session.Entry) *CompactionInfo {
	if e.Kind != session.EntryKindCompaction {
		return nil
	}
	p, err := e.CompactionPayload()
	if err != nil {
		return nil
	}
	return &CompactionInfo{
		ExcludedIDs:  p.ExcludedIDs,
		TokensBefore: p.TokensBefore,
		TokensAfter:  p.TokensAfter,
		Reset:        p.Reset,
	}
}

// Branch moves the session's active branch to entryID, so the next run
// continues from there. It appends a leaf entry rather than deleting anything.
func (s *EntryStore) Branch(ctx context.Context, entryID string) error {
	return session.NewSession(s).Branch(ctx, entryID)
}

// Leaf returns the session's active branch tip.
func (s *EntryStore) Leaf(ctx context.Context) (string, error) {
	at, err := s.appendPointIn(ctx, s.db)
	if err != nil {
		return "", err
	}
	return at.Leaf, nil
}

// onPath returns the ids on the branch ending at leaf as a set, walked over
// the rows' parent columns; a missing parent or a repeated id ends the walk.
func onPath(rows []entryRow, leaf string) map[string]bool {
	parent := make(map[string]string, len(rows))
	for i := range rows {
		parent[rows[i].EntryID] = rows[i].ParentID
	}
	on := make(map[string]bool, len(rows))
	for id := leaf; id != "" && !on[id]; {
		p, ok := parent[id]
		if !ok {
			break
		}
		on[id] = true
		id = p
	}
	return on
}

// activePath marks the session's active branch over rows read without bodies,
// from the stored tip — invariant 26.
func (s *EntryStore) activePath(ctx context.Context, rows []entryRow) (map[string]bool, error) {
	at, err := s.appendPointIn(ctx, s.db)
	if err != nil {
		return nil, err
	}
	return onPath(rows, at.Leaf), nil
}

// AppendCallDisplayUpdate records an amendment to the display of whichever
// entry holds callID. An update may land before its target; projection pairs
// them by call id.
func (s *EntryStore) AppendCallDisplayUpdate(ctx context.Context, callID string, display agents.ItemDisplay) error {
	e, err := session.NewCallUpdateEntry(callID, display)
	if err != nil {
		return err
	}
	return s.Append(ctx, e)
}

// AppendAnnotation records something shown to people but never sent to the
// model: an error banner, a cancellation notice.
func (s *EntryStore) AppendAnnotation(ctx context.Context, runID, text string) error {
	stamped := *s
	stamped.runID = runID
	return stamped.Append(ctx, session.NewAnnotationEntry(
		agents.ItemDisplay{Kind: agents.DisplayError, Text: text},
		agents.Source{Type: agents.SourceErrorHandler},
	))
}

// AppendWorkflowStarted leaves the note of a person's or a trigger's workflow
// start on the session: an annotation (people only) the result's wake-up run pairs to.
func (s *EntryStore) AppendWorkflowStarted(ctx context.Context, ws WorkflowStarted) error {
	return s.appendHostNote(ctx, DisplayWorkflowStarted, ws.Text(), ws)
}

// AppendTriggerFired leaves the note of a trigger's agent turn on the
// session, before the message the turn sends: an annotation (people only).
func (s *EntryStore) AppendTriggerFired(ctx context.Context, tf TriggerFired) error {
	return s.appendHostNote(ctx, DisplayTriggerFired, tf.Text(), tf)
}

// DisplayContainerRebuilt is the display kind of the note left on the session
// a container rebuild was asked from.
const DisplayContainerRebuilt = "container_rebuilt"

// ContainerRebuilt is that note's data.
type ContainerRebuilt struct {
	WorkspaceID   string `json:"workspace_id"`
	WorkspaceName string `json:"workspace_name"`
}

// Text is the note as a line, for a renderer that knows no better.
func (n ContainerRebuilt) Text() string {
	return fmt.Sprintf("Container rebuilt for %q: processes and anything outside /workspace are gone", n.WorkspaceName)
}

// AppendContainerRebuilt records a container rebuild on the session; for a
// person, not the model (SourceHost annotation).
func (s *EntryStore) AppendContainerRebuilt(ctx context.Context, n ContainerRebuilt) error {
	return s.appendHostNote(ctx, DisplayContainerRebuilt, n.Text(), n)
}

// appendHostNote writes a host annotation whose display extra is data's JSON
// object; text is the line a renderer that knows no better shows.
func (s *EntryStore) appendHostNote(ctx context.Context, kind, text string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encoding the %s note: %w", kind, err)
	}
	var extra map[string]any
	if err := json.Unmarshal(raw, &extra); err != nil {
		return fmt.Errorf("encoding the %s note: %w", kind, err)
	}
	return s.Append(ctx, session.NewAnnotationEntry(
		agents.ItemDisplay{Kind: kind, Text: text, Extra: extra},
		agents.Source{Type: agents.SourceHost, ID: kind},
	))
}

// forkEntriesTx copies a prefix of src's entries into dst with fresh ids and
// remapped parent links. A boundary that is not a row of src is ErrNotFound;
// a row whose entry does not decode is left out.
func forkEntriesTx(ctx context.Context, tx bun.Tx, src, dst session.Ref, upToID string, exclusive bool) ([]string, error) {
	var rows []entryRow
	q := tx.NewSelect().Model(&rows).
		Where("session_id = ?", src.ID).Where("gen = ?", src.Gen).
		OrderExpr("seq ASC")
	if upToID != "" {
		// The boundary names a row of THIS session; the prefix is everything
		// at or before its position.
		at := tx.NewSelect().Model((*entryRow)(nil)).Column("seq").
			Where("id = ?", upToID).Where("session_id = ?", src.ID).Where("gen = ?", src.Gen)
		exists, err := at.Exists(ctx)
		if err != nil {
			return nil, fmt.Errorf("fork boundary read: %w", err)
		}
		if !exists {
			return nil, fmt.Errorf("fork boundary %s: %w", upToID, ErrNotFound)
		}
		if exclusive {
			q = q.Where("seq < (?)", at)
		} else {
			q = q.Where("seq <= (?)", at)
		}
	}
	if err := q.Scan(ctx); err != nil {
		return nil, fmt.Errorf("fork entries read: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}

	var runIDs []string
	seen := map[string]bool{}
	remap := make(map[string]string, len(rows))
	// renamed holds only the rows copied: what a checkpoint may name.
	renamed := make(map[string]string, len(rows))
	copied := make([]entryRow, 0, len(rows))
	now := time.Now().UTC()
	// The fork's own numbering, from the shared allocator.
	seq := session.SeqFor(session.AppendPoint{})
	for i := range rows {
		var e storedEntry
		if err := json.Unmarshal([]byte(rows[i].Entry), &e); err != nil {
			// Its children link past it, to the nearest ancestor copied.
			remap[rows[i].EntryID] = remap[rows[i].ParentID]
			continue
		}
		if rid := rows[i].RunID; rid != "" && !seen[rid] {
			seen[rid] = true
			runIDs = append(runIDs, rid)
		}
		newID := session.EntryIDFor(seq)
		remap[rows[i].EntryID] = newID
		renamed[rows[i].EntryID] = newID
		e.ID = newID
		e.ParentID = remap[e.ParentID] // "" for a root maps to "" — the zero value
		remapLeafTarget(&e.Entry, remap)
		e.Seq = seq
		seq++
		if e.Kind == session.EntryKindCompaction {
			if err := renameFolded(&e.Entry, renamed); err != nil {
				return nil, fmt.Errorf("fork checkpoint %s: %w", rows[i].EntryID, err)
			}
		}
		raw, err := json.Marshal(e)
		if err != nil {
			return nil, fmt.Errorf("fork entries encode: %w", err)
		}
		row := rows[i]
		row.ID = "" // minted afresh on insert
		row.SessionID = dst.ID
		row.Gen = dst.Gen
		row.Seq = e.Seq
		row.EntryID = newID
		row.ParentID = e.ParentID
		row.Entry = string(raw)
		row.CreatedAt = now
		copied = append(copied, row)
	}
	if len(copied) > 0 {
		if _, err := tx.NewInsert().Model(&copied).Exec(ctx); err != nil {
			return nil, fmt.Errorf("fork entries write: %w", err)
		}
	}
	// Fold the copy's tip from its rows: the cut decides where the copy ends.
	if err := (&EntryStore{ref: dst}).refreshAppendPointIn(ctx, tx); err != nil {
		return nil, err
	}
	return runIDs, nil
}

// renameFolded points a copied checkpoint at the copies of the entries it
// names; one the fork did not copy is named no longer — invariant 108.
func renameFolded(e *session.Entry, renamed map[string]string) error {
	p, err := e.CompactionPayload()
	if err != nil {
		return err
	}
	rename := func(ids []string) []string {
		out := ids[:0]
		for _, id := range ids {
			if to, ok := renamed[id]; ok {
				out = append(out, to)
			}
		}
		return out
	}
	p.ExcludedIDs = rename(p.ExcludedIDs)
	for i := range p.Folds {
		p.Folds[i].Replaces = rename(p.Folds[i].Replaces)
		p.Folds[i].Before = renamed[p.Folds[i].Before]
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	e.Payload = raw
	return nil
}

// ForkSession atomically creates dst and copies this session's entries into it
// in one transaction, so a failure never leaves an orphaned empty session behind.
func (s *EntryStore) ForkSession(ctx context.Context, dst *Session, upToID string, exclusive bool) ([]string, error) {
	src := s.ref
	var runIDs []string
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// Confirm the source still exists inside the tx, by (id, gen): an id
		// alone would match a REPLACEMENT session created since.
		var parent Session
		if err := shareRow(ctx, tx, &parent, "id = ?", src.ID); err != nil {
			return fmt.Errorf("fork source check: %w", err)
		}
		if parent.Gen != src.Gen || parent.Detached() {
			return ErrNotFound
		}
		if parent.IsIM() {
			if dst.OwnerID != parent.OwnerID {
				return ErrNotFound
			}
			// The private copy has no authority over the source's thread or files.
			dst.Origin, dst.IMPlaceID, dst.IMAccountID, dst.IMKind, dst.WorkspaceID = "", "", "", "", ""
		}
		now := time.Now().UTC()
		dst.CreatedAt, dst.UpdatedAt = now, now
		if dst.Gen == "" {
			gen, gerr := session.NewGeneration()
			if gerr != nil {
				return gerr
			}
			dst.Gen = gen
		}
		if _, err := tx.NewInsert().Model(dst).Exec(ctx); err != nil {
			return fmt.Errorf("fork create session: %w", err)
		}
		dstRef := dst.Ref()
		var e error
		if runIDs, e = forkEntriesTx(ctx, tx, src, dstRef, upToID, exclusive); e != nil {
			return e
		}
		// The fork's memory is its own copy: a note written on one branch of
		// the tree stays on that branch.
		return copySessionMemories(ctx, tx, src, dstRef)
	})
	if err != nil {
		return nil, err
	}
	return runIDs, nil
}

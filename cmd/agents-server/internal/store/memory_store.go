package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"

	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/agents/session"
)

// Memory write refusals, each one policy rule.
var (
	ErrMemoryScope     = errors.New("no such memory scope")
	ErrMemoryTooLarge  = memory.ErrTooLarge
	ErrMemoryLimit     = memory.ErrLimit
	ErrMemoryForbidden = errors.New("the scope is not yours to write")
)

// MemoryScope addresses one scope's rows: the kind, its id, and for a
// session its generation.
type MemoryScope struct {
	Kind string
	ID   string
	Gen  string
}

// SessionMemoryScope is the scope of a session's own memory.
func SessionMemoryScope(ref session.Ref) MemoryScope {
	return MemoryScope{Kind: MemoryScopeSession, ID: ref.ID, Gen: ref.Gen}
}

// MemoryStore persists memories.
type MemoryStore struct {
	*CrudStore[Memory]
	db *bun.DB
}

// NewMemoryStore returns a MemoryStore backed by db.
func NewMemoryStore(db *bun.DB) *MemoryStore {
	return &MemoryStore{CrudStore: NewCrudStore[Memory](db, "memory"), db: db}
}

// ListInjectable returns what an agent's instructions carry on one person's
// run: global memory, that person's own and the agent's — an allow-list, never
// "all but session". An empty id leaves its scope out.
func (s *MemoryStore) ListInjectable(ctx context.Context, agentConfigID, ownerID string) ([]Memory, error) {
	var memories []Memory
	q := s.db.NewSelect().Model(&memories).Where("mem.scope_kind = ?", MemoryScopeGlobal)
	if ownerID != "" {
		q = q.WhereOr("(mem.scope_kind = ? AND mem.scope_id = ?)", MemoryScopeUser, ownerID)
	}
	if agentConfigID != "" {
		q = q.WhereOr("(mem.scope_kind = ? AND mem.scope_id = ?)", MemoryScopeAgent, agentConfigID)
	}
	if err := q.OrderExpr("mem.updated_at DESC").Scan(ctx); err != nil {
		return nil, fmt.Errorf("listing memories for agent: %w", err)
	}
	return memories, nil
}

// ListConfig lists the injected memories the caller may see (global rows, the
// caller's own, and the rows of visible agents), narrowed by kind and scopeID.
func (s *MemoryStore) ListConfig(ctx context.Context, callerID string, admin bool, kind, scopeID string) ([]Memory, error) {
	var memories []Memory
	q := s.db.NewSelect().Model(&memories).
		Where("(mem.scope_kind IN (?, ?) OR (mem.scope_kind = ? AND mem.scope_id = ?))",
			MemoryScopeGlobal, MemoryScopeAgent, MemoryScopeUser, callerID)
	if kind != "" {
		q = q.Where("mem.scope_kind = ?", kind)
	}
	if scopeID != "" {
		q = q.Where("mem.scope_id = ?", scopeID)
	}
	if !admin {
		// scope_id is text and the agent id a uuid: PostgreSQL needs the cast.
		visible := s.db.NewSelect().Model((*AgentConfig)(nil)).ColumnExpr("CAST(id AS TEXT)").
			Where("scope = ? OR owner_id = ?", ScopeGlobal, callerID)
		q = q.Where("(mem.scope_kind <> ? OR mem.scope_id IN (?))", MemoryScopeAgent, visible)
	}
	if err := q.OrderExpr("mem.updated_at DESC").Scan(ctx); err != nil {
		return nil, fmt.Errorf("listing memories: %w", err)
	}
	return memories, nil
}

// MemoryAgents returns the agents whose memory the caller may open, plus
// orphan ids an admin can clean up.
func (s *MemoryStore) MemoryAgents(ctx context.Context, callerID string, admin bool) ([]AgentConfig, []string, error) {
	var agents []AgentConfig
	q := s.db.NewSelect().Model(&agents).Column("id", "name", "owner_id", "scope", "avatar", "behavior")
	if err := visibleTo(q, callerID, admin).OrderExpr("name ASC, id ASC").Scan(ctx); err != nil {
		return nil, nil, err
	}
	agents = slices.DeleteFunc(agents, AgentConfig.IsDecision)
	if !admin {
		return agents, nil, nil
	}
	var orphans []string
	if err := s.db.NewSelect().Model((*Memory)(nil)).Column("scope_id").Distinct().
		Where("mem.scope_kind = ?", MemoryScopeAgent).
		Where("NOT EXISTS (SELECT 1 FROM agent_configs ac WHERE CAST(ac.id AS TEXT) = mem.scope_id)").
		OrderExpr("scope_id").Scan(ctx, &orphans); err != nil {
		return nil, nil, err
	}
	return agents, orphans, nil
}

// ListScope lists one scope's memories by key.
func (s *MemoryStore) ListScope(ctx context.Context, sc MemoryScope) ([]Memory, error) {
	var memories []Memory
	if err := scopedMemories(s.db.NewSelect().Model(&memories), sc).
		OrderExpr("mem.key ASC").Scan(ctx); err != nil {
		return nil, fmt.Errorf("listing %s memories: %w", sc.Kind, err)
	}
	return memories, nil
}

// GetByKey reads one memory; ErrNotFound when the scope has no such key.
func (s *MemoryStore) GetByKey(ctx context.Context, sc MemoryScope, key string) (*Memory, error) {
	m := new(Memory)
	if err := scopedMemories(s.db.NewSelect().Model(m), sc).Where("mem.key = ?", key).Scan(ctx); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("reading memory %q: %w", key, err)
	}
	return m, nil
}

// Version names the file and the write, including after delete and recreate.
func (m *Memory) Version() string { return memoryVersion(m.ID, m.UpdatedAt) }

func memoryVersion(id string, at time.Time) string {
	return id + "." + strconv.FormatInt(at.UnixMicro(), 10)
}

// MemoryFile describes a file without loading its body or application metadata.
type MemoryFile struct {
	ID        string    `json:"id"`
	Key       string    `json:"key"`
	Bytes     int       `json:"bytes"`
	WrittenBy string    `json:"written_by"`
	UpdatedAt time.Time `json:"updated_at"`
	Version   string    `bun:"-" json:"version"`
}

// ListFiles reads a page in key order. A zero limit selects the entire scope.
func (s *MemoryStore) ListFiles(ctx context.Context, sc MemoryScope, after string, limit int) ([]MemoryFile, error) {
	return memoryFiles(ctx, s.db, sc, after, limit)
}

func memoryFiles(ctx context.Context, db bun.IDB, sc MemoryScope, after string, limit int) ([]MemoryFile, error) {
	q := scopedMemories(db.NewSelect().Model((*Memory)(nil)), sc).
		Column("id", "key", "written_by", "updated_at")
	if db.Dialect().Name() == dialect.PG {
		q = q.ColumnExpr("octet_length(mem.content) AS bytes")
	} else {
		q = q.ColumnExpr("length(CAST(mem.content AS BLOB)) AS bytes")
	}
	if after != "" {
		q = q.Where("mem.key > ?", after)
	}
	if limit > 0 {
		q = q.Limit(int64(limit))
	}
	var rows []MemoryFile
	if err := q.OrderExpr("mem.key ASC").Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("listing %s memory files: %w", sc.Kind, err)
	}
	for i := range rows {
		rows[i].Version = memoryVersion(rows[i].ID, rows[i].UpdatedAt)
	}
	return rows, nil
}

// ListInfo supplies the SDK's file listing, without fetching the bodies.
func (s *MemoryStore) ListInfo(ctx context.Context, sc MemoryScope) ([]memory.Info, error) {
	return memoryInfo(ctx, s.db, sc)
}

func memoryInfo(ctx context.Context, db bun.IDB, sc MemoryScope) ([]memory.Info, error) {
	rows, err := memoryFiles(ctx, db, sc, "", 0)
	if err != nil {
		return nil, err
	}
	out := make([]memory.Info, len(rows))
	for i, f := range rows {
		out[i] = memory.Info{Key: f.Key, Bytes: f.Bytes, UpdatedAt: f.UpdatedAt, Version: f.Version}
	}
	return out, nil
}

// Upsert writes a workbench-maintained file. guard runs inside the transaction.
func (s *MemoryStore) Upsert(ctx context.Context, m *Memory, guard func(context.Context, bun.Tx) error) error {
	return s.apply(ctx, m, memory.Change{Op: "write", Key: m.Key, Text: m.Content}, guard)
}

// AppendContent creates a file or appends to it atomically.
func (s *MemoryStore) AppendContent(ctx context.Context, sc MemoryScope, key, text, writtenBy, ownerID string, guard func(context.Context, bun.Tx) error) error {
	m := &Memory{ScopeKind: sc.Kind, ScopeID: sc.ID, Gen: sc.Gen, WrittenBy: writtenBy, OwnerID: ownerID}
	return s.apply(ctx, m, memory.Change{Op: "append", Key: key, Text: text}, guard)
}

// Delete removes one memory by id. User and model actions go through ApplyAs.
func (s *MemoryStore) Delete(ctx context.Context, id string) error { return s.delete(ctx, id) }

func clampMemoryLimit(request, policy int) int {
	if request > 0 && (policy == 0 || request < policy) {
		return request
	}
	return policy
}

// apply serializes every file operation on the scope, including absent keys.
func (s *MemoryStore) apply(ctx context.Context, m *Memory, c memory.Change, guard func(context.Context, bun.Tx) error) error {
	policy, ok := MemoryPolicies[m.ScopeKind]
	if !ok {
		return fmt.Errorf("%w: %q", ErrMemoryScope, m.ScopeKind)
	}
	sc := MemoryScope{Kind: m.ScopeKind, ID: m.ScopeID, Gen: m.Gen}
	c.MaxBytes = clampMemoryLimit(c.MaxBytes, policy.MaxBytes)
	c.MaxKeys = clampMemoryLimit(c.MaxKeys, policy.MaxKeys)
	c.MaxIndexBytes = clampMemoryLimit(c.MaxIndexBytes, policy.MaxIndexBytes)
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if guard != nil {
			if err := guard(ctx, tx); err != nil {
				return err
			}
		}
		if tx.Dialect().Name() == dialect.PG {
			if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext(?))", sc.Kind+"|"+sc.ID+"|"+sc.Gen); err != nil {
				return fmt.Errorf("locking %s memories: %w", sc.Kind, err)
			}
		}
		return applyMemory(ctx, tx, sc, m, c)
	})
}

func applyMemory(ctx context.Context, tx bun.Tx, sc MemoryScope, m *Memory, c memory.Change) error {
	files, err := memoryInfo(ctx, tx, sc)
	if err != nil {
		return err
	}
	// A person can clear the entire place after confirming its exact
	// contents. The SDK still refuses deletion of a mount point.
	if c.Op == "delete" && c.Key == "/" && (sc.Kind == MemoryScopeChat || sc.Kind == MemoryScopeIMAgent) && m.WrittenBy == MemoryWrittenByUser {
		slices.SortFunc(files, func(a, b memory.Info) int { return strings.Compare(a.Key, b.Key) })
		if len(c.Expected) == 0 || !slices.EqualFunc(c.Expected, files, func(v memory.Version, f memory.Info) bool { return v.Key == f.Key && v.Version == f.Version }) {
			return memory.ErrConflict
		}
		return deleteMemoriesOf(ctx, tx, sc.Kind, sc.ID)
	}
	prev := new(Memory)
	err = scopedMemories(tx.NewSelect().Model(prev), sc).Where("mem.key = ?", c.Key).Scan(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("reading memory %q: %w", c.Key, err)
	}
	if m.ID != "" {
		if m.ID != prev.ID {
			return memory.ErrConflict
		}
		// An explicit file id disambiguates a legacy file with same-named children.
		if c.Op == "delete" {
			files = []memory.Info{{Key: prev.Key, Version: prev.Version()}}
		}
	}
	current := prev.Content
	if c.Op == "move" && m.WrittenBy == MemoryWrittenByUser {
		// A conditional PUT can rename and edit in one operation.
		current = m.Content
	}
	plan, err := memory.Plan(c, files, current)
	if err != nil {
		return err
	}
	if plan.Key == "" {
		_, err = tx.NewDelete().Model((*Memory)(nil)).
			Where("scope_kind = ? AND scope_id = ? AND gen = ?", sc.Kind, sc.ID, sc.Gen).
			Where("key IN (?)", bun.List(plan.Delete)).Exec(ctx)
		return err
	}
	m.Key, m.Content = plan.Key, plan.Text
	if prev.ID == "" {
		_, err = tx.NewInsert().Model(m).Returning("id, created_at, updated_at").Exec(ctx)
		return err
	}
	if m.WrittenBy == MemoryWrittenByModel && c.Op != "write" {
		m.Metadata = prev.Metadata
	}
	m.ID, m.CreatedAt = prev.ID, prev.CreatedAt
	m.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)
	if !m.UpdatedAt.After(prev.UpdatedAt) {
		m.UpdatedAt = prev.UpdatedAt.Add(time.Microsecond)
	}
	res, err := tx.NewUpdate().Model((*Memory)(nil)).
		Set("key = ?", m.Key).Set("content = ?", m.Content).Set("metadata = ?", m.Metadata).
		Set("written_by = ?", m.WrittenBy).Set("owner_id = ?", uuidOrNull(m.OwnerID)).Set("updated_at = ?", m.UpdatedAt).
		Where("id = ?", m.ID).Exec(ctx)
	if err != nil {
		return err
	}
	return requireRows(res)
}

// scopedMemories narrows a query to one scope's rows.
func scopedMemories(q *bun.SelectQuery, sc MemoryScope) *bun.SelectQuery {
	return q.Where("mem.scope_kind = ?", sc.Kind).Where("mem.scope_id = ?", sc.ID).Where("mem.gen = ?", sc.Gen)
}

// deleteMemoriesOf removes every memory of one scope id, whatever its
// generation: a session's or an agent's cascade.
func deleteMemoriesOf(ctx context.Context, db bun.IDB, kind, id string) error {
	if _, err := db.NewDelete().Model((*Memory)(nil)).
		Where("scope_kind = ?", kind).Where("scope_id = ?", id).Exec(ctx); err != nil {
		return fmt.Errorf("deleting %s memories of %s: %w", kind, id, err)
	}
	return nil
}

// copySessionMemories gives a fork its own copy of the source's session memory.
func copySessionMemories(ctx context.Context, tx bun.IDB, src, dst session.Ref) error {
	var rows []Memory
	if err := scopedMemories(tx.NewSelect().Model(&rows), SessionMemoryScope(src)).Scan(ctx); err != nil {
		return fmt.Errorf("fork memories read: %w", err)
	}
	if len(rows) == 0 {
		return nil
	}
	for i := range rows {
		rows[i].ID = ""
		rows[i].ScopeID, rows[i].Gen = dst.ID, dst.Gen
	}
	if _, err := tx.NewInsert().Model(&rows).Exec(ctx); err != nil {
		return fmt.Errorf("fork memories write: %w", err)
	}
	return nil
}

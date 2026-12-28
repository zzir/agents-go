package store

import (
	"errors"
	"strings"
	"testing"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/agents/memory/memorytest"
)

func TestRunMemoryConformance(t *testing.T) {
	runMemoryChecks(t, newTestDB(t))
}

func TestPGRunMemoryConformance(t *testing.T) {
	runMemoryChecks(t, pgTestDB(t))
}

func runMemoryChecks(t *testing.T, db *bun.DB) {
	t.Helper()
	ms := NewMemoryStore(db)
	memorytest.Run(t, func(t *testing.T) (memory.Store, memory.Scope) {
		t.Helper()
		sess := &Session{ID: NewID(), Name: "memory conformance", OwnerID: NewID()}
		if err := NewSessionStore(db).Create(t.Context(), sess); err != nil {
			t.Fatal(err)
		}
		return NewRunMemory(db, ms, sess.OwnerID, false), memory.Scope{Kind: MemoryScopeSession, ID: sess.ID}
	})
	m := mem(MemoryScopeUser, NewID(), "", "a/b", "目录")
	for i := range 2 {
		if err := ms.Upsert(t.Context(), m, nil); err != nil {
			t.Fatal(err)
		}
		list, err := ms.ListInfo(t.Context(), MemoryScope{Kind: m.ScopeKind, ID: m.ScopeID})
		if err != nil || len(list) != 1 || list[0].Version != m.Version() || list[0].Bytes != len(m.Content) {
			t.Fatalf("write %d version %q, listing %+v, err %v", i, m.Version(), list, err)
		}
		m.Content += "!"
	}
}

func TestRunMemoryScopeGuard(t *testing.T) {
	ctx := t.Context()
	db := newTestDB(t)
	ms := NewMemoryStore(db)
	alice, bob := NewID(), NewID()
	sessions := NewSessionStore(db)
	sess := &Session{ID: NewID(), OwnerID: alice, Name: "s"}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatal(err)
	}
	scope := memory.Scope{Kind: MemoryScopeSession, ID: sess.ID}
	sc := SessionMemoryScope(sess.Ref())
	rm := NewRunMemory(db, ms, alice, true)
	if err := ms.Upsert(ctx, mem(sc.Kind, sc.ID, sc.Gen, ApprovedPlanKey, "approved"), nil); err != nil {
		t.Fatal(err)
	}
	if err := rm.Write(ctx, scope, "draft", "new"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []memory.Change{
		{Op: "write", Key: ApprovedPlanKey, Text: "new"},
		{Op: "append", Key: ApprovedPlanKey, Text: "+more"},
		{Op: "edit", Key: ApprovedPlanKey, Old: "approved", Text: "changed"},
		{Op: "move", Key: ApprovedPlanKey, To: "other"},
		{Op: "move", Key: "draft", To: ApprovedPlanKey},
		{Op: "delete", Key: ApprovedPlanKey},
		{Op: "write", Key: ChecklistKey + "/bad", Text: "block the checklist"},
	} {
		if err := rm.Apply(ctx, scope, c); !errors.Is(err, ErrMemoryForbidden) {
			t.Errorf("change %+v: %v", c, err)
		}
	}
	if text, err := rm.Read(ctx, scope, ApprovedPlanKey); err != nil || text != "approved" {
		t.Fatalf("plan=%q, %v", text, err)
	}
	if _, err := NewRunMemory(db, ms, bob, true).Read(ctx, scope, "draft"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign session read: %v", err)
	}
	if err := sessions.Delete(ctx, sess.ID); err != nil {
		t.Fatal(err)
	}
	if err := sessions.Create(ctx, &Session{ID: sess.ID, OwnerID: alice, Name: "replacement"}); err != nil {
		t.Fatal(err)
	}
	if err := rm.ApplyReviewed(ctx, sc, memory.Change{Op: "write", Key: "new", Text: "old generation", Expected: []memory.Version{}}, 0); !errors.Is(err, memory.ErrConflict) {
		t.Fatalf("reviewed create in replacement: %v", err)
	}

	global := memory.Scope{Kind: MemoryScopeGlobal}
	if err := ms.Upsert(ctx, mem(global.Kind, "", "", "site", "all"), nil); err != nil {
		t.Fatal(err)
	}
	if got, err := rm.Read(ctx, global, "site"); err != nil || got != "all" {
		t.Fatalf("read global: %q, %v", got, err)
	}
	if err := rm.Write(ctx, global, "site", "new"); !errors.Is(err, ErrMemoryForbidden) {
		t.Fatalf("model global write: %v", err)
	}
	user := memory.Scope{Kind: MemoryScopeUser, ID: alice}
	if err := rm.Write(ctx, user, "notes", strings.Repeat("x", 8193)); err != nil {
		t.Fatal(err)
	}
	if err := rm.Apply(ctx, user, memory.Change{Op: "move", Key: "notes", To: "MEMORY.md", MaxIndexBytes: 1 << 20}); !errors.Is(err, ErrMemoryTooLarge) {
		t.Fatalf("oversize move: %v", err)
	}
}

func TestLegacyMemoryCollisionsRemainAddressable(t *testing.T) {
	ctx := t.Context()
	db := newTestDB(t)
	ms := NewMemoryStore(db)
	owner := NewID()
	rm := NewRunMemory(db, ms, owner, false)
	sc := memory.Scope{Kind: MemoryScopeUser, ID: owner}
	for _, key := range []string{"a", "a/b", "b", "b/c"} {
		m := mem(sc.Kind, sc.ID, "", key, key)
		if err := ms.create(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"a", "a/b", "b", "b/c"} {
		if text, err := rm.Read(ctx, sc, key); err != nil || text != key {
			t.Fatalf("read %q: %q, %v", key, text, err)
		}
	}
	if err := rm.Apply(ctx, sc, memory.Change{Op: "delete", Key: "a"}); !errors.Is(err, memory.ErrConflict) {
		t.Fatalf("ambiguous delete: %v", err)
	}
	if err := rm.Apply(ctx, sc, memory.Change{Op: "move", Key: "a", To: "moved"}); err != nil {
		t.Fatal(err)
	}
	row, err := ms.GetByKey(ctx, MemoryScope{Kind: sc.Kind, ID: owner}, "b")
	if err != nil {
		t.Fatal(err)
	}
	row.OwnerID = owner
	if err := ms.ApplyAs(ctx, row, false, memory.Change{Op: "delete", Key: "b", Expected: []memory.Version{{Key: "b", Version: row.Version()}}}); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"a/b": "a/b", "moved": "a", "b/c": "b/c"} {
		if text, err := rm.Read(ctx, sc, key); err != nil || text != want {
			t.Fatalf("resolved %q: %q, %v", key, text, err)
		}
	}
}

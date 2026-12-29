package session

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func appendText(t *testing.T, sess *Session, texts ...string) []Entry {
	t.Helper()
	ctx := context.Background()
	for _, text := range texts {
		if err := sess.AppendItems(ctx, userTextItems(text), Source{}); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := sess.Entries(ctx, Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func contextTexts(t *testing.T, sess *Session) []string {
	t.Helper()
	items, err := sess.ContextItems(context.Background(), Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, item := range items {
		raw, err := MarshalInputItem(item)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, string(raw))
	}
	return out
}

// Appends chain: each entry names the one before it, so the session is a walk
// rather than a pile.
func TestTree_AppendsChain(t *testing.T) {
	sess := NewInMemorySession()
	entries := appendText(t, sess, "a", "b", "c")

	if entries[0].ParentID != "" {
		t.Errorf("first entry has parent %q, want none", entries[0].ParentID)
	}
	for i := 1; i < len(entries); i++ {
		if entries[i].ParentID != entries[i-1].ID {
			t.Errorf("entry %d parent = %q, want %q", i, entries[i].ParentID, entries[i-1].ID)
		}
	}
	if leaf := LeafOf(entries); leaf != entries[2].ID {
		t.Errorf("leaf = %q, want the last entry", leaf)
	}
}

// The point of a tree: retrying from an earlier point keeps the abandoned
// attempt recorded but off the path the model sees.
func TestTree_BranchAbandonsWithoutDeleting(t *testing.T) {
	ctx := context.Background()
	sess := NewInMemorySession()
	entries := appendText(t, sess, "question", "first answer")

	// Go back to the question and answer differently.
	if err := sess.Branch(ctx, entries[0].ID); err != nil {
		t.Fatal(err)
	}
	appendText(t, sess, "second answer")

	got := contextTexts(t, sess)
	if len(got) != 2 {
		t.Fatalf("context = %d items, want the question and the second answer: %v", len(got), got)
	}
	if !strings.Contains(got[1], "second answer") {
		t.Errorf("context ends with %q, want the second answer", got[1])
	}
	for _, item := range got {
		if strings.Contains(item, "first answer") {
			t.Error("the abandoned answer reached the model")
		}
	}

	// It is abandoned, not deleted — the log still has it.
	all, err := sess.Entries(ctx, Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, e := range all {
		if e.Kind == EntryKindItem && strings.Contains(string(e.Item), "first answer") {
			found = true
		}
	}
	if !found {
		t.Error("branching deleted the abandoned attempt; it should still be recorded")
	}
}

// Switching branches is itself an append, so the switch is part of the history
// and the leaf can be derived rather than stored.
func TestTree_BranchIsRecordedAsAnEntry(t *testing.T) {
	ctx := context.Background()
	sess := NewInMemorySession()
	entries := appendText(t, sess, "a", "b")
	if err := sess.Branch(ctx, entries[0].ID); err != nil {
		t.Fatal(err)
	}

	all, _ := sess.Entries(ctx, Cursor{})
	var leaves int
	for _, e := range all {
		if e.Kind == EntryKindLeaf {
			leaves++
		}
	}
	if leaves != 1 {
		t.Errorf("leaf entries = %d, want 1 — the switch should be in the log", leaves)
	}
	if got := LeafOf(all); got != entries[0].ID {
		t.Errorf("leaf = %q, want the branch target", got)
	}
}

func TestTree_BranchRejectsUnknownEntry(t *testing.T) {
	sess := NewInMemorySession()
	appendText(t, sess, "a")
	if err := sess.Branch(context.Background(), "nope"); err == nil {
		t.Error("branching to an entry that does not exist should fail")
	}
}

// A compaction checkpoint does NOT end the walk: an entry it folded is still
// on the branch it was written to. What the MODEL sees is the projection's
// question — it drops what the checkpoint's exclusions name — and conflating
// the two is what once made everything behind a checkpoint unreachable to a
// pop while the model could still see it.
func TestTree_PathContinuesPastCompaction(t *testing.T) {
	ctx := context.Background()
	sess := NewInMemorySession()
	entries := appendText(t, sess, "ancient")
	cp, err := NewCompactionEntry(CompactionPayload{Summary: "SUMMARY", ExcludedIDs: []string{entries[0].ID}})
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.Append(ctx, cp); err != nil {
		t.Fatal(err)
	}
	appendText(t, sess, "recent")

	all, err := sess.Entries(ctx, Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	path := ActiveBranchOf(all)
	if len(path) != 3 || path[1].Kind != EntryKindCompaction {
		t.Fatalf("path = %d entries, want the folded entry, the checkpoint and what followed", len(path))
	}
	for _, item := range contextTexts(t, sess) {
		if strings.Contains(item, "ancient") {
			t.Error("history folded away by compaction came back")
		}
	}
}

func TestTree_ParentlessEntriesStartSeparateBranches(t *testing.T) {
	entries := []Entry{
		{ID: "first", Kind: EntryKindItem},
		{ID: "second", Kind: EntryKindItem},
	}
	check := func(want ...string) {
		t.Helper()
		if got := ids(ActiveBranchOf(entries)); !slices.Equal(got, want) {
			t.Fatalf("active branch = %v, want %v", got, want)
		}
	}
	check("second")
	entries = append(entries, Entry{ID: "child", Kind: EntryKindItem, ParentID: "second"})
	check("second", "child")

	move, err := NewLeafEntry("first")
	if err != nil {
		t.Fatal(err)
	}
	entries = append(entries, move)
	check("first")
}

func TestTree_WalkStopsAtMissingAndRepeatedIDs(t *testing.T) {
	entries := []Entry{
		{ID: "a", ParentID: "b"}, {ID: "b", ParentID: "a"},
		{ID: "c", ParentID: "missing"}, {ID: "d", ParentID: "c"},
		{ID: "move", Kind: EntryKindLeaf}, {ID: "e", ParentID: "move"},
	}
	for tip, want := range map[string][]string{
		"a": {"b", "a"}, "b": {"a", "b"}, "d": {"c", "d"},
		"e": {"e"}, "move": {}, "missing": {}, "": {},
	} {
		if got := ids(PathToLeaf(entries, tip)); !slices.Equal(got, want) {
			t.Errorf("path to %q = %v, want %v", tip, got, want)
		}
	}
}

func TestInMemoryAppendPointAcrossBatchesAndClear(t *testing.T) {
	withClock(t, 100)
	ctx := t.Context()
	store := NewInMemoryStorage("test")
	appendBatch := func(batch ...Entry) {
		t.Helper()
		if err := store.Append(ctx, batch...); err != nil {
			t.Fatal(err)
		}
	}
	move, err := NewLeafEntry("a")
	if err != nil {
		t.Fatal(err)
	}
	appendBatch(Entry{ID: "a"}, Entry{ID: "b"}, move)
	appendBatch(Entry{Kind: EntryKindLeaf, Payload: []byte("invalid")})
	appendBatch()
	before, err := store.Entries(ctx, Cursor{})
	if err != nil || LeafOf(before) != "a" {
		t.Fatalf("tip after malformed move = %q, err = %v", LeafOf(before), err)
	}
	appendBatch(Entry{ID: "c"})
	all, err := store.Entries(ctx, Cursor{})
	if err != nil || !slices.Equal(ids(ActiveBranchOf(all)), []string{"a", "c"}) {
		t.Fatalf("branch = %v, err = %v", ids(ActiveBranchOf(all)), err)
	}
	last := all[len(all)-1].Seq
	if err := store.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	appendBatch(Entry{})
	after, err := store.Entries(ctx, Cursor{AfterSeq: last})
	if err != nil || len(after) != 1 || after[0].ParentID != "" || after[0].Seq != last+1 {
		t.Fatalf("after clear = %+v, err = %v", after, err)
	}
}

func TestInMemoryLeafMoveOwnsItsPayload(t *testing.T) {
	ctx := t.Context()
	store := NewInMemoryStorage("test")
	move, err := NewLeafEntry("a")
	if err != nil {
		t.Fatal(err)
	}
	move.ID = "move"
	if err := store.Append(ctx, Entry{ID: "a"}, Entry{ID: "b"}, move); err != nil {
		t.Fatal(err)
	}
	one, err := store.Entry(ctx, move.ID)
	if err != nil || one == nil {
		t.Fatalf("reading move: entry=%v err=%v", one, err)
	}
	page, err := store.Entries(ctx, Cursor{Limit: -1})
	if err != nil || len(page) != 1 {
		t.Fatalf("reading move page: entries=%d err=%v", len(page), err)
	}
	// Reuse the caller's input buffer and both returned buffers.
	other, err := NewLeafEntry("b")
	if err != nil {
		t.Fatal(err)
	}
	copy(move.Payload, other.Payload)
	copy(one.Payload, other.Payload)
	copy(page[0].Payload, other.Payload)
	if err := store.Append(ctx, Entry{ID: "c"}); err != nil {
		t.Fatal(err)
	}
	all, err := store.Entries(ctx, Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	if tip, parent := LeafOf(all[:3]), all[3].ParentID; tip != "a" || parent != tip {
		t.Errorf("recorded tip = %q and next parent = %q, want a for both", tip, parent)
	}
}

func BenchmarkPathToLeaf(b *testing.B) {
	entries := PrepareAppend(make([]Entry, 10_000), AppendPoint{})
	tip := entries[len(entries)-1].ID
	for b.Loop() {
		PathToLeaf(entries, tip)
	}
}

func BenchmarkInMemorySingleAppends(b *testing.B) {
	for b.Loop() {
		store := NewInMemoryStorage("bench")
		for range 10_000 {
			if err := store.Append(b.Context(), Entry{}); err != nil {
				b.Fatal(err)
			}
		}
	}
}

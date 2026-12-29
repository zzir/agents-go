package store

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
)

func TestMessagePageReadsOnlyTheRunWindowAndDelta(t *testing.T) {
	db := newTestDB(t)
	sess := &Session{ID: NewID(), OwnerID: LocalUserID, Name: "chat"}
	if err := NewSessionStore(db).Create(t.Context(), sess); err != nil {
		t.Fatal(err)
	}
	s := NewEntryStoreFor(db, sess.Ref())
	var reads historyBodyReads
	sessions := NewSessionStore(db.WithQueryHook(&reads))
	fetch := func(before, after string, limit int) MessagePage {
		t.Helper()
		reads = nil
		p, err := sessions.MessagePage(t.Context(), sess, before, after, limit)
		if err != nil {
			t.Fatal(err)
		}
		if p.After == "" || p.Entries == nil {
			t.Fatalf("incomplete page: %+v", p)
		}
		return p
	}
	empty := fetch("", "", 2)
	if empty.Before != "" || empty.Reset || len(empty.Entries) != 0 {
		t.Fatalf("empty = %+v", empty)
	}
	for i := range 3 {
		s.SetRunID(NewID())
		seed(t, s, userEntry(t, "prompt"), assistantEntry(t, "reply"))
		if i == 0 {
			first := fetch("", empty.After, 2)
			if first.Reset || len(first.Entries) != 2 {
				t.Fatalf("from empty: %+v", first)
			}
		}
	}
	s.SetRunID(NewID())
	seed(t, s, userEntry(t, "last"), rawEntry(t, `{"type":"function_call","name":"read","call_id":"c1","arguments":"{}"}`), toolOutputEntry(t, "c1", "text"), assistantEntry(t, "answer"))
	all, err := s.GetEntries(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	page := fetch("", "", 2)
	if page.Reset || page.Before == "" || !reflect.DeepEqual(page.Entries, all[6:]) || !slices.Equal(reads, []int64{4}) {
		t.Fatalf("tail got %d messages, reads %v", len(page.Entries), reads)
	}
	if p := fetch("", page.After, 2); p.Reset || len(p.Entries) != 0 || p.After != page.After || len(reads) != 0 {
		t.Fatalf("unchanged = %+v, reads %v", p, reads)
	}
	seed(t, s, assistantEntry(t, "continued"))
	delta := fetch("", page.After, 2)
	if delta.Reset || len(delta.Entries) != 1 || delta.Entries[0].Content != "continued" || delta.After == page.After || !slices.Equal(slices.DeleteFunc(reads, func(n int64) bool { return n == 0 }), []int64{1}) {
		t.Fatalf("delta = %+v, reads %v", delta, reads)
	}
	older := fetch(page.Before, "", 3)
	oldest := fetch(older.Before, "", 3)
	if older.Before == "" || oldest.Before != "" || older.Reset || oldest.Reset || !reflect.DeepEqual(slices.Concat(oldest.Entries, older.Entries, page.Entries), all) {
		t.Fatal("page boundary skipped or duplicated a row")
	}
	for range 4 {
		s.SetRunID(NewID())
		seed(t, s, userEntry(t, "offline"))
	}
	if p := fetch("", delta.After, 2); !p.Reset || len(p.Entries) != 2 || p.Before == "" {
		t.Fatalf("long gap = %+v", p)
	}
	if err := s.Clear(t.Context()); err != nil {
		t.Fatal(err)
	}
	if p := fetch("", delta.After, 2); !p.Reset || len(p.Entries) != 0 {
		t.Fatalf("cleared = %+v", p)
	}
	seed(t, s, userEntry(t, "fresh"))
	for _, p := range []MessagePage{fetch("", delta.After, 2), fetch(page.Before, "", 2)} {
		if !p.Reset || len(p.Entries) != 1 || p.Entries[0].Content != "fresh" {
			t.Fatalf("stale cursor = %+v", p)
		}
	}
	if _, err := db.NewDelete().Model((*appendPointRow)(nil)).Where("session_id = ?", sess.ID).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.MessagePage(t.Context(), sess, "", "", 2); !errors.Is(err, errMissingAppendPoint) {
		t.Fatalf("missing tip: %v", err)
	}
}

func TestMessagePageResetsProjectionThenResumes(t *testing.T) {
	db := newTestDB(t)
	sessions := NewSessionStore(db)
	sess := &Session{ID: NewID(), OwnerID: LocalUserID, Name: "chat"}
	if err := sessions.Create(t.Context(), sess); err != nil {
		t.Fatal(err)
	}
	s := NewEntryStoreFor(db, sess.Ref())
	root := userEntry(t, "root")
	root.ID = "root"
	s.SetRunID(NewID())
	seed(t, s, root)
	s.SetRunID(NewID())
	seed(t, s, assistantEntry(t, "old"))
	page := func(before, after string) MessagePage {
		t.Helper()
		p, err := sessions.MessagePage(t.Context(), sess, before, after, 1)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	checkFull := func(p MessagePage) {
		t.Helper()
		all, err := s.GetEntries(t.Context())
		if err != nil || !p.Reset || p.Before != "" || !reflect.DeepEqual(p.Entries, all) {
			t.Fatalf("reset: got %+v, want %+v, err %v", p, all, err)
		}
	}
	initial := page("", "")
	if err := s.Branch(t.Context(), root.ID); err != nil {
		t.Fatal(err)
	}
	checkFull(page(initial.Before, ""))
	p := page("", initial.After)
	checkFull(p)
	appendOne := func() {
		t.Helper()
		s.SetRunID(NewID())
		seed(t, s, assistantEntry(t, "new"))
		p = page("", p.After)
		if p.Reset || len(p.Entries) != 1 || !p.Entries[0].OnPath || p.Entries[0].Content != "new" {
			t.Fatalf("failed to resume: %+v", p)
		}
	}
	appendOne()
	foldAway(t, s, root.ID)
	p = page("", p.After)
	checkFull(p)
	appendOne()
	if err := s.AppendCallDisplayUpdate(t.Context(), "call", agents.ItemDisplay{Text: "amended"}); err != nil {
		t.Fatal(err)
	}
	p = page("", p.After)
	checkFull(p)
	appendOne()
	for range 2 {
		call := rawEntry(t, `{"type":"function_call","name":"read","call_id":"call","arguments":"{}"}`)
		call.Display = &agents.ItemDisplay{Kind: agents.DisplayToolCall, CallID: "call"}
		seed(t, s, call)
		p = page("", p.After)
		checkFull(p)
		appendOne()
	}
}

func TestMessagePageFoldsUpdatesAcrossWindows(t *testing.T) {
	ctx := t.Context()
	db := newTestDB(t)
	var reads historyBodyReads
	sessions := NewSessionStore(db.WithQueryHook(&reads))
	sess := &Session{ID: NewID(), OwnerID: LocalUserID, Name: "chat"}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatal(err)
	}
	s := NewEntryStoreFor(db, sess.Ref())
	page := func(before, after string) MessagePage {
		t.Helper()
		reads = nil
		p, err := sessions.MessagePage(ctx, sess, before, after, 1)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if err := s.AppendCallDisplayUpdate(ctx, "call", agents.ItemDisplay{Text: "approved"}); err != nil {
		t.Fatal(err)
	}
	empty := page("", "")
	if empty.After == "empty" || len(empty.Entries) != 0 || empty.Before != "" {
		t.Fatalf("update only: %+v", empty)
	}
	call := rawEntry(t, `{"type":"function_call","name":"read","call_id":"call","arguments":"{}"}`)
	call.Display = &agents.ItemDisplay{Kind: agents.DisplayToolCall, CallID: "call"}
	seed(t, s, call)
	first := page("", empty.After)
	if !first.Reset || len(first.Entries) != 1 || first.Entries[0].Content != "approved" {
		t.Fatalf("update before target: %+v", first)
	}
	for range 20 {
		seed(t, s, userEntry(t, "ordinary"))
	}
	s.SetRunID(NewID())
	update, err := session.NewUpdateEntry(first.Entries[0].EntryID, agents.ItemDisplay{Title: "reviewed"})
	if err != nil {
		t.Fatal(err)
	}
	seed(t, s, userEntry(t, "retry"), update, call)
	tail := page("", "")
	if len(tail.Entries) != 2 || tail.Before == "" || tail.Entries[1].Content != "approved" {
		t.Fatalf("tail: %+v", tail)
	}
	for _, n := range reads {
		if n > 4 {
			t.Fatalf("read the transcript for a two-message run: %v", reads)
		}
	}
	s.SetRunID(NewID())
	seed(t, s, assistantEntry(t, "done"))
	last := page("", tail.After)
	if last.Reset || len(last.Entries) != 1 {
		t.Fatalf("delta: %+v", last)
	}
	update, err = session.NewUpdateEntry(first.Entries[0].EntryID, agents.ItemDisplay{Title: "revised"})
	if err != nil {
		t.Fatal(err)
	}
	seed(t, s, update)
	p := page("", last.After)
	if !p.Reset || p.Before == "" || len(p.Entries) != 1 || p.After == last.After {
		t.Fatalf("trailing update: %+v", p)
	}
	if delta := page("", p.After); delta.Reset || len(delta.Entries) != 0 || delta.After != p.After {
		t.Fatalf("repeated reset: %+v", delta)
	}
	got := p.Entries
	for p.Before != "" {
		p = page(p.Before, "")
		if p.Reset || len(p.Entries) == 0 || len(got) > 24 {
			t.Fatalf("older: %+v", p)
		}
		got = slices.Concat(p.Entries, got)
	}
	all, err := s.GetEntries(ctx)
	if err != nil || !reflect.DeepEqual(got, all) {
		t.Fatalf("paged updates differ from full projection: %d vs %d, err %v", len(got), len(all), err)
	}
}

func TestSQLiteMessageUpdatesUseProjectionIndex(t *testing.T) {
	db, err := NewSQLiteDB("file:" + NewID() + "?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := CreateSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	s := NewEntryStoreFor(db, session.Direct(NewID()))
	var plan []struct {
		ID, Parent, Notused int
		Detail              string
	}
	if err := db.NewRaw("EXPLAIN QUERY PLAN ?", s.messageUpdates(db)).Scan(t.Context(), &plan); err != nil {
		t.Fatal(err)
	}
	for _, step := range plan {
		if strings.Contains(step.Detail, "idx_entries_projection") {
			return
		}
	}
	t.Fatalf("expected the partial index for amendments, got %v", plan)
}

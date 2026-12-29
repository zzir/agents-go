package store

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/zzir/agents-go/agents"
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

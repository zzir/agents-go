package store

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
)

func assistantEntry(t *testing.T, text string) session.Entry {
	t.Helper()
	return rawEntryFrom(t, `{"type":"message","role":"assistant","content":[{"type":"output_text","text":`+quoteJSON(text)+`}],"status":"completed"}`,
		agents.Source{Type: agents.SourceModel})
}

func hitTexts(hits []session.Entry) []string {
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = session.RenderItem(h.Item)
	}
	return out
}

// Folded rows are exactly what the search exists for: Entries leaves them
// out of the model's view, SearchHistory reads them back.
func TestSearchHistoryReadsCompactedRows(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	sa := NewEntryStoreFor(db, session.Direct(NewID()))
	seed(t, sa, userEntry(t, "Who wrote the parser?"), assistantEntry(t, "Ada wrote the PARSER."), userEntry(t, "thanks"))
	entries, err := sa.load(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	foldAway(t, sa, entries[0].ID, entries[1].ID)

	// What is left is the kept message and the checkpoint.
	visible, _ := sa.Entries(ctx, session.Cursor{})
	if len(visible) != 2 || visible[0].ID != entries[2].ID || visible[1].Kind != session.EntryKindCompaction {
		t.Fatalf("Entries must leave folded rows out, got %d", len(visible))
	}
	hits, more, err := sa.SearchHistory(ctx, session.HistoryQuery{Query: "parser"})
	if err != nil {
		t.Fatal(err)
	}
	if more || len(hits) != 2 || hits[0].ID != entries[1].ID || hits[1].ID != entries[0].ID {
		t.Fatalf("hits = %v more=%v", hitTexts(hits), more)
	}
	if got, err := sa.Entry(ctx, entries[0].ID); err != nil || got == nil {
		t.Fatalf("a folded row reads by id: %v %v", got, err)
	}
}

// An abandoned branch is not the conversation: its rows never match.
func TestSearchHistoryStaysOnTheActiveBranch(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	sa := NewEntryStoreFor(db, session.Direct(NewID()))
	seed(t, sa, userEntry(t, "question"), assistantEntry(t, "abandoned answer"))
	entries, _ := sa.load(ctx, false)
	if err := session.NewSession(sa).Branch(ctx, entries[0].ID); err != nil {
		t.Fatal(err)
	}
	seed(t, sa, assistantEntry(t, "kept answer"))

	hits, _, err := sa.SearchHistory(ctx, session.HistoryQuery{Query: "answer"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || session.RenderItem(hits[0].Item) != "kept answer" {
		t.Fatalf("hits = %v", hitTexts(hits))
	}
}

// Compare complete hits and pagination against the SDK, including folded history.
func checkHistoryQueries(t *testing.T, sa *EntryStore, queries ...session.HistoryQuery) {
	t.Helper()
	all, err := sa.load(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range queries {
		want, wantMore := session.SearchHistory(all, q)
		got, more, err := sa.SearchHistory(t.Context(), q)
		if err != nil || more != wantMore || !slices.EqualFunc(got, want, session.Entry.Equal) {
			t.Errorf("query %.80q tool %q before %q: got %v more=%v err=%v, SDK got %v more=%v",
				q.Query, q.ToolName, q.Before, hitTexts(got), more, err, hitTexts(want), wantMore)
		}
	}
}

// The SQL narrowing is case-folded and wildcard-safe, and a query the JSON
// encoding would alter falls back to a full read that still matches.
func TestSearchHistoryQueryShapes(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	sa := NewEntryStoreFor(db, session.Direct(NewID()))
	seed(t, sa,
		userEntry(t, "progress: 100% done"),
		userEntry(t, "he said \"hi\" <b>"),
		userEntry(t, "Ünïcode Straße"),
		userEntry(t, "a1b"),
	)
	cases := []struct {
		query string
		want  int
	}{
		{"100%", 1}, {"1%0", 0}, {"DONE", 1},
		{`"hi" <b>`, 1}, {"straße", 1}, {"a_b", 0}, {"a1b", 1},
	}
	for _, c := range cases {
		hits, _, err := sa.SearchHistory(ctx, session.HistoryQuery{Query: c.query})
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != c.want {
			t.Errorf("query %q: %d hits (%v), want %d", c.query, len(hits), hitTexts(hits), c.want)
		}
	}

	seed(t, sa,
		rawEntry(t, `{"role":"user","content":[{"text":"strad"},{"text":"dled"}]}`),
		rawEntry(t, `{"role":"assistant","content":[{"text":"stradd"},{"text":"led"}]}`),
		rawEntry(t, `{"role":"user","content":"a\/b"}`),
		rawEntry(t, `{"role":"user","content":"esc\u0061ped"}`),
		userEntry(t, "KELVIN"),
		userEntry(t, "İstanbul"),
		userEntry(t, "wow!_100%"),
	)
	checkHistoryQueries(t, sa,
		session.HistoryQuery{Query: "STRADDLED", Limit: 1},
		session.HistoryQuery{Query: "straddled", Role: "user"},
		session.HistoryQuery{Query: "a/b"},
		session.HistoryQuery{Query: "escaped"},
		session.HistoryQuery{Query: "kelvin"},
		session.HistoryQuery{Query: "istanbul"},
		session.HistoryQuery{Query: "wow!_100%"},
		session.HistoryQuery{Query: "content"},
		session.HistoryQuery{Query: strings.Repeat("x", 50001)},
	)
}

func TestSearchHistoryPagesAndFiltersTools(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	sa := NewEntryStoreFor(db, session.Direct(NewID()))
	seed(t, sa,
		userEntry(t, "one"),
		rawEntryFrom(t, `{"type":"function_call","call_id":"c1","name":"exec_command","arguments":"{\"cmd\":\"ls\"}"}`, agents.Source{Type: agents.SourceModel}),
		toolOutputEntry(t, "c1", "main.go"),
		rawEntryFrom(t, `{"type":"function_call","call_id":"c2","name":"read_file","arguments":"{}"}`, agents.Source{Type: agents.SourceModel}),
		toolOutputEntry(t, "c2", "package main"),
		userEntry(t, "two"),
		userEntry(t, "three"),
	)
	first, more, err := sa.SearchHistory(ctx, session.HistoryQuery{Role: "user", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !more || strings.Join(hitTexts(first), ",") != "three,two" {
		t.Fatalf("first page = %v more=%v", hitTexts(first), more)
	}
	second, more, err := sa.SearchHistory(ctx, session.HistoryQuery{Role: "user", Limit: 2, Before: first[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	if more || strings.Join(hitTexts(second), ",") != "one" {
		t.Fatalf("second page = %v more=%v", hitTexts(second), more)
	}
	tools, _, err := sa.SearchHistory(ctx, session.HistoryQuery{ToolName: "exec_command"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(hitTexts(tools), ",") != `main.go,exec_command({"cmd":"ls"})` {
		t.Fatalf("tool filter = %v", hitTexts(tools))
	}
	if none, _, _ := sa.SearchHistory(ctx, session.HistoryQuery{Before: "nope"}); len(none) != 0 {
		t.Fatal("an unknown before id matches nothing")
	}
}

// A function call renders as name(arguments): the parentheses are not in the
// stored JSON, so a query carrying one must not be narrowed in SQL.
func TestSearchHistoryFindsRenderedCalls(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	sa := NewEntryStoreFor(db, session.Direct(NewID()))
	seed(t, sa,
		userEntry(t, "look"),
		rawEntryFrom(t, `{"type":"function_call","call_id":"c1","name":"read_file","arguments":"{\"path\":\"main.go\"}"}`, agents.Source{Type: agents.SourceModel}),
		toolOutputEntry(t, "c1", "package main"),
	)
	for _, q := range []string{"read_file(", `read_file({"path"`, `main.go"})`} {
		hits, _, err := sa.SearchHistory(ctx, session.HistoryQuery{Query: q})
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 1 {
			t.Fatalf("query %q: %d hits, want the call (%v)", q, len(hits), hitTexts(hits))
		}
	}
}

func TestSearchHistoryUsesTheActivePrefix(t *testing.T) {
	sa := NewEntryStoreFor(newTestDB(t), session.Direct(NewID()))
	root := userEntry(t, "root")
	root.ID = "root"
	seed(t, sa, root, rawEntry(t, `{"type":"function_call","call_id":"same","name":"abandoned","arguments":"{}"}`))
	if err := sa.Branch(t.Context(), root.ID); err != nil {
		t.Fatal(err)
	}
	seed(t, sa,
		rawEntry(t, `{"type":"function_c\u0061ll","call_id":"same","name":"re\u0061d_file","arguments":"{}"}`),
		toolOutputEntry(t, "same", "earlier output"),
		rawEntry(t, `{"type":"function_call","call_id":"same","name":"later","arguments":"{}"}`),
		toolOutputEntry(t, "same", "later output"),
	)
	all, err := sa.load(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	foldAway(t, sa, all[3].ID, all[4].ID)
	checkHistoryQueries(t, sa,
		session.HistoryQuery{Before: all[1].ID}, // abandoned branch
		session.HistoryQuery{Before: all[2].ID}, // leaf move
		session.HistoryQuery{ToolName: "abandoned"},
		session.HistoryQuery{ToolName: "later", Before: all[5].ID},
		session.HistoryQuery{ToolName: "read_file", Before: all[5].ID, Query: "output"},
		session.HistoryQuery{ToolName: "read_file"},
		session.HistoryQuery{ToolName: "later", Limit: 1},
	)
}

// Count returned bodies, independently of the SQL dialect's quoting.
type historyBodyReads []int64

func (*historyBodyReads) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context {
	return ctx
}
func (reads *historyBodyReads) AfterQuery(_ context.Context, event *bun.QueryEvent) {
	cols, _, _ := strings.Cut(event.Query, " FROM ")
	if strings.Contains(cols, `"entry"`) && event.Result != nil {
		n, _ := event.Result.RowsAffected()
		*reads = append(*reads, n)
	}
}

func TestSearchHistoryPagesOnlyActiveCalls(t *testing.T) {
	ctx := t.Context()
	db := newTestDB(t)
	ref := session.Direct(NewID())
	s := NewEntryStoreFor(db, ref)
	call := func(name string) session.Entry {
		return rawEntry(t, `{"type":"function_call","call_id":"same","name":"`+name+`","arguments":"{}"}`)
	}
	root := userEntry(t, "root")
	root.ID = "root"
	seed(t, s, root, call("abandoned"))
	if err := s.Branch(ctx, root.ID); err != nil {
		t.Fatal(err)
	}
	batch := make([]session.Entry, historyPage)
	for i := range batch {
		batch[i] = call("old")
	}
	seed(t, s, batch...)
	seed(t, s, call("latest"), toolOutputEntry(t, "same", "target"))
	var reads historyBodyReads
	reader := NewEntryStoreFor(db.WithQueryHook(&reads), ref)
	hits, more, err := reader.SearchHistory(ctx, session.HistoryQuery{Query: "target", ToolName: "latest", Limit: 1})
	if err != nil || more || len(hits) != 1 || session.RenderItem(hits[0].Item) != "target" {
		t.Fatalf("hits %v more %v err %v", hitTexts(hits), more, err)
	}
	// Exactly one page plus one active call, then the matching output.
	if !slices.Equal(reads, []int64{historyPage, 1, 1}) {
		t.Fatalf("body reads %v", reads)
	}
}

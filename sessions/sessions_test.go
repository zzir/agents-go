package sessions_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"github.com/uptrace/bun/driver/pgdriver"
	"github.com/uptrace/bun/driver/sqliteshim"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/sessions"
)

func item(text string) agents.InputItem {
	return agents.InputItemsFromText(text)[0]
}

func jsonOf(t *testing.T, it agents.InputItem) string {
	t.Helper()
	b, err := session.MarshalInputItem(it)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// runSessionContract exercises the full Session contract against any backend.
func runSessionContract(t *testing.T, s *sessions.Session) {
	t.Helper()
	ctx := context.Background()

	got, err := session.NewSession(s).ContextItems(ctx, session.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("new session: got %d items, want 0", len(got))
	}

	in := []agents.InputItem{item("a"), item("b"), item("c")}
	if err := session.NewSession(s).AppendItems(ctx, in, agents.Source{}); err != nil {
		t.Fatal(err)
	}

	got, err = session.NewSession(s).ContextItems(ctx, session.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d items, want 3", len(got))
	}
	for i := range in {
		if jsonOf(t, got[i]) != jsonOf(t, in[i]) {
			t.Errorf("item %d: got %s, want %s", i, jsonOf(t, got[i]), jsonOf(t, in[i]))
		}
	}

	// Most recent 2, still oldest-first => b, c.
	got, err = session.NewSession(s).ContextItems(ctx, session.Cursor{Limit: -2})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || jsonOf(t, got[0]) != jsonOf(t, in[1]) || jsonOf(t, got[1]) != jsonOf(t, in[2]) {
		t.Errorf("limit=2 returned wrong items: %v", got)
	}

	if err := s.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ = session.NewSession(s).ContextItems(ctx, session.Cursor{})
	if len(got) != 0 {
		t.Errorf("after clear: got %d items, want 0", len(got))
	}
}

func TestSQLite(t *testing.T) {
	dsn := "file:" + filepath.Join(t.TempDir(), "agents.db")
	db, err := sessions.OpenSQLite(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := sessions.CreateSchema(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	runSessionContract(t, sessions.New(db, "sess-1"))
}

// Two writers on one session must not fork it: reading the append point and
// writing against it are one step, so every entry (bar the first) has exactly
// one child following it and the sequence numbers never collide. The unique
// (session, gen, seq) index is the backstop that would turn a regression here
// into a failed write rather than a silently forked branch.
func TestSQLSession_ConcurrentAppendsDoNotFork(t *testing.T) {
	ctx := context.Background()
	db := sessionTestDB(t)
	s := sessions.New(db, "contested")

	const writers, perWriter = 4, 8
	errc := make(chan error, writers)
	for range writers {
		go func() {
			for range perWriter {
				e, err := session.NewItemEntry(item("x"), agents.Source{})
				if err != nil {
					errc <- err
					return
				}
				if err := s.Append(ctx, e); err != nil {
					errc <- err
					return
				}
			}
			errc <- nil
		}()
	}
	for range writers {
		if err := <-errc; err != nil {
			t.Fatal(err)
		}
	}

	entries, err := s.Entries(ctx, session.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != writers*perWriter {
		t.Fatalf("stored %d entries, want %d", len(entries), writers*perWriter)
	}
	seqs := map[int64]bool{}
	for _, e := range entries {
		if seqs[e.Seq] {
			t.Fatalf("sequence number %d handed out twice", e.Seq)
		}
		seqs[e.Seq] = true
	}
	// A fork shows up as a branch walk that does not cover every entry.
	if path := session.PathToLeaf(entries, session.LeafOf(entries)); len(path) != len(entries) {
		t.Fatalf("the active branch holds %d of %d entries — concurrent appends forked the session", len(path), len(entries))
	}
}

func TestSQLSession_SessionIsolation(t *testing.T) {
	ctx := context.Background()
	db := sessionTestDB(t)
	a, b := sessions.New(db, "a"), sessions.New(db, "b")

	if err := session.NewSession(a).AppendItems(ctx, []agents.InputItem{item("only-a")}, agents.Source{}); err != nil {
		t.Fatal(err)
	}
	got, _ := session.NewSession(b).ContextItems(ctx, session.Cursor{})
	if len(got) != 0 {
		t.Errorf("session b leaked %d items from a", len(got))
	}
}

// New and NewRepo cap a caller-opened SQLite pool at one connection, the
// serialization an append relies on there (spec §2.5e2); another dialect's
// pool is the caller's. No PostgreSQL is dialled: the pool is only configured.
func TestSQLite_WrappingCapsThePoolAtOneConnection(t *testing.T) {
	wraps := map[string]func(*bun.DB){
		"New":     func(db *bun.DB) { _ = sessions.New(db, "sess") },
		"NewRepo": func(db *bun.DB) { _ = sessions.NewRepo(db) },
	}
	for name, wrap := range wraps {
		t.Run(name, func(t *testing.T) {
			sqldb, err := sql.Open(sqliteshim.ShimName, "file:"+filepath.Join(t.TempDir(), "agents.db"))
			if err != nil {
				t.Fatal(err)
			}
			sqldb.SetMaxOpenConns(4)
			lite := bun.NewDB(sqldb, sqlitedialect.New())
			defer lite.Close()
			wrap(lite)
			if got := lite.Stats().MaxOpenConnections; got != 1 {
				t.Errorf("SQLite MaxOpenConnections = %d after %s, want 1", got, name)
			}

			pg := bun.NewDB(sql.OpenDB(pgdriver.NewConnector()), pgdialect.New())
			defer pg.Close()
			pg.SetMaxOpenConns(4)
			wrap(pg)
			if got := pg.Stats().MaxOpenConnections; got != 4 {
				t.Errorf("PostgreSQL MaxOpenConnections = %d after %s, want the caller's 4", got, name)
			}
		})
	}
}

func TestPostgres(t *testing.T) {
	if os.Getenv("AGENTS_TEST_PG_DSN") == "" {
		t.Skip("set AGENTS_TEST_PG_DSN to run PostgreSQL session tests")
	}

	// The same ID in a second fixture must start empty and clear independently.
	db := sessionTestDB(t)
	if db.Dialect().Name() != dialect.PG {
		t.Fatalf("AGENTS_TEST_PG_DSN selected %v instead of PostgreSQL", db.Dialect().Name())
	}
	first := session.NewSession(sessions.New(db, "sess-pg"))
	if err := first.AppendItems(t.Context(), []agents.InputItem{item("keep")}, agents.Source{}); err != nil {
		t.Fatal(err)
	}
	runSessionContract(t, sessions.New(sessionTestDB(t), "sess-pg"))
	got, err := first.ContextItems(t.Context(), session.Cursor{})
	if err != nil || len(got) != 1 || jsonOf(t, got[0]) != jsonOf(t, item("keep")) {
		t.Fatalf("another fixture changed the first session: %v, %v", got, err)
	}
}

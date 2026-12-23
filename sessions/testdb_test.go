package sessions_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/driver/pgdriver"

	"github.com/zzir/agents-go/sessions"
)

// Every factory gets an empty database, even when tests reuse the same IDs.
func testSQLDB(t *testing.T) *bun.DB {
	t.Helper()
	dsn := os.Getenv("AGENTS_TEST_PG_DSN")
	if dsn == "" {
		db, err := sessions.OpenSQLite("file:" + filepath.Join(t.TempDir(), "test.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	}

	schema := "sdk_" + strings.ToLower(rand.Text())
	admin := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	t.Cleanup(func() { _ = admin.Close() })
	if _, err := admin.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("drop test schema: %v", err)
		}
	})

	// Set the search path on every pooled connection, including concurrent writers.
	pool := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn),
		pgdriver.WithConnParams(map[string]any{"search_path": schema})))
	t.Cleanup(func() { _ = pool.Close() })
	return sessions.OpenPostgres(pool)
}

func sessionTestDB(t *testing.T) *bun.DB {
	t.Helper()
	db := testSQLDB(t)
	if err := sessions.CreateSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	return db
}

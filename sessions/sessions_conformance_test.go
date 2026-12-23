package sessions_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/agents/session/sessiontest"
	"github.com/zzir/agents-go/sessions"
)

func TestSQLSessionConformance(t *testing.T) {
	sessiontest.StorageConformance(t, func(t *testing.T) session.Storage {
		t.Helper()
		db, err := sessions.OpenSQLite("file:" + filepath.Join(t.TempDir(), "c.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		if err := sessions.CreateSchema(context.Background(), db); err != nil {
			t.Fatal(err)
		}
		return sessions.New(db, "s1")
	})
}

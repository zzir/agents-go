package sessions_test

import (
	"testing"

	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/agents/session/sessiontest"
	"github.com/zzir/agents-go/sessions"
)

func TestSQLSessionConformance(t *testing.T) {
	sessiontest.StorageConformance(t, func(t *testing.T) session.Storage {
		t.Helper()
		db := sessionTestDB(t)
		return sessions.New(db, "s1")
	})
}

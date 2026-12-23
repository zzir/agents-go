package sessions_test

import (
	"testing"

	"github.com/zzir/agents-go/agents/tasks"
	"github.com/zzir/agents-go/agents/tasks/conformancetest"
)

// The sessions package's TaskStore passes the same behavioral contract as the
// SDK's in-memory store and the server's — one suite, three implementations,
// no drift. The session-generation predicates are this store's own behavior
// on TOP of the contract and keep their tests in tasks_generation_test.go.
func TestSQLTaskStoreConformance(t *testing.T) {
	conformancetest.Run(t, func(t *testing.T) tasks.Store {
		t.Helper()
		return newTaskStore(t)
	})
}

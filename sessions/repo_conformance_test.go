package sessions_test

import (
	"testing"

	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/agents/session/sessiontest"
	"github.com/zzir/agents-go/sessions"
)

func TestSQLRepoConformance(t *testing.T) {
	sessiontest.RepoConformance(t, func(t *testing.T) sessiontest.RepoUnderTest {
		t.Helper()
		db := sessionTestDB(t)
		return sessiontest.RepoUnderTest{
			Repo: sessions.NewRepo(db),
			Direct: func(id string) (*session.Session, error) {
				return session.NewSession(sessions.New(db, id)), nil
			},
		}
	})
}

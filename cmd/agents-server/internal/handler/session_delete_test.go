package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// trustForgettingStopper records which sessions' command trust a delete drops.
func (s *trustForgettingStopper) StopSessionTree(id string) { s.stopped = append(s.stopped, id) }

type trustForgettingStopper struct {
	stopped []string
	noopStopper
	forgot []string
}

func (s *trustForgettingStopper) ForgetSessionTrust(id string) { s.forgot = append(s.forgot, id) }

// Deleting a session drops its exec_command trust grants — in-memory state
// that would otherwise outlive the row until restart.
func TestSessionDeleteForgetsCommandTrust(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.New(t)
	sess := &store.Session{OwnerID: store.LocalUserID, ID: store.NewID(), Name: "s"}
	if err := store.NewSessionStore(db).Create(context.Background(), sess); err != nil {
		t.Fatal(err)
	}
	stopper := &trustForgettingStopper{}
	h := NewSessionHandler(testSessionDeps(db, func(d *SessionDeps) { d.Stopper = stopper }))
	engine := newTestEngine()
	engine.DELETE("/sessions/:id", wrap(h.Delete))

	if w := doJSON(t, engine, http.MethodDelete, "/sessions/"+sess.ID, "", sess.Revision, sess.SetRevision); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	if len(stopper.forgot) != 1 || stopper.forgot[0] != sess.ID {
		t.Fatalf("forgot = %v, want [%s]", stopper.forgot, sess.ID)
	}
}

func TestSessionTreeChangesBeforeConfirmation(t *testing.T) {
	db := testdb.New(t)
	sessions := store.NewSessionStore(db)
	parent := &store.Session{ID: store.NewID(), OwnerID: store.LocalUserID, Name: "draft"}
	child := &store.Session{ID: store.NewID(), OwnerID: parent.OwnerID, Hidden: true}
	for _, s := range []*store.Session{parent, child} {
		if err := sessions.Create(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	stopper := &trustForgettingStopper{}
	h := NewSessionHandler(testSessionDeps(db, func(d *SessionDeps) { d.Stopper = stopper }))
	engine := newTestEngine()
	engine.DELETE("/sessions/:id", wrap(h.Delete))
	taskID := store.NewID()
	if err := store.NewTaskStore(db).Create(t.Context(), &store.Task{ID: taskID, RunID: store.NewID(), ParentSessionID: parent.ID, ChildSessionID: child.ID}); err != nil {
		t.Fatal(err)
	}
	w := doJSON(t, engine, http.MethodDelete, "/sessions/"+parent.ID, "", parent.Revision, parent.SetRevision)
	if w.Code != 409 || len(stopper.forgot) != 0 || len(stopper.stopped) != 0 {
		t.Fatal(w.Code, w.Body)
	}
	if _, err := sessions.Get(t.Context(), child.ID); err != nil {
		t.Fatal(err)
	}
	before, err := sessions.Get(t.Context(), parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.NewTaskStore(db).DeleteByID(t.Context(), taskID); err != nil {
		t.Fatal(err)
	}
	w = doJSON(t, engine, http.MethodDelete, "/sessions/"+parent.ID, "", before.Revision, before.SetRevision)
	if w.Code != 409 || len(stopper.stopped) != 0 {
		t.Fatal(w.Code, w.Body)
	}
}

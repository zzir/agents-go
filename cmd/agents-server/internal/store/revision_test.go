package store

import (
	"errors"
	"testing"
)

func TestCanonicalReview(t *testing.T) {
	id := NewID()
	for _, values := range [][]string{nil, {""}, {"*"}, {id + ".1", id + ".1"}, {id + ".1," + id + ".1"}, {id + ".+1"}, {id + ".01"}, {id + ".0"}, {id + ".-1"}, {id + ".9223372036854775808"}, {"00000000-0000-0000-0000-000000000000.1"}} {
		if _, err := ParseRevision(values); !errors.Is(err, ErrInvalidRevision) {
			t.Errorf("accepted %s", values)
		}
	}
	v := id + ".9007199254740993"
	if r, err := ParseRevision([]string{v}); err != nil || r.String() != v {
		t.Fatal(r, err)
	}
}

// Run under the shared SQLite suite and the focused PostgreSQL selection.
func TestPGReviewedWorkflow(t *testing.T) {
	ctx := t.Context()
	s := NewWorkflowStore(newTestDB(t))
	w := Workflow{OwnerID: NewID(), Name: "draft"}
	if err := s.Create(ctx, &w); err != nil {
		t.Fatal(err)
	}
	r, err := ParseRevision([]string{w.Revision})
	if err != nil || r.Counter != 1 || w.SetRevision == "" {
		t.Fatal(w, err)
	}
	ctx = WithReview(ctx, Review{Target: r})
	results := make(chan error, 2)
	for _, name := range []string{"one", "two"} {
		go func() { results <- s.Update(ctx, w.ID, &Workflow{Name: name, OwnerID: w.OwnerID, Scope: w.Scope}, nil) }()
	}
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, ErrRevisionConflict) {
		t.Fatalf("expected one winner, got %v / %v", a, b)
	}
	got, err := s.Get(ctx, w.ID)
	if err != nil || got.EditVersion != 2 || got.Revision != w.ID+".2" || got.SetRevision != w.SetRevision {
		t.Fatal(got, err)
	}
	if err := s.DeleteOwnedBy(ctx, w.ID, w.OwnerID); !errors.Is(err, ErrRevisionConflict) {
		t.Fatal(err)
	}
}

func TestPGStaleWorkflowCannotAttachTaskOrBindWorkspace(t *testing.T) {
	ctx := t.Context()
	db := newTestDB(t)
	wf, sess := seedRefs(t, db)
	workflows := NewWorkflowStore(db)
	if err := workflows.SetOwner(ctx, wf.ID, sess.OwnerID); err == nil {
		t.Fatal("workflow transfer retained another owner's private agent")
	}
	own := &Workflow{Name: "owned", OwnerID: sess.OwnerID}
	if err := workflows.Create(ctx, own); err != nil {
		t.Fatal(err)
	}
	admission, err := WithWorkflowStart(ctx, sess, own)
	if err != nil {
		t.Fatal(err)
	}
	if err := workflows.Update(ctx, own.ID, &Workflow{Name: "changed", OwnerID: sess.OwnerID}, nil); err != nil {
		t.Fatal(err)
	}
	sessions := NewSessionStore(db)
	if bound, err := sessions.BindWorkspaceIfEmpty(admission, sess.ID, NewID()); bound || !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale binding: %t %v", bound, err)
	}
	task := &Task{ID: NewID(), ParentSessionID: sess.ID, ChildSessionID: NewID(), Kind: TaskKindWorkflow, Status: "working"}
	if err := NewTaskStore(db).Create(admission, task); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale launch: %v", err)
	}
	fresh, err := sessions.Get(ctx, sess.ID)
	if err != nil || fresh.SetRevision != sess.SetRevision || fresh.WorkspaceID != "" {
		t.Fatalf("stale launch changed parent: %v", err)
	}
}

func TestPGWorkflowRollbackCannotDeleteAnotherGeneration(t *testing.T) {
	ctx := t.Context()
	db := newTestDB(t)
	wf, sess := seedRefs(t, db)
	start, err := WithWorkflowStart(ctx, sess, wf)
	if err != nil {
		t.Fatal(err)
	}
	sessions := NewSessionStore(db)
	repo := NewSessionRepoAdapter(sessions, nil)
	other := &Session{ID: NewID(), OwnerID: sess.OwnerID, Hidden: true, Name: "unrelated"}
	if err := sessions.Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{sess.ID, other.ID} {
		if err := repo.Delete(start, id); !errors.Is(err, ErrRevisionConflict) {
			t.Fatalf("unsafe rollback: %v", err)
		}
		if _, err := sessions.Get(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
}

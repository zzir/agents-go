package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/uptrace/bun"
)

// createSandboxRow persists a sandbox under the given id.
// BindWorkspaceIfEmpty refuses a bind whose workspace is gone (the in-write
// existence guard), so binding tests must create what they bind.
func createSandboxRow(t *testing.T, db *bun.DB, id string) {
	t.Helper()
	sb := &Sandbox{ID: id, Name: id, Type: "docker", Config: []byte(`{"host":"ssh://u@h","image":"i"}`)}
	if err := NewSandboxStore(db).Create(context.Background(), sb); err != nil {
		t.Fatalf("create sandbox %s: %v", id, err)
	}
}

// createWorkspaceRow persists a workspace on the given sandbox — a bind's workspace
// must exist (the existence guard mirrors WorkspaceStore.DeleteIfUnreferenced).
func createWorkspaceRow(t *testing.T, db *bun.DB, id, sandboxID string) {
	t.Helper()
	p := &Workspace{ID: id, OwnerID: LocalUserID, SandboxID: sandboxID, Name: id}
	if err := NewWorkspaceStore(db).Create(context.Background(), p); err != nil {
		t.Fatalf("create workspace %s: %v", id, err)
	}
}

// deleting a task's hidden child session directly must remove the owning
// task row too, so no orphan tasks row is left pointing at a deleted session.
func TestSessionDeleteRemovesOwningTask(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	sessions := NewSessionStore(db)
	tasks := NewTaskStore(db)

	parent := &Session{OwnerID: LocalUserID, ID: NewID(), Name: "parent"}
	child := &Session{OwnerID: LocalUserID, ID: NewID(), Name: "child"}
	for _, s := range []*Session{parent, child} {
		if err := sessions.Create(ctx, s); err != nil {
			t.Fatalf("create session: %v", err)
		}
	}
	task := &Task{ID: NewID(), RunID: NewID(), ParentSessionID: parent.ID, ChildSessionID: child.ID, Status: "working"}
	if err := tasks.Create(ctx, task); err != nil {
		t.Fatalf("create task: %v", err)
	}

	// Delete the hidden child session directly (e.g. via the REST endpoint).
	if err := sessions.Delete(ctx, child.ID); err != nil {
		t.Fatalf("delete child: %v", err)
	}
	if _, err := tasks.Get(ctx, task.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("owning task should be gone, got %v", err)
	}
}

// The first run to bind a session to an agent config wins: the binding is what
// a reload reopens the session with, and a later run under a different agent
// must not rewrite it. Binding one that is not there, or binding nothing, is
// not an error — the caller has a run to finish either way.
func TestBindAgentIfEmptyKeepsTheFirstBinding(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	id := ids(t)
	sessions := NewSessionStore(db)

	sess := &Session{OwnerID: LocalUserID, ID: NewID(), Name: "s"}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := sessions.BindAgentIfEmpty(ctx, sess.ID, id("agent-1")); err != nil {
		t.Fatalf("first bind: %v", err)
	}
	if err := sessions.BindAgentIfEmpty(ctx, sess.ID, id("agent-2")); err != nil {
		t.Fatalf("second bind: %v", err)
	}
	got, err := sessions.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.AgentConfigID != id("agent-1") {
		t.Fatalf("session bound to %q, want the first binding %q", got.AgentConfigID, id("agent-1"))
	}

	if err := sessions.BindAgentIfEmpty(ctx, sess.ID, ""); err != nil {
		t.Fatalf("binding nothing: %v", err)
	}
	if err := sessions.BindAgentIfEmpty(ctx, NewID(), id("agent-3")); err != nil {
		t.Fatalf("binding a session that is not there: %v", err)
	}
}

// The first workspace-carrying run permanently binds workspace_id: the binding is
// the session's file system context and must never change under a
// conversation that already touched it. Exactly one caller wins.
func TestBindWorkspaceIfEmptyKeepsTheFirstBinding(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	id := ids(t)
	sessions := NewSessionStore(db)
	createSandboxRow(t, db, id("tg-1"))

	sess := &Session{OwnerID: LocalUserID, ID: NewID(), Name: "s"}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatalf("create: %v", err)
	}

	createWorkspaceRow(t, db, id("p-1"), id("tg-1"))
	createWorkspaceRow(t, db, id("p-2"), id("tg-1"))
	won, err := sessions.BindWorkspaceIfEmpty(ctx, sess.ID, id("p-1"))
	if err != nil || !won {
		t.Fatalf("first bind: won=%v err=%v, want a win", won, err)
	}
	won, err = sessions.BindWorkspaceIfEmpty(ctx, sess.ID, id("p-2"))
	if err != nil || won {
		t.Fatalf("second bind: won=%v err=%v, want a silent loss", won, err)
	}
	got, err := sessions.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.WorkspaceID != id("p-1") {
		t.Fatalf("bound to %q, want the first binding p-1", got.WorkspaceID)
	}

	// Binding nothing and binding a missing session are quiet non-events.
	if won, err := sessions.BindWorkspaceIfEmpty(ctx, sess.ID, ""); err != nil || won {
		t.Fatalf("empty workspace: won=%v err=%v, want a no-op", won, err)
	}
	if won, err := sessions.BindWorkspaceIfEmpty(ctx, NewID(), id("p-1")); err != nil || won {
		t.Fatalf("missing session: won=%v err=%v, want a no-op", won, err)
	}
}

// The reference count behind "may this cached instance be released": one
// workspace, dropping to zero when the last bound session goes.
func TestCountWorkspaceRefs(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	id := ids(t)
	sessions := NewSessionStore(db)
	createSandboxRow(t, db, id("tg-1"))
	createWorkspaceRow(t, db, id("p-1"), id("tg-1"))
	createWorkspaceRow(t, db, id("p-2"), id("tg-1"))
	mk := func(workspaceID string) *Session {
		s := &Session{OwnerID: LocalUserID, ID: NewID(), Name: "s"}
		if err := sessions.Create(ctx, s); err != nil {
			t.Fatalf("create: %v", err)
		}
		if workspaceID != "" {
			if won, err := sessions.BindWorkspaceIfEmpty(ctx, s.ID, workspaceID); err != nil || !won {
				t.Fatalf("bind: won=%v err=%v", won, err)
			}
		}
		return s
	}
	a := mk(id("p-1"))
	mk(id("p-2"))
	mk("")

	if n, err := sessions.CountWorkspaceRefs(ctx, id("p-1")); err != nil || n != 1 {
		t.Fatalf("CountWorkspaceRefs(p-1) = %d, %v; want 1", n, err)
	}
	if n, err := sessions.CountWorkspaceRefs(ctx, NewID()); err != nil || n != 0 {
		t.Fatalf("CountWorkspaceRefs(unknown) = %d, %v; want 0", n, err)
	}
	// An unset binding is stored as NULL, so it is asked for as NULL: "" is
	// the unbound sessions, not a syntax error (PostgreSQL refuses "" as a
	// uuid) and not silently nothing (what SQLite would answer).
	if n, err := sessions.CountWorkspaceRefs(ctx, ""); err != nil || n != 1 {
		t.Fatalf("CountWorkspaceRefs(unbound) = %d, %v; want the one unbound session", n, err)
	}
	if err := sessions.Delete(ctx, a.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if n, err := sessions.CountWorkspaceRefs(ctx, id("p-1")); err != nil || n != 0 {
		t.Fatalf("CountWorkspaceRefs after delete = %d, %v; want 0", n, err)
	}
}

// The in-write existence guard: a bind whose workspace vanished between the caller's
// validation and the write must lose, not point the session at nothing
// forever — the caller's re-plan then reports the workspace as missing.
func TestBindWorkspaceRefusesVanishedTarget(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	sessions := NewSessionStore(db)

	sess := &Session{OwnerID: LocalUserID, ID: NewID(), Name: "s"}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatalf("create: %v", err)
	}
	// No workspace row at all — the delete already landed.
	won, err := sessions.BindWorkspaceIfEmpty(ctx, sess.ID, NewID())
	if err != nil || won {
		t.Fatalf("bind to a vanished workspace: won=%v err=%v, want a quiet loss", won, err)
	}
	if got, _ := sessions.Get(ctx, sess.ID); got.WorkspaceID != "" {
		t.Fatalf("session bound to %q, want unbound", got.WorkspaceID)
	}
}

// Two racing binds settle in SQL: exactly one wins.
func TestBindWorkspaceIfEmptyRace(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	id := ids(t)
	sessions := NewSessionStore(db)
	createSandboxRow(t, db, id("tg-a"))
	createWorkspaceRow(t, db, id("p-a"), id("tg-a"))
	createWorkspaceRow(t, db, id("p-b"), id("tg-a"))

	sess := &Session{OwnerID: LocalUserID, ID: NewID(), Name: "s"}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatalf("create: %v", err)
	}
	results := make(chan bool, 2)
	var wg sync.WaitGroup
	for _, pid := range []string{id("p-a"), id("p-b")} {
		wg.Go(func() {
			won, err := sessions.BindWorkspaceIfEmpty(ctx, sess.ID, pid)
			if err != nil {
				t.Error(err)
			}
			results <- won
		})
	}
	wg.Wait()
	close(results)
	wins := 0
	for won := range results {
		if won {
			wins++
		}
	}
	if wins != 1 {
		t.Fatalf("wins = %d, want exactly one", wins)
	}
}

// The title generator names a session only while it still carries the default
// name: a rename made while it was thinking stands.
func TestNameIfDefaultKeepsAPersonsRename(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	sessions := NewSessionStore(db)
	sess := &Session{OwnerID: LocalUserID, ID: NewID(), Name: DefaultSessionName}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatal(err)
	}
	if won, err := sessions.NameIfDefault(ctx, sess, "Sorting a list"); err != nil || !won {
		t.Fatalf("first naming = %v, %v — want it to land", won, err)
	}
	// A second generator, or one arriving after a rename, loses.
	if won, err := sessions.NameIfDefault(ctx, sess, "Something else"); err != nil || won {
		t.Fatalf("second naming = %v, %v — want it to lose", won, err)
	}
	if err := sessions.UpdateFields(ctx, sess.ID, new("My name"), nil); err != nil {
		t.Fatal(err)
	}
	if won, _ := sessions.NameIfDefault(ctx, sess, "Generated"); won {
		t.Fatal("a generated title must not overwrite a person's name")
	}
	got, _ := sessions.Get(ctx, sess.ID)
	if got.Name != "My name" {
		t.Fatalf("name = %q, want the person's", got.Name)
	}
}

// Delete follows the task tree to any depth — a workflow step's task under a
// hidden session goes with the conversation — but only over LIVE edges: a
// stale task row from an earlier incarnation of the parent names a child id
// that may since have been reused by an unrelated session, and following it
// would delete that session's history.
func TestSessionDeleteCascadesTheWholeTreeOverLiveEdges(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	sessions := NewSessionStore(db)
	tasks := NewTaskStore(db)

	root := &Session{OwnerID: LocalUserID, ID: NewID(), Name: "root"}
	child := &Session{OwnerID: LocalUserID, ID: NewID(), Name: "child", Hidden: true}
	grandchild := &Session{OwnerID: LocalUserID, ID: NewID(), Name: "grandchild", Hidden: true}
	// A session that shares an id with the root's FORMER incarnation's child:
	// the stale row below points at it, but was bound to a generation of the
	// root that no longer exists.
	bystander := &Session{OwnerID: LocalUserID, ID: NewID(), Name: "bystander"}
	for _, s := range []*Session{root, child, grandchild, bystander} {
		if err := sessions.Create(ctx, s); err != nil {
			t.Fatalf("create session: %v", err)
		}
	}
	for _, task := range []*Task{
		{ID: NewID(), RunID: NewID(), ParentSessionID: root.ID, ChildSessionID: child.ID, Status: "completed"},
		{ID: NewID(), RunID: NewID(), ParentSessionID: child.ID, ChildSessionID: grandchild.ID, Status: "completed"},
	} {
		if err := tasks.Create(ctx, task); err != nil {
			t.Fatalf("create task: %v", err)
		}
	}
	// The stale edge: root → bystander, bound to a generation the root never
	// had (what a row left over from a deleted-and-recreated root looks like).
	stale := &Task{ID: NewID(), RunID: NewID(), ParentSessionID: root.ID, ChildSessionID: bystander.ID, Status: "completed"}
	if _, err := db.NewInsert().Model(stale).
		Value("parent_session_gen", "?", "gen-of-a-former-root").
		Value("child_session_gen", genOf, bystander.ID).
		Exec(ctx); err != nil {
		t.Fatalf("insert stale task: %v", err)
	}

	if err := sessions.Delete(ctx, root.ID); err != nil {
		t.Fatalf("delete root: %v", err)
	}
	for _, id := range []string{root.ID, child.ID, grandchild.ID} {
		if _, err := sessions.Get(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("session %s should be gone with the tree, got %v", id, err)
		}
	}
	if _, err := sessions.Get(ctx, bystander.ID); err != nil {
		t.Fatalf("the bystander behind a stale edge must survive: %v", err)
	}
	// The stale row itself goes — it named the deleted root as its parent.
	if _, err := tasks.Get(ctx, stale.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stale task row should be deleted with its parent, got %v", err)
	}
	if err := sessions.Delete(ctx, root.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: want ErrNotFound, got %v", err)
	}
}

// Reassigning a session moves the hidden sessions serving it too — the tree
// has one owner — over live task edges only, and a missing root is not found.
func TestSetOwnerMovesTheWholeTree(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	sessions := NewSessionStore(db)
	tasks := NewTaskStore(db)

	root := &Session{OwnerID: LocalUserID, ID: NewID(), Name: "root"}
	child := &Session{OwnerID: LocalUserID, ID: NewID(), Name: "child", Hidden: true}
	grandchild := &Session{OwnerID: LocalUserID, ID: NewID(), Name: "grandchild", Hidden: true}
	bystander := &Session{OwnerID: LocalUserID, ID: NewID(), Name: "bystander"}
	for _, s := range []*Session{root, child, grandchild, bystander} {
		if err := sessions.Create(ctx, s); err != nil {
			t.Fatalf("create session: %v", err)
		}
	}
	for _, task := range []*Task{
		{ID: NewID(), RunID: NewID(), ParentSessionID: root.ID, ChildSessionID: child.ID, Status: "completed"},
		{ID: NewID(), RunID: NewID(), ParentSessionID: child.ID, ChildSessionID: grandchild.ID, Status: "completed"},
	} {
		if err := tasks.Create(ctx, task); err != nil {
			t.Fatalf("create task: %v", err)
		}
	}
	stale := &Task{ID: NewID(), RunID: NewID(), ParentSessionID: root.ID, ChildSessionID: bystander.ID, Status: "completed"}
	if _, err := db.NewInsert().Model(stale).
		Value("parent_session_gen", "?", "gen-of-a-former-root").
		Value("child_session_gen", genOf, bystander.ID).
		Exec(ctx); err != nil {
		t.Fatalf("insert stale task: %v", err)
	}

	alice := &User{Email: "alice@example.com", Role: RoleMember}
	if _, err := db.NewInsert().Model(alice).Exec(ctx); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if err := sessions.SetOwner(ctx, root.ID, alice.ID); err != nil {
		t.Fatalf("set owner: %v", err)
	}
	for _, id := range []string{root.ID, child.ID, grandchild.ID} {
		if got, err := sessions.Get(ctx, id); err != nil || got.OwnerID != alice.ID {
			t.Fatalf("session %s owner = %v, %v; want %s", id, got, err, alice.ID)
		}
	}
	if got, _ := sessions.Get(ctx, bystander.ID); got.OwnerID != LocalUserID {
		t.Fatalf("the bystander behind a stale edge moved: owner = %s", got.OwnerID)
	}
	if err := sessions.SetOwner(ctx, NewID(), alice.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reassigning a missing session: want ErrNotFound, got %v", err)
	}
}

// The plan phase is addressed by (id, generation): a session recreated under
// a deleted one's id neither reads nor takes the old handle's phase.
func TestPlanningIsKeyedByGeneration(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	sessions := NewSessionStore(db)

	sid := NewID()
	if err := sessions.Create(ctx, &Session{OwnerID: LocalUserID, ID: sid, Name: "first"}); err != nil {
		t.Fatal(err)
	}
	first, err := RefFor(ctx, db, sid)
	if err != nil {
		t.Fatal(err)
	}
	if err := NewEntryStoreFor(db, first).SetSessionPlanning(ctx, true); err != nil {
		t.Fatal(err)
	}
	if got, err := NewEntryStoreFor(db, first).SessionIsPlanning(ctx); err != nil || !got {
		t.Fatalf("first generation planning = %v, %v; want true", got, err)
	}
	if err := sessions.Delete(ctx, sid); err != nil {
		t.Fatal(err)
	}
	if err := sessions.Create(ctx, &Session{OwnerID: LocalUserID, ID: sid, Name: "second"}); err != nil {
		t.Fatal(err)
	}
	second, err := RefFor(ctx, db, sid)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := NewEntryStoreFor(db, first).SessionIsPlanning(ctx); err != nil || got {
		t.Fatalf("stale handle reads planning = %v, %v; want false", got, err)
	}
	if err := NewEntryStoreFor(db, first).SetSessionPlanning(ctx, true); err != nil {
		t.Fatal(err)
	}
	if got, err := NewEntryStoreFor(db, second).SessionIsPlanning(ctx); err != nil || got {
		t.Fatalf("a stale handle's write reached the replacement: planning = %v, %v", got, err)
	}
	if err := NewEntryStoreFor(db, second).SetSessionPlanning(ctx, true); err != nil {
		t.Fatal(err)
	}
	if got, err := NewEntryStoreFor(db, second).SessionIsPlanning(ctx); err != nil || !got {
		t.Fatalf("second generation planning = %v, %v; want true", got, err)
	}
}

// Naming and pinning are metadata: the listing's sort key does not move for
// them, so a renamed or unpinned session stays where its last message left it
// (invariant 76).
func TestMetadataUpdatesKeepTheListingOrder(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	sessions := NewSessionStore(db)
	sess := &Session{OwnerID: LocalUserID, ID: NewID(), Name: DefaultSessionName}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatal(err)
	}
	before, _ := sessions.Get(ctx, sess.ID)
	time.Sleep(2 * time.Millisecond)

	if _, err := sessions.NameIfDefault(ctx, sess, "Generated"); err != nil {
		t.Fatal(err)
	}
	if err := sessions.UpdateFields(ctx, sess.ID, new("Renamed"), nil); err != nil {
		t.Fatal(err)
	}
	pinned := true
	if err := sessions.UpdateFields(ctx, sess.ID, nil, &pinned); err != nil {
		t.Fatal(err)
	}
	pinned = false
	if err := sessions.UpdateFields(ctx, sess.ID, nil, &pinned); err != nil {
		t.Fatal(err)
	}

	after, _ := sessions.Get(ctx, sess.ID)
	if !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("updated_at moved %v -> %v on metadata-only updates", before.UpdatedAt, after.UpdatedAt)
	}
	if after.Name != "Renamed" || after.Pinned {
		t.Fatalf("got name %q pinned %v, want the writes to have landed", after.Name, after.Pinned)
	}
}

func TestClipRunesEndsACutNameWithAnEllipsis(t *testing.T) {
	if got := ClipRunes("short", 40); got != "short" {
		t.Fatalf("short name changed to %q", got)
	}
	long := "研究 inter-session context handoff design and write it up for the team wiki"
	got := ClipName(long)
	if r := []rune(got); len(r) != AutoNameMax || r[len(r)-1] != '…' {
		t.Fatalf("ClipName(long) = %q (%d runes), want %d ending in an ellipsis", got, len(r), AutoNameMax)
	}
	// A cut that lands on a space does not leave it before the ellipsis.
	if got := ClipRunes("abcd efgh", 6); got != "abcd…" {
		t.Fatalf("ClipRunes on a space = %q, want %q", got, "abcd…")
	}
}

func TestNameIfDefaultRequiresSameSession(t *testing.T) {
	ctx := t.Context()
	sessions := NewSessionStore(newTestDB(t))
	sess := &Session{OwnerID: LocalUserID, ID: NewID(), Name: DefaultSessionName}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatal(err)
	}
	for _, stale := range []*Session{{ID: sess.ID, OwnerID: NewID(), Gen: sess.Gen}, {ID: sess.ID, OwnerID: sess.OwnerID, Gen: NewID()}} {
		if won, err := sessions.NameIfDefault(ctx, stale, "late title"); err != nil || won {
			t.Fatalf("accepted stale title: %v %v", won, err)
		}
	}
}

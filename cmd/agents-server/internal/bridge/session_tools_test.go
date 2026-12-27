package bridge

import (
	"strings"
	"testing"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestSessionToolsStartVisibleLocalChild(t *testing.T) {
	ctx := t.Context()
	_, srv := newRecordingModel(t, func(call int, b []byte) []any {
		if call == 1 {
			if strings.Contains(string(b), SpawnToolName) {
				t.Error("session tools advertised delegation without an opt-in")
			}
			for _, name := range []string{"session_list", "session_start", "session_send", "session_stop", "history_read", "history_search"} {
				if !strings.Contains(string(b), name) {
					t.Errorf("missing %s", name)
				}
			}
			return callOutput("start", "session_start", `{"name":"Follow-up","text":"local investigation"}`)
		}
		return sayOutput("complete")
	})
	defer srv.Close()
	r, sess, a := trustFixture(t, srv.URL)
	a.Approval = store.ApprovalGroup{}
	a.Session.SessionTools = true
	if _, err := r.db.NewUpdate().Model(a).Column("session", "approval").WherePK().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	id, err := r.StartRun(sess.ID, a.ID, sess.WorkspaceID, RunInput{Text: "create a new session"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := awaitRunSettled(t, r, id); got != RunCompleted {
		t.Fatal(got)
	}
	var child store.Session
	if err := r.db.NewSelect().Model(&child).Where("derived_from=?", sess.ID).Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if child.Hidden || child.WorkspaceID != sess.WorkspaceID || child.AgentConfigID != a.ID || child.DerivedRoot != id {
		t.Fatal(child)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, busy := r.hub.ActiveRunForSession(child.ID); !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child still running")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n, err := r.db.NewSelect().Table("entries").Where("session_id=?", child.ID).Count(ctx); err != nil || n < 2 {
		t.Fatal(n, err)
	}
}

func TestIMSessionToolsReadBoundary(t *testing.T) {
	ctx := t.Context()
	r, _, a := trustFixture(t, "http://localhost.invalid")
	a.Memory.Tools = true
	a.Approval = store.ApprovalGroup{}
	a.Session.SessionTools = true
	if _, err := r.db.NewUpdate().Model(a).Column("session", "memory").WherePK().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	parent, _ := setupIMThread(t, r, a.ID, "")
	for _, kind := range []string{"same", "other", "ordinary", "hidden", "detached"} {
		curr := *parent
		curr.ID = store.NewID()
		curr.Gen = ""
		curr.Name = kind
		switch kind {
		case "other":
			curr.IMPlaceID = store.NewID()
		case "ordinary":
			curr.Origin = ""
			curr.IMAccountID = ""
			curr.IMPlaceID = ""
			curr.IMKind = ""
		case "hidden":
			curr.Hidden = true
		case "detached":
			curr.IMKind = "detached"
		}
		if err := r.Deps.Sessions.Create(ctx, &curr); err != nil {
			t.Fatal(err)
		}
		if parent.CanReadSession(&curr) != (kind == "same") {
			t.Fatalf("wrong read scope: %s", kind)
		}
	}
	rows, err := r.Deps.Sessions.ListPage(ctx, parent.OwnerID, store.SessionPage{Within: parent, Limit: 30})
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	for _, row := range rows {
		if !parent.CanReadSession(&row) {
			t.Fatal("unexpected row", row)
		}
	}
}

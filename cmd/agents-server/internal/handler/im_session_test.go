package handler

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestSessionListOrigin(t *testing.T) {
	r := statusRig(t)
	chat := &store.Session{ID: store.NewID(), OwnerID: memberUser.ID}
	im := &store.Session{ID: store.NewID(), OwnerID: memberUser.ID, Origin: "im", IMKind: "thread"}
	foreign := &store.Session{ID: store.NewID(), OwnerID: adminUser.ID, Origin: "im", IMKind: "thread"}
	for _, s := range []*store.Session{chat, im, foreign} {
		if err := r.sessions.Create(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		query    string
		chat, im bool
	}{
		{"", true, true},
		{"origin=all", true, true},
		{"origin=chat", true, false},
		{"origin=im", false, true},
	} {
		w := serve(r.engine, as(memberUser, http.MethodGet, "/api/v1/sessions?"+tc.query, ""))
		body := w.Body.String()
		if w.Code != 200 || strings.Contains(body, foreign.ID) || strings.Contains(body, chat.ID) != tc.chat || strings.Contains(body, im.ID) != tc.im {
			t.Errorf("list %q = %d %s", tc.query, w.Code, body)
		}
	}
	for _, origin := range []string{"", "slack"} {
		w := serve(r.engine, as(memberUser, http.MethodGet, "/api/v1/sessions?origin="+origin, ""))
		if w.Code != 400 {
			t.Errorf("origin %q = %d, want 400", origin, w.Code)
		}
	}
	if w := serve(r.engine, as(adminUser, http.MethodGet, "/api/v1/sessions?all=true&origin=im", "")); w.Code != 200 || w.Body.String() != "[]" {
		t.Errorf("admin view included IM sessions: %d %s", w.Code, w.Body)
	}
}

func TestIMSessionBoundaries(t *testing.T) {
	ctx := t.Context()
	r := statusRig(t)
	s := &store.Session{ID: store.NewID(), Name: "private-keyword", OwnerID: memberUser.ID, WorkspaceID: store.NewID(), AgentConfigID: store.NewID(), Origin: "im", IMKind: "thread", IMAccountID: store.NewID(), IMPlaceID: store.NewID()}
	if err := r.sessions.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/sessions/" + s.ID
	for _, url := range []string{"/api/v1/sessions?all=true", "/api/v1/sessions?all=true&q=private-keyword", "/api/v1/approvals"} {
		w := serve(r.engine, as(adminUser, http.MethodGet, url, ""))
		if w.Code != 200 || strings.Contains(w.Body.String(), s.ID) {
			t.Fatalf("admin list %s = %d %s", url, w.Code, w.Body.String())
		}
	}
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, path, ""},
		{http.MethodGet, "/api/v1/sessions?all=true&before=" + s.ID, ""},
		{http.MethodDelete, path, ""},
		{http.MethodPut, path + "/owner", `{"user_id":"` + adminUser.ID + `"}`},
	} {
		w := serve(r.engine, as(adminUser, tc.method, tc.path, tc.body))
		if w.Code != 404 {
			t.Errorf("admin %s %s = %d", tc.method, tc.path, w.Code)
		}
	}
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{http.MethodPatch, path, `{"pinned":true,"name":"renamed"}`, 200},
		{http.MethodPatch, path, `{"workspace_id":"other"}`, 409},
		{http.MethodPost, path + "/branch", `{"entry_id":"x"}`, 409},
		{http.MethodPost, path + "/runs", `{"input":"unexpected"}`, 409},
		{http.MethodPost, path + "/runs", `{"intent":"local","input":""}`, 409},
		{http.MethodPost, "/api/v1/workflows/" + store.NewID() + "/runs", `{"input":"x","session_id":"` + s.ID + `"}`, 400},
	} {
		req := as(memberUser, tc.method, tc.path, tc.body)
		if tc.method == "PATCH" {
			withSnapshot(r.engine, req)
		}
		w := serve(r.engine, req)
		if w.Code != tc.want {
			t.Errorf("owner %s %s = %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
	ms := r.runner.Deps.Memories
	if err := ms.Upsert(ctx, &store.Memory{ScopeKind: "session", ScopeID: s.ID, Gen: s.Gen, Key: "note", Content: "thread note", WrittenBy: "user"}, nil); err != nil {
		t.Fatal(err)
	}
	w := serve(r.engine, as(memberUser, http.MethodPost, path+"/fork", "{}"))
	var fork store.Session
	if err := json.Unmarshal(w.Body.Bytes(), &fork); err != nil || w.Code != 201 || fork.ID == "" || fork.WorkspaceID != "" || fork.Origin != "" || fork.IMPlaceID != "" || fork.IMAccountID != "" {
		t.Fatalf("fork: %d %s", w.Code, w.Body.String())
	}
	fs, err := r.sessions.Get(ctx, fork.ID)
	if err != nil {
		t.Fatal(err)
	}
	if f, err := ms.GetByKey(ctx, store.SessionMemoryScope(fs.Ref()), "note"); err != nil || f.Content != "thread note" {
		t.Fatalf("fork memory %+v %v", f, err)
	}
	if _, err := r.db.NewUpdate().Model(s).Set("im_kind='detached'").WherePK().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"/fork", "/runs"} {
		w := serve(r.engine, as(memberUser, http.MethodPost, path+suffix, `{"intent":"local","input":"new"}`))
		if w.Code != 409 {
			t.Errorf("detached %s = %d", suffix, w.Code)
		}
	}
	w = serve(r.engine, withSnapshot(r.engine, as(memberUser, http.MethodDelete, path, "")))
	if w.Code != 204 {
		t.Fatalf("delete %d %s", w.Code, w.Body.String())
	}
}

func TestIMMemoryVisibilityAndClear(t *testing.T) {
	ctx := t.Context()
	r := statusRig(t)
	a := &store.IMAccount{ID: store.NewID(), OwnerID: memberUser.ID, Name: "bot"}
	place := &store.IMPlace{ID: store.NewID(), AccountID: a.ID, ChannelID: "D", Name: "Private place", DM: true}
	for _, row := range []any{a, place} {
		if _, err := r.db.NewInsert().Model(row).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	h := NewMemoryHandler(r.runner.Deps.Memories, r.sessions, r.runner.Deps.AgentConfigs)
	owner, other := engineAs(memberUser.ID, store.RoleAdmin, h), engineAs(adminUser.ID, store.RoleAdmin, h)
	root := doJSON(t, owner, http.MethodGet, "/memories/scopes", "")
	if root.Code != 200 || !strings.Contains(root.Body.String(), place.ID) || !strings.Contains(root.Body.String(), a.Name) {
		t.Fatalf("owner roots: %d %s", root.Code, root.Body.String())
	}
	if w := doJSON(t, other, http.MethodGet, "/memories/scopes", ""); strings.Contains(w.Body.String(), place.ID) {
		t.Fatalf("foreign roots %s", w.Body.String())
	}
	for _, sc := range []store.MemoryScope{{Kind: "chat", ID: place.ID}, {Kind: "im_agent", ID: a.ID}} {
		if !strings.Contains(root.Body.String(), `"scope_kind":"`+sc.Kind+`"`) {
			t.Fatalf("missing scope %s", sc.Kind)
		}
		var expected []memoryReview
		for _, key := range []string{"a/b", "c"} {
			payload := `{"scope_kind":"` + sc.Kind + `","scope_id":"` + sc.ID + `","key":"` + key + `","content":"secret"}`
			w := doJSON(t, owner, http.MethodPost, "/memories", payload)
			var file MemoryFile
			if err := json.Unmarshal(w.Body.Bytes(), &file); err != nil || w.Code != 201 || file.Memory == nil {
				t.Fatalf("new file %d %s", w.Code, w.Body.String())
			}
			expected = append(expected, memoryReview{Key: key, Revision: file.Version})
			for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
				if rec := doJSON(t, other, method, "/memories/"+file.ID, payload); rec.Code != 404 {
					t.Errorf("foreign %s: %d %s", method, rec.Code, rec.Body.String())
				}
			}
		}
		for i := range 2 {
			payload, _ := json.Marshal(memoryDeleteReq{ScopeKind: sc.Kind, ScopeID: sc.ID, Key: "/", Expected: expected[:i+1]})
			if w := doJSON(t, other, http.MethodPost, "/memories/delete-directory", string(payload)); w.Code != 404 {
				t.Fatalf("other clear=%d", w.Code)
			}
			w := doJSON(t, owner, http.MethodPost, "/memories/delete-directory", string(payload))
			if i == 0 && w.Code != 409 || i == 1 && w.Code != 204 {
				t.Fatalf("clear %d = %d %s", i, w.Code, w.Body.String())
			}
		}
		if files, err := r.runner.Deps.Memories.ListInfo(ctx, sc); err != nil || len(files) > 0 {
			t.Fatalf("remaining %+v %v", files, err)
		}
	}
}

func TestIMPausedDecisionsStayOnTheirRun(t *testing.T) {
	r := statusRig(t)
	ctx := t.Context()
	s := &store.Session{ID: store.NewID(), Name: "mine", OwnerID: memberUser.ID, Origin: "im", IMKind: "thread"}
	if err := r.sessions.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	foreign := &store.Session{ID: store.NewID(), Name: "theirs", OwnerID: adminUser.ID}
	if err := r.sessions.Create(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	pauseOn(t, r, foreign.ID, "same")
	pauseOn(t, r, s.ID, "same")
	waiting, err := r.runner.Deps.PendingApprovals.ListBySession(ctx, s.ID)
	if err != nil || len(waiting) != 1 {
		t.Fatal(err)
	}
	run := waiting[0].RunID
	calls := waiting[0].ParsedToolCalls()
	version := store.NewID()
	calls[0].ApprovalID = version
	waiting[0].ToolCalls, _ = json.Marshal(calls)
	if err := r.runner.Deps.PendingApprovals.Save(ctx, &waiting[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := ownsApproval(ctx, r.runner.Deps.PendingApprovals, r.sessions, memberUser.ID, run, "same", version); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/approvals/same/approve", "/api/v1/approvals/same/reject"} {
		if w := serve(r.engine, as(memberUser, http.MethodPost, path, "{}")); w.Code != 404 {
			t.Errorf("unscoped %s = %d", path, w.Code)
		}
		for _, query := range []string{"?run_id=" + run, "?run_id=" + run + "&approval_id=old"} {
			if w := serve(r.engine, as(memberUser, http.MethodPost, path+query, "{}")); w.Code != 404 {
				t.Errorf("stale %s = %d", path, w.Code)
			}
		}
		if w := serve(r.engine, as(adminUser, http.MethodPost, path+"?run_id="+run+"&approval_id="+version, "{}")); w.Code != 404 {
			t.Errorf("foreign %s = %d", path, w.Code)
		}
	}
	path := "/api/v1/runs/" + run + "/cancel"
	if w := serve(r.engine, as(adminUser, http.MethodPost, path, "")); w.Code != 404 {
		t.Errorf("foreign stop=%d", w.Code)
	}
	if w := serve(r.engine, as(memberUser, http.MethodPost, path, "")); w.Code != 204 {
		t.Errorf("stop after restart=%d %s", w.Code, w.Body.String())
	}
	if rows, err := r.runner.Deps.PendingApprovals.ListBySession(ctx, s.ID); err != nil || len(rows) != 0 {
		t.Fatal("stop left pending approval")
	}
	if rows, err := r.runner.Deps.PendingApprovals.ListBySession(ctx, foreign.ID); err != nil || len(rows) != 1 {
		t.Fatal("foreign approval changed")
	}
}

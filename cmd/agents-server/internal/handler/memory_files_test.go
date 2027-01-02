package handler

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestMemoryFilesByScope(t *testing.T) {
	r, sessions, agents := newMemoryRig(t)
	ctx := t.Context()
	priv := &store.AgentConfig{Name: "Alice's agent", OwnerID: r.aliceID, Scope: store.ScopePrivate}
	if err := agents.Create(ctx, priv); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		engine                       *gin.Engine
		global, hasAgent, editsAgent bool
	}{{r.admin, true, true, false}, {r.alice, false, true, true}, {r.bob, false, false, false}} {
		w := doJSON(t, tc.engine, http.MethodGet, "/memories/scopes", "")
		var roots []MemoryScope
		if err := json.Unmarshal(w.Body.Bytes(), &roots); err != nil || len(roots) < 2 {
			t.Fatalf("scopes: %s, %v", w.Body.String(), err)
		}
		if roots[0].ScopeKind != "global" || roots[0].CanWrite != tc.global || !roots[1].CanWrite || roots[1].ScopeKind != "user" {
			t.Fatalf("permissions: %+v", roots)
		}
		if (len(roots) > 2) != tc.hasAgent || (tc.hasAgent && (roots[2].ScopeID != priv.ID || roots[2].CanWrite != tc.editsAgent || roots[2].CanDelete != tc.editsAgent)) {
			t.Fatalf("agent permissions: %+v", roots)
		}
	}
	sess := &store.Session{ID: store.NewID(), Name: "s", OwnerID: r.aliceID}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatal(err)
	}
	if code, out := r.post(r.alice, `{"scope_kind":"session","scope_id":"`+sess.ID+`","key":"dir/a","content":"mine"}`); code != 201 {
		t.Fatalf("session file: %d %+v", code, out)
	}
	for _, p := range []string{
		"/memories/files?scope_kind=agent&scope_id=" + priv.ID,
		"/memories/files?scope_kind=user&scope_id=" + r.aliceID,
		"/memories/files?scope_kind=session&scope_id=" + sess.ID,
		"/sessions/" + sess.ID + "/memory",
		"/sessions/" + sess.ID + "/memory/dir/a",
	} {
		if w := doJSON(t, r.bob, http.MethodGet, p, ""); w.Code != 404 {
			t.Errorf("foreign read %s = %d", p, w.Code)
		}
	}
	for _, p := range []string{"/memories/files?scope_kind=other", "/memories/files?scope_kind=agent", "/memories/files?scope_kind=global&limit=0"} {
		if w := doJSON(t, r.alice, http.MethodGet, p, ""); w.Code != 400 {
			t.Errorf("invalid query %s = %d", p, w.Code)
		}
	}
	for _, k := range []string{"a/笔记", "b/memo"} {
		if code, out := r.post(r.alice, `{"scope_kind":"user","key":"`+k+`","content":"内容","metadata":"private"}`); code != 201 {
			t.Fatalf("POST %d: %+v", code, out)
		}
	}
	path := "/memories/files?scope_kind=user&limit=1"
	var first MemoryPage
	w := doJSON(t, r.alice, http.MethodGet, path, "")
	if err := json.Unmarshal(w.Body.Bytes(), &first); err != nil || len(first.Files) != 1 || first.Next != "a/笔记" || first.Files[0].Bytes != 6 || first.Files[0].Version == "" || !first.CanWrite || !first.CanDelete || strings.Contains(w.Body.String(), "内容") || strings.Contains(w.Body.String(), "private") {
		t.Fatalf("first page: %s %v", w.Body.String(), err)
	}
	var last MemoryPage
	w = doJSON(t, r.alice, http.MethodGet, path+"&after="+url.QueryEscape(first.Next), "")
	if err := json.Unmarshal(w.Body.Bytes(), &last); err != nil || len(last.Files) != 1 || last.Next != "" || last.Files[0].Key != "b/memo" {
		t.Fatalf("last page: %s %v", w.Body.String(), err)
	}
	var file MemoryFile
	w = doJSON(t, r.alice, http.MethodGet, "/memories/"+first.Files[0].ID, "")
	if err := json.Unmarshal(w.Body.Bytes(), &file); err != nil || file.Memory == nil || file.Content != "内容" || file.Version != first.Files[0].Version {
		t.Fatalf("file: %s %v", w.Body.String(), err)
	}
}

func TestMemoryConditionalChanges(t *testing.T) {
	r, _, _ := newMemoryRig(t)
	create := func(key string) (string, memory.Version) {
		t.Helper()
		body := `{"scope_kind":"user","key":"` + key + `","content":"original"}`
		code, out := r.post(r.alice, body)
		if code != 201 {
			t.Fatalf("create: %d %+v", code, out)
		}
		if code, _ := r.post(r.alice, body); code != 409 {
			t.Fatalf("create again: %d", code)
		}
		return out["id"].(string), memory.Version{Key: key, Version: out["revision"].(string)}
	}
	id, a := create("notes/a")
	_, sibling := create("notes-other/b")
	path := "/memories/" + id
	update := func(key, version string, status int) MemoryFile {
		t.Helper()
		w := doJSON(t, r.alice, http.MethodPut, path, `{"scope_kind":"user","key":"`+key+`","content":"edited"}`, version)
		if w.Code != status {
			t.Fatalf("update %q: %d %s", key, w.Code, w.Body.String())
		}
		var file MemoryFile
		if status == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &file); err != nil || file.Memory == nil || file.Content != "edited" || file.Key != key || file.Version == version || path != "/memories/"+file.ID {
				t.Fatalf("rename: %s %v", w.Body.String(), err)
			}
		}
		return file
	}
	update(sibling.Key, a.Version, 409)
	moved := update("notes/z", a.Version, 200)
	update("notes/a", a.Version, 409)
	if w := doJSON(t, r.alice, http.MethodDelete, path, "", a.Version); w.Code != 409 {
		t.Fatalf("stale delete: %d", w.Code)
	}
	directory := func(key string, expected []memory.Version, status int) {
		t.Helper()
		var entries []memoryReview
		for _, item := range expected {
			entries = append(entries, memoryReview{Key: item.Key, Revision: item.Version})
		}
		body, _ := json.Marshal(memoryDeleteReq{ScopeKind: "user", Key: key, Expected: entries})
		w := doJSON(t, r.alice, http.MethodPost, "/memories/delete-directory", string(body))
		if w.Code != status {
			t.Fatalf("delete %q: %d %s", key, w.Code, w.Body.String())
		}
	}
	dir := []memory.Version{{Key: moved.Key, Version: moved.Version}}
	directory("notes/", nil, 400)
	directory("/", dir, 400)
	_, b := create("notes/b")
	directory("notes/", dir, 409)
	dir = append(dir, b)
	next := update("notes/z", moved.Version, 200)
	directory("notes/", dir, 409)
	dir[0].Version = next.Version
	directory("notes/", dir, 204)
	w := doJSON(t, r.alice, http.MethodGet, "/memories/files?scope_kind=user", "")
	var page MemoryPage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || len(page.Files) != 1 || page.Files[0].Key != sibling.Key || page.Files[0].Version != sibling.Version {
		t.Fatalf("remaining files: %s, %v", w.Body.String(), err)
	}
}

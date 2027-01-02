package handler

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// TestRestContract locks the REST API conventions: 404 for writes against
// missing resources, 204 for deletes, PATCH partial updates returning the
// resource, and the {"error": {code, message}} envelope.
func TestRestContract(t *testing.T) {
	testdb.SkipOnPostgres(t)
	gin.SetMode(gin.TestMode)
	db := testdb.New(t)
	sessions := store.NewSessionStore(db)
	sh := NewSessionHandler(testSessionDeps(db, func(d *SessionDeps) { d.Sessions = sessions }))
	ah := testAgentConfigHandler(db)

	engine := newTestEngine()
	engine.POST("/sessions", wrap(sh.Create))
	engine.GET("/sessions/:id", wrap(sh.Get))
	engine.PATCH("/sessions/:id", wrap(sh.Patch))
	engine.DELETE("/sessions/:id", wrap(sh.Delete))
	engine.POST("/agents", wrap(ah.Create))
	engine.PUT("/agents/:id", wrap(ah.Update))
	engine.DELETE("/agents/:id", wrap(ah.Delete))

	// Writes against a missing resource are 404 with the error envelope.
	w := doJSON(t, engine, http.MethodPut, "/agents/nope", `{"skills":[],"name":"x","model":"gpt-4o"}`)
	if w.Code != http.StatusNotFound {
		t.Errorf("PUT missing agent: got %d, want 404 (body %s)", w.Code, w.Body.String())
	}
	// Literal bytes, not a re-marshalled protocol.ErrorResponse — the wire
	// shape is the contract, and comparing the envelope against itself would
	// survive a renamed field. server/auth_test.go pins the same bytes for the
	// 401/404s that package writes itself.
	const wantEnvelope = `{"error":{"code":"not_found","message":"not found"}}`
	if got := strings.TrimSpace(w.Body.String()); got != wantEnvelope {
		t.Errorf("error envelope = %s, want %s", got, wantEnvelope)
	}
	if w := doJSON(t, engine, http.MethodDelete, "/agents/nope", ""); w.Code != http.StatusNotFound {
		t.Errorf("DELETE missing agent: got %d, want 404", w.Code)
	}

	// Create a session, PATCH name+pin, delete with 204.
	w = doJSON(t, engine, http.MethodPost, "/sessions", `{"name":"s1"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("create session: %d", w.Code)
	}
	// A fresh session has no sandbox binding — the omitempty fields must be
	// absent, not empty strings, or clients would treat "" as a binding.
	if body := w.Body.String(); strings.Contains(body, "sandbox_id") || strings.Contains(body, "work_dir") {
		t.Errorf("created session leaks empty binding fields: %s", body)
	}
	var sess struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &sess)

	w = reviewedJSON(t, engine, http.MethodPatch, "/sessions/"+sess.ID, `{"pinned":true}`)
	if w.Code != http.StatusOK {
		t.Fatalf("patch session: %d %s", w.Code, w.Body.String())
	}
	var patched struct {
		Name   string `json:"name"`
		Pinned bool   `json:"pinned"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &patched)
	if !patched.Pinned || patched.Name != "s1" {
		t.Errorf("patch should pin and keep name, got %+v", patched)
	}

	// PATCH with empty name is a validation error.
	if w := reviewedJSON(t, engine, http.MethodPatch, "/sessions/"+sess.ID, `{"name":""}`); w.Code != http.StatusBadRequest {
		t.Errorf("patch empty name: got %d, want 400", w.Code)
	}

	if w := reviewedJSON(t, engine, http.MethodDelete, "/sessions/"+sess.ID, ""); w.Code != http.StatusNoContent {
		t.Errorf("delete session: got %d, want 204", w.Code)
	}
	if w := reviewedJSON(t, engine, http.MethodDelete, "/sessions/"+sess.ID, ""); w.Code != http.StatusNotFound {
		t.Errorf("re-delete session: got %d, want 404", w.Code)
	}

	// Update validation parity: PUT with empty name is rejected before
	// touching the store.
	w = doJSON(t, engine, http.MethodPost, "/agents", `{"skills":[],"name":"a1","model":"gpt-4o"}`)
	var agent struct {
		Revision string
		ID       string `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &agent)
	if w := doJSON(t, engine, http.MethodPut, "/agents/"+agent.ID, `{"skills":[],"name":""}`, agent.Revision); w.Code != http.StatusBadRequest {
		t.Errorf("PUT empty agent name: got %d, want 400", w.Code)
	}
}

// A fork inherits the source's sandbox binding verbatim — it continues the
// same conversation over the same file system context, with no CAS of its own.
func TestForkCopiesSandboxBinding(t *testing.T) {
	testdb.SkipOnPostgres(t)
	gin.SetMode(gin.TestMode)
	db := testdb.New(t)
	sessions := store.NewSessionStore(db)
	// BindWorkspaceIfEmpty refuses a workspace with no row.
	sandboxID := mkSandboxRow(t, db)
	sh := NewSessionHandler(testSessionDeps(db, func(d *SessionDeps) { d.Sessions = sessions }))

	engine := newTestEngine()
	engine.POST("/sessions", wrap(sh.Create))
	engine.POST("/sessions/:id/fork", wrap(sh.Fork))

	w := doJSON(t, engine, http.MethodPost, "/sessions", `{"name":"src"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("create session: %d", w.Code)
	}
	var src struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &src)
	if err := store.NewWorkspaceStore(db).Create(t.Context(), &store.Workspace{ID: "p-1", OwnerID: store.LocalUserID, SandboxID: sandboxID, Name: "p-1"}); err != nil {
		t.Fatal(err)
	}
	if won, err := sessions.BindWorkspaceIfEmpty(t.Context(), src.ID, "p-1"); err != nil || !won {
		t.Fatalf("bind: won=%v err=%v", won, err)
	}

	w = doJSON(t, engine, http.MethodPost, "/sessions/"+src.ID+"/fork", `{}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("fork: %d %s", w.Code, w.Body.String())
	}
	var forked struct {
		WorkspaceID string `json:"workspace_id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &forked)
	if forked.WorkspaceID != "p-1" {
		t.Fatalf("fork binding = %q, want the source's p-1", forked.WorkspaceID)
	}
}

// A session's workspace_id binding is immutable: PATCH carries
// no binding fields, so a request naming one changes nothing — switching
// workspaces means starting (or forking into) another session.
func TestPatchCannotMoveBinding(t *testing.T) {
	testdb.SkipOnPostgres(t)
	gin.SetMode(gin.TestMode)
	db := testdb.New(t)
	sessions := store.NewSessionStore(db)
	sandboxID := mkSandboxRow(t, db)
	sh := NewSessionHandler(testSessionDeps(db, func(d *SessionDeps) { d.Sessions = sessions }))

	engine := newTestEngine()
	engine.POST("/sessions", wrap(sh.Create))
	engine.GET("/sessions/:id", wrap(sh.Get))
	engine.PATCH("/sessions/:id", wrap(sh.Patch))

	w := doJSON(t, engine, http.MethodPost, "/sessions", `{"name":"s"}`)
	var sess struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &sess)

	if err := store.NewWorkspaceStore(db).Create(t.Context(), &store.Workspace{ID: "p-1", OwnerID: store.LocalUserID, SandboxID: sandboxID, Name: "p-1"}); err != nil {
		t.Fatal(err)
	}
	if won, err := sessions.BindWorkspaceIfEmpty(t.Context(), sess.ID, "p-1"); err != nil || !won {
		t.Fatalf("bind: won=%v err=%v", won, err)
	}
	w = reviewedJSON(t, engine, http.MethodPatch, "/sessions/"+sess.ID, `{"name":"renamed","workspace_id":"elsewhere"}`)
	if w.Code != 400 {
		t.Fatalf("accepted workspace echo: %d %s", w.Code, w.Body)
	}
	w = reviewedJSON(t, engine, http.MethodPatch, "/sessions/"+sess.ID, `{"name":"renamed"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", w.Code, w.Body.String())
	}
	var patched struct {
		Name        string `json:"name"`
		WorkspaceID string `json:"workspace_id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &patched)
	if patched.Name != "renamed" {
		t.Fatalf("rename lost: %q", patched.Name)
	}
	if patched.WorkspaceID != "p-1" {
		t.Fatalf("binding moved to %q, want p-1 untouched", patched.WorkspaceID)
	}
}

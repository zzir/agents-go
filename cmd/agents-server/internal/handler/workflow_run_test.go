package handler

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestWorkflowRefusesTaskSessionBeforeBinding(t *testing.T) {
	r := authzRig(t)
	ctx := t.Context()
	wf := &store.Workflow{Name: "build", OwnerID: memberUser.ID}
	if err := store.NewWorkflowStore(r.db).Create(ctx, wf); err != nil {
		t.Fatal(err)
	}
	ws := &store.Workspace{OwnerID: memberUser.ID, SandboxID: mkSandboxRow(t, r.db), Name: "files"}
	if err := store.NewWorkspaceStore(r.db).Create(ctx, ws); err != nil {
		t.Fatal(err)
	}
	task := &store.Session{ID: store.NewID(), OwnerID: memberUser.ID, Name: "task", Hidden: true}
	if err := r.sessions.Create(ctx, task); err != nil {
		t.Fatal(err)
	}
	body := `{"session_id":"` + task.ID + `","workspace_id":"` + ws.ID + `","input":"go"}`
	req := as(memberUser, http.MethodPost, "/api/v1/workflows/"+wf.ID+"/runs", body)
	req.Header.Set("Expected-Revision", wf.Revision)
	rec := serve(r.engine, req)
	got, err := r.sessions.Get(ctx, task.ID)
	if err != nil || rec.Code != http.StatusBadRequest || got.WorkspaceID != "" {
		t.Fatalf("rejected workflow changed binding: %d %s, session = %+v, error = %v", rec.Code, rec.Body, got, err)
	}
}

// A workflow start the hub refuses answers what every other start does — 409
// for a session mid-delete, 503 for a draining server — never a 500.
func TestWorkflowRunAnswersTheHubsRefusals(t *testing.T) {
	r := authzRig(t)
	ctx := context.Background()
	pv := &store.Provider{Name: "endpoint", APIKey: "k", BaseURL: "http://127.0.0.1:1", OwnerID: memberUser.ID}
	if err := store.NewProviderStore(r.db).Create(ctx, pv); err != nil {
		t.Fatal(err)
	}
	ac := &store.AgentConfig{Name: "worker", Model: "gpt-test", ProviderID: pv.ID, OwnerID: memberUser.ID}
	if err := store.NewAgentConfigStore(r.db).Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	wf := &store.Workflow{Name: "build", OwnerID: memberUser.ID,
		Steps: store.WorkflowSteps{{ID: store.NewID(), Name: "one", AgentConfigID: ac.ID, Prompt: "p"}}}
	if err := store.NewWorkflowStore(r.db).Create(ctx, wf); err != nil {
		t.Fatal(err)
	}
	sess := &store.Session{OwnerID: memberUser.ID, ID: store.NewID(), Name: "mine"}
	if err := r.sessions.Create(ctx, sess); err != nil {
		t.Fatal(err)
	}
	run := func() (int, string) {
		req := as(memberUser, http.MethodPost, "/api/v1/workflows/"+wf.ID+"/runs", `{"session_id":"`+sess.ID+`","input":"go"}`)
		req.Header.Set("Expected-Revision", wf.Revision)
		rec := serve(r.engine, req)
		return rec.Code, rec.Body.String()
	}

	r.runner.StopSessionTree(sess.ID) // the delete cascade has begun
	if code, body := run(); code != http.StatusConflict || !strings.Contains(body, "being deleted") {
		t.Fatalf("run into a session mid-delete = %d %s, want 409 naming the delete", code, body)
	}
	r.runner.EndSessionDelete(sess.ID)

	drain, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	r.runner.Shutdown(drain)
	if code, body := run(); code != http.StatusServiceUnavailable {
		t.Fatalf("run into a draining server = %d %s, want 503", code, body)
	}
}

func TestWorkflowRunRejectsAdminReadingForeignPrivateWorkflow(t *testing.T) {
	r := authzRig(t)
	ctx := t.Context()
	wf := &store.Workflow{Name: "private", OwnerID: memberUser.ID}
	if err := store.NewWorkflowStore(r.db).Create(ctx, wf); err != nil {
		t.Fatal(err)
	}
	sess := &store.Session{ID: store.NewID(), OwnerID: adminUser.ID, Name: "owned"}
	if err := r.sessions.Create(ctx, sess); err != nil {
		t.Fatal(err)
	}
	req := as(adminUser, http.MethodPost, "/api/v1/workflows/"+wf.ID+"/runs", `{"session_id":"`+sess.ID+`","workspace_id":"`+store.NewID()+`"}`)
	req.Header.Set("Expected-Revision", wf.Revision)
	rec := serve(r.engine, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("run by admin: %d %s", rec.Code, rec.Body)
	}
}

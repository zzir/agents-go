package handler

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestPGWorkflowReviewAndCascade(t *testing.T) {
	r := authzRig(t)
	ctx := t.Context()
	agent := store.AgentConfig{Name: "worker", Model: "test", OwnerID: memberUser.ID}
	if err := store.NewAgentConfigStore(r.db).Create(ctx, &agent); err != nil {
		t.Fatal(err)
	}
	body := `{"name":"example","description":"one","steps":[{"prompt":"one","agent_config_id":"` + agent.ID + `"}]}`
	path := "/api/v1/workflows"
	write := func(method, p string, want int, revisions ...string) store.Workflow {
		input := body
		if method == http.MethodDelete {
			input = ""
		}
		req := as(memberUser, method, p, input)
		for i, v := range revisions {
			req.Header.Set([]string{"Expected-Revision", "Expected-Set-Revision"}[i], v)
		}
		rec := serve(r.engine, req)
		if rec.Code != want {
			t.Fatalf("%s %d: %s", method, rec.Code, rec.Body)
		}
		if want == 409 && !strings.Contains(rec.Body.String(), "revision_conflict") {
			t.Fatal(rec.Body)
		}
		var row store.Workflow
		if want == 200 || want == 201 {
			if err := json.Unmarshal(rec.Body.Bytes(), &row); err != nil {
				t.Fatal(err)
			}
		}
		return row
	}
	first := write(http.MethodPost, path, 201)
	path += "/" + first.ID
	write(http.MethodPut, path, 400)
	second := write(http.MethodPut, path, 200, first.Revision)
	if second.Revision != first.ID+".2" || second.Name != "example" {
		t.Fatal(second)
	}
	write(http.MethodPut, path, 409, first.Revision)
	write(http.MethodDelete, path, 400, second.Revision)
	sess := store.Session{ID: store.NewID(), OwnerID: memberUser.ID, Name: "destination"}
	if err := r.sessions.Create(ctx, &sess); err != nil {
		t.Fatal(err)
	}
	triggers := store.NewTriggerStore(r.db)
	tr := store.Trigger{Target: store.TriggerTargetWorkflow, WorkflowID: first.ID, SessionID: sess.ID, Kind: store.TriggerKindWebhook, Secret: "initial"}
	if err := triggers.Create(ctx, &tr); err != nil {
		t.Fatal(err)
	}
	write(http.MethodDelete, path, 409, second.Revision, second.SetRevision)
	current, err := store.NewWorkflowStore(r.db).Get(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := triggers.SetSecret(ctx, tr.ID, "rotated"); err != nil {
		t.Fatal(err)
	}
	write(http.MethodDelete, path, 409, current.Revision, current.SetRevision)
	if got, err := triggers.Get(ctx, tr.ID); err != nil || got.Secret != "rotated" || got.Revision == tr.Revision {
		t.Fatal("unexpected trigger snapshot", err)
	}
	latest, err := store.NewWorkflowStore(r.db).Get(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	write(http.MethodDelete, path, 204, latest.Revision, latest.SetRevision)
}

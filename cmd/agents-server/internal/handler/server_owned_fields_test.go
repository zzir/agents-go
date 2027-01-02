package handler

import (
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/guardrails"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestCreateRejectsClientIDAndCreatedAt(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.New(t)
	agents := store.NewAgentConfigStore(db)
	grStore := store.NewGuardrailStore(db)
	engine := newTestEngine()
	engine.POST("/agents", wrap(testAgentConfigHandler(db).Create))
	engine.POST("/guardrails", wrap(NewGuardrailHandler(grStore, guardrails.NewResolver(grStore)).Create))
	engine.POST("/workflows", wrap(NewWorkflowHandler(store.NewWorkflowStore(db), agents, store.NewSessionStore(db), nil).Create))

	stepAgent := &store.AgentConfig{Name: "step", Model: "m", OwnerID: store.LocalUserID}
	if err := agents.Create(t.Context(), stepAgent); err != nil {
		t.Fatal(err)
	}
	const claimed = `"id":"11111111-1111-4111-8111-111111111111","created_at":"2001-01-01T00:00:00Z"`
	for path, body := range map[string]string{
		"/agents":     `{` + claimed + `,"name":"a","model":"m"}`,
		"/guardrails": `{` + claimed + `,"name":"g","stages":["input"],"mode":"regex","config":{"pattern":"x"}}`,
		"/workflows":  `{` + claimed + `,"name":"w","description":"d","steps":[{"agent_config_id":"` + stepAgent.ID + `","prompt":"p"}]}`,
	} {
		w := doJSON(t, engine, http.MethodPost, path, body)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("accepted server fields on %s: %d", path, w.Code)
		}
	}
}

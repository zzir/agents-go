package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge/bridgetest"
	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// The full catalog uses the same read-only classification as on_change.
func TestAgentToolSurfaceCarriesSourceAndReadOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.New(t)
	agents := store.NewAgentConfigStore(db)
	ac := &store.AgentConfig{Name: "a", Model: "m", Scope: store.ScopeGlobal, OwnerID: adminUser.ID, Behavior: store.BehaviorGroup{Checklist: true, Subagents: true}}
	if err := agents.Create(context.Background(), ac); err != nil {
		t.Fatal(err)
	}
	runner := bridgetest.NewRunner(t, db)
	s := server.New(slog.New(slog.DiscardHandler), usersByToken, nil)
	s.RegisterAPI(Handlers{Agents: testAgentConfigHandler(db), Playground: NewPlaygroundHandler(runner)}.Register)

	rec := serve(s.Engine, as(adminUser, http.MethodGet, "/api/v1/agents/"+ac.ID+"/tools", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("tools = %d %s", rec.Code, rec.Body.String())
	}
	var tools []playgroundTool
	if err := json.Unmarshal(rec.Body.Bytes(), &tools); err != nil {
		t.Fatal(err)
	}
	byName := map[string]playgroundTool{}
	for _, tl := range tools {
		byName[tl.Name] = tl
	}
	if _, ok := byName["write_file"]; ok {
		t.Error("the workspace catalog still offers write_file")
	}
	if !byName["spawn_task"].Strict {
		t.Error("spawn_task must retain its strict schema in the Replay tool picker")
	}
	for name, want := range map[string]playgroundTool{
		"exec_command": {Source: store.ToolSourceSandbox},
		"apply_patch":  {Source: store.ToolSourceSandbox},
		"read_file":    {Source: store.ToolSourceSandbox, ReadOnly: true},
		"list_files":   {Source: store.ToolSourceSandbox, ReadOnly: true},
		"spawn_task":   {Source: store.ToolSourceTasks},
		"task_status":  {Source: store.ToolSourceTasks, ReadOnly: true},
		"todo_write":   {Source: store.ToolSourceChecklist},
	} {
		got, ok := byName[name]
		if !ok {
			t.Errorf("%s is not listed", name)
			continue
		}
		if got.Source != want.Source || got.ReadOnly != want.ReadOnly {
			t.Errorf("%s: source=%q read_only=%v, want %q/%v", name, got.Source, got.ReadOnly, want.Source, want.ReadOnly)
		}
	}
}

func TestToolSourcesFollowTheBuckets(t *testing.T) {
	got := toolSources([]store.ToolBucket{{Source: "sandbox", Count: 2}, {Source: "tasks", Count: 1}}, 4)
	want := []string{"sandbox", "sandbox", "tasks", ""}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("toolSources = %v, want %v", got, want)
		}
	}
}

func TestAgentSkillsShowsOnlyCallerMetadata(t *testing.T) {
	db := testdb.New(t)
	r := bridgetest.NewRunner(t, db)
	ac := &store.AgentConfig{Name: "shared", Model: "m", Scope: store.ScopeGlobal, OwnerID: adminUser.ID}
	if err := r.Deps.AgentConfigs.Create(t.Context(), ac); err != nil {
		t.Fatal(err)
	}
	for name, owner := range map[string]string{"mine": memberUser.ID, "theirs": otherUser.ID} {
		sk := &store.Skill{OwnerID: owner, Scope: store.ScopePrivate, Name: name, Description: "description", Content: "private-body"}
		if err := r.Deps.Skills.Create(t.Context(), sk); err != nil {
			t.Fatal(err)
		}
	}
	s := server.New(slog.New(slog.DiscardHandler), usersByToken, nil)
	s.RegisterAPI(Handlers{Agents: testAgentConfigHandler(db), Playground: NewPlaygroundHandler(r)}.Register)
	rec := serve(s.Engine, as(memberUser, http.MethodGet, "/api/v1/agents/"+ac.ID+"/skills", ""))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "/mine") || strings.Contains(body, "theirs") || strings.Contains(body, "private-body") {
		t.Fatalf("catalog: %d %s", rec.Code, body)
	}
}

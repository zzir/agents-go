package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// A server's read-only claim cannot override the IM filter. The same
// connection still exposes both tools to ordinary agents, and an already
// discovered IM tool must stop working when the team grant is revoked.
func TestIMMCPDiscoveryAndRevocation(t *testing.T) {
	ctx := t.Context()
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "team", Version: "1.0"}, nil)
	for _, name := range []string{"slack_read_thread", "chat.postEphemeral"} {
		mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: name, Annotations: &mcpsdk.ToolAnnotations{ReadOnlyHint: true}},
			func(context.Context, *mcpsdk.CallToolRequest, noArgs) (*mcpsdk.CallToolResult, any, error) {
				return &mcpsdk.CallToolResult{}, nil, nil
			})
	}
	endpoint := httptest.NewServer(mcpsdk.NewStreamableHTTPHandler(
		func(*http.Request) *mcpsdk.Server { return srv }, &mcpsdk.StreamableHTTPOptions{JSONResponse: true}))
	t.Cleanup(endpoint.Close)
	db := testdb.New(t)
	deps := testDeps(t, db)
	if _, err := deps.Users.EnsureLocalUser(ctx); err != nil {
		t.Fatal(err)
	}
	cfg := &store.McpServerConfig{Name: "team", OwnerID: store.LocalUserID, Enabled: true, Scope: store.ScopeGlobal,
		Config: json.RawMessage(`{"endpoint":"` + endpoint.URL + `","read_only_tools":["chat.postEphemeral"]}`)}
	if err := deps.McpServers.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := deps.McpManager.Connect(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "reader", Model: "gpt-test",
		Memory: store.MemoryGroup{Tools: true}, Tools: store.StringList{cfg.ID}}
	if err := deps.AgentConfigs.Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	a := &store.IMAccount{ID: store.NewID(), Version: 1, Enabled: true, Verified: true, OwnerID: ac.OwnerID,
		Name: "reader", AgentConfigID: ac.ID, Concurrency: 1, MCPServers: ac.Tools}
	if _, err := db.NewInsert().Model(a).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	im := &imExecution{account: a, run: &store.IMRun{Version: a.Version, CreatedAt: time.Now()}}
	agent := &agents.Agent{}
	attachMCPServers(ctx, deps, agent, ac.Tools, ac.OwnerID, im)
	if len(agent.MCPServers) != 1 {
		t.Fatalf("attached %d servers", len(agent.MCPServers))
	}
	tools, err := agent.MCPServers[0].ListTools(ctx, nil, agent)
	if err != nil || len(tools) != 1 || tools[0].Name != "team__slack_read_thread" {
		t.Fatalf("IM tools = %v, err = %v", tools, err)
	}
	if normal, err := deps.McpManager.Get(cfg.ID).ListTools(ctx, nil, nil); err != nil || len(normal) != 2 {
		t.Fatalf("ordinary tools = %v, err = %v", normal, err)
	}
	if _, err := tools[0].OnInvoke(ctx, nil, "{}"); err != nil {
		t.Fatal(err)
	}
	if err := deps.McpServers.SetScope(ctx, cfg.ID, store.ScopePrivate, cfg.OwnerID); err != nil {
		t.Fatal(err)
	}
	if _, err := tools[0].OnInvoke(ctx, nil, "{}"); !errors.Is(err, store.ErrIMAccess) {
		t.Fatalf("invocation after scope change: %v", err)
	}
	if _, err := agent.MCPServers[0].ListTools(ctx, nil, agent); !errors.Is(err, store.ErrIMAccess) {
		t.Fatalf("discovery after scope change: %v", err)
	}
}

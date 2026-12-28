package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/mcpservers"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func profileRunner(t *testing.T) (*Runner, *store.AgentConfig) {
	t.Helper()
	db := testdb.New(t)
	agentConfigs := store.NewAgentConfigStore(db)
	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "a", Model: "gpt-test", Instructions: "Be brief."}
	if err := agentConfigs.Create(context.Background(), ac); err != nil {
		t.Fatal(err)
	}
	return testRunner(context.Background(), t, db), ac
}

func TestContextProfileCountsTheBackgroundSuffix(t *testing.T) {
	runner, ac := profileRunner(t)
	bg, err := runner.buildFullAgent(context.Background(), ac.ID, "", true, store.LocalUserID)
	if err != nil {
		t.Fatal(err)
	}
	if bg.Profile.BackgroundChars != len(BackgroundInstructions) {
		t.Fatalf("background profile: background=%d (want %d)", bg.Profile.BackgroundChars, len(BackgroundInstructions))
	}
	chat, err := runner.buildFullAgent(context.Background(), ac.ID, "", false, store.LocalUserID)
	if err != nil {
		t.Fatal(err)
	}
	if chat.Profile.BackgroundChars != 0 {
		t.Fatalf("a chat build counted a background suffix: %d", chat.Profile.BackgroundChars)
	}
}

// fakeMCP answers a listing without a connection.
type fakeMCP struct {
	name  string
	tools []*agents.Tool
	err   error
}

func (f fakeMCP) Name() string { return f.name }
func (f fakeMCP) Close() error { return nil }
func (f fakeMCP) ListTools(context.Context, *agents.RunContext, *agents.Agent) ([]*agents.Tool, error) {
	return f.tools, f.err
}

// Sizing is one bucket per server, after the local ones and in the agent's
// order; a server that cannot answer is unknown, never zero (invariant 93).
func TestMeasureMCPToolsBucketsEachServer(t *testing.T) {
	tool := &agents.Tool{Name: "search", Description: "find things", ParamsJSONSchema: map[string]any{"type": "object"}}
	agent := &agents.Agent{Name: "a", MCPServers: []agents.MCPServer{
		fakeMCP{name: "docs", tools: []*agents.Tool{tool, tool}},
		fakeMCP{name: "down", err: errors.New("not connected")},
	}}
	prof := store.PromptProfile{Tools: []store.ToolBucket{{Source: store.ToolSourceTasks, Count: 4}}}
	measureMCPTools(context.Background(), agent, &prof)
	want := []store.ToolBucket{
		{Source: store.ToolSourceTasks, Count: 4},
		{Source: store.ToolSourceMCP + "docs", Count: 2, Chars: 2 * store.ToolChars(tool)},
		{Source: store.ToolSourceMCP + "down", Unavailable: true},
	}
	if !slices.Equal(prof.Tools, want) {
		t.Fatalf("buckets = %+v, want %+v", prof.Tools, want)
	}
}

type noArgs struct{}

// A built agent's profile ends with its MCP servers' buckets, named by the
// server, so the Context panel reads the snapshot and asks no server
// (invariant 93).
func TestBuildFullAgentProfileCarriesMCPBuckets(t *testing.T) {
	ctx := context.Background()
	db := testdb.New(t)
	mcpSrv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "docs", Version: "1.0"}, nil)
	mcpsdk.AddTool(mcpSrv, &mcpsdk.Tool{Name: "search", Description: "find things"},
		func(context.Context, *mcpsdk.CallToolRequest, noArgs) (*mcpsdk.CallToolResult, any, error) {
			return &mcpsdk.CallToolResult{}, nil, nil
		})
	endpoint := httptest.NewServer(mcpsdk.NewStreamableHTTPHandler(
		func(*http.Request) *mcpsdk.Server { return mcpSrv }, &mcpsdk.StreamableHTTPOptions{JSONResponse: true}))
	t.Cleanup(endpoint.Close)

	mcpStore := store.NewMcpServerStore(db)
	cfg := &store.McpServerConfig{Name: "docs", OwnerID: store.LocalUserID, Enabled: true,
		Config: json.RawMessage(`{"endpoint":"` + endpoint.URL + `"}`)}
	if err := mcpStore.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	manager := mcpservers.NewManager(ctx)
	t.Cleanup(manager.CloseAll)
	if err := manager.Connect(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	agentConfigs := store.NewAgentConfigStore(db)
	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "a", Model: "gpt-test", Tools: store.StringList{cfg.ID}}
	if err := agentConfigs.Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	runner := testRunner(ctx, t, db, func(d *AgentDeps) { d.McpManager = manager })
	built, err := runner.buildFullAgent(ctx, ac.ID, "", false, store.LocalUserID)
	if err != nil {
		t.Fatal(err)
	}
	tools := built.Profile.Tools
	last := tools[len(tools)-1]
	if last.Source != store.ToolSourceMCP+"docs" || last.Count != 1 || last.Chars == 0 || last.Unavailable {
		t.Fatalf("last bucket = %+v, want mcp:docs with its one tool sized", last)
	}
	if first := slices.IndexFunc(tools, func(b store.ToolBucket) bool { return strings.HasPrefix(b.Source, store.ToolSourceMCP) }); first != len(tools)-1 {
		t.Fatalf("an mcp bucket before the local ones: %+v", tools)
	}
}

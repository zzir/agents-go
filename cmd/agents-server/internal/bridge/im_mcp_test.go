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
	a := &store.IMAccount{Enabled: true, OwnerID: ac.OwnerID,
		Name: "reader", AgentConfigID: ac.ID, Concurrency: 1, MCPServers: ac.Tools}
	a.BotToken, a.AppToken = "bot", "app"
	if err := testdb.CreateIMAccount(ctx, deps.IM, a, "mask"); err != nil {
		t.Fatal(err)
	}
	a.TeamID, a.AppID, a.BotID, a.BotUserID = "T1", "A1", "B1", "U1"
	if err := deps.IM.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	im := &imExecution{account: a, run: &store.IMRun{AccountID: a.ID, AgentConfigID: ac.ID, Version: a.Version, CreatedAt: time.Now()}}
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

func newSlackMCPFixture(t *testing.T, search string) (*AgentDeps, *store.AgentConfig, *store.McpServerConfig) {
	t.Helper()
	ctx := t.Context()
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "inbox", Version: "1"}, nil)
	for _, name := range []string{search, "dispatch", "slack_read_thread"} {
		mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: name}, func(context.Context, *mcpsdk.CallToolRequest, noArgs) (*mcpsdk.CallToolResult, any, error) {
			return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "No matching messages."}}}, nil, nil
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
	cfg := &store.McpServerConfig{Name: "inbox", OwnerID: store.LocalUserID, Scope: store.ScopePrivate, Enabled: true,
		Config: json.RawMessage(`{"endpoint":"https://mcp.slack.com/mcp","auth_mode":"oauth","enabled_tools":["slack_search_public_and_private","slack_search_public","dispatch"]}`)}
	if err := deps.McpServers.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := deps.McpServers.SaveCurrentGrant(ctx, cfg.ID, cfg.EditVersion, `{"access_token":"fixture","slack_team_id":"T1","slack_user_id":"U1"}`, false); err != nil {
		t.Fatal(err)
	}
	if err := deps.McpManager.ConnectHTTPWithOAuth(ctx, cfg, &store.HTTPMcpConfig{Endpoint: endpoint.URL}, nil); err != nil {
		t.Fatal(err)
	}
	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "reader", Model: "gpt-test", Scope: store.ScopePrivate,
		Memory: store.MemoryGroup{Tools: true}, Tools: store.StringList{cfg.ID}}
	if err := deps.AgentConfigs.Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	return deps, ac, cfg
}

func TestPersonalSlackMCPIndependentOfIM(t *testing.T) {
	ctx := t.Context()
	const search = "slack_search_public_and_private"
	deps, ac, _ := newSlackMCPFixture(t, search)
	check := func(im *imExecution, want bool) {
		t.Helper()
		agent := &agents.Agent{}
		attachMCPServers(ctx, deps, agent, ac.Tools, ac.OwnerID, im)
		if !want {
			if len(agent.MCPServers) != 0 {
				t.Fatal("private server attached to IM")
			}
			return
		}
		if len(agent.MCPServers) != 1 {
			t.Fatal("private server unavailable")
		}
		tools, err := agent.MCPServers[0].ListTools(ctx, nil, agent)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range tools {
			if tool.Name == "inbox__"+search {
				if _, err := tool.OnInvoke(ctx, nil, "{}"); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		t.Fatal("missing Slack search tool")
	}
	check(nil, true) // No IM installation exists yet.
	a := &store.IMAccount{Name: "reader", OwnerID: ac.OwnerID, AgentConfigID: ac.ID, Enabled: true,
		Members: store.StringList{"U1", "U2"}, ResponseMode: "active", Description: "Help with research",
		AppToken: "app", BotToken: "bot"}
	if err := testdb.CreateIMAccount(ctx, deps.IM, a, "********"); err != nil {
		t.Fatal(err)
	}
	a.TeamID, a.AppID, a.BotID, a.BotUserID = "T1", "A1", "B1", "UB1"
	if err := deps.IM.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	im := &imExecution{account: a, place: &store.IMPlace{DM: true, UserID: "U1"},
		run: &store.IMRun{AccountID: a.ID, AgentConfigID: ac.ID, Initiator: "U1", Source: "slack", Version: a.Version, CreatedAt: time.Now()}}
	check(im, false)
	a.MCPServers = ac.Tools
	if err := deps.IM.SaveAccount(ctx, a, "********"); !errors.Is(err, store.ErrIMAccess) {
		t.Fatalf("private server selection: %v", err)
	}
	// A stale selection cannot restore private access at runtime, even in the owner's DM.
	for _, mode := range []string{"active", "passive"} {
		a.ResponseMode = mode
		im.place.DM, im.place.UserID, im.run.Initiator, im.run.Source = true, "U1", "U1", "slack"
		check(im, false)
		im.place.UserID, im.run.Initiator = "U2", "U2"
		check(im, false)
		im.place.DM, im.place.UserID, im.run.Initiator = false, "", "U1"
		check(im, false)
		im.run.Source = "schedule"
		check(im, false)
	}
	check(nil, true)
}

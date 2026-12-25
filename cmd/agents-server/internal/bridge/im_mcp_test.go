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

func TestPersonalSlackGrantAudience(t *testing.T) {
	ctx := t.Context()
	im := &imExecution{
		account: &store.IMAccount{OwnerID: "owner", Access: "personal", TeamID: "T1", Members: store.StringList{"U1"}, MCPServers: store.StringList{"mcp"}},
		place:   &store.IMPlace{DM: true, UserID: "U1"},
		run:     &store.IMRun{Digest: true},
	}
	cfg := store.McpServerConfig{ID: "mcp", OwnerID: "owner", Scope: store.ScopePrivate, Enabled: true,
		Config:     json.RawMessage(`{"endpoint":"https://mcp.slack.com/mcp","auth_mode":"oauth"}`),
		OAuthToken: `{"access_token":"fixture","slack_team_id":"T1","slack_user_id":"U1"}`}
	allowed := func(row store.McpServerConfig) bool {
		var hc store.HTTPMcpConfig
		return im.account.AllowsMCP(&row) && store.DecodeConfig(row.Config, &hc) == nil && im.permitsGrant(ctx, &row, hc)
	}
	if !allowed(cfg) {
		t.Fatal("matching private OAuth grant refused")
	}
	for name, change := range map[string]func(*store.McpServerConfig){
		"other user": func(c *store.McpServerConfig) {
			c.OAuthToken = `{"access_token":"fixture","slack_team_id":"T1","slack_user_id":"U2"}`
		},
		"other team": func(c *store.McpServerConfig) {
			c.OAuthToken = `{"access_token":"fixture","slack_team_id":"T2","slack_user_id":"U1"}`
		},
		"revoked": func(c *store.McpServerConfig) { c.OAuthToken = "" },
		"no DM search": func(c *store.McpServerConfig) {
			c.Config = json.RawMessage(`{"endpoint":"https://mcp.slack.com/mcp","auth_mode":"oauth","oauth_scopes":"search:read.public"}`)
		},
		"other owner":    func(c *store.McpServerConfig) { c.OwnerID = "someone" },
		"published":      func(c *store.McpServerConfig) { c.Scope = store.ScopeGlobal },
		"another server": func(c *store.McpServerConfig) { c.Config = json.RawMessage(`{"endpoint":"https://example.com/mcp"}`) },
	} {
		bad := cfg
		change(&bad)
		if allowed(bad) {
			t.Error(name)
		}
	}
	im.place.DM = false
	if allowed(cfg) {
		t.Fatal("channel admitted")
	}
	im.place.DM = true
	im.place.UserID = "U2"
	if allowed(cfg) {
		t.Fatal("another DM admitted")
	}
}

// Exercise the private grant, agent discovery and digest evidence together.
// Only the transport points to the local fixture.
func TestPersonalDigestMCPReadAndRevocation(t *testing.T) {
	for _, name := range []string{"slack_search_public_and_private", "slack_search_public"} {
		t.Run(name, func(t *testing.T) { testDigestSearch(t, name) })
	}
}

func testDigestSearch(t *testing.T, search string) {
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
	if err := deps.McpServers.SaveOAuthToken(ctx, cfg.ID, `{"access_token":"fixture","slack_team_id":"T1","slack_user_id":"U1"}`); err != nil {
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
	a := &store.IMAccount{Name: "reader", OwnerID: ac.OwnerID, AgentConfigID: ac.ID, Enabled: true,
		Members: store.StringList{"U1"}, Access: "personal", MCPServers: ac.Tools, AppToken: "app", BotToken: "bot"}
	if err := deps.IM.SaveAccount(ctx, a, "********"); err != nil {
		t.Fatal(err)
	}
	a.TeamID, a.AppID, a.BotID, a.BotUserID = "T1", "A1", "B1", "UB1"
	if err := deps.IM.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	def := &store.IMSchedule{OwnerID: ac.OwnerID, AccountID: a.ID, Name: "inbox", Brief: "Check for messages", Schedule: "@hourly",
		UserID: "U1", ChannelID: "D1", DM: true, Digest: true, Silent: true, Enabled: true}
	if err := deps.IM.SaveSchedule(ctx, def, a.Version, 5); err != nil {
		t.Fatal(err)
	}
	tick, _, err := deps.IM.EnqueueSchedule(ctx, def, time.Now(), store.NewID(), "im_pause_proactive")
	if err != nil {
		t.Fatal(err)
	}
	r, err := deps.IM.BeginSchedule(ctx, tick)
	if err != nil {
		t.Fatal(err)
	}
	im := &imExecution{account: a, run: r, place: &store.IMPlace{DM: true, UserID: "U1"}}
	agent := &agents.Agent{}
	attachMCPServers(ctx, deps, agent, ac.Tools, ac.OwnerID, im)
	if len(agent.MCPServers) != 1 {
		t.Fatalf("attached %d servers", len(agent.MCPServers))
	}
	tools, err := agent.MCPServers[0].ListTools(ctx, nil, agent)
	if err != nil || len(tools) != 1 || tools[0].Name != "inbox__"+search {
		t.Fatalf("personal tools = %v, err = %v", tools, err)
	}
	if _, err := tools[0].OnInvoke(ctx, nil, "{}"); err != nil {
		t.Fatal(err)
	}
	if err := deps.IM.Settle(ctx, r.ID, "completed", "NOTHING_TO_REPORT", []store.IMOutbound{{Kind: "reply", Text: "NOTHING_TO_REPORT", Part: 1, Parts: 1}}); err != nil {
		t.Fatal(err)
	}
	if row, err := deps.IM.GetSchedule(ctx, def.ID); err != nil || (row.CoveredUntil != nil) != (search == "slack_search_public_and_private") {
		t.Fatal("only a DM-capable search may advance the cutoff", err)
	}
	if err := deps.McpServers.ClearOAuthToken(ctx, cfg.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := tools[0].OnInvoke(ctx, nil, "{}"); !errors.Is(err, store.ErrIMAccess) {
		t.Fatalf("revoked grant still usable: %v", err)
	}
}

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zzir/agents-go/cmd/agents-server/internal/mcpservers"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestMcpServerToolsIMPreview(t *testing.T) {
	ctx := t.Context()
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "team", Version: "1.0"}, nil)
	for _, name := range []string{"slack_read_thread", "chat.postEphemeral"} {
		mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: name, Annotations: &mcpsdk.ToolAnnotations{ReadOnlyHint: true}},
			func(context.Context, *mcpsdk.CallToolRequest, struct{}) (*mcpsdk.CallToolResult, any, error) {
				return &mcpsdk.CallToolResult{}, nil, nil
			})
	}
	endpoint := httptest.NewServer(mcpsdk.NewStreamableHTTPHandler(
		func(*http.Request) *mcpsdk.Server { return srv }, &mcpsdk.StreamableHTTPOptions{JSONResponse: true}))
	t.Cleanup(endpoint.Close)
	h := NewMcpServerHandler(store.NewMcpServerStore(testdb.New(t)), mcpservers.NewManager(ctx), nil, "")
	t.Cleanup(h.manager.CloseAll)
	cfg := &store.McpServerConfig{Name: "team", OwnerID: store.LocalUserID, Enabled: true, Scope: store.ScopeGlobal,
		Config: json.RawMessage(`{"endpoint":"` + endpoint.URL + `","enabled_tools":["chat.postEphemeral"]}`)}
	if err := h.store.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := h.manager.Connect(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	engine := newTestEngine()
	engine.GET("/mcp-servers/:id/tools", wrap(h.Tools))
	w := doJSON(t, engine, http.MethodGet, "/mcp-servers/"+cfg.ID+"/tools", "")
	var tools []mcpToolInfo
	if err := json.Unmarshal(w.Body.Bytes(), &tools); err != nil || w.Code != http.StatusOK || len(tools) != 2 {
		t.Fatalf("unexpected tools: %d %s", w.Code, w.Body.String())
	}
	for _, tool := range tools {
		if tool.Enabled != (tool.OriginalName == "chat.postEphemeral") || tool.WriteTool != tool.Enabled {
			t.Fatalf("catalog must retain disabled tools and distinguish writes: %+v", tool)
		}
		if !tool.ReadOnlyHint || tool.BlockedInIM != (tool.OriginalName == "chat.postEphemeral") {
			t.Fatalf("IM exclusion should be independent of the server's hint: %+v", tool)
		}
	}
	if err := h.store.SetScope(ctx, cfg.ID, store.ScopePrivate, cfg.OwnerID); err != nil {
		t.Fatal(err)
	}
	w = doJSON(t, engine, http.MethodGet, "/mcp-servers/"+cfg.ID+"/tools", "")
	if err := json.Unmarshal(w.Body.Bytes(), &tools); err != nil || w.Code != http.StatusOK || len(tools) != 2 {
		t.Fatalf("private tools: %d %s", w.Code, w.Body.String())
	}
	for _, tool := range tools {
		if !tool.BlockedInIM {
			t.Fatalf("private tool listed for IM: %+v", tool)
		}
	}
}

func TestMcpServerHostedSlackCannotBePublished(t *testing.T) {
	h := NewMcpServerHandler(store.NewMcpServerStore(testdb.New(t)), mcpservers.NewManager(t.Context()), nil, "")
	t.Cleanup(h.manager.CloseAll)
	engine := newTestEngine()
	engine.POST("/mcp-servers", wrap(h.Create))
	engine.POST("/mcp-servers/:id/scope", wrap(h.SetScope))
	const config = `"name":"inbox","config":{"endpoint":"https://mcp.slack.com/mcp","auth_mode":"oauth"}`
	w := doJSON(t, engine, http.MethodPost, "/mcp-servers", `{"scope":"global",`+config+"}")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("global create: %d %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPost, "/mcp-servers", "{"+config+"}")
	var created mcpServerListItem
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || w.Code != http.StatusCreated || created.Scope != store.ScopePrivate {
		t.Fatalf("private create: %d %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPost, "/mcp-servers/"+created.ID+"/scope", `{"scope":"global"}`, created.Revision)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("publish: %d %s", w.Code, w.Body.String())
	}
}

func TestMcpServerStaleDraftCannotReenableTools(t *testing.T) {
	h := NewMcpServerHandler(store.NewMcpServerStore(testdb.New(t)), mcpservers.NewManager(t.Context()), nil, "")
	engine := newTestEngine()
	engine.POST("/mcp-servers", wrap(h.Create))
	engine.GET("/mcp-servers/:id", wrap(h.Get))
	engine.PUT("/mcp-servers/:id", wrap(h.Update))
	const initial = `{"name":"docs","config":{"endpoint":"https://example.com/mcp","read_only_tools":["search"]}}`
	w := doJSON(t, engine, http.MethodPost, "/mcp-servers", initial)
	var draft mcpServerListItem
	if err := json.Unmarshal(w.Body.Bytes(), &draft); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	path := "/mcp-servers/" + draft.ID
	stale := initial
	draft.Config = json.RawMessage(`{"endpoint":"https://example.com/mcp","enabled_tools":[]}`)
	disabled, err := json.Marshal(McpServerInput{Name: draft.Name, Config: draft.Config, Enabled: draft.Enabled})
	if err != nil {
		t.Fatal(err)
	}
	if w = doJSON(t, engine, http.MethodPut, path, string(disabled), draft.Revision); w.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", w.Code, w.Body.String())
	}
	if w = doJSON(t, engine, http.MethodPut, path, stale, draft.Revision); w.Code != http.StatusConflict {
		t.Fatalf("stale save: %d %s", w.Code, w.Body.String())
	}
	row, err := h.store.Get(t.Context(), draft.ID)
	var hc store.HTTPMcpConfig
	if err != nil || store.DecodeConfig(row.Config, &hc) != nil || hc.EnabledTools == nil || len(hc.EnabledTools)+len(hc.ReadOnlyTools) != 0 {
		t.Fatal("stale editor restored tool access", err)
	}
}

func TestMcpServerToolSelectionRoundTrip(t *testing.T) {
	ctx := t.Context()
	h := NewMcpServerHandler(store.NewMcpServerStore(testdb.New(t)), mcpservers.NewManager(ctx), nil, "")
	engine := newTestEngine()
	engine.POST("/mcp-servers", wrap(h.Create))
	engine.GET("/mcp-servers/:id", wrap(h.Get))
	engine.PUT("/mcp-servers/:id", wrap(h.Update))
	const base = `{"name":"docs","config":{"endpoint":"https://example.com/mcp","auth_mode":"oauth","oauth_client_id":"client",`
	w := doJSON(t, engine, http.MethodPost, "/mcp-servers", base+`"enabled_tools":null}}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("null selection: %d %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPost, "/mcp-servers", base+`"enabled_tools":[],"read_only_tools":["search"]}}`)
	var created mcpServerListItem
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	check := func(n int, grant string) {
		t.Helper()
		row, err := h.store.Get(ctx, created.ID)
		if err != nil {
			t.Fatal(err)
		}
		var hc store.HTTPMcpConfig
		if err := json.Unmarshal(row.Config, &hc); err != nil || hc.EnabledTools == nil || len(hc.EnabledTools) != n ||
			len(hc.ReadOnlyTools) != 0 || row.OAuthToken != grant {
			t.Fatalf("selection or trust lost: %s, err=%v", row.Config, err)
		}
	}
	check(0, "")
	if err := h.store.SaveCurrentGrant(ctx, created.ID, 1, "test-grant", false); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ tail, grant string }{
		{`"enabled_tools":["search","chat.postMessage"],"read_only_tools":["chat.postMessage"]}}`, "test-grant"},
		{`"enabled_tools":["search","chat.postMessage"],"oauth_scopes":"read"}}`, ""},
	} {
		w = reviewedJSON(t, engine, http.MethodPut, "/mcp-servers/"+created.ID, base+tc.tail)
		if w.Code != http.StatusOK {
			t.Fatalf("save offline: %d %s", w.Code, w.Body.String())
		}
		check(2, tc.grant)
	}
}

// The list of trusted read-only tools rides in the server's config, so it
// crosses the sealed storage with the rest and comes back as saved.
func TestMcpServerReadOnlyToolsRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.New(t)
	h := NewMcpServerHandler(store.NewMcpServerStore(db), mcpservers.NewManager(t.Context()), nil, "")
	engine := newTestEngine()
	engine.POST("/mcp-servers", wrap(h.Create))
	engine.GET("/mcp-servers/:id", wrap(h.Get))
	engine.PUT("/mcp-servers/:id", wrap(h.Update))

	w := doJSON(t, engine, http.MethodPost, "/mcp-servers", `{"name":"docs","config":{"endpoint":"http://x","headers":{"X-Key":"s3cret"},"read_only_tools":["search","fetch"]}}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var created struct {
		ID     string `json:"id"`
		Config struct {
			ReadOnlyTools []string `json:"read_only_tools"`
		} `json:"config"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	read := func() []string {
		w := doJSON(t, engine, http.MethodGet, "/mcp-servers/"+created.ID, "")
		if w.Code != http.StatusOK {
			t.Fatalf("get: %d %s", w.Code, w.Body.String())
		}
		var got struct {
			Config struct {
				ReadOnlyTools []string `json:"read_only_tools"`
			} `json:"config"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got.Config.ReadOnlyTools
	}
	if got := read(); len(got) != 2 || got[0] != "search" || got[1] != "fetch" {
		t.Fatalf("read_only_tools after create = %v, want [search fetch]", got)
	}
	// An update with the masked header keeps the secret and takes the new list.
	w = reviewedJSON(t, engine, http.MethodPut, "/mcp-servers/"+created.ID, `{"name":"docs","enabled":true,"config":{"endpoint":"http://x","headers":{"X-Key":"********"},"read_only_tools":["search"]}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("update: %d %s", w.Code, w.Body.String())
	}
	if got := read(); len(got) != 1 || got[0] != "search" {
		t.Fatalf("read_only_tools after update = %v, want [search]", got)
	}
}

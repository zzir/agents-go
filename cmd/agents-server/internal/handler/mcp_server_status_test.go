package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zzir/agents-go/cmd/agents-server/internal/mcpservers"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// A saved grant for this client allows a silent reconnect. An old CIMD
// origin requires the browser to open a new authorization window.
func TestMcpServerStatusDerivation(t *testing.T) {
	db := testdb.New(t)
	rows := store.NewMcpServerStore(db)
	const origin = "https://workbench.example"
	oc := mcpservers.NewOAuthCoordinator(rows, MCPClientMetadataURL(origin))
	h := NewMcpServerHandler(rows, mcpservers.NewManager(t.Context()), oc, origin)

	oauthCfg := json.RawMessage(`{"endpoint":"http://x","auth_mode":"oauth"}`)
	cases := []struct {
		name string
		cfg  store.McpServerConfig
		want string
	}{
		{"disabled", store.McpServerConfig{ID: "a", Config: json.RawMessage(`{"endpoint":"http://x"}`), Enabled: false}, "disabled"},
		{"disabled oauth without token", store.McpServerConfig{ID: "b", Config: oauthCfg, Enabled: false}, "disabled"},
		{"oauth without token", store.McpServerConfig{ID: "d", Config: oauthCfg, Enabled: true}, "needs_auth"},
		{"oauth with saved token", store.McpServerConfig{ID: "e", Config: oauthCfg, OAuthToken: `{"access_token":"t"}`, Enabled: true}, "disconnected"},
		{"same CIMD origin", store.McpServerConfig{ID: "g", Config: oauthCfg, OAuthToken: `{"access_token":"t","cimd":true,"client_id":"https://workbench.example/api/v1/mcp-servers/oauth/client-metadata.json"}`, Enabled: true}, "disconnected"},
		{"changed CIMD origin", store.McpServerConfig{ID: "h", Config: oauthCfg, OAuthToken: `{"access_token":"t","cimd":true,"client_id":"https://old.example/api/v1/mcp-servers/oauth/client-metadata.json"}`, Enabled: true}, "needs_auth"},
		{"http without oauth", store.McpServerConfig{ID: "f", Config: json.RawMessage(`{"endpoint":"http://x"}`), Enabled: true}, "disconnected"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := h.listItem(&tc.cfg).Status; got != tc.want {
				t.Fatalf("status = %q, want %q", got, tc.want)
			}
		})
	}
}

// Connecting a disabled server must be refused: agents pick tools by live
// connection state, so a connection here would put the server's tools back in
// play and silently void the disable switch.
func TestMcpServerConnectRejectsDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.New(t)
	mcpStore := store.NewMcpServerStore(db)
	h := NewMcpServerHandler(mcpStore, mcpservers.NewManager(t.Context()), nil, "")
	engine := newTestEngine()
	engine.POST("/mcp-servers/:id/connect", wrap(h.Connect))

	cfg := &store.McpServerConfig{ID: store.NewID(), Name: "fs", OwnerID: store.LocalUserID, Config: json.RawMessage(`{"endpoint":"http://x"}`), Enabled: false}
	if err := mcpStore.Create(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	if w := doJSON(t, engine, http.MethodPost, "/mcp-servers/"+cfg.ID+"/connect", "", cfg.Revision); w.Code != http.StatusConflict {
		t.Fatalf("connect on disabled server: got %d, want 409 (body %s)", w.Code, w.Body.String())
	}
}

// Disabling a server via PUT must report status "disabled" — not leave the row
// looking like a disconnected server inviting a reconnect (the old UI showed a
// Connect button right after disabling).
func TestMcpServerUpdateDisableReportsDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.New(t)
	mcpStore := store.NewMcpServerStore(db)
	h := NewMcpServerHandler(mcpStore, mcpservers.NewManager(t.Context()), nil, "")
	engine := newTestEngine()
	engine.PUT("/mcp-servers/:id", wrap(h.Update))

	cfg := &store.McpServerConfig{ID: store.NewID(), Name: "fs", OwnerID: store.LocalUserID, Config: json.RawMessage(`{"endpoint":"http://x"}`), Enabled: true}
	if err := mcpStore.Create(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	body := `{"name":"fs","enabled":false,"config":{"endpoint":"http://x"}}`
	w := doJSON(t, engine, http.MethodPut, "/mcp-servers/"+cfg.ID, body, cfg.Revision)
	if w.Code != http.StatusOK {
		t.Fatalf("update: got %d (body %s)", w.Code, w.Body.String())
	}
	var resp struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status != "disabled" {
		t.Fatalf("status after disable = %q, want %q", resp.Status, "disabled")
	}
}

func TestMcpServerConnectionSnapshot(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "catalog", Version: "3.2"}, &mcpsdk.ServerOptions{
		Instructions: "omit private server instructions",
		Capabilities: &mcpsdk.ServerCapabilities{
			Tools:        &mcpsdk.ToolCapabilities{ListChanged: true},
			Prompts:      &mcpsdk.PromptCapabilities{},
			Resources:    &mcpsdk.ResourceCapabilities{Subscribe: true},
			Completions:  &mcpsdk.CompletionCapabilities{},
			Experimental: map[string]any{"private": "omit"},
		},
	})
	var calls atomic.Int32
	srv.AddReceivingMiddleware(func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
		return func(ctx context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
			switch method {
			case "server/discover", "initialize", "tools/list":
				calls.Add(1)
			}
			return next(ctx, method, req)
		}
	})
	endpoint := httptest.NewServer(mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return srv }, nil))
	t.Cleanup(endpoint.Close)
	mgr := mcpservers.NewManager(t.Context())
	t.Cleanup(mgr.CloseAll)
	h := NewMcpServerHandler(store.NewMcpServerStore(testdb.New(t)), mgr, nil, "")
	cfg := &store.McpServerConfig{Name: "docs", OwnerID: store.LocalUserID, Enabled: true,
		Config: json.RawMessage(`{"endpoint":"` + endpoint.URL + `","protocol_version":"2025-11-25"}`)}
	if err := h.store.Create(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Connect(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	before := calls.Load()
	engine := newTestEngine()
	engine.GET("/mcp-servers/:id", wrap(h.Get))
	engine.GET("/mcp-servers", wrap(h.List))
	w := doJSON(t, engine, http.MethodGet, "/mcp-servers/"+cfg.ID, "")
	var item mcpServerListItem
	if err := json.Unmarshal(w.Body.Bytes(), &item); err != nil || item.Connection == nil || item.Status != "connected" {
		t.Fatalf("connection: %d %s", w.Code, w.Body)
	}
	info := item.Connection
	if info.ProtocolVersion != "2025-11-25" || info.ServerName != "catalog" || info.ServerVersion != "3.2" ||
		!slices.Equal(info.Capabilities, []string{"tools", "tools.listChanged", "prompts", "resources", "resources.subscribe", "completions"}) {
		t.Fatalf("unexpected handshake: %+v", info)
	}
	w = doJSON(t, engine, http.MethodGet, "/mcp-servers", "")
	if !strings.Contains(w.Body.String(), `"connection"`) || strings.Contains(w.Body.String(), "omit") || calls.Load() != before {
		t.Fatalf("list must reuse only the public handshake snapshot: %s", w.Body)
	}
	if err := mgr.Disconnect(cfg.ID); err != nil {
		t.Fatal(err)
	}
	if item := h.listItem(cfg); item.Connection != nil || item.Status != "disconnected" {
		t.Fatalf("stale connection: %+v", item.Connection)
	}
}

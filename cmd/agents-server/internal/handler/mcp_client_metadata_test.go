package handler

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
)

func TestMcpClientMetadataPublicOrigin(t *testing.T) {
	const origin = "https://workbench.example:8443"
	for _, base := range []string{"", "http://workbench.example", origin, origin + "/"} {
		s := server.New(slog.New(slog.DiscardHandler), testAuthFunc("required"), nil)
		h := NewMcpServerHandler(nil, nil, nil, base)
		Handlers{McpServers: h}.Register(s.Engine.Group(server.APIPrefix))
		req := httptest.NewRequest(http.MethodGet, "https://request.example/api/v1/mcp-servers/oauth/client-metadata.json", nil)
		req.Header.Set("X-Forwarded-Host", "proxy.example")
		w := httptest.NewRecorder()
		s.Engine.ServeHTTP(w, req)
		if base != origin && base != origin+"/" {
			if w.Code != http.StatusNotFound || MCPClientMetadataURL(base) != "" {
				t.Fatalf("unexpected metadata at base %q: %d %s", base, w.Code, w.Body)
			}
			continue
		}
		var doc mcpClientMetadata
		if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil || w.Code != http.StatusOK {
			t.Fatalf("public document: %d %s", w.Code, w.Body)
		}
		if doc.ClientID != origin+req.URL.Path || doc.ClientName == "" || doc.TokenEndpointAuthMethod != "none" ||
			!slices.Equal(doc.RedirectURIs, []string{origin + "/api/v1/mcp-servers/oauth/callback"}) ||
			!slices.Contains(doc.GrantTypes, "refresh_token") || strings.Contains(w.Body.String(), "client_secret") {
			t.Fatalf("unexpected client document: %s", w.Body)
		}
		if rsp := doJSON(t, s.Engine, http.MethodGet, "/api/v1/mcp-servers", ""); rsp.Code != http.StatusUnauthorized {
			t.Fatalf("catalog must still require authentication, got %d", rsp.Code)
		}
	}
}

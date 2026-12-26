package mcpservers

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

type slackTransport func(*http.Request) (*http.Response, error)

func (f slackTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSlackUserVerification(t *testing.T) {
	for _, tc := range []struct {
		body   string
		status int
		ok     bool
	}{
		{`{"ok":true,"team_id":"T","user_id":"U"}`, 200, true},
		{`{"ok":true,"team_id":"T","user_id":"U","bot_id":"B"}`, 200, false},
		{`{"ok":true,"team_id":"T"}`, 200, false},
		{`{"ok":false,"error":"not_authed"}`, 200, false},
		{`{"ok":true,"team_id":"T","user_id":"U"}`, 302, false},
	} {
		calls := 0
		team, user, err := verifySlackUser(t.Context(), "fake-token", slackTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.String() != "https://slack.com/api/auth.test" || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer fake-token" {
				t.Fatal("incorrect Slack verification request")
			}
			return &http.Response{StatusCode: tc.status, Header: http.Header{"Location": []string{"https://untrusted.example/"}}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		}))
		if calls != 1 || (err == nil) != tc.ok || tc.ok && (team != "T" || user != "U") {
			t.Fatalf("verify %s: team=%s user=%s err=%v", tc.body, team, user, err)
		}
	}
}

func TestSlackConnectRejectsAnonymousConfig(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // A regression must not open a real connection.
	cfg := &store.McpServerConfig{
		Name: "slack", Config: store.McpConfigJSON(`{"endpoint":"https://mcp.slack.com/mcp"}`),
	}
	if err := NewManager(t.Context()).Connect(ctx, cfg); err == nil || !strings.Contains(err.Error(), "Slack OAuth") {
		t.Fatalf("expected Slack authentication error, got %v", err)
	}
}

func TestSlackOAuthScopes(t *testing.T) {
	const slack = "https://mcp.slack.com/mcp"
	defaults := []string{"im:history", "search:read.im", "search:read.mpim", "search:read.private", "search:read.public"}
	for _, tc := range []struct {
		endpoint, scopes string
		want             []string
	}{
		{slack, "", defaults},
		{"https://MCP.Slack.com:443/mcp/", " \t ", defaults},
		{slack, "search:read.im im:history", []string{"im:history", "search:read.im"}},
		{slack, "im:read im:read", []string{"im:read"}},
		{"https://mcp.slack.com.example.org/mcp", "", nil},
	} {
		hc := store.HTTPMcpConfig{Endpoint: tc.endpoint, OAuthScopes: tc.scopes}
		if got := OAuthScopes(hc); !slices.Equal(got, tc.want) {
			t.Errorf("OAuthScopes(%q, %q) = %v, want %v", tc.endpoint, tc.scopes, got, tc.want)
		}
	}
}

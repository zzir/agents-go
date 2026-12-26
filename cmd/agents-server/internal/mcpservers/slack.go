package mcpservers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

var errSlackIdentity = errors.New("verified Slack user authorization required; authorize Slack MCP again")

func officialSlackMCP(endpoint string) bool {
	u, err := url.Parse(endpoint)
	return err == nil && u.Scheme == "https" && strings.EqualFold(u.Hostname(), "mcp.slack.com") &&
		(u.Port() == "" || u.Port() == "443") && u.User == nil && (u.Path == "/mcp" || u.Path == "/mcp/") &&
		u.RawQuery == "" && u.Fragment == ""
}

// ValidateSlackConfig checks the hosted service before save and before every connection.
func ValidateSlackConfig(hc *store.HTTPMcpConfig) error {
	if !store.IsSlackEndpoint(hc.Endpoint) {
		return nil
	}
	if !officialSlackMCP(hc.Endpoint) {
		return errors.New("use https://mcp.slack.com/mcp for Slack MCP")
	}
	for name, value := range hc.Headers {
		if !strings.EqualFold(name, "Authorization") {
			continue
		}
		if hc.AuthMode == "oauth" {
			return errors.New("remove the Authorization header when using Slack OAuth")
		}
		if hc.AuthMode == "header" && strings.TrimSpace(value) != "" {
			return nil
		}
	}
	if hc.AuthMode != "oauth" {
		return errors.New("choose Slack OAuth or set an Authorization header in static headers")
	}
	return nil
}

// Always target Slack directly. Never follow redirects or forward custom
// MCP headers, and keep credentials and response bodies out of errors.
func verifySlackUser(ctx context.Context, token string, transport http.RoundTripper) (string, string, error) {
	client := &http.Client{
		Transport:     transport,
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://slack.com/api/auth.test", nil)
	if err != nil || token == "" {
		return "", "", errSlackIdentity
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return "", "", errSlackIdentity
	}
	defer resp.Body.Close()
	var result struct {
		OK     bool   `json:"ok"`
		TeamID string `json:"team_id"`
		UserID string `json:"user_id"`
		BotID  string `json:"bot_id"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result) != nil ||
		!result.OK || result.TeamID == "" || result.UserID == "" || result.BotID != "" {
		return "", "", errSlackIdentity
	}
	return result.TeamID, result.UserID, nil
}

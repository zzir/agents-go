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

// SlackIdentity reads only an identity verified at token issuance or refresh.
// Neither the server's display name nor client-submitted config supplies it.
func SlackIdentity(ctx context.Context, cfg *store.McpServerConfig) (teamID, userID string, err error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	var hc store.HTTPMcpConfig
	var grant tokenPayload
	if cfg == nil || !cfg.Enabled || cfg.Scope != store.ScopePrivate ||
		store.DecodeConfig(cfg.Config, &hc) != nil || !officialSlackMCP(hc.Endpoint) ||
		hc.AuthMode != "oauth" || len(hc.Headers) != 0 ||
		json.Unmarshal([]byte(cfg.OAuthToken), &grant) != nil || grant.AccessToken == "" ||
		grant.SlackTeamID == "" || grant.SlackUserID == "" ||
		(!grant.Expiry.IsZero() && !time.Now().Before(grant.Expiry) && grant.RefreshToken == "") {
		return "", "", errSlackIdentity
	}
	return grant.SlackTeamID, grant.SlackUserID, nil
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

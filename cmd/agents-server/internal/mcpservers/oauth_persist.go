package mcpservers

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// tokenPayload is the JSON persisted for an OAuth grant: the oauth2.Token plus
// the refresh context needed to rebuild a REFRESHING source — invariant 11.
type tokenPayload struct {
	AccessToken  string    `json:"access_token"`
	SlackTeamID  string    `json:"slack_team_id,omitempty"`
	SlackUserID  string    `json:"slack_user_id,omitempty"`
	TokenType    string    `json:"token_type,omitempty"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	Expiry       time.Time `json:"expiry"`

	// Refresh context. A grant without it degrades to a static token (usable
	// until expiry, then interactive re-authorization).
	TokenURL     string   `json:"token_url,omitempty"`
	AuthStyle    int      `json:"auth_style,omitempty"`
	ClientID     string   `json:"client_id,omitempty"`
	CIMD         bool     `json:"cimd,omitempty"`
	ClientSecret string   `json:"client_secret,omitempty"`
	Scopes       []string `json:"scopes,omitempty"`
}

type grantTarget struct {
	id                string
	version           int64
	login             bool
	clientMetadataURL string
	verifySlack       func(context.Context, string) (string, string, error)
	teamID, userID    string
}

// persistGrant binds a verified grant to its current server configuration.
// The write outlives the browser request, which may already have returned.
func persistGrant(ctx context.Context, s *store.McpServerStore, target *grantTarget, ocfg *oauth2.Config, tok *oauth2.Token) error {
	ctx = context.WithoutCancel(ctx)
	log := logging.Ctx(ctx)
	p := tokenPayload{
		AccessToken:  tok.AccessToken,
		TokenType:    tok.TokenType,
		RefreshToken: tok.RefreshToken,
		Expiry:       tok.Expiry,
		TokenURL:     ocfg.Endpoint.TokenURL,
		AuthStyle:    int(ocfg.Endpoint.AuthStyle),
		ClientID:     ocfg.ClientID,
		CIMD:         target.clientMetadataURL != "" && ocfg.ClientID == target.clientMetadataURL,
		ClientSecret: ocfg.ClientSecret,
		Scopes:       ocfg.Scopes,
	}
	if target.verifySlack != nil {
		team, user, err := target.verifySlack(ctx, tok.AccessToken)
		if err != nil || target.teamID != "" && (team != target.teamID || user != target.userID) {
			return errSlackIdentity
		}
		p.SlackTeamID, p.SlackUserID = team, user
		target.teamID, target.userID = team, user
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := s.SaveCurrentGrant(ctx, target.id, target.version, string(b), target.login); err != nil {
		log.Error("persisting MCP OAuth grant failed", "mcp", target.id)
		return err
	}
	if target.login {
		target.version++
		target.login = false
	}
	// The response's "scope" is what the server ACTUALLY granted.
	if granted, _ := tok.Extra("scope").(string); granted != "" {
		log.Info("mcp oauth grant persisted", "mcp", target.id, "granted_scopes", granted)
	}
	return nil
}

// persistingTokenSource wraps a refreshing oauth2.TokenSource and re-persists
// the grant whenever a refresh produced a new token — invariant 11.
type persistingTokenSource struct {
	// ctx is what a refresh persists under: oauth2.TokenSource takes no
	// context, so it is captured here, detached from the caller's cancellation.
	ctx    context.Context
	inner  oauth2.TokenSource
	cfg    *oauth2.Config
	target grantTarget
	store  *store.McpServerStore

	mu   sync.Mutex
	last *oauth2.Token // last persisted token; unchanged tokens are not re-written
}

// newPersistingSource wraps inner. last is the token already persisted (the
// restored or just-persisted one), so serving it unchanged writes nothing.
func newPersistingSource(ctx context.Context, inner oauth2.TokenSource, ocfg *oauth2.Config, target grantTarget, s *store.McpServerStore, last *oauth2.Token) *persistingTokenSource {
	return &persistingTokenSource{
		ctx:    context.WithoutCancel(ctx),
		inner:  inner,
		cfg:    ocfg,
		target: target,
		store:  s,
		last:   last,
	}
}

func (p *persistingTokenSource) Token() (*oauth2.Token, error) {
	// Concurrent callers must wait for verification before using a rotated grant.
	p.mu.Lock()
	defer p.mu.Unlock()
	tok, err := p.inner.Token()
	if err != nil || tok == nil {
		return tok, err
	}
	changed := p.last == nil || tok.AccessToken != p.last.AccessToken ||
		tok.RefreshToken != p.last.RefreshToken
	if changed {
		if err := persistGrant(p.ctx, p.store, &p.target, p.cfg, tok); err != nil {
			return nil, err
		}
		p.last = tok
	}
	return tok, nil
}

// HasMatchingGrant checks the client identity without refreshing a token.
func (c *OAuthCoordinator) HasMatchingGrant(saved string) bool {
	var metadataURL string
	if c != nil {
		metadataURL = c.clientMetadataURL
	}
	return matchingGrant(saved, metadataURL) != nil
}

func matchingGrant(saved, metadataURL string) *tokenPayload {
	if saved == "" {
		return nil
	}
	var p tokenPayload
	if err := json.Unmarshal([]byte(saved), &p); err != nil {
		return nil
	}
	// A change to the deployment's public origin changes its CIMD client ID.
	if p.CIMD && (metadataURL == "" || p.ClientID != metadataURL) {
		return nil
	}
	return &p
}

// restoredTokenSource rebuilds a token source from a persisted grant: refreshing
// (invariant 11), static for a refresh-less valid token, nil for the interactive flow.
func restoredTokenSource(ctx context.Context, target grantTarget, saved string, s *store.McpServerStore, hc *http.Client) oauth2.TokenSource {
	p := matchingGrant(saved, target.clientMetadataURL)
	if p == nil {
		return nil
	}
	tok := &oauth2.Token{
		AccessToken:  p.AccessToken,
		TokenType:    p.TokenType,
		RefreshToken: p.RefreshToken,
		Expiry:       p.Expiry,
	}
	if p.TokenURL == "" || p.ClientID == "" || p.RefreshToken == "" {
		if tok.Valid() {
			return oauth2.StaticTokenSource(tok)
		}
		return nil
	}
	ocfg := &oauth2.Config{
		ClientID:     p.ClientID,
		ClientSecret: p.ClientSecret,
		Endpoint: oauth2.Endpoint{
			TokenURL:  p.TokenURL,
			AuthStyle: oauth2.AuthStyle(p.AuthStyle),
		},
		Scopes: p.Scopes,
	}
	// Mirror the SDK's refresh context: detached from the caller's
	// cancellation, carrying the HTTP client oauth2 should use.
	rctx := context.WithValue(context.WithoutCancel(ctx), oauth2.HTTPClient, hc)
	target.teamID, target.userID = p.SlackTeamID, p.SlackUserID
	return newPersistingSource(rctx, ocfg.TokenSource(rctx, tok), ocfg, target, s, tok)
}

package store

import (
	"context"
	"errors"
	"testing"
)

// Update preserves the persisted OAuth grant by copying it forward inside the
// transaction — and hands it to prepare, which can therefore clear it. The
// handler clears it when the grant's identity (endpoint / auth mode / client
// id) moved; a token minted under one identity surviving into another is how
// a stale grant silently 403s every call.
func TestMcpServerUpdateGrantSurvivesUnlessCleared(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	s := NewMcpServerStore(db)

	cfg := &McpServerConfig{Name: "srv", OwnerID: NewID(), Config: []byte(`{"endpoint":"https://a/mcp","auth_mode":"oauth"}`)}
	if err := s.Create(ctx, cfg); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := s.SaveCurrentGrant(ctx, cfg.ID, cfg.EditVersion, `{"access_token":"tok"}`, false); err != nil {
		t.Fatalf("save token: %v", err)
	}

	// A plain update (nil prepare) keeps the grant.
	upd := &McpServerConfig{Name: "srv2", Config: cfg.Config, Scope: cfg.Scope, OwnerID: cfg.OwnerID}
	if err := s.Update(ctx, cfg.ID, upd, nil); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, err := s.Get(ctx, cfg.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.OAuthToken != `{"access_token":"tok"}` {
		t.Fatalf("grant after plain update = %q, want preserved", got.OAuthToken)
	}

	// A prepare that clears the copied-forward token drops it in the same
	// transaction.
	upd = &McpServerConfig{Name: "srv3", Config: cfg.Config, Scope: cfg.Scope, OwnerID: cfg.OwnerID}
	if err := s.Update(ctx, cfg.ID, upd, func(prev *McpServerConfig) error {
		upd.OAuthToken = ""
		return nil
	}); err != nil {
		t.Fatalf("clearing update: %v", err)
	}
	if got, err = s.Get(ctx, cfg.ID); err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.OAuthToken != "" {
		t.Fatalf("grant after clearing update = %q, want empty", got.OAuthToken)
	}
}

func TestMcpServerPrivateSlackGrantCannotMoveOrReturn(t *testing.T) {
	ctx := t.Context()
	db := newTestDB(t)
	s := NewMcpServerStore(db)
	user, err := NewUserStore(db).EnsureLocalUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &McpServerConfig{Name: "slack", Scope: ScopePrivate, OwnerID: NewID(), Config: []byte(`{"endpoint":"https://mcp.slack.com/mcp","auth_mode":"oauth"}`)}
	if err := s.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveCurrentGrant(ctx, cfg.ID, cfg.EditVersion, "grant", false); err != nil {
		t.Fatal(err)
	}
	if err := s.SetScope(ctx, cfg.ID, ScopeGlobal, cfg.OwnerID); !errors.Is(err, ErrSlackMCPPrivate) {
		t.Fatalf("scope: %v", err)
	}
	if err := s.SetOwner(ctx, cfg.ID, user.ID); !errors.Is(err, ErrSlackOAuthMove) {
		t.Fatalf("ownership: %v", err)
	}
	if err := s.ClearOAuthToken(ctx, cfg.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SetScope(ctx, cfg.ID, ScopeGlobal, cfg.OwnerID); !errors.Is(err, ErrSlackMCPPrivate) {
		t.Fatalf("scope after clearing OAuth: %v", err)
	}
	if err := s.SetOwner(ctx, cfg.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveCurrentGrant(ctx, cfg.ID, cfg.EditVersion, "late", false); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("late refresh: %v", err)
	}
	if got, err := s.Get(ctx, cfg.ID); err != nil || got.OAuthToken != "" {
		t.Fatalf("grant survived: %v", err)
	}
}

func TestMcpServerHostedSlackPrivate(t *testing.T) {
	ctx := t.Context()
	s := NewMcpServerStore(newTestDB(t))
	slack := []byte(`{"endpoint":"https://MCP.Slack.com.:443/mcp","auth_mode":"header"}`)
	cfg := &McpServerConfig{Name: "inbox", Scope: ScopeGlobal, OwnerID: NewID(), Config: slack}
	if err := s.Create(ctx, cfg); !errors.Is(err, ErrSlackMCPPrivate) {
		t.Fatalf("creating a global Slack server: %v", err)
	}
	cfg.Config = []byte(`{"endpoint":"https://mcp.slack.com.example.com/mcp"}`)
	if err := s.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	updated := *cfg
	updated.Config = slack
	if err := s.Update(ctx, cfg.ID, &updated, nil); !errors.Is(err, ErrSlackMCPPrivate) {
		t.Fatalf("repointing a global server to Slack: %v", err)
	}
	got, err := s.Get(ctx, cfg.ID)
	if err != nil || string(got.Config) != string(cfg.Config) {
		t.Fatalf("global endpoint changed: %v, %v", got, err)
	}
}

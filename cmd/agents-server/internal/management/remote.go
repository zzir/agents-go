package management

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"

	"github.com/zzir/agents-go/cmd/agents-server/internal/authz"
	"github.com/zzir/agents-go/cmd/agents-server/internal/mcpservers"
	"github.com/zzir/agents-go/cmd/agents-server/internal/providers"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Provider has no credential fields. The owner completes authentication separately.
type Provider struct {
	Name     string `json:"name"`
	Type     string `json:"type,omitempty"`
	BaseURL  string `json:"base_url,omitempty"`
	AuthMode string `json:"auth_mode,omitempty"`
}

// MCP describes a disabled HTTP server. The human grants trust separately.
type MCP struct {
	Name             string   `json:"name"`
	Endpoint         string   `json:"endpoint"`
	AuthMode         string   `json:"auth_mode,omitempty"`
	EnabledTools     []string `json:"enabled_tools"`
	MaxRetryAttempts int      `json:"max_retry_attempts,omitempty"`
	RetryBackoffMs   int      `json:"retry_backoff_ms,omitempty"`
}

func safeURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Hostname() != "" && (u.Scheme == "https" || u.Scheme == "http") && u.User == nil && u.RawQuery == "" && u.Fragment == "" && !u.ForceQuery && !strings.ContainsAny(u.Path, "?#@")
}

func providerView(p *store.Provider) Provider {
	cfg := Provider{p.Name, p.Type, p.BaseURL, p.AuthMode}
	if !safeURL(cfg.BaseURL) {
		cfg.BaseURL = ""
	}
	return cfg
}

func (c *change) provider() error {
	s := store.NewProviderStore(c.tx)
	p := &store.Provider{ID: c.id, OwnerID: c.actor.ID, Scope: store.ScopePrivate}
	if c.op != authz.Create {
		old, err := s.Get(c.ctx, c.id)
		if err != nil {
			return err
		}
		p = old
		c.pin([]any{p.Scope, p.OwnerID, p.UpdatedAt, p.AuthMode, p.APIKey != "", p.ChatGPTToken != ""})
		if err := c.references("providers", p.ID, c.op == authz.Delete); err != nil {
			return err
		}
	}
	before := providerView(p)
	if c.op == authz.Delete {
		c.effect("Remove this endpoint, its API key and any OAuth grant.")
		c.show(before, nil)
		n, err := s.DeleteIfUnreferenced(c.ctx, p.ID, c.actor.ID)
		if n != 0 {
			return ErrInvalid
		}
		return err
	}
	cfg := before
	if decode(c.fields, &cfg) != nil || cfg.BaseURL != "" && !safeURL(cfg.BaseURL) || p.BaseURL != "" && !safeURL(p.BaseURL) {
		return ErrInvalid
	}
	changed := !providers.SameEndpoint(p.Type, p.BaseURL, cfg.Type, cfg.BaseURL) || p.AuthMode != cfg.AuthMode
	if changed && (p.APIKey != "" || p.ChatGPTToken != "") {
		return ErrInvalid
	}
	p.Name, p.Type, p.BaseURL, p.AuthMode = cfg.Name, cfg.Type, cfg.BaseURL, cfg.AuthMode
	if store.NormalizeProvider(p) != nil || providers.Validate(p) != nil {
		return ErrInvalid
	}
	if changed || c.op == authz.Create {
		c.effect("Review the destination and enter a new credential or complete OAuth under Providers before use. No test runs now.")
	}
	c.show(before, providerView(p))
	if c.op == authz.Create {
		return s.Create(c.ctx, p)
	}
	return s.Update(c.ctx, c.id, p, nil)
}

func mcpView(name string, h store.HTTPMcpConfig) MCP {
	v := MCP{name, h.Endpoint, h.AuthMode, h.EnabledTools, h.MaxRetryAttempts, h.RetryBackoffMs}
	if !safeURL(v.Endpoint) {
		v.Endpoint = ""
	}
	return v
}

func (c *change) mcp() error {
	s := store.NewMcpServerStore(c.tx)
	m := &store.McpServerConfig{ID: c.id, OwnerID: c.actor.ID, Scope: store.ScopePrivate}
	h := store.HTTPMcpConfig{EnabledTools: []string{}}
	if c.op != authz.Create {
		old, err := s.Get(c.ctx, c.id)
		if err != nil || old.Enabled || c.services.MCPLive != nil && c.services.MCPLive(c.id) {
			return ErrInvalid
		}
		m = old
		h = store.HTTPMcpConfig{}
		if json.Unmarshal(m.Config, &h) != nil {
			return ErrInvalid
		}
		c.pin([]any{m.Scope, m.OwnerID, m.UpdatedAt, m.OAuthToken != "", h.ReadOnlyTools})
		if err := c.references("mcp", m.ID, c.op == authz.Delete); err != nil {
			return err
		}
	}
	before := mcpView(m.Name, h)
	if c.op == authz.Delete {
		c.effect("Remove this disabled server, saved credentials, trust and authorization.")
		c.show(before, nil)
		return s.DeleteOwnedBy(c.ctx, m.ID, c.actor.ID)
	}
	v := before
	v.EnabledTools = slices.Clone(before.EnabledTools)
	if decode(c.fields, &v) != nil || !safeURL(v.Endpoint) || strings.TrimSpace(v.Name) == "" || v.MaxRetryAttempts < -1 || v.RetryBackoffMs < 0 {
		return ErrInvalid
	}
	if v.AuthMode != "" && v.AuthMode != "oauth" && v.AuthMode != "header" {
		return ErrInvalid
	}
	for _, name := range v.EnabledTools {
		if strings.TrimSpace(name) == "" {
			return ErrInvalid
		}
	}
	changed := h.Endpoint != v.Endpoint || h.AuthMode != v.AuthMode
	if changed && (len(h.Headers) != 0 || h.OAuthClientID != "" || h.OAuthClientSecret != "" || m.OAuthToken != "") {
		return ErrInvalid
	}
	if changed || !slices.Equal(v.EnabledTools, h.EnabledTools) || (v.EnabledTools == nil) != (h.EnabledTools == nil) {
		h.ReadOnlyTools = nil
		c.effect("Recheck the tool selection and grant read-only trust manually.")
	}
	m.Name = strings.TrimSpace(v.Name)
	h.Endpoint, h.AuthMode, h.EnabledTools = v.Endpoint, v.AuthMode, v.EnabledTools
	h.MaxRetryAttempts, h.RetryBackoffMs = v.MaxRetryAttempts, v.RetryBackoffMs
	if mcpservers.ValidateSlackConfig(&h) != nil {
		return ErrInvalid
	}
	raw, err := json.Marshal(h)
	if err != nil {
		return err
	}
	// Unknown transport settings may contain authentication material.
	if len(m.Config) > 0 {
		var original, next map[string]json.RawMessage
		if json.Unmarshal(m.Config, &original) != nil || json.Unmarshal(raw, &next) != nil {
			return ErrInvalid
		}
		for name, data := range original {
			switch name {
			case "endpoint", "auth_mode", "enabled_tools", "read_only_tools", "max_retry_attempts", "retry_backoff_ms":
				continue
			default:
				if changed {
					if _, ok := next[name]; !ok {
						return ErrInvalid
					}
				}
				next[name] = data
			}
		}
		raw, err = json.Marshal(next)
		if err != nil {
			return err
		}
	}
	m.Config = raw
	c.show(before, mcpView(m.Name, h))
	c.effect("Remains disabled. Review this destination, enter credentials and connect manually under MCP servers.")
	if c.op == authz.Create {
		return s.Create(c.ctx, m)
	}
	return s.Update(c.ctx, m.ID, m, nil)
}

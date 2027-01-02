package store

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/uptrace/bun"
)

// McpServerStore persists MCP server connection configs.
type McpServerStore struct {
	*CrudStore[McpServerConfig]
}

// NewMcpServerStore returns an McpServerStore backed by db. Names are unique
// per scope (partial indexes, decisions §5.29); a duplicate is a UNIQUE error.
func NewMcpServerStore(db bun.IDB) *McpServerStore {
	return &McpServerStore{NewCrudStore[McpServerConfig](db, "mcp server config").withSecrets(sealMcpServer, openMcpServer)}
}

// IsSlackEndpoint identifies Slack's hosted MCP server independently of its configured name.
func IsSlackEndpoint(endpoint string) bool {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	return err == nil && strings.EqualFold(strings.TrimRight(u.Hostname(), "."), "mcp.slack.com")
}

// ErrSlackMCPPrivate protects user-authorized Slack access from sharing.
var ErrSlackMCPPrivate = errors.New("the hosted Slack MCP server must be private")

// CheckScope validates publishing against the endpoint even before authorization.
func (m *McpServerConfig) CheckScope() error {
	if m.Scope != ScopeGlobal {
		return nil
	}
	// Row locks can return sealed headers. Only the public endpoint is needed.
	var cfg struct {
		Endpoint string `json:"endpoint"`
	}
	if err := DecodeConfig(m.Config, &cfg); err != nil {
		return err
	}
	if IsSlackEndpoint(cfg.Endpoint) {
		return ErrSlackMCPPrivate
	}
	return nil
}

// Create inserts the server config, its credentials sealed.
func (s *McpServerStore) Create(ctx context.Context, m *McpServerConfig) error {
	if err := m.CheckScope(); err != nil {
		return err
	}
	return s.create(ctx, m)
}

// DeleteOwnedBy removes the server config while it still belongs to expectOwner.
func (s *McpServerStore) DeleteOwnedBy(ctx context.Context, id, expectOwner string) error {
	return removeUnreferenced(ctx, s.CrudStore, "mcp", id, expectOwner)
}

// SetScope moves the server config between global and private; expectOwner is the
// owner the caller authorized against.
func (s *McpServerStore) SetScope(ctx context.Context, id, scope, expectOwner string) error {
	return s.move(ctx, id, func(row *McpServerConfig) error {
		if row.OwnerID != expectOwner {
			return ErrOwnershipChanged
		}
		if row.Scope == scope {
			return ErrSameScope
		}
		row.Scope = scope
		return nil
	})
}

// SetOwner transfers the server config to another user.
func (s *McpServerStore) SetOwner(ctx context.Context, id, ownerID string) error {
	if err := requireUser(ctx, s.db, ownerID); err != nil {
		return err
	}
	return s.move(ctx, id, func(row *McpServerConfig) error {
		row.OwnerID = ownerID
		return nil
	})
}

// ErrSlackOAuthMove prevents a private user grant from changing hands.
var ErrSlackOAuthMove = errors.New("clear Slack OAuth authorization before transferring this MCP server")

func (s *McpServerStore) move(ctx context.Context, id string, change func(*McpServerConfig) error) error {
	var next McpServerConfig
	return s.updateInTx(ctx, id, &next, func(prev *McpServerConfig) error {
		next = *prev
		if err := change(&next); err != nil {
			return err
		}
		if err := next.CheckScope(); err != nil {
			return err
		}
		if prev.OAuthToken != "" && prev.OwnerID != next.OwnerID {
			var hc HTTPMcpConfig
			if err := DecodeConfig(prev.Config, &hc); err != nil {
				return err
			}
			if IsSlackEndpoint(hc.Endpoint) {
				return ErrSlackOAuthMove
			}
		}
		return nil
	})
}

// Update overwrites the server config; the stored row is read in the same
// transaction and handed to prepare (nil to skip), oauth_token already copied
// onto m. ErrNotFound when absent.
func (s *McpServerStore) Update(ctx context.Context, id string, m *McpServerConfig, prepare func(prev *McpServerConfig) error) error {
	return s.updateInTx(ctx, id, m, func(prev *McpServerConfig) error {
		m.OAuthToken = prev.OAuthToken
		if prepare != nil {
			if err := prepare(prev); err != nil {
				return err
			}
		}
		return m.CheckScope()
	})
}

// SaveOAuthToken persists the serialized OAuth token for the given server,
// updating only the oauth_token column.
func (s *McpServerStore) SaveOAuthToken(ctx context.Context, id, tokenJSON string) error {
	// A token written for a deleted server is ErrNotFound (updateColumn).
	return updateColumn(ctx, s.db, (*McpServerConfig)(nil), "mcp server oauth token", id, "oauth_token", sealSecret(labelMcpOAuthToken, tokenJSON))
}

// SaveCurrentGrant rejects a late callback or refresh after a config edit,
// sign-out, scope change or ownership transfer. A refresh itself never
// advances the edit counter: the live configuration is still the same.
func (s *McpServerStore) SaveCurrentGrant(ctx context.Context, id string, version int64, tokenJSON string, login bool) error {
	q := s.db.NewUpdate().Model((*McpServerConfig)(nil)).Set("oauth_token = ?", sealSecret(labelMcpOAuthToken, tokenJSON)).Where("id=? AND edit_version=?", id, version)
	if login {
		q = q.Set("edit_version=edit_version+1")
	}
	res, err := q.Exec(ctx)
	if err != nil {
		return err
	}
	if err := requireRows(res); err != nil {
		return ErrRevisionConflict
	}
	return nil
}

// ClearOAuthToken also invalidates any outstanding refresh.
func (s *McpServerStore) ClearOAuthToken(ctx context.Context, id string) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var current McpServerConfig
		if err := lockRow(ctx, tx, &current, "id=?", id); err != nil {
			return err
		}
		if err := checkEdited(ctx, id, &current); err != nil {
			return err
		}
		res, err := tx.NewUpdate().Model((*McpServerConfig)(nil)).Set("oauth_token=NULL").Set("edit_version=edit_version+1").Set("updated_at=?", time.Now().UTC()).Where("id=?", id).Exec(ctx)
		if err != nil {
			return err
		}
		return requireRows(res)
	})
}

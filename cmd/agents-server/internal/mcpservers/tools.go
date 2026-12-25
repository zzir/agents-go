package mcpservers

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/mcp"
)

// ToolEnabled uses the server's original, case-sensitive name. An explicit
// list also keeps tools introduced by a later tools/list_changed off.
func ToolEnabled(hc store.HTTPMcpConfig, name string) bool {
	return hc.EnabledTools == nil || slices.Contains(hc.EnabledTools, name)
}

var writeVerb = regexp.MustCompile("^(add|append|archive|assign|cancel|create|delete|edit|forward|grant|invite|join|kick|leave|move|openconversation|post|publish|remove|rename|revoke|schedule|send|set|share|submit|unarchive|update|upload|write)")

// KnownWrite marks operations that cannot receive a planning or approval
// exemption. A server's readOnlyHint cannot change this decision.
func KnownWrite(original string) bool {
	name := imToolSeparator.ReplaceAllString(strings.ToLower(original), "")
	return imWrites.MatchString(name) || writeVerb.MatchString(strings.TrimPrefix(strings.TrimPrefix(name, "mcp"), "slack"))
}

// PlanningTools applies the same restrictions to old records as to new saves.
func PlanningTools(hc store.HTTPMcpConfig) []string {
	var names []string
	for _, name := range hc.ReadOnlyTools {
		if name != "" && ToolEnabled(hc, name) && !KnownWrite(name) {
			names = append(names, name)
		}
	}
	return names
}

// The management endpoint reads the raw catalog. Every agent, including
// previews and restored approvals, gets only this restricted view.
type agentServer struct {
	agents.MCPServer
	updatedAt        time.Time
	manager          *Manager
	rows             *store.McpServerStore
	id, owner, scope string
}

// ForAgent binds the runtime view to one connection and saved configuration.
func ForAgent(live *mcp.Server, manager *Manager, rows *store.McpServerStore, row *store.McpServerConfig) agents.MCPServer {
	return &agentServer{MCPServer: live, updatedAt: row.UpdatedAt, manager: manager, rows: rows,
		id: row.ID, owner: row.OwnerID, scope: row.Scope}
}

var errToolUnavailable = errors.New("MCP tool is no longer available")

func (s *agentServer) current(ctx context.Context) (store.HTTPMcpConfig, error) {
	var hc store.HTTPMcpConfig
	row, err := s.rows.Get(ctx, s.id)
	if err != nil {
		return hc, err
	}
	if !row.Enabled || row.OwnerID != s.owner || row.Scope != s.scope || !row.UpdatedAt.Equal(s.updatedAt) || s.manager.Get(s.id) != s.MCPServer {
		return hc, errToolUnavailable
	}
	err = store.DecodeConfig(row.Config, &hc)
	return hc, err
}

func (s *agentServer) ListTools(ctx context.Context, rc *agents.RunContext, agent *agents.Agent) ([]*agents.Tool, error) {
	hc, err := s.current(ctx)
	if err != nil || hc.EnabledTools != nil && len(hc.EnabledTools) == 0 {
		return nil, err
	}
	tools, err := s.MCPServer.ListTools(ctx, rc, agent)
	if err != nil {
		return nil, err
	}
	out := make([]*agents.Tool, 0, len(tools))
	for _, tool := range tools {
		name := strings.TrimPrefix(tool.Name, ToolPrefix(s.Name()))
		if !ToolEnabled(hc, name) {
			continue
		}
		// The underlying tool can be cached and shared across agents.
		guarded := *tool
		guarded.OnInvoke = func(ctx context.Context, tc *agents.ToolContext, raw string) (agents.ToolResult, error) {
			current, err := s.current(ctx)
			if err != nil || !ToolEnabled(current, name) {
				return agents.ToolResult{}, errToolUnavailable
			}
			return tool.OnInvoke(ctx, tc, raw)
		}
		out = append(out, &guarded)
	}
	return out, nil
}

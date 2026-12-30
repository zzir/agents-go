package agents

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// resolveModel returns the Model for the given agent, honoring (in order) the
// agent's explicit ModelImpl, the run-level Model override, then the provider.
func (r *runner) resolveModel(agent *Agent) (Model, error) {
	if agent.ModelImpl != nil {
		return agent.ModelImpl, nil
	}
	if r.opts.Model.Override != nil {
		return r.opts.Model.Override, nil
	}
	if r.opts.Model.Provider != nil {
		return r.opts.Model.Provider.Model(agent.Model)
	}
	return nil, NewUserError("no model available: set Agent.ModelImpl, RunOptions.Model.Override, or RunOptions.Model.Provider")
}

// resolveSettings merges the run-level settings override over the agent's own.
func (r *runner) resolveSettings(agent *Agent) *ModelSettings {
	base := agent.ModelSettings
	if base == nil {
		base = &ModelSettings{}
	}
	s := base.Resolve(r.opts.Model.Settings)
	// Once an agent has called tools, tool_choice is left unset on its later turns.
	if !agent.DisableToolChoiceReset && s.ToolChoice != "" && r.toolsUsedBy[agent] {
		s.ToolChoice = ""
	}
	return s
}

// The model sees one function namespace, including handoffs.
type toolTarget struct {
	tool    *Tool
	handoff *Handoff
}

func (r *runner) resolveTools(ctx context.Context, agent *Agent, snap *turnSnapshot) error {
	add := func(name string, target toolTarget) error {
		if strings.TrimSpace(name) == "" {
			return NewUserError("empty tool or handoff name on agent %q", agent.Name)
		}
		if snap.targets == nil {
			snap.targets = make(map[string]toolTarget, len(agent.Tools)+len(agent.Handoffs))
		}
		if _, exists := snap.targets[name]; exists {
			return NewUserError("duplicate tool name %q on agent %q: tools, MCP tools and handoffs must have unique names", name, agent.Name)
		}
		snap.targets[name] = target
		return nil
	}

	snap.Handoffs = make([]Handoff, 0, len(agent.Handoffs))
	for _, h := range agent.Handoffs {
		if h.IsEnabled != nil {
			ok, err := h.IsEnabled(ctx, r.rc, agent)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
		}
		snap.Handoffs = append(snap.Handoffs, h)
		if err := add(h.ToolName, toolTarget{handoff: &snap.Handoffs[len(snap.Handoffs)-1]}); err != nil {
			return err
		}
	}

	snap.Tools = make([]*Tool, 0, len(agent.Tools))
	addTools := func(tools []*Tool, source string) error {
		for i, t := range tools {
			if t == nil {
				return NewUserError("agent %q: %s[%d] is nil", agent.Name, source, i)
			}
			enabled, err := t.enabled(ctx, r.rc, agent)
			if err != nil {
				return err
			}
			if !enabled {
				continue
			}
			if err := add(t.Name, toolTarget{tool: t}); err != nil {
				return err
			}
			snap.Tools = append(snap.Tools, t)
		}
		return nil
	}
	if err := addTools(agent.Tools, "Tools"); err != nil {
		return err
	}
	for i, server := range agent.MCPServers {
		if server == nil {
			return NewUserError("agent %q: MCPServers[%d] is nil", agent.Name, i)
		}
		tools, err := server.ListTools(ctx, r.rc, agent)
		if err != nil {
			return fmt.Errorf("listing tools of MCP server for agent %q: %w", agent.Name, err)
		}
		if err := addTools(tools, "MCP tools"); err != nil {
			return err
		}
	}
	return nil
}

// markToolsUsed records that agent called tools this run (for tool_choice reset).
func (r *runner) markToolsUsed(agent *Agent) {
	if r.toolsUsedBy == nil {
		r.toolsUsedBy = map[*Agent]bool{}
	}
	r.toolsUsedBy[agent] = true
}

// Keep the sorted name summary compatible with existing pauses.
func (r *runner) toolCallerNames() []string {
	names := make([]string, 0, len(r.toolsUsedBy))
	for agent := range r.toolsUsedBy {
		names = append(names, agent.Name)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

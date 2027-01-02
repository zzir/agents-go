package management

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zzir/agents-go/cmd/agents-server/internal/authz"
	"github.com/zzir/agents-go/cmd/agents-server/internal/guardrails"
	"github.com/zzir/agents-go/cmd/agents-server/internal/providers"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Agent excludes identity, sharing, role, credentials and management permissions.
type Agent struct {
	Name          string                `json:"name"`
	Model         string                `json:"model"`
	ProviderID    string                `json:"provider_id"`
	Description   string                `json:"description,omitempty"`
	Instructions  string                `json:"instructions,omitempty"`
	ContextWindow int                   `json:"context_window,omitempty"`
	Behavior      Behavior              `json:"behavior,omitempty"`
	Resilience    store.ResilienceGroup `json:"resilience,omitempty"`
	Guardrails    store.GuardrailGroup  `json:"guardrails,omitempty"`
	Session       store.SessionGroup    `json:"session,omitempty"`
	Approval      store.ApprovalGroup   `json:"approval,omitempty"`
	Compaction    store.CompactionGroup `json:"compaction,omitempty"`
	Memory        store.MemoryGroup     `json:"memory,omitempty"`
	Tools         []string              `json:"tools,omitempty"`
	Skills        []string              `json:"skills"`
	Handoffs      []string              `json:"handoffs,omitempty"`
}

// Behavior is the set of runnable-agent switches a proposal can edit.
type Behavior struct {
	MaxTurns              int    `json:"max_turns,omitempty"`
	HandoffDescription    string `json:"handoff_description,omitempty"`
	ToolChoiceReset       *bool  `json:"tool_choice_reset,omitempty"`
	StopAtTools           string `json:"stop_at_tools,omitempty"`
	HandoffInputFilter    string `json:"handoff_input_filter,omitempty"`
	MaxToolConcurrency    int    `json:"max_tool_concurrency,omitempty"`
	ToolNotFoundBehavior  string `json:"tool_not_found_behavior,omitempty"`
	ToolLoop              string `json:"tool_loop,omitempty"`
	ReasoningItemIDPolicy string `json:"reasoning_item_id_policy,omitempty"`
	Checklist             bool   `json:"checklist,omitempty"`
	BackgroundCommands    bool   `json:"background_commands,omitempty"`
	Subagents             bool   `json:"subagents,omitempty"`
	Vision                bool   `json:"vision,omitempty"`
	OverrideSystemPrompt  bool   `json:"override_system_prompt,omitempty"`
}

func agentView(a *store.AgentConfig) Agent {
	var result Agent
	data, _ := json.Marshal(a)
	_ = json.Unmarshal(data, &result)
	return result
}

func (c *change) references(kind, id string, protect bool) error {
	rows, err := store.AffectedAgents(c.ctx, c.tx, kind, id)
	if err != nil {
		return err
	}
	for _, a := range rows {
		if a.Behavior.Management != nil || protect || !c.actor.Delegated("agents", authz.Update, a.Scope, a.OwnerID) {
			return ErrInvalid
		}
		c.pin(a)
		c.effect("Affects future runs of " + a.Name + ".")
		if err := c.bindings(a.ID, false); err != nil {
			return err
		}
	}
	return nil
}

func (c *change) bindings(id string, revoking bool) error {
	// Revoking a live config also detaches definitions and stops sockets.
	if revoking {
		linked, err := c.tx.NewSelect().Model((*store.IMDefinition)(nil)).Where("agent_config_id=?", id).Exists(c.ctx)
		if err != nil || linked {
			return ErrInvalid
		}
	}
	var bots []store.IMAccount
	if err := c.tx.NewSelect().Model(&bots).Column("id", "name", "agent_config_id", "owner_id", "version", "task_agents", "enabled").Order("id").Scan(c.ctx); err != nil {
		return err
	}
	for _, bot := range bots {
		if bot.AgentConfigID != id && !slices.Contains(bot.TaskAgents, id) {
			continue
		}
		if bot.OwnerID != c.actor.ID || revoking {
			return ErrInvalid
		}
		c.pin(bot)
		c.effect("Slack connection " + bot.Name + " uses the new instructions, routing and tools on its next run. Missing access can stop it.")
	}
	return nil
}

func (c *change) reviewOrders(id string) error {
	var orders []store.SessionOrder
	if err := c.tx.NewSelect().Model(&orders).Where("agent_id=?", id).Order("id").Scan(c.ctx); err != nil {
		return err
	}
	for _, order := range orders {
		if order.OwnerID != c.actor.ID {
			return ErrInvalid
		}
		c.effect("Cancel pending session order " + order.ID + ".")
	}
	c.pin(digest(orders))
	return nil
}

func (c *change) agentReferences(a *store.AgentConfig) error {
	if a.Name == "" || utf8.RuneCountInString(a.Name) > 256 || a.Model == "" || a.ProviderID == "" || a.ContextWindow < 0 || a.Behavior.MaxTurns < 0 || a.Behavior.MaxToolConcurrency < 0 || store.RetiredChoice(a) {
		return ErrInvalid
	}
	ids := []string{a.ProviderID}
	for _, f := range a.Resilience.FallbackModels {
		ids = append(ids, f.ProviderID)
	}
	visible := func(scope, owner string) bool { return store.RefVisible(scope, owner, a.Scope, a.OwnerID) }
	for _, id := range ids {
		p, err := store.NewProviderStore(c.tx).Get(c.ctx, id)
		if err != nil || !visible(p.Scope, p.OwnerID) || providers.Validate(p) != nil || p.Type == providers.TypeSystemOne {
			return ErrInvalid
		}
		c.pin([]any{p.ID, p.Scope, p.OwnerID, p.UpdatedAt})
	}
	for _, id := range a.Tools {
		m, err := store.NewMcpServerStore(c.tx).Get(c.ctx, id)
		if err != nil || !visible(m.Scope, m.OwnerID) {
			return ErrInvalid
		}
		c.pin([]any{m.ID, m.Scope, m.OwnerID, m.UpdatedAt})
	}
	for _, id := range a.Skills {
		s := store.NewSkillStore(c.tx)
		sk, err := s.Get(c.ctx, id)
		if err != nil || !visible(sk.Scope, sk.OwnerID) {
			return ErrInvalid
		}
		chosen, err := s.GetByNameFor(c.ctx, sk.QualifiedName(), a.OwnerID)
		if err != nil || chosen.ID != id {
			return ErrInvalid
		}
		c.pin(sk)
	}
	for _, id := range a.Handoffs {
		target, err := store.NewAgentConfigStore(c.tx).Runnable(c.ctx, id)
		if err != nil || target.Behavior.Management != nil || id == a.ID || !visible(target.Scope, target.OwnerID) {
			return ErrInvalid
		}
		c.pin(target)
	}
	resolver := guardrails.NewResolver(store.NewGuardrailStore(c.tx))
	if err := resolver.ValidateNames(c.ctx, a.Guardrails.Guardrails); err != nil {
		return err
	}
	defs, err := resolver.List(c.ctx)
	if err != nil {
		return err
	}
	for _, g := range defs {
		if slices.Contains(a.Guardrails.Guardrails, g.Name) {
			c.pin(g)
		}
	}
	if c.services.ValidateAgent != nil {
		return c.services.ValidateAgent(c.ctx, c.tx, a)
	}
	return nil
}

func (c *change) agent() error {
	s := store.NewAgentConfigStore(c.tx)
	a := &store.AgentConfig{ID: c.id, Scope: store.ScopePrivate, OwnerID: c.actor.ID, Skills: store.StringList{}, Approval: store.ApprovalGroup{Mode: store.ApprovalModeNever}}
	if c.op != authz.Create {
		old, err := s.Runnable(c.ctx, c.id)
		if err != nil || old.Behavior.Management != nil || old.ID == c.binding.Agent {
			return ErrInvalid
		}
		a = old
		c.pin(digest(a))
		if err := c.references("agents", a.ID, c.op == authz.Delete); err != nil {
			return err
		}
		var sessions []store.Session
		if err := c.tx.NewSelect().Model(&sessions).Column("id", "owner_id", "gen").Where("agent_config_id=?", a.ID).Order("id").Scan(c.ctx); err != nil {
			return err
		}
		c.pin(sessions)
		c.effect(fmt.Sprintf("Retains %d conversations. Active runs keep their snapshots.", len(sessions)))
	}
	before := agentView(a)
	if c.op == authz.Delete {
		if err := c.bindings(a.ID, true); err != nil {
			return err
		}
		if err := c.triggers("agent_config_id"); err != nil {
			return err
		}
		var files []store.Memory
		if err := c.tx.NewSelect().Model(&files).Where("scope_kind=? AND scope_id=?", store.MemoryScopeAgent, a.ID).Order("id").Scan(c.ctx); err != nil {
			return err
		}
		if len(files) > 0 && !c.binding.Grants.Allows("memory", authz.Delete) {
			return ErrInvalid
		}
		c.pin(files)
		for _, f := range files {
			c.effect("Remove agent file " + f.Key)
		}
		if err := c.reviewOrders(a.ID); err != nil {
			return err
		}
		c.show(before, nil)
		return s.DeleteOwnedBy(c.ctx, c.id, c.actor.ID)
	}
	var patch Agent
	if decode(c.fields, &patch) != nil {
		return ErrInvalid
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(c.fields, &fields) != nil {
		return ErrInvalid
	}
	if v, ok := fields["behavior"]; ok {
		var behavior map[string]json.RawMessage
		if json.Unmarshal(v, &behavior) != nil {
			return ErrInvalid
		}
		for k := range behavior {
			if strings.EqualFold(k, "management") || strings.EqualFold(k, "purpose") {
				return ErrInvalid
			}
		}
	}
	if json.Unmarshal(c.fields, a) != nil || a.Behavior.Management != nil || a.Behavior.Purpose != "" {
		return ErrInvalid
	}
	a.Name = strings.TrimSpace(a.Name)
	a.Model = strings.TrimSpace(a.Model)
	if err := c.agentReferences(a); err != nil {
		return err
	}
	c.show(before, agentView(a))
	if c.op == authz.Create {
		return s.Create(c.ctx, a)
	}
	if err := c.bindings(a.ID, !a.SupportsIM()); err != nil {
		return err
	}
	if before.Session.SessionTools && !a.Session.SessionTools {
		if err := c.reviewOrders(a.ID); err != nil {
			return err
		}
	}
	return s.Update(c.ctx, a.ID, a, nil)
}

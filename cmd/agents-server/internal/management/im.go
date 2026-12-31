package management

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"

	"github.com/zzir/agents-go/cmd/agents-server/internal/authz"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Definition edits reusable behavior independently of installed copies.
type Definition struct {
	Name          string `json:"name"`
	Description   string `json:"description,omitempty"`
	AgentConfigID string `json:"agent_config_id"`
	ResponseMode  string `json:"response_mode,omitempty"`
}

func definitionView(d *store.IMDefinition) Definition {
	return Definition{d.Name, d.Description, d.AgentConfigID, d.ResponseMode}
}

func (c *change) definition() error {
	s := store.IMInTransaction(c.tx)
	d := &store.IMDefinition{OwnerID: c.actor.ID, Scope: store.ScopePrivate, ResponseMode: "passive"}
	if c.op != authz.Create {
		old, err := s.Definitions().Get(c.ctx, c.id)
		if err != nil {
			return err
		}
		d = old
		c.pin(*d)
		c.effect("Installed copies keep their pinned revision. Owners review and apply changes separately.")
	}
	before := definitionView(d)
	if c.op == authz.Delete {
		c.show(before, nil)
		return s.DeleteDefinition(c.ctx, d)
	}
	var patch Definition
	if decode(c.fields, &patch) != nil || json.Unmarshal(c.fields, d) != nil {
		return ErrInvalid
	}
	if d.AgentConfigID != "" {
		agent, err := store.NewAgentConfigStore(c.tx).Runnable(c.ctx, d.AgentConfigID)
		if err != nil || agent.Behavior.Management != nil {
			return ErrInvalid
		}
		c.pin(agent)
	}
	if c.op == authz.Create {
		if err := s.CreateDefinition(c.ctx, d); err != nil {
			return err
		}
		c.id = d.ID
	} else if err := s.UpdateDefinition(c.ctx, d); err != nil {
		return err
	}
	c.show(before, definitionView(d))
	c.revision = strconv.Itoa(d.Version)
	return nil
}

// Connection configures a stopped Slack installation without touching credentials or identity.
type Connection struct {
	Name                string   `json:"name"`
	DefinitionID        string   `json:"definition_id,omitempty"`
	DefinitionVersion   int      `json:"definition_version,omitempty"`
	WorkspaceID         string   `json:"workspace_id,omitempty"`
	Access              string   `json:"access,omitempty"`
	Members             []string `json:"members,omitempty"`
	Channels            []string `json:"channels,omitempty"`
	Approvers           []string `json:"approvers,omitempty"`
	DMApprover          string   `json:"dm_approver,omitempty"`
	GuardrailContact    string   `json:"guardrail_contact,omitempty"`
	TieredApprovals     bool     `json:"tiered_approvals,omitempty"`
	UnifiedApprovals    bool     `json:"unified_approvals,omitempty"`
	FollowupTools       bool     `json:"followup_tools,omitempty"`
	AllowScheduledPeers bool     `json:"allow_scheduled_peers,omitempty"`
	FileReplies         bool     `json:"file_replies,omitempty"`
	MCPServers          []string `json:"mcp_servers,omitempty"`
	TaskAgents          []string `json:"task_agents,omitempty"`
	TaskWorkflows       []string `json:"task_workflows,omitempty"`
	TaskCommands        bool     `json:"task_commands,omitempty"`
	Concurrency         int      `json:"concurrency,omitempty"`
	Instructions        string   `json:"instructions,omitempty"`
}

func connectionView(a *store.IMAccount) Connection {
	raw, _ := json.Marshal(a)
	var cfg Connection
	_ = json.Unmarshal(raw, &cfg)
	return cfg
}

func (c *change) connection() error {
	s := store.IMInTransaction(c.tx)
	var a *store.IMAccount
	var input Connection
	if c.op != authz.Delete && decode(c.fields, &input) != nil {
		return ErrInvalid
	}
	if c.op == authz.Create {
		d, err := s.Definitions().Get(c.ctx, input.DefinitionID)
		if err != nil || d.Version != input.DefinitionVersion {
			return ErrInvalid
		}
		c.pin(d)
		a, err = s.CreateConnection(c.ctx, c.actor.ID, input.Name, input.DefinitionID, input.DefinitionVersion)
		if err != nil {
			return err
		}
		c.id = a.ID
	} else {
		old, err := s.GetAccount(c.ctx, c.id)
		if err != nil || old.OwnerID != c.actor.ID || old.Enabled {
			return ErrInvalid
		}
		a = old
		c.pin(digest(a))
		if input.DefinitionID != "" || input.DefinitionVersion != 0 {
			return ErrInvalid
		}
	}
	before := connectionView(a)
	if c.op == authz.Delete {
		var schedules []store.IMSchedule
		if err := c.tx.NewSelect().Model(&schedules).Where("account_id=?", a.ID).Order("id").Scan(c.ctx); err != nil {
			return err
		}
		c.pin(schedules)
		for _, schedule := range schedules {
			c.effect("Remove schedule " + schedule.Name)
		}
		var deliveries []store.IMOutbound
		if err := c.tx.NewSelect().Model(&deliveries).Where("account_id=?", a.ID).Order("id").Scan(c.ctx); err != nil {
			return err
		}
		c.pin(digest(deliveries))
		var files []store.Memory
		places := c.tx.NewSelect().Model((*store.IMPlace)(nil)).ColumnExpr("CAST(id AS TEXT)").Where("account_id=?", a.ID)
		if err := c.tx.NewSelect().Model(&files).Where("(scope_kind=? AND scope_id=?) OR (scope_kind='chat' AND scope_id IN (?))", store.MemoryScopeIMAgent, a.ID, places).Order("id").Scan(c.ctx); err != nil {
			return err
		}
		c.pin(files)
		c.effect(fmt.Sprintf("Remove credentials, %d outbound delivery records, scheduled work and %d shared memory files. Conversation history remains detached and read-only.", len(deliveries), len(files)))
		c.show(before, nil)
		return s.DeleteAccount(c.ctx, a.ID, a.OwnerID, a.Version)
	}
	if json.Unmarshal(c.fields, a) != nil || a.Enabled {
		return ErrInvalid
	}
	agent, err := store.NewAgentConfigStore(c.tx).Runnable(c.ctx, a.AgentConfigID)
	if err != nil || agent.Behavior.Management != nil {
		return ErrInvalid
	}
	c.pin(agent)
	if a.WorkspaceID != "" {
		var ws store.Workspace
		if !store.IsID(a.WorkspaceID) || c.tx.NewSelect().Model(&ws).Column("id", "owner_id", "sandbox_id", "name", "revision", "runtime_gen").Where("id=? AND owner_id=?", a.WorkspaceID, c.actor.ID).Scan(c.ctx) != nil {
			return ErrInvalid
		}
		c.pin([]any{ws, ws.RuntimeGen})
		c.effect("Workspace " + ws.Name + " supplies files and command access when activated.")
	}
	for _, id := range a.TaskAgents {
		target, err := store.NewAgentConfigStore(c.tx).Runnable(c.ctx, id)
		if err != nil || target.Behavior.Management != nil {
			return ErrInvalid
		}
		c.pin(target)
	}
	for _, id := range a.TaskWorkflows {
		wf, err := store.NewWorkflowStore(c.tx).Get(c.ctx, id)
		if err != nil {
			return ErrInvalid
		}
		c.pin(wf)
	}
	for _, id := range a.MCPServers {
		m, err := store.NewMcpServerStore(c.tx).Get(c.ctx, id)
		if err != nil || !slices.Contains(agent.Tools, id) || !a.AllowsMCP(m) {
			return ErrInvalid
		}
		c.pin([]any{m.ID, m.UpdatedAt})
	}
	a.AppToken, a.BotToken = "********", "********"
	if err := s.SaveAccount(c.ctx, a, "********"); err != nil {
		return err
	}
	c.show(before, connectionView(a))
	c.revision = strconv.Itoa(a.Version)
	c.effect("Remains disabled. Enter credentials, verify the workspace and activate manually. An empty channel list allows eligible channels and does not limit DMs.")
	if a.Access == "members" {
		c.effect("Allows eligible Slack workspace members even without a workbench account.")
	}
	return nil
}

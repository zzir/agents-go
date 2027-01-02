// Package handler implements the HTTP and WebSocket request handlers for the
// agents-server API.
package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/guardrails"
	"github.com/zzir/agents-go/cmd/agents-server/internal/providers"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// AgentConfigHandler serves CRUD endpoints for agent configurations.
type AgentConfigHandler struct {
	store *store.AgentConfigStore
	// mcpServers resolves the MCP server ids the tools field names, at save time.
	mcpServers *store.McpServerStore
	// guardrails resolves guardrail names at save time.
	guardrails *guardrails.Resolver
	// providers resolves provider_id at save time (the read side is
	// ProviderStore.DeleteIfUnreferenced).
	providers *store.ProviderStore
	// skills backs the reference-scope validation of the skills selection.
	skills *store.SkillStore
}

// NewAgentConfigHandler returns a handler over the agent store and the stores
// its validation reads. Every argument is required; a nil is a wiring error.
func NewAgentConfigHandler(s *store.AgentConfigStore, mcpServers *store.McpServerStore, providers *store.ProviderStore, skills *store.SkillStore, guardrails *guardrails.Resolver) *AgentConfigHandler {
	if s == nil || mcpServers == nil || providers == nil || skills == nil || guardrails == nil {
		panic("handler: NewAgentConfigHandler needs every store")
	}
	return &AgentConfigHandler{store: s, mcpServers: mcpServers, providers: providers, skills: skills, guardrails: guardrails}
}

// avatarPath is the shape of a built-in avatar reference — a same-origin path
// into the catalog shipped with the UI, never an arbitrary URL.
var avatarPath = regexp.MustCompile(`^/avatars/[A-Za-z0-9_-]+\.svg$`)

// validateAgentConfig checks a Create/Update body against what a run would
// otherwise hit at run time.
func (h *AgentConfigHandler) validateAgentConfig(c *gin.Context, ac *store.AgentConfig) error {
	ctx := c.Request.Context()
	if store.RetiredChoice(ac) {
		return badRequest("remove retired workflow tools from tool choice, stop and approval lists")
	}
	if ac.Name == "" {
		return badRequest("name is required")
	}
	if err := nameFits(ac.Name); err != nil {
		return err
	}
	// No provider ships a default model: an empty one is refused at save.
	if strings.TrimSpace(ac.Model) == "" {
		return badRequest("model is required")
	}
	// Only the built-in catalog: the CSP blocks an external image URL — invariant 50.
	if ac.Avatar != "" && !avatarPath.MatchString(ac.Avatar) {
		return badRequest("avatar must be a built-in path (/avatars/<name>.svg) or empty")
	}
	// A provider that does not exist, or that this scope may not reference,
	// is refused at save — decisions §5.29.
	if ac.ProviderID != "" {
		if err := h.providerRef(c, ac, ac.ProviderID, "provider_id"); err != nil {
			return err
		}
	}
	if ac.IsDecision() {
		if ac.ProviderID == "" {
			return badRequest("a decision agent needs a provider")
		}
		hasTools := len(ac.Handoffs)+len(ac.Tools)+len(ac.Skills) != 0
		hasApproval := ac.Approval.Mode != "" || ac.Approval.CommandReview != "" || len(ac.Approval.ApproveTools) != 0
		hasRetry := ac.Resilience.RetryEnabled || ac.Resilience.RetryPolicy != "" || len(ac.Resilience.FallbackModels) != 0
		hasOutput := ac.ErrorHandlers != "" || len(ac.Guardrails.Guardrails) != 0 || ac.Guardrails.OutputSchema != ""
		if hasTools || hasApproval || hasRetry || hasOutput || ac.Instructions != "" || ac.ModelSettings != "" || ac.ContextWindow != 0 ||
			ac.Behavior != (store.BehaviorGroup{Purpose: "decision"}) || ac.Session != (store.SessionGroup{}) ||
			ac.Memory != (store.MemoryGroup{}) || ac.Compaction != (store.CompactionGroup{}) {
			return badRequest("decision agents accept only identity, provider and model")
		}
		return nil
	}
	if err := bridge.ValidateAgentToolNames(ctx, h.mcpServers, ac.Tools); err != nil {
		return badRequest(err.Error())
	}
	// The same decode backs the build: what does not parse is refused here.
	if _, err := bridge.DecodeAgentSpec(ac); err != nil {
		return badRequest(err.Error())
	}
	for i, e := range ac.Resilience.FallbackModels {
		if err := h.providerRef(c, ac, e.ProviderID, fmt.Sprintf("fallback_models[%d].provider_id", i)); err != nil {
			return err
		}
	}
	// MCP servers, skills and handoff targets must be ones this scope may name;
	// a missing id, or one the caller cannot see, is dropped by the run the
	// same way — invariant 13.
	for _, id := range ac.Tools {
		if ms, err := h.mcpServers.Get(ctx, id); err == nil {
			if reason, _ := refRefusal(c, "MCP server", ms.Name, ms.Scope, ms.OwnerID, ac.Scope, ac.OwnerID); reason != "" {
				return badRequest(reason)
			}
		}
	}
	for _, id := range ac.Skills {
		if sk, err := h.skills.Get(ctx, id); err == nil {
			if reason, _ := refRefusal(c, "skill", sk.Name, sk.Scope, sk.OwnerID, ac.Scope, ac.OwnerID); reason != "" {
				return badRequest(reason)
			}
		}
	}
	for _, id := range ac.Handoffs {
		if target, err := h.store.Get(ctx, id); err == nil {
			if reason, _ := refRefusal(c, "handoff agent", target.Name, target.Scope, target.OwnerID, ac.Scope, ac.OwnerID); reason != "" {
				return badRequest(reason)
			}
			if target.IsDecision() {
				return badRequest("a decision agent cannot receive handoffs")
			}
		}
	}
	if err := h.guardrails.ValidateNames(ctx, ac.Guardrails.Guardrails); err != nil {
		return badRequest(err.Error())
	}
	return nil
}

// providerRef checks that the agent may name provider id; field words the
// refusal. A provider the caller cannot see reads as absent.
func (h *AgentConfigHandler) providerRef(c *gin.Context, ac *store.AgentConfig, id, field string) error {
	absent := badRequest(field + " names no provider")
	pv, err := h.providers.Get(c.Request.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return absent
		}
		return err
	}
	switch reason, hidden := refRefusal(c, "provider", pv.Name, pv.Scope, pv.OwnerID, ac.Scope, ac.OwnerID); {
	case hidden:
		return absent
	case reason != "":
		return badRequest(reason)
	}
	if ac.IsDecision() {
		if err := providers.ValidateDecision(*pv); err != nil {
			return badRequest(err.Error())
		}
	} else if pv.Type == providers.TypeSystemOne {
		return badRequest("System One requires a decision agent")
	}
	if err := providers.Validate(pv); err != nil {
		return badRequest(field + ": " + err.Error())
	}
	return nil
}

// List responds with all agent configurations.
//
//	@Summary	List agents
//	@Tags		agents
//	@Produce	json
//	@Success	200	{array}		store.AgentConfig
//	@Failure	500	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			listAgents
//	@Router		/agents [get]
func (h *AgentConfigHandler) List(c *gin.Context) error {
	configs, err := listVisible(c, h.store.CrudStore)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, configs)
	return nil
}

// Create persists a new agent configuration from the request body.
//
//	@Summary		Create agent
//	@Description	No secret lives here: the credential is on the agent's provider, and each resilience.fallback_models entry names a provider by provider_id (an api_key in an entry is 400). Tool selections whose statically known tool names would collide are rejected.
//	@Tags			agents
//	@Accept			json
//	@Produce		json
//	@Param			agent	body		agentCreate	true	"Agent configuration"
//	@Success		201		{object}	store.AgentConfig
//	@Failure		400		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				createAgent
//	@Router			/agents [post]
func (h *AgentConfigHandler) Create(c *gin.Context) error {
	if err := rejectCreateReview(c); err != nil {
		return err
	}
	var input agentCreate
	if err := decodeObject(c, &input, "name", "model", "skills"); err != nil {
		return badRequest(err.Error())
	}
	ac := input.row()
	ac.Scope = input.Scope

	if err := stampCreateScope(c, &ac.Scope, &ac.OwnerID); err != nil {
		return err
	}
	// A new agent's approval mode is explicit.
	if !ac.IsDecision() && ac.Approval.Mode == "" {
		ac.Approval.Mode = store.ApprovalModeNever
	}
	if err := h.validateAgentConfig(c, &ac); err != nil {
		return err
	}
	if err := h.store.Create(c.Request.Context(), &ac); err != nil {
		return err // duplicate name -> 409
	}
	created(c, ac.ID, ac)
	return nil
}

// Get responds with the agent configuration identified by the id path
// parameter.
//
//	@Summary	Get agent
//	@Tags		agents
//	@Produce	json
//	@Param		id	path		string	true	"Agent ID"
//	@Success	200	{object}	store.AgentConfig
//	@Failure	404	{object}	ErrorResponse
//	@Failure	500	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			getAgent
//	@Router		/agents/{id} [get]
func (h *AgentConfigHandler) Get(c *gin.Context) error {
	ac, err := gatedRow(c, h.store.CrudStore, agentScope, visibleRow)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, ac)
	return nil
}

// Update overwrites the agent configuration identified by the id path parameter.
//
//	@Summary		Update agent
//	@Description	Full replace. Each resilience.fallback_models entry names a provider by provider_id. Tool selections whose statically known tool names would collide are rejected.
//	@Tags			agents
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string		true	"Agent ID"
//	@Param			agent	body		AgentInput	true	"Agent configuration"
//	@Success		200		{object}	store.AgentConfig
//	@Failure		400		{object}	ErrorResponse
//	@Failure		404		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Security		BearerAuth
//
//	@Param			Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID				replaceAgent
//	@Router			/agents/{id} [put]
func (h *AgentConfigHandler) Update(c *gin.Context) error {
	var input AgentInput
	if err := decodeObject(c, &input, "name", "model", "skills"); err != nil {
		return badRequest(err.Error())
	}
	ac := input.row()

	id := c.Param("id")
	cur, err := gatedRow(c, h.store.CrudStore, agentScope, editableRow)
	if err != nil {
		return err
	}
	if err := reviewScoped(c, cur, false); err != nil {
		return err
	}
	ctx := c.Request.Context()
	// Scope and owner never move on an update (POST /:id/scope does); the
	// validation runs with the row's real scope.
	ac.Scope, ac.OwnerID = cur.Scope, cur.OwnerID
	if ac.Behavior.Purpose != cur.Behavior.Purpose {
		return badRequest("agent purpose cannot change")
	}
	if err := h.validateAgentConfig(c, &ac); err != nil {
		return err
	}
	// ownershipGuard turns a transfer that landed since into 409.
	err = h.store.Update(ctx, id, &ac, ownershipGuard(cur.Scope, cur.OwnerID, agentScope,
		func(prev *store.AgentConfig) error {
			ac.Scope, ac.OwnerID = prev.Scope, prev.OwnerID
			return nil
		}))
	if err != nil {
		return err // duplicate name -> 409, not-found -> 404
	}
	c.JSON(http.StatusOK, ac)
	return nil
}

// Delete removes the agent configuration identified by the id path parameter.
//
//	@Summary		Delete agent
//	@Description	The memory scoped to the agent and the triggers that fire it are deleted with it.
//	@Tags			agents
//	@Param			id	path	string	true	"Agent ID"
//	@Success		204	"deleted"
//	@Failure		404	{object}	ErrorResponse
//	@Failure		500	{object}	ErrorResponse
//	@Security		BearerAuth
//
//	@Param			Expected-Revision		header	string	true	"Original configuration revision"
//	@Param			Expected-Set-Revision	header	string	true	"Reviewed dependency set"
//
//	@ID				deleteAgent
//	@Router			/agents/{id} [delete]
func (h *AgentConfigHandler) Delete(c *gin.Context) error {
	if err := deleteOwned(c, h.store.CrudStore, agentScope, h.store.DeleteOwnedBy); err != nil {
		return err
	}
	c.Status(http.StatusNoContent)
	return nil
}

// SetScope promotes an agent to global (every reference must be global too)
// or demotes it back to its author's private set — decisions §5.29.
//
//	@Summary	Change an agent's scope
//	@Tags		agents
//	@Accept		json
//	@Param		id		path	string		true	"Agent ID"
//	@Param		scope	body	scopeReq	true	"global or private"
//	@Success	204
//	@Failure	400	{object}	ErrorResponse	"a promote holds non-global references"
//	@Failure	409	{object}	ErrorResponse	"name collision in the target scope"
//	@Security	BearerAuth
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			setAgentScope
//	@Router		/agents/{id}/scope [post]
func (h *AgentConfigHandler) SetScope(c *gin.Context) error {
	// The store rechecks ownership and references after the handler's validation.
	return setScope(c, h.store.CrudStore, "agent", agentScope,
		func(ac *store.AgentConfig, target string) error {
			ac.Scope = target
			return h.validateAgentConfig(c, ac)
		},
		h.store.SetScope)
}

// SetOwner transfers the agent to another account (admin).
//
//	@Summary	Reassign an agent's owner (admin)
//	@Tags		agents
//	@Accept		json
//	@Param		id		path	string			true	"Agent ID"
//	@Param		body	body	SetOwnerRequest	true	"The new owner"
//	@Success	204
//	@Failure	400	{object}	ErrorResponse	"malformed body, or no such user"
//	@Failure	409	{object}	ErrorResponse	"name collision in the target owner's namespace"
//	@Security	BearerAuth
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			setAgentOwner
//	@Router		/agents/{id}/owner [put]
func (h *AgentConfigHandler) SetOwner(c *gin.Context) error {
	return setOwner(c, func(ctx context.Context, id, userID string) error {
		ac, err := h.store.Get(ctx, id)
		if err != nil {
			return err
		}
		// References are re-validated as the new owner — decisions §5.29.
		if err := reviewScoped(c, ac, false); err != nil {
			return err
		}
		ctx = c.Request.Context()
		ac.OwnerID = userID
		if err := h.validateAgentConfig(c, ac); err != nil {
			return err
		}
		err = h.store.TransferOwner(ctx, id, userID)
		if errors.Is(err, store.ErrProviderScope) {
			return badRequest("the new owner cannot see this agent's provider; repoint or publish it first")
		}
		return err
	})
}

// agentScope reads an agent's (scope, owner) pair for the scoped-CRUD gates.
func agentScope(a *store.AgentConfig) (string, string) { return a.Scope, a.OwnerID }

// AgentInput accepts only editable fields.
type AgentInput struct {
	Name          string                `json:"name"`
	Description   string                `json:"description,omitempty"`
	Avatar        string                `json:"avatar,omitempty"`
	Instructions  string                `json:"instructions"`
	Model         string                `json:"model"`
	ProviderID    string                `json:"provider_id,omitempty"`
	ContextWindow int                   `json:"context_window,omitempty"`
	Behavior      agentBehavior         `json:"behavior"`
	Resilience    store.ResilienceGroup `json:"resilience"`
	Guardrails    store.GuardrailGroup  `json:"guardrails"`
	Session       store.SessionGroup    `json:"session"`
	Approval      store.ApprovalGroup   `json:"approval"`
	Compaction    store.CompactionGroup `json:"compaction"`
	Memory        store.MemoryGroup     `json:"memory"`
	ModelSettings string                `json:"model_settings,omitempty"`
	Tools         store.StringList      `json:"tools,omitempty"`
	Skills        store.StringList      `json:"skills"`
	Handoffs      store.StringList      `json:"handoffs,omitempty"`
	ErrorHandlers string                `json:"error_handlers,omitempty"`
}
type agentCreate struct {
	AgentInput
	Scope string `json:"scope,omitempty"`
}

func (in AgentInput) row() store.AgentConfig {
	return store.AgentConfig{
		Name:          in.Name,
		Description:   in.Description,
		Avatar:        in.Avatar,
		Instructions:  in.Instructions,
		Model:         in.Model,
		ProviderID:    in.ProviderID,
		ContextWindow: in.ContextWindow,
		Behavior:      store.BehaviorGroup(in.Behavior),
		Resilience:    in.Resilience,
		Guardrails:    in.Guardrails,
		Session:       in.Session,
		Approval:      in.Approval,
		Compaction:    in.Compaction,
		Memory:        in.Memory,
		ModelSettings: in.ModelSettings,
		Tools:         in.Tools,
		Skills:        in.Skills,
		Handoffs:      in.Handoffs,
		ErrorHandlers: in.ErrorHandlers,
	}
}

// Keep persistence decoding independent of the closed HTTP request.
type agentBehavior store.BehaviorGroup

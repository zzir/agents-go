package handler

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func (h *PlaygroundHandler) runnableAgent(c *gin.Context) (*store.AgentConfig, error) {
	ac, err := h.runner.Deps.AgentConfigs.Runnable(c.Request.Context(), c.Param("id"))
	if err != nil {
		return nil, err
	}
	if err := visibleRow(c, ac.Scope, ac.OwnerID); err != nil {
		return nil, err
	}
	if err := runnableRow(c, ac.Scope, ac.OwnerID); err != nil {
		return nil, err
	}
	return ac, nil
}

// AgentSkills returns the skills available in the caller's own chat.
//
//	@Summary	List skill commands
//	@Tags		agents
//	@Produce	json
//	@Param		id	path		string	true	"Agent ID"
//	@Success	200	{array}		bridge.SkillCommand
//	@Failure	403	{object}	ErrorResponse
//	@Failure	404	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			listAgentSkills
//	@Router		/agents/{id}/skills [get]
func (h *PlaygroundHandler) AgentSkills(c *gin.Context) error {
	ac, err := h.runnableAgent(c)
	if err != nil {
		return err
	}
	u, _ := server.CurrentUser(c)
	commands, err := bridge.SkillCommands(c.Request.Context(), h.runner.Deps.Skills, ac.Skills, u.ID)
	if err != nil {
		return err
	}
	if commands == nil {
		commands = []bridge.SkillCommand{}
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, commands)
	return nil
}

type skillDraftRequest struct {
	Request string `json:"request" binding:"required,max=16000"`
	// SessionID optionally supplies the caller's recent personal chat.
	SessionID string `json:"session_id,omitempty"`
}

type skillDraft struct {
	Content string `json:"content"`
}

// DraftSkill returns an editable document. Creating it is a separate request.
//
//	@Summary	Draft a private skill with the selected agent's model
//	@Tags		agents
//	@Accept		json
//	@Produce	json
//	@Param		id		path		string				true	"Agent ID"
//	@Param		draft	body		skillDraftRequest	true	"Skill request"
//	@Success	200		{object}	skillDraft
//	@Failure	400		{object}	ErrorResponse
//	@Failure	403		{object}	ErrorResponse
//	@Failure	404		{object}	ErrorResponse
//	@Failure	409		{object}	ErrorResponse
//	@Failure	503		{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			draftSkill
//	@Router		/agents/{id}/skills/draft [post]
func (h *PlaygroundHandler) DraftSkill(c *gin.Context) error {
	ac, err := h.runnableAgent(c)
	if err != nil {
		return err
	}
	var req skillDraftRequest
	if err := decodeObject(c, &req, "request"); err != nil || strings.TrimSpace(req.Request) == "" || utf8.RuneCountInString(req.Request) > 16000 || (req.SessionID != "" && !store.IsID(req.SessionID)) {
		return badRequest("Provide a skill request of up to 16000 characters and a valid session ID if using chat history.")
	}
	u, _ := server.CurrentUser(c)
	content, err := h.runner.DraftSkill(c.Request.Context(), u.ID, ac.ID, req.SessionID, req.Request)
	if err != nil {
		return systemTaskError(err)
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, skillDraft{Content: content})
	return nil
}

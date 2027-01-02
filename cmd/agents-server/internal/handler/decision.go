package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// TestDecisions evaluates fixed inputs without creating a session.
//
//	@Summary		Test a system reviewer
//	@Description	Admin only. Sends five synthetic samples to the saved model. This may incur charges. No commands run or settings change.
//	@Tags			agents
//	@Produce		json
//	@Param			id	path		string	true	"Global agent ID"
//	@Success		200	{array}		bridge.DecisionSample
//	@Failure		400	{object}	ErrorResponse
//	@Failure		403	{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				testDecisions
//	@Router			/agents/{id}/decision-test [post]
func (h *PlaygroundHandler) TestDecisions(c *gin.Context) error {
	samples, err := h.runner.Deps.TestDecisions(c.Request.Context(), c.Param("id"))
	if err != nil {
		return badRequest("select a global reviewer and provider owned by active admins")
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, samples)
	return nil
}

// DecisionUsage returns per-role live usage.
//
//	@Summary		Get live review totals since startup
//	@Description	Admin only. Totals are per agent ID across model edits and exclude synthetic tests.
//	@Tags			agents
//	@Produce		json
//	@Param			id	path		string	true	"Global agent ID"
//	@Success		200	{object}	map[string]bridge.DecisionUsage
//	@Failure		404	{object}	ErrorResponse
//	@Failure		403	{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				getDecisionUsage
//	@Router			/agents/{id}/decision-usage [get]
func (h *PlaygroundHandler) DecisionUsage(c *gin.Context) error {
	id := c.Param("id")
	ac, err := h.runner.Deps.AgentConfigs.Get(c.Request.Context(), id)
	if err != nil || ac.Scope != store.ScopeGlobal {
		return errNotFound
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, h.runner.Deps.ReviewUsage(id))
	return nil
}

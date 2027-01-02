package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// IMMemoryDecision applies to the exact change shown to the connection owner.
type IMMemoryDecision struct {
	Approve *bool `json:"approve" binding:"required"`
	// MemoryScope is required for a choice of destinations and for any IM agent write.
	MemoryScope string `json:"memory_scope,omitempty"`
}

// MemoryProposals lists pending memory changes for the caller's own connections.
//
//	@Summary		List pending IM memory changes
//	@Description	Returns up to ten proposals for connections owned by the caller, oldest first.
//	@Tags			im
//	@Produce		json
//	@Success		200	{array}		store.IMMemoryProposal
//	@Failure		403	{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				listImMemoryProposals
//	@Router			/im/memory-proposals [get]
func (h *IMHandler) MemoryProposals(c *gin.Context) error {
	u, _ := server.CurrentUser(c)
	rows, err := h.st.IM.MemoryProposals(c.Request.Context(), u.ID)
	if err != nil {
		return err
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, nonNilList(rows))
	return nil
}

// DecideMemoryProposal records the owner's decision independently of the Slack reply.
//
//	@Summary		Approve or reject an IM memory change
//	@Description	Only the connection owner can use this endpoint. A decision closes any matching Slack card without resuming the run.
//	@Tags			im
//	@Accept			json
//	@Produce		json
//	@Param			id			path	string				true	"Proposal ID"
//	@Param			decision	body	IMMemoryDecision	true	"Approve the proposed change or reject it"
//	@Success		204
//	@Failure		400,403,404,409	{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				decideImMemoryProposal
//	@Router			/im/memory-proposals/{id}/decision [post]
func (h *IMHandler) DecideMemoryProposal(c *gin.Context) error {
	var req IMMemoryDecision
	if !decodeIMSettings(c, &req) || req.Approve == nil {
		return badRequest("set approve to true or false")
	}
	u, _ := server.CurrentUser(c)
	if req.MemoryScope != "" && (!*req.Approve || (req.MemoryScope != store.MemoryScopeAgent && req.MemoryScope != store.MemoryScopeChat)) {
		return badRequest("choose agent or chat when approving a memory change")
	}
	err := h.st.IM.DecideMemoryProposal(c.Request.Context(), u.ID, c.Param("id"), *req.Approve, req.MemoryScope)
	switch {
	case errors.Is(err, store.ErrIMConflict), errors.Is(err, store.ErrIMAccess),
		errors.Is(err, memory.ErrConflict), errors.Is(err, memory.ErrNotFound):
		return conflict("the proposed change is out of date. Refresh pending memory changes")
	case errors.Is(err, memory.ErrInvalid), errors.Is(err, store.ErrMemoryForbidden), errors.Is(err, store.ErrMemoryScope),
		errors.Is(err, store.ErrMemoryLimit), errors.Is(err, store.ErrMemoryTooLarge):
		return badRequest("the proposed change violates memory rules or limits")
	case err != nil:
		return err
	}
	h.svc.MemoryProposalsChanged(u.ID)
	c.Status(http.StatusNoContent)
	return nil
}

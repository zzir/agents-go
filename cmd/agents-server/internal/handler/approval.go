package handler

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// ApprovalHandler serves the REST surface for human-in-the-loop approvals:
// listing what waits, and approving or rejecting a pending tool call.
type ApprovalHandler struct {
	store  *store.PendingApprovalStore
	runner *bridge.Runner
}

// NewApprovalHandler returns a handler backed by the pending-approval store
// and the runner.
func NewApprovalHandler(s *store.PendingApprovalStore, runner *bridge.Runner) *ApprovalHandler {
	return &ApprovalHandler{store: s, runner: runner}
}

// SessionApproval is a pending approval enriched with the background task it
// belongs to; empty for the session's own foreground run.
type SessionApproval struct {
	store.PendingApproval
	ToolCalls []store.PendingToolCall `json:"tool_calls,omitempty"`
	TaskID    string                  `json:"task_id,omitempty"`
	TaskLabel string                  `json:"task_label,omitempty"`
}

// ListBySession responds with the pending approvals for the session
// identified by the id path parameter.
//
//	@Summary		List pending approvals
//	@Description	Tool calls the session is paused on, awaiting a human decision. Survives restarts.
//	@Tags			approvals
//	@Produce		json
//	@Param			id	path		string	true	"Session ID"
//	@Success		200	{array}		SessionApproval
//	@Failure		500	{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				listSessionApprovals
//	@Router			/sessions/{id}/approvals [get]
func (h *ApprovalHandler) ListBySession(c *gin.Context) error {
	ctx := c.Request.Context()
	items, err := h.store.ListBySession(ctx, c.Param("id"))
	if err != nil {
		return err
	}
	out := make([]SessionApproval, 0, len(items))
	for _, it := range items {
		out = append(out, SessionApproval{PendingApproval: it, ToolCalls: it.ParsedToolCalls()})
	}
	// Approvals paused inside the session's background tasks surface here too,
	// tagged with their task.
	taskItems, err := h.store.ListByParentTasks(ctx, c.Param("id"))
	if err != nil {
		return err
	}
	for _, it := range taskItems {
		out = append(out, SessionApproval{PendingApproval: it.PendingApproval, ToolCalls: it.ParsedToolCalls(), TaskID: it.TaskID, TaskLabel: it.TaskLabel})
	}
	c.JSON(http.StatusOK, out)
	return nil
}

// List responds with every decision the caller's conversations wait on.
//
//	@Summary		List the caller's pending approvals
//	@Description	Every tool call and workflow step waiting on the caller, across conversations and their background tasks, oldest first. Read-only: a decision is made on the call itself.
//	@Tags			approvals
//	@Produce		json
//	@Success		200	{array}		bridge.PendingCall
//	@Failure		500	{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				listApprovals
//	@Router			/approvals [get]
func (h *ApprovalHandler) List(c *gin.Context) error {
	u, _ := server.CurrentUser(c)
	calls, err := h.runner.PendingCalls(c.Request.Context(), u.ID, nil)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, calls)
	return nil
}

type rejectReq struct {
	Reason string `json:"reason"`
}

type approvalResultResp struct {
	RunID  string `json:"run_id"`
	Status string `json:"status"`
}

// Approve approves the pending tool call identified by the tool_call_id path parameter.
//
//	@Summary		Approve tool call
//	@Description	Approves a pending tool call and resumes the run under its original run id; stream it via GET /runs/{id}/events (existing cursors stay valid). For IM memory, memory_scope selects a reviewed agent or chat destination. For exec_command, the optional body scope extends the approval: "once" (default), "same" (trust this exact command for the session), or "all" (trust every command).
//	@Tags			approvals
//	@Accept			json
//	@Produce		json
//	@Param			tool_call_id	path		string		true	"Tool call ID"
//	@Param			run_id			query		string		true	"Run ID from the reviewed pause."
//
//	@Param			approval_id		query		string		true	"Approval ID from the reviewed call."
//
//	@Param			body			body		approveReq	false	"Optional approval scope"
//	@Success		202				{object}	approvalResultResp
//	@Failure		400				{object}	ErrorResponse	"body present but not valid JSON"
//	@Failure		404				{object}	ErrorResponse	"call not found or missing or stale approval details"
//	@Failure		409				{object}	ErrorResponse	"session already has an active run or the saved approval no longer matches the agents"
//	@Failure		500				{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				approveCall
//	@Router			/approvals/{tool_call_id}/approve [post]
func (h *ApprovalHandler) Approve(c *gin.Context) error {
	var req approveReq
	if err := bindOptional(c, &req); err != nil { // absent → once
		return err
	}
	if req.ManagementCredential != "" {
		c.Request = c.Request.WithContext(bridge.WithManagementCredential(c.Request.Context(), req.ManagementCredential))
	}
	return h.resolve(c, true, req.toScope(), "", req.MemoryScope)
}

// Reject rejects the pending tool call identified by the tool_call_id path parameter.
//
//	@Summary		Reject tool call
//	@Description	Rejects a pending tool call and resumes the run under its original run id so the model can react.
//	@Tags			approvals
//	@Accept			json
//	@Produce		json
//	@Param			tool_call_id	path		string		true	"Tool call ID"
//	@Param			run_id			query		string		true	"Run ID from the reviewed pause."
//
//	@Param			approval_id		query		string		true	"Approval ID from the reviewed call."
//
//	@Param			body			body		rejectReq	false	"Optional rejection reason"
//	@Success		202				{object}	approvalResultResp
//	@Failure		400				{object}	ErrorResponse	"body present but not valid JSON"
//	@Failure		404				{object}	ErrorResponse	"call not found or missing or stale approval details"
//	@Failure		409				{object}	ErrorResponse	"session already has an active run or the saved approval no longer matches the agents"
//	@Failure		500				{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				rejectCall
//	@Router			/approvals/{tool_call_id}/reject [post]
func (h *ApprovalHandler) Reject(c *gin.Context) error {
	var req rejectReq
	if err := bindOptional(c, &req); err != nil {
		return err
	}
	return h.resolve(c, false, bridge.ApprovalOnce, req.Reason, "")
}

// ApproveAllRequest identifies the exact pause and eligible calls the user reviewed.
type ApproveAllRequest struct {
	RunID       string   `json:"run_id" binding:"required"`
	ApprovalID  string   `json:"approval_id" binding:"required"`
	ToolCallIDs []string `json:"tool_call_ids" binding:"required,min=1,unique,dive,required"`
}

// approveAllResp names the resumed run and how many calls were approved.
type approveAllResp struct {
	RunID string `json:"run_id"`
	// Approved counts the calls approved. Workflow saves and memory proposals
	// stay pending for individual review.
	Approved int `json:"approved"`
}

// ApproveAll approves every call of the session's own pause at once.
//
//	@Summary		Approve all eligible calls of the displayed pause
//	@Description	Pass the run ID, approval ID and complete set of eligible call IDs from one pause. Order is immaterial. Workflow saves and memory proposals require individual decisions. The session's own run resumes once. Background tasks and IM sessions require individual decisions. Refresh and review the current pause after a conflict.
//	@Tags			approvals
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string				true	"Session ID"
//	@Param			body	body		ApproveAllRequest	true	"Displayed pause and unique eligible tool call IDs"
//	@Success		202		{object}	approveAllResp
//	@Failure		400		{object}	ErrorResponse	"invalid request or no eligible calls"
//	@Failure		404		{object}	ErrorResponse
//	@Failure		409		{object}	ErrorResponse	"pause, agents or call set changed, run active, or batch unavailable"
//	@Failure		500		{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				approveBatch
//	@Router			/sessions/{id}/approvals/approve-all [post]
func (h *ApprovalHandler) ApproveAll(c *gin.Context) error {
	server.SetAuditDetail(c, "approve-all")
	var req ApproveAllRequest
	if err := decodeObject(c, &req, "run_id", "approval_id", "tool_call_ids"); err != nil || binding.Validator.ValidateStruct(req) != nil {
		return badRequest("run_id, approval_id and a non-empty list of unique tool_call_ids are required")
	}
	runID, n, err := h.runner.ApproveAll(c.Request.Context(), c.Param("id"), bridge.ApprovalBatch(req), nil)
	if err != nil {
		if errors.Is(err, bridge.ErrApprovalChanged) {
			return conflict(err.Error())
		}
		if errors.Is(err, bridge.ErrNothingToApproveAll) {
			return badRequest(err.Error())
		}
		return h.resolveError(err)
	}
	c.JSON(http.StatusAccepted, approveAllResp{RunID: runID, Approved: n})
	return nil
}

// approveReq is the optional body of an approve request. Scope extends an
// exec_command decision: "once" (default), "same" (this exact command), "all".
type approveReq struct {
	// ManagementCredential supplies a fresh key only for a preview requesting it.
	ManagementCredential string `json:"management_credential,omitempty"`
	Scope                string `json:"scope"`
	// MemoryScope is required for a choice of destinations and for any IM agent write.
	MemoryScope string `json:"memory_scope,omitempty"`
}

func (r approveReq) toScope() bridge.ApprovalScope {
	return bridge.ParseApprovalScope(r.Scope)
}

func resolveReviewedCall(ctx context.Context, r *bridge.Runner, p *ownedCall, approve bool, scope bridge.ApprovalScope, reason, target string) (string, string, error) {
	if target != "" {
		if !approve || scope != bridge.ApprovalOnce {
			return "", p.row.SessionID, store.ErrIMAccess
		}
		return r.ApproveMemoryAt(ctx, p.row, p.call, target)
	}
	return r.ResolveOwnedCall(ctx, p.row, p.call, approve, scope, reason, nil)
}

func (h *ApprovalHandler) resolve(c *gin.Context, approve bool, scope bridge.ApprovalScope, reason, target string) error {
	p := pendingCall(c)
	if p == nil {
		return errNotFound
	}
	server.SetAuditDetail(c, auditDecision(approve, scope, p.call))
	user, _ := server.CurrentUser(c)
	runID, _, err := resolveReviewedCall(bridge.WithDecisionActor(c.Request.Context(), user), h.runner, p, approve, scope, reason, target)
	if err != nil {
		return h.resolveError(err)
	}
	// A decision that resumed or started a run names it; a rejected workflow
	// step starts nothing — the execution is cancelled and no run exists.
	status := string(bridge.RunRunning)
	if runID == "" {
		status = string(bridge.RunCancelled)
	}
	c.JSON(http.StatusAccepted, approvalResultResp{RunID: runID, Status: status})
	return nil
}

func (h *ApprovalHandler) resolveError(err error) error {
	if errors.Is(err, store.ErrIMAccess) {
		return conflict("approval is unavailable for this audience")
	}
	if errors.Is(err, bridge.ErrCredentialOrder) {
		return conflict(bridge.ErrCredentialOrder.Error())
	}
	if errors.Is(err, bridge.ErrCommandScopeChanged) {
		return conflict(bridge.ErrCommandScopeChanged.Error())
	}
	if errors.Is(err, bridge.ErrApprovalMCPConflict) {
		return conflict(bridge.ErrApprovalMCPConflict.Error())
	}
	if errors.Is(err, bridge.ErrApprovalAgentConflict) {
		return conflict(bridge.ErrApprovalAgentConflict.Error())
	}
	// Unresumable by version: 409 with the reason; the stale record is already
	// discarded.
	if stale, ok := errors.AsType[*bridge.StaleApprovalStateError](err); ok {
		return conflict(stale.Error())
	}
	// The paused run reached a terminal state (a concurrent stop won): 409.
	if notResumable, ok := errors.AsType[bridge.ErrRunNotResumable](err); ok {
		return conflict(notResumable.Error())
	}
	// The task was stopped/reaped before the decision landed — 409, not 500.
	if void, ok := errors.AsType[*bridge.ApprovalVoidError](err); ok {
		return conflict(void.Error())
	}
	// The task was retried past the paused run and the approval discarded: 409.
	if staleAttempt, ok := errors.AsType[*bridge.StaleApprovalAttemptError](err); ok {
		return conflict(staleAttempt.Error())
	}
	// The paused run had not finished settling; the row is kept for a retry: 409.
	if notReady, ok := errors.AsType[*bridge.ApprovalNotReadyError](err); ok {
		return conflict(notReady.Error())
	}
	return err // busy, deleting, draining: classify
}

// auditDecision is the audit detail of an approval decision: the verdict,
// the scope, and the tool it was about.
func auditDecision(approve bool, scope bridge.ApprovalScope, call *store.PendingToolCall) string {
	d := "reject"
	if approve {
		d = "approve scope=" + string(scope)
	}
	if call != nil && call.ToolName != "" {
		d += " tool=" + call.ToolName
	}
	return d
}

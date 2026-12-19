package handler

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// IMScheduleService checks the destination against live Slack membership.
type IMScheduleService interface {
	ValidateSchedule(context.Context, *store.IMAccount, *store.IMSchedule) error
}

// IMScheduleClock holds the cron entries and queues manual runs.
type IMScheduleClock interface {
	SyncIM(context.Context, *store.IMSchedule)
	NextIMFire(*store.IMSchedule) *time.Time
	FireIM(context.Context, *store.IMSchedule, string) (*store.IMScheduleRun, error)
}

// IMScheduleHandler manages owner-only Slack schedules and execution history.
type IMScheduleHandler struct {
	st    *store.IMStore
	svc   IMScheduleService
	clock IMScheduleClock
}

// NewIMScheduleHandler connects the owner's schedule editor to the shared clock.
func NewIMScheduleHandler(st *store.IMStore, svc IMScheduleService, clock IMScheduleClock) *IMScheduleHandler {
	return &IMScheduleHandler{st: st, svc: svc, clock: clock}
}

// IMChanged invalidates the owner's views even before a session exists.
func (h *WSHandler) IMChanged(ownerID, accountID string) {
	if env, err := protocol.NewEnvelope(protocol.EventIMChanged, protocol.IMChanged{AccountID: accountID}); err == nil {
		h.registry.sendOwner(ownerID, env, "")
	}
}

// IMScheduleView adds the next enabled cron tick to a rule. The server
// resolves the destination name, DM channel, owner, IDs and timestamps.
type IMScheduleView struct {
	*store.IMSchedule
	NextFireAt *time.Time `json:"next_fire_at,omitempty"`
}

// IMScheduleFire identifies a single deliberate manual run across retries.
type IMScheduleFire struct {
	Version   int    `json:"version"`
	RequestID string `json:"request_id"`
}

func (h *IMScheduleHandler) owned(c *gin.Context) (*store.IMSchedule, error) {
	t, err := h.st.GetSchedule(c.Request.Context(), c.Param("id"))
	if err != nil {
		return nil, err
	}
	u, ok := server.CurrentUser(c)
	if !ok || u.ID != t.OwnerID {
		return nil, errNotFound
	}
	return t, nil
}

func (h *IMScheduleHandler) view(t *store.IMSchedule) IMScheduleView {
	return IMScheduleView{IMSchedule: t, NextFireAt: h.clock.NextIMFire(t)}
}

// List returns the current administrator's schedules.
//
//	@Summary	List Slack schedules
//	@Tags		im
//	@Produce	json
//	@Success	200	{array}		IMScheduleView
//	@Failure	403	{object}	ErrorResponse
//	@Security	BearerAuth
//	@Router		/triggers/im [get]
func (h *IMScheduleHandler) List(c *gin.Context) error {
	u, ok := server.CurrentUser(c)
	if !ok || u.ID == "" {
		return errNotFound
	}
	rows, err := h.st.Schedules(c.Request.Context(), u.ID)
	if err != nil {
		return err
	}
	out := make([]IMScheduleView, 0, len(rows))
	for i := range rows {
		out = append(out, h.view(&rows[i]))
	}
	c.JSON(http.StatusOK, out)
	return nil
}

// Get returns one owned schedule.
//
//	@Summary	Get a Slack schedule
//	@Tags		im
//	@Produce	json
//	@Param		id		path		string	true	"Schedule ID"
//	@Success	200		{object}	IMScheduleView
//	@Failure	403,404	{object}	ErrorResponse
//	@Security	BearerAuth
//	@Router		/triggers/im/{id} [get]
func (h *IMScheduleHandler) Get(c *gin.Context) error {
	t, err := h.owned(c)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, h.view(t))
	return nil
}

// Create verifies the target before adding a schedule.
//
//	@Summary	Create a Slack schedule
//	@Tags		im
//	@Accept		json
//	@Produce	json
//	@Param		schedule			body		IMScheduleView	true	"Slack schedule and channel ID or DM member ID"
//	@Success	201					{object}	IMScheduleView
//	@Failure	400,403,404,409,503	{object}	ErrorResponse
//	@Security	BearerAuth
//	@Router		/triggers/im [post]
func (h *IMScheduleHandler) Create(c *gin.Context) error { return h.save(c, nil) }

// Update replaces the rule while preserving the original account.
//
//	@Summary	Replace a Slack schedule at the supplied version
//	@Tags		im
//	@Accept		json
//	@Produce	json
//	@Param		id					path		string			true	"Schedule ID"
//	@Param		schedule			body		IMScheduleView	true	"Schedule and current version"
//	@Success	200					{object}	IMScheduleView
//	@Failure	400,403,404,409,503	{object}	ErrorResponse
//	@Security	BearerAuth
//	@Router		/triggers/im/{id} [put]
func (h *IMScheduleHandler) Update(c *gin.Context) error {
	t, err := h.owned(c)
	if err != nil {
		return err
	}
	return h.save(c, t)
}

func (h *IMScheduleHandler) save(c *gin.Context, prev *store.IMSchedule) error {
	var req store.IMSchedule
	if err := c.ShouldBindJSON(&req); err != nil {
		return badRequest("invalid schedule or deadline")
	}
	u, _ := server.CurrentUser(c)
	t := &store.IMSchedule{
		OwnerID: u.ID, AccountID: req.AccountID, Name: strings.TrimSpace(req.Name),
		Schedule: strings.TrimSpace(req.Schedule), Brief: strings.TrimSpace(req.Brief),
		Enabled: req.Enabled, Silent: req.Silent, DM: req.DM, AllowRelay: req.AllowRelay && !req.DM, Deadline: req.Deadline,
	}
	if t.DM {
		t.UserID = strings.TrimSpace(req.UserID)
	} else {
		t.ChannelID = strings.TrimSpace(req.ChannelID)
	}
	if prev != nil {
		if t.AccountID != prev.AccountID {
			return badRequest("account_id cannot change")
		}
		if req.Version != prev.Version {
			return store.ErrIMConflict
		}
		t.ID, t.Version = prev.ID, prev.Version
	}
	if !store.IsID(t.AccountID) || t.Name == "" || t.Brief == "" || len(t.Brief) > bridge.FirePayloadLimit {
		return badRequest("provide an account, name and brief of at most 64 KiB")
	}
	if err := nameFits(t.Name); err != nil {
		return err
	}
	if err := bridge.ValidateCronSchedule(t.Schedule); err != nil {
		return badRequest(err.Error())
	}
	if t.DM && t.UserID == "" || !t.DM && (t.ChannelID == "" || req.UserID != "") {
		return badRequest("provide a member ID for a DM or a channel ID for a channel")
	}
	ctx := c.Request.Context()
	a, err := h.st.GetAccount(ctx, t.AccountID)
	if err != nil {
		return err
	}
	if a.OwnerID != t.OwnerID {
		return errNotFound
	}
	if prev != nil && !t.Enabled && t.DM == prev.DM && t.UserID == prev.UserID && (t.DM || t.ChannelID == prev.ChannelID) {
		t.ChannelID, t.TargetName = prev.ChannelID, prev.TargetName
	} else {
		if !a.Enabled || !a.Verified {
			return conflict("connect and verify the Slack account before saving")
		}
		if err := h.svc.ValidateSchedule(ctx, a, t); err != nil {
			if e, ok := errors.AsType[*slack.Error](err); ok {
				if e.Retryable || e.Terminal {
					return unavailable("Slack could not verify the destination. Check the connection and try again.")
				}
				return badRequest("Slack could not confirm the destination")
			}
			if errors.Is(err, store.ErrIMAccess) {
				return forbidden("connect the account and choose an allowed Slack destination")
			}
			return err
		}
	}
	if err := h.st.SaveSchedule(ctx, t, a.Version, maxTriggersPerOwner); err != nil {
		return err
	}
	h.clock.SyncIM(ctx, t)
	if prev == nil {
		created(c, t.ID, h.view(t))
	} else {
		c.JSON(http.StatusOK, h.view(t))
	}
	return nil
}

// Delete removes an owned schedule after all outstanding decisions are settled.
//
//	@Summary	Remove a Slack schedule
//	@Tags		im
//	@Param		id		path	string	true	"Schedule ID"
//	@Param		version	query	int		true	"Current version"
//	@Success	204
//	@Failure	400,403,404,409	{object}	ErrorResponse
//	@Security	BearerAuth
//	@Router		/triggers/im/{id} [delete]
func (h *IMScheduleHandler) Delete(c *gin.Context) error {
	t, err := h.owned(c)
	if err != nil {
		return err
	}
	version, err := queryInt(c, "version")
	if err != nil {
		return err
	}
	if version != t.Version {
		return store.ErrIMConflict
	}
	ctx := c.Request.Context()
	if err := h.st.DeleteSchedule(ctx, t); err != nil {
		return err
	}
	h.clock.SyncIM(ctx, t)
	c.Status(http.StatusNoContent)
	return nil
}

// Fire records one manual execution or returns a replay's original record.
//
//	@Summary	Run a Slack schedule now
//	@Tags		im
//	@Accept		json
//	@Produce	json
//	@Param		id				path		string			true	"Schedule ID"
//	@Param		fire			body		IMScheduleFire	true	"Current version and request UUID"
//	@Success	200				{object}	store.IMScheduleRun
//	@Failure	400,403,404,409	{object}	ErrorResponse
//	@Security	BearerAuth
//	@Router		/triggers/im/{id}/fire [post]
func (h *IMScheduleHandler) Fire(c *gin.Context) error {
	t, err := h.owned(c)
	if err != nil {
		return err
	}
	var req IMScheduleFire
	if err := c.ShouldBindJSON(&req); err != nil || !store.IsID(req.RequestID) {
		return badRequest("provide a request_id UUID")
	}
	// The clock checks this revision under lock after checking for a
	// replay, so retries still work after a concurrent edit.
	t.Version = req.Version
	run, err := h.clock.FireIM(c.Request.Context(), t, req.RequestID)
	if err != nil {
		return err
	}
	server.SetAuditDetail(c, "execution="+run.ID+" status="+run.Status)
	c.JSON(http.StatusOK, run)
	return nil
}

// Runs lists this rule's executions with their delivery outcomes.
//
//	@Summary	List a Slack schedule's runs
//	@Tags		im
//	@Produce	json
//	@Param		id			path		string	true	"Schedule ID"
//	@Param		before		query		string	false	"Exclusive run ID from the same schedule"
//	@Param		limit		query		int		false	"Maximum runs to return"	default(50)	minimum(1)	maximum(100)
//	@Success	200			{array}		store.IMScheduleRun
//	@Failure	400,403,404	{object}	ErrorResponse
//	@Security	BearerAuth
//	@Router		/triggers/im/{id}/runs [get]
func (h *IMScheduleHandler) Runs(c *gin.Context) error {
	t, err := h.owned(c)
	if err != nil {
		return err
	}
	before := c.Query("before")
	if before != "" && !store.IsID(before) {
		return badRequest("before must be an execution ID")
	}
	limit, err := nonNegativeInt("limit", c.DefaultQuery("limit", "50"))
	if err != nil {
		return err
	}
	if limit < 1 || limit > 100 {
		return badRequest("limit must be between 1 and 100")
	}
	rows, err := h.st.ScheduleRuns(c.Request.Context(), t.OwnerID, t.ID, before, limit)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, nonNilList(rows))
	return nil
}

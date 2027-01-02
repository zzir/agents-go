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
	NextIMFires([]store.IMSchedule) []*time.Time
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

// IMScheduleView adds the next scheduled time to a rule. The server
// resolves the destination name, DM channel, owner, IDs and timestamps.
type IMScheduleView struct {
	*store.IMSchedule
	NextFireAt *time.Time `json:"next_fire_at,omitempty"`
}

type imScheduleInput struct {
	AccountID     string     `json:"account_id"`
	Name          string     `json:"name"`
	Schedule      string     `json:"schedule"`
	Brief         string     `json:"brief"`
	ChannelID     string     `json:"channel_id"`
	UserID        string     `json:"user_id"`
	DM            bool       `json:"dm"`
	Silent        bool       `json:"silent"`
	AllowRelay    bool       `json:"allow_relay"`
	Enabled       bool       `json:"enabled"`
	Deadline      *time.Time `json:"deadline,omitempty"`
	PostToChannel bool       `json:"post_to_channel,omitempty"`
	FixedMessage  bool       `json:"fixed_message,omitempty"`
	RunAt         *time.Time `json:"run_at,omitempty"`
	TimeZone      string     `json:"time_zone,omitempty"`
	SessionID     string     `json:"session_id,omitempty"`
	SessionGen    string     `json:"session_gen,omitempty"`
	RequestID     string     `json:"request_id,omitempty"`
}

// IMScheduleFire identifies a single deliberate manual run across retries.
type IMScheduleFire struct {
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
	t.Revision = store.Revision{ID: t.ID, Counter: int64(t.Version)}.String()
	return IMScheduleView{IMSchedule: t, NextFireAt: h.clock.NextIMFires([]store.IMSchedule{*t})[0]}
}

// List returns the current user's schedules.
//
//	@Summary	List Slack schedules
//	@Tags		im
//	@Produce	json
//	@Success	200	{array}		IMScheduleView
//	@Failure	403	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			listImSchedules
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
	next := h.clock.NextIMFires(rows)
	out := make([]IMScheduleView, len(rows))
	for i := range rows {
		out[i] = IMScheduleView{IMSchedule: &rows[i], NextFireAt: next[i]}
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
//	@ID			getImSchedule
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
//	@Param		schedule			body		imScheduleInput	true	"Cron and channel or member ID, or run_at, time_zone, session_id, session_gen and request_id for a one-time follow-up"
//	@Success	201					{object}	IMScheduleView
//	@Failure	400,403,404,409,503	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			createImSchedule
//	@Router		/triggers/im [post]
func (h *IMScheduleHandler) Create(c *gin.Context) error { return h.save(c, nil) }

// Update replaces the rule while preserving the original account.
//
//	@Summary	Replace a Slack schedule at the supplied version
//	@Tags		im
//	@Accept		json
//	@Produce	json
//	@Param		id					path		string			true	"Schedule ID"
//	@Param		schedule			body		imScheduleInput	true	"Editable schedule fields"
//	@Success	200					{object}	IMScheduleView
//	@Failure	400,403,404,409,503	{object}	ErrorResponse
//	@Security	BearerAuth
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			replaceImSchedule
//	@Router		/triggers/im/{id} [put]
func (h *IMScheduleHandler) Update(c *gin.Context) error {
	t, err := h.owned(c)
	if err != nil {
		return err
	}
	return h.save(c, t)
}

func (h *IMScheduleHandler) save(c *gin.Context, prev *store.IMSchedule) error {
	if prev == nil {
		if err := rejectCreateReview(c); err != nil {
			return err
		}
	}
	var req imScheduleInput
	if decodeObject(c, &req, "name", "brief", "enabled", "account_id") != nil {
		return badRequest("invalid schedule, run time or deadline")
	}
	u, ok := server.CurrentUser(c)
	if !ok || u.ID == "" {
		return errNotFound
	}
	t := &store.IMSchedule{
		OwnerID: u.ID, AccountID: req.AccountID, Name: strings.TrimSpace(req.Name),
		Schedule: strings.TrimSpace(req.Schedule), Brief: strings.TrimSpace(req.Brief),
		Enabled: req.Enabled, Silent: req.Silent, DM: req.DM, AllowRelay: req.AllowRelay && !req.DM, Deadline: req.Deadline,
	}
	if t.Deadline != nil {
		*t.Deadline = t.Deadline.UTC().Truncate(time.Microsecond)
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
		if err := requireReview(c, prev.ID, int64(prev.Version), ""); err != nil {
			return err
		}
		if (req.RunAt == nil) != (prev.RunAt == nil) {
			return badRequest("schedule type cannot change")
		}
		t.ID, t.Version = prev.ID, prev.Version
	}
	if !store.IsID(t.AccountID) || t.Name == "" || t.Brief == "" || len(t.Brief) > bridge.FirePayloadLimit {
		return badRequest("provide an account, name and brief of at most 64 KiB")
	}
	if err := nameFits(t.Name); err != nil {
		return err
	}
	ctx := c.Request.Context()
	if req.RunAt != nil {
		replay, err := h.followup(ctx, t, &req, prev)
		if err != nil {
			return err
		}
		if replay != nil {
			created(c, replay.ID, h.view(replay))
			return nil
		}
	} else {
		if req.FixedMessage || req.PostToChannel || req.SessionID != "" || req.SessionGen != "" || req.TimeZone != "" || req.RequestID != "" {
			return badRequest("a thread follow-up requires run_at")
		}
		if err := bridge.ValidateCronSchedule(t.Schedule); err != nil {
			return badRequest(err.Error())
		}
		if t.DM && t.UserID == "" || !t.DM && (t.ChannelID == "" || req.UserID != "") {
			return badRequest("provide a member ID for a DM or a channel ID for a channel")
		}
	}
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
		if err := h.validateDestination(ctx, a, t); err != nil {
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

func (h *IMScheduleHandler) validateDestination(ctx context.Context, a *store.IMAccount, t *store.IMSchedule) error {
	err := h.svc.ValidateSchedule(ctx, a, t)
	if e, ok := errors.AsType[*slack.Error](err); ok {
		// A temporary outage can defer a check of the same thread. SaveSchedule
		// locks its original installation revision and rejects claimed starts.
		// The connector still validates Slack access before starting the run.
		if t.ID != "" && t.RunAt != nil && e.Retryable && !e.Terminal {
			return nil
		}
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

// followup accepts only the original session reference from the owner. The
// destination is resolved here and checked again under lock by SaveSchedule.
func (h *IMScheduleHandler) followup(ctx context.Context, t *store.IMSchedule, req *imScheduleInput, prev *store.IMSchedule) (*store.IMSchedule, error) {
	if req.PostToChannel != (prev != nil && prev.PostToChannel) {
		return nil, badRequest("the original follow-up destination is fixed")
	}
	if prev != nil && prev.FixedMessage != req.FixedMessage {
		return nil, badRequest("the follow-up mode cannot change")
	}
	if req.FixedMessage && !store.ValidReminder(t.Brief, t.Silent) {
		return nil, badRequest("fixed reminders must be non-silent messages of at most 1800 characters")
	}
	t.PostToChannel, t.FixedMessage = req.PostToChannel, req.FixedMessage
	if t.Schedule != "" || t.Deadline != nil || req.AllowRelay || !t.Enabled {
		return nil, badRequest("a one-time follow-up must be enabled and cannot use cron, a deadline or relays")
	}
	if !store.IsID(req.SessionID) || req.SessionGen == "" || req.ChannelID != "" || req.UserID != "" || req.DM {
		return nil, badRequest("provide the original session_id and session_gen without a Slack destination")
	}
	at := req.RunAt.UTC()
	t.RunAt, t.TimeZone = &at, req.TimeZone
	t.SessionID, t.SessionGen = req.SessionID, req.SessionGen
	if prev == nil {
		if !store.IsID(req.RequestID) {
			return nil, badRequest("provide a request_id UUID for this follow-up")
		}
		// A retry after the due time or a disconnect must still resolve to
		// the original schedule without performing another live Slack check.
		existing, err := h.st.FollowupByRequest(ctx, t.OwnerID, req.RequestID)
		if err == nil {
			if !existing.MatchesFollowupRetry(t) {
				return nil, store.ErrIMConflict
			}
			return existing, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		t.RequestID = req.RequestID
	} else {
		if !prev.Enabled || prev.SessionID != req.SessionID || prev.SessionGen != req.SessionGen ||
			(req.RequestID != "" && req.RequestID != prev.RequestID) {
			return nil, store.ErrIMConflict
		}
		t.RequestID = prev.RequestID
	}
	if err := validateFollowupTime(*req.RunAt, req.TimeZone, time.Now()); err != nil {
		return nil, err
	}
	dst, err := h.st.FollowupTarget(ctx, t.OwnerID, req.SessionID)
	if err != nil {
		return nil, err
	}
	if t.AccountID != dst.AccountID || req.SessionGen != dst.SessionGen ||
		(prev != nil && (prev.ThreadTS != dst.ThreadTS || prev.ChannelID != dst.ChannelID || prev.UserID != dst.UserID)) {
		return nil, store.ErrIMConflict
	}
	t.ThreadTS = dst.ThreadTS
	t.ChannelID, t.UserID, t.DM, t.TargetName = dst.ChannelID, dst.UserID, dst.DM, dst.TargetName
	return nil, nil
}

func validateFollowupTime(at time.Time, zone string, now time.Time) error {
	if err := bridge.ValidateFollowupTime(at, zone, now); err != nil {
		return badRequest(err.Error())
	}
	return nil
}

// Delete cancels a pending follow-up or removes a recurring schedule.
//
//	@Summary	Cancel a pending follow-up or remove a recurring Slack schedule
//	@Tags		im
//	@Param		id	path	string	true	"Schedule ID"
//	@Success	204
//	@Failure	400,403,404,409	{object}	ErrorResponse
//	@Security	BearerAuth
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			deleteImSchedule
//	@Router		/triggers/im/{id} [delete]
func (h *IMScheduleHandler) Delete(c *gin.Context) error {
	t, err := h.owned(c)
	if err != nil {
		return err
	}
	if err := requireReview(c, t.ID, int64(t.Version), ""); err != nil {
		return err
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
//	@Param		fire			body		IMScheduleFire	true	"Request UUID"
//	@Success	200				{object}	store.IMScheduleRun
//	@Failure	400,403,404,409	{object}	ErrorResponse
//	@Security	BearerAuth
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			fireImSchedule
//	@Router		/triggers/im/{id}/fire [post]
func (h *IMScheduleHandler) Fire(c *gin.Context) error {
	t, err := h.owned(c)
	if err != nil {
		return err
	}
	if t.RunAt != nil {
		return conflict("a one-time follow-up cannot be run manually")
	}
	var req IMScheduleFire
	if err := decodeObject(c, &req, "request_id"); err != nil || !store.IsID(req.RequestID) {
		return badRequest("provide a request_id UUID")
	}
	// The clock checks this revision under lock after checking for a
	// replay, so retries still work after a concurrent edit.
	version, err := commandVersion(c, t.ID)
	if err != nil {
		return err
	}
	t.Version = version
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
//	@ID			listImScheduleRuns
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

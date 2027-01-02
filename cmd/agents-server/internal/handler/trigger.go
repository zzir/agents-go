package handler

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// The webhook's signing contract: the caller sends the request's UNIX time and
// HMAC-SHA256(secret, "<timestamp>.<body>") in hex; outside the tolerance is refused.
const (
	HookSignatureHeader = "X-Signature-256"
	HookTimestampHeader = "X-Timestamp"
	HookTimestampSkew   = 5 * time.Minute
	// HookBodyLimit bounds a payload.
	HookBodyLimit = bridge.FirePayloadLimit
)

// TriggerFirer fires triggers — a person's fire now, a webhook's delivery as a
// debt — and keeps cron ones on the clock; the bridge's TriggerScheduler.
type TriggerFirer interface {
	Fire(ctx context.Context, triggerID, payload string) (*bridge.Fired, error)
	DeliverTo(ctx context.Context, t *store.Trigger, payload, key string) (*bridge.Fired, error)
	Sync(ctx context.Context, triggerID string)
	NextTriggerFires([]store.Trigger) []*time.Time
}

// TriggerHandler serves the triggers that start work without a conversation
// asking, and the webhook endpoint they are called through.
type TriggerHandler struct {
	store     *store.TriggerStore
	sessions  *store.SessionStore
	workflows *store.WorkflowStore
	agents    *store.AgentConfigStore
	firer     TriggerFirer
}

// maxTriggersPerOwner caps how many triggers one user may hold: unattended
// starts are spend.
const maxTriggersPerOwner = store.MaxTriggersPerOwner

// NewTriggerHandler returns a handler over the stores and the firer; the
// workflow and agent stores back the target-visibility checks.
func NewTriggerHandler(s *store.TriggerStore, sessions *store.SessionStore, workflows *store.WorkflowStore, agents *store.AgentConfigStore, firer TriggerFirer) *TriggerHandler {
	return &TriggerHandler{store: s, sessions: sessions, workflows: workflows, agents: agents, firer: firer}
}

// TriggerView is a trigger as the API shows it: the secret only when just
// made (creation, rotation), else its last four characters; and the webhook path.
type TriggerView struct {
	*store.Trigger
	// Secret is set on the response that minted it, and never again.
	Secret string `json:"secret,omitempty"`
	// SecretHint is the secret's tail, to tell one from another.
	SecretHint string `json:"secret_hint,omitempty"`
	// HookPath is where a webhook trigger is called (POST, signed).
	HookPath string `json:"hook_path,omitempty"`
	// NextFireAt is when an enabled cron trigger next fires, in the server's
	// zone (ServerInfo.Timezone); absent for webhooks and disabled triggers.
	NextFireAt *time.Time `json:"next_fire_at,omitempty"`
}

func (h *TriggerHandler) view(t *store.Trigger, mintedSecret string) TriggerView {
	v := triggerView(t, h.firer.NextTriggerFires([]store.Trigger{*t})[0])
	v.Secret = mintedSecret
	return v
}

func triggerView(t *store.Trigger, next *time.Time) TriggerView {
	v := TriggerView{Trigger: t, NextFireAt: next}
	if t.Kind == store.TriggerKindWebhook {
		v.HookPath = HookPath(t.ID)
		if n := len(t.Secret); n >= 4 {
			v.SecretHint = "…" + t.Secret[n-4:]
		}
	}
	return v
}

// HookPath is the webhook URL path of a trigger, relative to the server root.
func HookPath(triggerID string) string { return server.HooksPrefix + "/" + triggerID }

// triggerReq is the request body for Create and Update: what a client may
// set. The id, the secret and the fire record are the server's.
type triggerReq struct {
	Target        string `json:"target,omitempty"`
	WorkflowID    string `json:"workflow_id,omitempty"`
	AgentConfigID string `json:"agent_config_id,omitempty"`
	SessionID     string `json:"session_id"`
	Kind          string `json:"kind"`
	Brief         string `json:"brief"`
	Schedule      string `json:"schedule,omitempty"`
	Enabled       bool   `json:"enabled"`
}

func (r *triggerReq) toModel() *store.Trigger {
	return &store.Trigger{
		Target: r.Target, WorkflowID: r.WorkflowID, AgentConfigID: r.AgentConfigID,
		SessionID: r.SessionID, Kind: r.Kind, Brief: r.Brief, Schedule: r.Schedule, Enabled: r.Enabled,
	}
}

// bind decodes and validates an incoming trigger: shape, schedule, and the
// session it names. The target is checked by the store, in the writing transaction.
func (h *TriggerHandler) bind(c *gin.Context) (*store.Trigger, error) {
	var req triggerReq
	keys := make(map[string]bool)
	if err := readFields(c, &req, false, keys, "target", "kind", "session_id", "enabled"); err != nil {
		return nil, badRequest(err.Error())
	}
	if req.Target != store.TriggerTargetAgent && req.Target != store.TriggerTargetWorkflow ||
		req.Kind != store.TriggerKindCron && req.Kind != store.TriggerKindWebhook ||
		keys["workflow_id"] != (req.Target == store.TriggerTargetWorkflow) ||
		keys["agent_config_id"] != (req.Target == store.TriggerTargetAgent) ||
		keys["schedule"] != (req.Kind == store.TriggerKindCron) {
		return nil, badRequest("Choose a target and a schedule only for cron triggers.")
	}
	t := req.toModel()
	if err := store.NormalizeTrigger(t); err != nil {
		return nil, badRequest(err.Error())
	}
	if t.Kind == store.TriggerKindCron {
		if err := bridge.ValidateCronSchedule(t.Schedule); err != nil {
			return nil, badRequest(err.Error())
		}
	}
	ctx := c.Request.Context()
	sess, err := h.sessions.Get(ctx, t.SessionID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, badRequest("session_id names no session")
		}
		return nil, err
	}
	if !ownsSession(c, sess) {
		return nil, badRequest("session_id names no session")
	}
	if err := sess.CheckAutomationTarget(); err != nil {
		return nil, badRequest(err.Error())
	}
	// A workflow target must be one the session's owner may see (decisions
	// §5.29): the execution runs under their identity.
	if t.WorkflowID != "" {
		wf, err := h.workflows.Get(ctx, t.WorkflowID)
		if err != nil || !store.Visible(wf.Scope, wf.OwnerID, sess.OwnerID, false) {
			return nil, badRequest("workflow_id names no workflow")
		}
	}
	// An agent target follows the same rule.
	if t.AgentConfigID != "" {
		ac, err := h.agents.Runnable(ctx, t.AgentConfigID)
		if err != nil || !store.Visible(ac.Scope, ac.OwnerID, sess.OwnerID, false) {
			return nil, badRequest("agent_config_id names no agent")
		}
	}
	return t, nil
}

// List responds with the caller's triggers, or a workflow's with ?workflow_id=.
//
//	@Summary	List triggers
//	@Tags		triggers
//	@Produce	json
//	@Param		workflow_id	query		string	false	"Only this workflow's triggers"
//	@Success	200			{array}		TriggerView
//	@Failure	500			{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			listTriggers
//	@Router		/triggers [get]
func (h *TriggerHandler) List(c *gin.Context) error {
	u, _ := server.CurrentUser(c)
	rows, err := h.store.ListByOwner(c.Request.Context(), u.ID, c.Query("workflow_id"))
	if err != nil {
		return err
	}
	next := h.firer.NextTriggerFires(rows)
	views := make([]TriggerView, len(rows))
	for i := range rows {
		views[i] = triggerView(&rows[i], next[i])
	}
	c.JSON(http.StatusOK, views)
	return nil
}

// Get responds with one trigger.
//
//	@Summary	Get a trigger
//	@Tags		triggers
//	@Produce	json
//	@Param		id	path		string	true	"Trigger ID"
//	@Success	200	{object}	TriggerView
//	@Failure	404	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			getTrigger
//	@Router		/triggers/{id} [get]
func (h *TriggerHandler) Get(c *gin.Context) error {
	c.JSON(http.StatusOK, h.view(gatedTrigger(c), ""))
	return nil
}

// Create stores a trigger and puts it on the clock. A webhook trigger's
// secret is minted here and returned ONCE, in this response.
//
//	@Summary		Create a trigger
//	@Description	A cron trigger (schedule: five fields or @hourly/@every 10m) or a webhook trigger, firing its target into the session with the brief: target "workflow" (workflow_id) starts an execution that reports back to the session, target "agent" (agent_config_id) sends the brief as a message of the session, run by that agent. The webhook secret is in this response only; rotate it to get another.
//	@Tags			triggers
//	@Accept			json
//	@Produce		json
//	@Param			trigger	body		triggerReq	true	"Trigger"
//	@Success		201		{object}	TriggerView
//	@Failure		400		{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				createTrigger
//	@Router			/triggers [post]
func (h *TriggerHandler) Create(c *gin.Context) error {
	if err := rejectCreateReview(c); err != nil {
		return err
	}
	caller, _ := server.CurrentUser(c)
	c.Request = c.Request.WithContext(store.ForTriggerOwner(c.Request.Context(), caller.ID))
	t, err := h.bind(c)
	if err != nil {
		return err
	}
	u, _ := server.CurrentUser(c)
	existing, err := h.store.ListByOwner(c.Request.Context(), u.ID, "")
	if err != nil {
		return err // a cap that cannot be checked refuses (spec §2.13)
	}
	if len(existing) >= maxTriggersPerOwner {
		return conflict(fmt.Sprintf("trigger limit reached (%d per user); delete one first", maxTriggersPerOwner))
	}
	minted := ""
	if t.Kind == store.TriggerKindWebhook {
		minted = store.NewTriggerSecret()
		t.Secret = minted
	}
	if err := h.store.Create(c.Request.Context(), t); err != nil {
		return h.saveError(err)
	}
	h.firer.Sync(c.Request.Context(), t.ID)
	created(c, t.ID, h.view(t, minted))
	return nil
}

// saveError maps a trigger write's failure: a reference that vanished between
// the handler's check and the store's is the caller's 400, like the check's.
func (h *TriggerHandler) saveError(err error) error {
	if errors.Is(err, store.ErrTriggerRef) {
		return badRequest(err.Error())
	}
	return err
}

// Update overwrites a trigger's settings; the secret and the fire record stay.
//
//	@Summary	Update a trigger
//	@Tags		triggers
//	@Accept		json
//	@Produce	json
//	@Param		id		path		string		true	"Trigger ID"
//	@Param		trigger	body		triggerReq	true	"Trigger"
//	@Success	200		{object}	TriggerView
//	@Failure	400		{object}	ErrorResponse
//	@Failure	404		{object}	ErrorResponse
//	@Security	BearerAuth
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			replaceTrigger
//	@Router		/triggers/{id} [put]
func (h *TriggerHandler) Update(c *gin.Context) error {
	current := gatedTrigger(c)
	if err := requireReview(c, current.ID, current.EditVersion, ""); err != nil {
		return err
	}
	caller, _ := server.CurrentUser(c)
	c.Request = c.Request.WithContext(store.ForTriggerOwner(c.Request.Context(), caller.ID))
	ctx, id := c.Request.Context(), c.Param("id")
	t, err := h.bind(c)
	if err != nil {
		return err
	}
	// The kind is fixed at creation; UpdateSettings touches the settable
	// columns only, so a racing rotation or fire is not undone.
	if t.Kind != gatedTrigger(c).Kind {
		return badRequest("kind cannot change; create another trigger")
	}
	if err := h.store.UpdateSettings(ctx, id, t); err != nil {
		return h.saveError(err)
	}
	h.firer.Sync(ctx, id)
	c.JSON(http.StatusOK, h.view(t, ""))
	return nil
}

// Delete removes a trigger and takes it off the clock.
//
//	@Summary	Delete a trigger
//	@Tags		triggers
//	@Param		id	path	string	true	"Trigger ID"
//	@Success	204
//	@Failure	404	{object}	ErrorResponse
//	@Security	BearerAuth
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			deleteTrigger
//	@Router		/triggers/{id} [delete]
func (h *TriggerHandler) Delete(c *gin.Context) error {
	current := gatedTrigger(c)
	if err := requireReview(c, current.ID, current.EditVersion, ""); err != nil {
		return err
	}
	caller, _ := server.CurrentUser(c)
	c.Request = c.Request.WithContext(store.ForTriggerOwner(c.Request.Context(), caller.ID))
	ctx, id := c.Request.Context(), c.Param("id")
	if err := h.store.Delete(ctx, id); err != nil {
		return err
	}
	h.firer.Sync(ctx, id)
	c.Status(http.StatusNoContent)
	return nil
}

// fireReq is the body of a manual fire: an optional payload, as a webhook
// would carry.
type fireReq struct {
	Payload string `json:"payload"`
}

// Fire starts what the trigger names now, by hand — the way to test one.
//
//	@Summary		Fire a trigger
//	@Description	Starts a workflow task or an agent turn immediately. The optional payload follows the brief as external data. Returns 201 with the task or {run_id}. A disabled trigger returns 409, as does a workflow at the session's task limit or an agent targeting a session that is busy or awaiting approval.
//	@Tags			triggers
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string	true	"Trigger ID"
//	@Param			request	body		fireReq	false	"Optional payload"
//	@Success		201		{object}	bridge.Fired
//	@Failure		400		{object}	ErrorResponse
//	@Failure		404		{object}	ErrorResponse
//	@Failure		409		{object}	ErrorResponse
//	@Security		BearerAuth
//
//	@Param			Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID				fireTrigger
//	@Router			/triggers/{id}/fire [post]
func (h *TriggerHandler) Fire(c *gin.Context) error {
	current := gatedTrigger(c)
	if err := requireReview(c, current.ID, current.EditVersion, ""); err != nil {
		return err
	}
	caller, _ := server.CurrentUser(c)
	c.Request = c.Request.WithContext(store.ForTriggerOwner(c.Request.Context(), caller.ID))
	var req fireReq
	if err := bindOptional(c, &req); err != nil {
		return err
	}
	fired, err := h.firer.Fire(c.Request.Context(), c.Param("id"), req.Payload)
	if err != nil {
		return fireError(err)
	}
	c.JSON(http.StatusCreated, fired)
	return nil
}

// fireError maps what a fire or a delivery was refused with to its status.
func fireError(err error) error {
	switch {
	case errors.Is(err, bridge.ErrWorkflowUnavailable), errors.Is(err, bridge.ErrTriggerTarget):
		return badRequest(err.Error())
	case errors.Is(err, bridge.ErrTriggerDisabled), errors.Is(err, bridge.ErrSessionAwaitingApproval),
		errors.Is(err, bridge.ErrDeliveryReplayed), errors.Is(err, bridge.ErrTriggerBacklog):
		return conflict(err.Error())
	default:
		return err // busy, deleting, at the task cap, draining: classify
	}
}

// HookQueued answers a delivery that was accepted and waits for its session.
type HookQueued struct {
	Queued bool `json:"queued"`
}

// RotateSecret mints a webhook trigger a new secret, returned once.
//
//	@Summary		Rotate a webhook trigger's secret
//	@Description	The old secret stops working at once; the new one is in this response only.
//	@Tags			triggers
//	@Produce		json
//	@Param			id	path		string	true	"Trigger ID"
//	@Success		200	{object}	TriggerView
//	@Failure		400	{object}	ErrorResponse	"not a webhook trigger"
//	@Failure		404	{object}	ErrorResponse
//	@Security		BearerAuth
//
//	@Param			Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID				rotateTriggerSecret
//	@Router			/triggers/{id}/rotate-secret [post]
func (h *TriggerHandler) RotateSecret(c *gin.Context) error {
	current := gatedTrigger(c)
	if err := requireReview(c, current.ID, current.EditVersion, ""); err != nil {
		return err
	}
	caller, _ := server.CurrentUser(c)
	c.Request = c.Request.WithContext(store.ForTriggerOwner(c.Request.Context(), caller.ID))
	ctx, id := c.Request.Context(), c.Param("id")
	t := gatedTrigger(c)
	if t.Kind != store.TriggerKindWebhook {
		return badRequest("only a webhook trigger has a secret")
	}
	t.Secret = store.NewTriggerSecret()
	if err := h.store.SetSecret(ctx, id, t.Secret); err != nil {
		return err
	}
	t.EditVersion++
	t.Revision = store.Revision{ID: t.ID, Counter: t.EditVersion}.String()
	c.JSON(http.StatusOK, h.view(t, t.Secret))
	return nil
}

// Hook is the webhook endpoint (POST /hooks/{id}), outside the token-guarded
// API; its contract is protocol.md, Workflows.
func (h *TriggerHandler) Hook(c *gin.Context) error {
	ctx, id := c.Request.Context(), c.Param("id")
	t, err := h.store.Get(ctx, id)
	if err != nil {
		return err
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, HookBodyLimit+1))
	if err != nil {
		return badRequest("reading the body: " + err.Error())
	}
	if len(body) > HookBodyLimit {
		return badRequest("payload larger than 64 KB")
	}
	now := time.Now()
	sig := c.GetHeader(HookSignatureHeader)
	if t.Kind != store.TriggerKindWebhook || !verifyHookSignature(t.Secret, c.GetHeader(HookTimestampHeader), sig, body, now) {
		return unauthorized("bad or stale signature")
	}
	// A valid delivery is owed once, under its signature: 201 with what it
	// started, 202 while its session cannot take it yet.
	key := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(sig), "sha256="))
	fired, err := h.firer.DeliverTo(ctx, t, string(body), key)
	switch {
	case err != nil:
		return fireError(err)
	case fired == nil:
		c.JSON(http.StatusAccepted, HookQueued{Queued: true})
	default:
		c.JSON(http.StatusCreated, fired)
	}
	return nil
}

// SignHook computes the signature a caller sends: hex(HMAC-SHA256(secret,
// timestamp + "." + body)). Exported for clients and tests.
func SignHook(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// verifyHookSignature checks the timestamp is within HookTimestampSkew and
// the signature equals SignHook's in constant time; a "sha256=" prefix is accepted.
func verifyHookSignature(secret, timestamp, signature string, body []byte, now time.Time) bool {
	if secret == "" || timestamp == "" || signature == "" {
		return false
	}
	ts, err := strconv.ParseInt(strings.TrimSpace(timestamp), 10, 64)
	if err != nil {
		return false
	}
	if d := now.Sub(time.Unix(ts, 0)); d > HookTimestampSkew || d < -HookTimestampSkew {
		return false
	}
	want := SignHook(secret, strings.TrimSpace(timestamp), body)
	got := strings.TrimPrefix(strings.TrimSpace(signature), "sha256=")
	return hmac.Equal([]byte(strings.ToLower(got)), []byte(want))
}

package handler

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
)

// RunHandler exposes the REST surface for starting and observing agent runs.
// It shares the runner with the WebSocket handler, so a run is observable over both.
type RunHandler struct {
	runner *bridge.Runner
}

// NewRunHandler returns a run handler backed by the given runner.
func NewRunHandler(runner *bridge.Runner) *RunHandler {
	return &RunHandler{runner: runner}
}

const retiredPlanError = "Plan mode has been removed. Review the agent approval settings before starting a run."

type createRunReq struct {
	// Intent must be local for a workbench turn on a Slack thread.
	Intent  string `json:"intent,omitempty"`
	InputID string `json:"input_id,omitempty"`
	// AbandonRunID confirms replacing exactly this thread's paused run.
	AbandonRunID string `json:"abandon_run_id,omitempty"`
	Input        string `json:"input"`
	// AttachmentIDs name previously uploaded images (POST /attachments) to
	// send with the message; the agent must have Vision enabled.
	AttachmentIDs []string `json:"attachment_ids,omitempty"`
	AgentConfigID string   `json:"agent_config_id"`
	// WorkspaceID only matters until the session's first workspace-carrying run
	// permanently binds it; after that it is ignored.
	WorkspaceID string `json:"workspace_id"`
	// Reject legacy requests that counted on a read-only first phase.
	LegacyPlan bool `json:"plan" swaggerignore:"true"`
}

type createRunResp struct {
	RunID     string `json:"run_id"`
	SessionID string `json:"session_id"`
	Status    string `json:"status"`
}

// Create starts a run for the session identified by the id path parameter;
// `Prefer: wait=N` holds the request for the outcome.
//
//	@Summary		Start run
//	@Description	Starts an agent run on the session. Default returns 201 with a run id. With the header `Prefer: wait=N` (RFC 7240) the request is held up to N seconds (capped at 10 minutes): 200 with the final output when the run ends in time — or status "interrupted" when it pauses for tool approval (list via /sessions/{id}/approvals, decide via POST /approvals/{tool_call_id}/approve or /reject) — else 202 with the run id, still running (`Preference-Applied: wait=N` marks the honored wait). Fails 409 if the session already has an active run.
//	@Tags			runs
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string			true	"Session ID"
//	@Param			Prefer	header		string			false	"wait=N — hold the request up to N seconds for the run to end"
//	@Param			run		body		createRunReq	true	"Run input"
//	@Success		201		{object}	createRunResp
//	@Success		200		{object}	map[string]interface{}	"Final result (the wait ended with the run)"
//	@Success		202		{object}	createRunResp			"Still running when the wait ran out"
//	@Failure		400		{object}	ErrorResponse
//	@Failure		404		{object}	ErrorResponse
//	@Failure		409		{object}	ErrorResponse	"session already has an active run, or the sandbox config kept changing under the bind"
//	@Failure		502		{object}	ErrorResponse	"the awaited run failed or was cancelled"
//	@Failure		503		{object}	ErrorResponse	"the server is shutting down"
//	@Security		BearerAuth
//	@Router			/sessions/{id}/runs [post]
func (h *RunHandler) Create(c *gin.Context) error {
	sessionID := c.Param("id")
	var req createRunReq
	if err := c.ShouldBindJSON(&req); err != nil {
		return badRequest(err.Error())
	}

	if req.LegacyPlan {
		return badRequest(retiredPlanError)
	}

	if wait, ok := preferWait(c.Request); ok {
		c.Header("Preference-Applied", "wait="+strconv.Itoa(int(wait/time.Second)))
		return h.createAndWait(c, sessionID, req, wait)
	}

	runID, err := h.runner.StartRun(sessionID, req.AgentConfigID, req.WorkspaceID, bridge.RunInput{Direct: true, Text: req.Input, AttachmentIDs: req.AttachmentIDs, Intent: req.Intent, InputID: req.InputID, AbandonRunID: req.AbandonRunID}, nil)
	if err != nil {
		return err // busy, deleting, a bad binding, draining: classify
	}
	c.JSON(http.StatusCreated, createRunResp{RunID: runID, SessionID: sessionID, Status: string(bridge.RunRunning)})
	return nil
}

// MaxPreferWait caps how long `Prefer: wait=N` may hold a connection: a run
// can take longer, and a client wanting more waits again on the run's events.
const MaxPreferWait = 10 * time.Minute

// preferWait reads the client's `Prefer: wait=N` (RFC 7240), capped at
// MaxPreferWait; ok=false when the header asks for no wait.
func preferWait(r *http.Request) (time.Duration, bool) {
	for _, h := range r.Header.Values("Prefer") {
		for pref := range strings.SplitSeq(h, ",") {
			k, v, _ := strings.Cut(strings.TrimSpace(pref), "=")
			if !strings.EqualFold(strings.TrimSpace(k), "wait") {
				continue
			}
			// Bounded BEFORE the multiplication: seconds past the cap would
			// overflow the duration.
			if secs, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && secs > 0 {
				if secs > int(MaxPreferWait/time.Second) {
					return MaxPreferWait, true
				}
				return time.Duration(secs) * time.Second, true
			}
		}
	}
	return 0, false
}

// createAndWait starts a run and holds the request up to wait for its
// outcome; when the wait passes first the answer is 202 and the run keeps executing.
func (h *RunHandler) createAndWait(c *gin.Context, sessionID string, req createRunReq, wait time.Duration) error {
	// Buffered so onDone never blocks if the client hangs up first.
	done := make(chan *bridge.RunOutcome, 1)
	runID, err := h.runner.StartRun(sessionID, req.AgentConfigID, req.WorkspaceID, bridge.RunInput{Direct: true, Text: req.Input, AttachmentIDs: req.AttachmentIDs, Intent: req.Intent, InputID: req.InputID, AbandonRunID: req.AbandonRunID}, func(res *bridge.RunOutcome) {
		done <- res
	})
	if err != nil {
		return err
	}

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-c.Request.Context().Done():
		// Client hung up; the run keeps executing in the hub.
		return nil
	case <-timer.C:
		c.JSON(http.StatusAccepted, createRunResp{RunID: runID, SessionID: sessionID, Status: string(bridge.RunRunning)})
	case res := <-done:
		switch {
		case res.Interrupted:
			// Paused for tool approval: report the state; a decision resumes
			// the same run id.
			c.JSON(http.StatusOK, gin.H{"run_id": runID, "session_id": sessionID, "status": string(bridge.RunInterrupted)})
		case res.Cancelled:
			return upstream("run cancelled")
		case res.ErrCode != "":
			return upstream(res.ErrMessage)
		default:
			c.JSON(http.StatusOK, gin.H{"run_id": runID, "session_id": sessionID, "status": string(bridge.RunCompleted), "final_output": res.FinalText})
		}
	}
	return nil
}

// Get reports the current status of the run identified by the id path parameter.
//
//	@Summary	Get run status
//	@Tags		runs
//	@Produce	json
//	@Param		id	path		string	true	"Run ID"
//	@Success	200	{object}	bridge.RunInfo
//	@Failure	404	{object}	ErrorResponse
//	@Security	BearerAuth
//	@Router		/runs/{id} [get]
func (h *RunHandler) Get(c *gin.Context) error {
	info, ok := h.runner.Hub().Info(c.Param("id"))
	if !ok {
		return errNotFound
	}
	c.JSON(http.StatusOK, info)
	return nil
}

// Cancel cancels the run identified by the id path parameter.
//
//	@Summary		Cancel run
//	@Description	A run paused for tool approval is abandoned either way: its approval is deleted, the calls it waited on are recorded as not run, and run.cancelled carries reason stopped.
//	@Tags			runs
//	@Param			id		path	string	true	"Run ID"
//	@Param			mode	query	string	false	"graceful = stop after the current turn; default aborts immediately"
//	@Success		204		"cancelling"
//	@Failure		404		{object}	ErrorResponse
//	@Security		BearerAuth
//	@Router			/runs/{id}/cancel [post]
func (h *RunHandler) Cancel(c *gin.Context) error {
	if c.Query("mode") == "graceful" {
		h.runner.StopRunAfterTurn(c.Param("id"))
	} else {
		h.runner.CancelRun(c.Param("id"))
	}
	c.Status(http.StatusNoContent)
	return nil
}

// injectReq is the body of an inject request.
type injectReq struct {
	// Intent is local for a workbench run or slack to steer a public reply.
	Intent  string `json:"intent,omitempty"`
	InputID string `json:"input_id,omitempty"`
	// Queue is steer, next_turn or follow_up.
	Queue string `json:"queue"`
	Input string `json:"input"`
}

type injectResp struct {
	RunID string `json:"run_id"`
	Queue string `json:"queue"`
}

// injectRefusal says why a run took no injected input, from where it stands.
func injectRefusal(status bridge.RunStatus) string {
	switch status {
	case bridge.RunInterrupted:
		return "the run is paused for approval — decide it or send a new message"
	case bridge.RunRunning:
		return "the run is starting — retry"
	}
	return "the run has ended"
}

// Inject queues input on the live run identified by the id path parameter.
//
//	@Summary		Inject input into a live run
//	@Description	Queues input on a run that is executing: steer changes course inside the current exchange, next_turn rides along with a turn the run takes anyway, follow_up starts a new exchange once this one finishes. 202 means queued, not read: a run that ends before its queue is taken drops it.
//	@Tags			runs
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string		true	"Run ID"
//	@Param			body	body		injectReq	true	"The queue and the input"
//	@Success		202		{object}	injectResp
//	@Failure		400		{object}	ErrorResponse	"unknown queue or empty input"
//	@Failure		404		{object}	ErrorResponse
//	@Failure		409		{object}	ErrorResponse	"the run is paused for approval, still starting, or has ended"
//	@Security		BearerAuth
//	@Router			/runs/{id}/inject [post]
func (h *RunHandler) Inject(c *gin.Context) error {
	var req injectReq
	if err := c.ShouldBindJSON(&req); err != nil {
		return badRequest(err.Error())
	}
	switch req.Queue {
	case protocol.InjectQueueSteer, protocol.InjectQueueNextTurn, protocol.InjectQueueFollowUp:
	default:
		return badRequest("queue must be steer, next_turn or follow_up")
	}
	if strings.TrimSpace(req.Input) == "" {
		return badRequest("input is required")
	}
	runID := c.Param("id")
	info, ok := h.runner.Hub().Info(runID)
	if !ok {
		return errNotFound
	}
	delivered, err := h.runner.InjectInput(c.Request.Context(), info, req.Queue, req.Intent, req.InputID, req.Input)
	if err != nil {
		return err
	}
	if !delivered {
		// Read again: the run may have moved between the two looks.
		if cur, ok := h.runner.Hub().Info(runID); ok {
			info = cur
		}
		return conflict(injectRefusal(info.Status))
	}
	c.JSON(http.StatusAccepted, injectResp{RunID: runID, Queue: req.Queue})
	return nil
}

// Events streams the run's events as Server-Sent Events, resumable by
// Last-Event-ID.
//
//	@Summary		Stream run events (SSE)
//	@Description	The SSE event ID is the hub sequence number. Resume with Last-Event-ID or from_seq. A pause keeps the stream open while the hub retains the run. Approval reuses the run ID. After restart or eviction, reconnect without the old cursor once the run resumes. The stream closes on run.output, run.error, run.cancelled, eviction or shutdown.
//	@Tags			runs
//	@Produce		text/event-stream
//	@Param			id			path		string			true	"Run ID"
//	@Param			from_seq	query		int				false	"Resume after this sequence number"
//	@Success		200			{string}	string			"SSE stream"
//	@Failure		400			{object}	ErrorResponse	"from_seq or Last-Event-ID is not a non-negative integer"
//	@Failure		404			{object}	ErrorResponse
//	@Security		BearerAuth
//	@Router			/runs/{id}/events [get]
func (h *RunHandler) Events(c *gin.Context) error {
	runID := c.Param("id")
	var fromSeq int
	var err error
	if lastID := c.GetHeader("Last-Event-ID"); lastID != "" {
		fromSeq, err = nonNegativeInt("Last-Event-ID", lastID)
	} else {
		fromSeq, err = queryInt(c, "from_seq")
	}
	if err != nil {
		return err
	}

	ctx := c.Request.Context()

	// Slow clients can receive run.gap. A separate channel delivers the
	// final event even when the ordinary event buffer is full.
	events := make(chan bridge.SeqEnvelope, bridge.EventBufferCap)
	terminal := make(chan bridge.SeqEnvelope, 1)
	sink := func(item bridge.SeqEnvelope) {
		if bridge.IsFinalRunEvent(item.Env.Type) {
			select {
			case terminal <- item:
			default:
			}
			return
		}
		select {
		case events <- item:
		case <-ctx.Done():
		}
	}

	cancel, done, ok := h.runner.Hub().SubscribeSeq(runID, fromSeq, sink)
	if !ok {
		return errNotFound
	}
	defer cancel()

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	// A heartbeat keeps intermediaries from idling the connection out.
	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()

	// id is the hub sequence number, enabling Last-Event-ID resume; event
	// carries the envelope type.
	write := func(w io.Writer, item bridge.SeqEnvelope) bool {
		data, _ := json.Marshal(item.Env)
		_, err := io.WriteString(w, "id: "+strconv.Itoa(item.Seq)+"\nevent: "+item.Env.Type+"\ndata: "+string(data)+"\n\n")
		return err == nil
	}

	// drain writes what is queued ahead of an ending (their seqs precede it).
	drain := func(w io.Writer) bool {
		for {
			select {
			case queued := <-events:
				if !write(w, queued) {
					return false
				}
			default:
				return true
			}
		}
	}

	c.Stream(func(w io.Writer) bool {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
			_, err := io.WriteString(w, ": ping\n\n")
			return err == nil
		case item := <-events:
			return write(w, item)
		case item := <-terminal:
			if drain(w) {
				_ = write(w, item)
			}
			return false
		case <-done:
			// The broadcaster ended with no final event (shutdown, or the run
			// aged out of the hub), so the stream returns — invariant 43.
			if drain(w) {
				select {
				case item := <-terminal:
					_ = write(w, item)
				default:
				}
			}
			return false
		}
	})
	return nil
}

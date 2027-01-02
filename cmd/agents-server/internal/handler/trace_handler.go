package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// TraceHandler serves trace events recorded for sessions.
type TraceHandler struct {
	traces   *store.TraceStore
	settings *settings.Reader
}

// NewTraceHandler returns a handler over the trace store; settings supplies
// the public base the spans' attachment URLs are built against.
func NewTraceHandler(traces *store.TraceStore, settings *settings.Reader) *TraceHandler {
	return &TraceHandler{traces: traces, settings: settings}
}

// ListBySession responds with the trace events for the session identified by the id path parameter.
//
//	@Summary		List session traces
//	@Description	Returns events oldest first. Use limit to select the newest events or run_limit with summary=true to select whole runs by first event. Pass the smallest retained event id as before_id to load older pages.
//	@Description	summary=true leaves payload fields out of data and marks those rows payload_omitted. GET /sessions/{id}/traces/{span_id} serves one span whole.
//	@Tags			sessions
//	@Produce		json
//	@Param			id			path		string	true	"Session ID"
//	@Param			limit		query		int		false	"Max events to return (0 for all)"
//	@Param			run_limit	query		int		false	"Max complete runs (summary=true only, omit limit)"	minimum(1)
//	@Param			before_id	query		string	false	"Exclusive upper bound on event id, or first event id per run with run_limit"
//	@Param			summary		query		bool	false	"Leave the payload fields out of data (rows marked payload_omitted)"
//	@Success		200			{array}		store.TraceEvent
//	@Failure		400			{object}	ErrorResponse	"Invalid trace pagination parameters"
//	@Failure		500			{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				listSessionTraces
//	@Router			/sessions/{id}/traces [get]
func (h *TraceHandler) ListBySession(c *gin.Context) error {
	limit, err := queryInt(c, "limit")
	if err != nil {
		return err
	}
	list := h.traces.ListBySession
	summary := c.Query("summary") == "true"
	if _, byRun := c.GetQuery("run_limit"); byRun {
		_, byEvent := c.GetQuery("limit")
		limit, err = queryInt(c, "run_limit")
		if err != nil || limit == 0 || byEvent || !summary {
			return badRequest("run_limit requires a positive integer, summary=true and no limit")
		}
		if before := c.Query("before_id"); before != "" && !store.IsID(before) {
			return badRequest("invalid before_id")
		}
		list = h.traces.ListSummaryByRun
	} else if summary {
		list = h.traces.ListSummaryBySession
	}
	events, err := list(c.Request.Context(), c.Param("id"), c.Query("before_id"), limit)
	if err != nil {
		return err
	}
	if !summary {
		if base := h.settings.String(c.Request.Context(), settings.KeyS3PublicBaseURL); base != "" {
			for i := range events {
				fillAttachmentURLs(base, events[i].Attachments)
			}
		}
	}
	c.JSON(http.StatusOK, nonNilList(events))
	return nil
}

// GetBySpan responds with one span of the session, payload included.
//
//	@Summary		Get one trace span
//	@Description	The whole row of one span — what a `summary=true` listing left out (`payload_omitted`), or what the live cap replaced with a marker on the WebSocket — with the image attachments its input references listed beside it as `attachments`.
//	@Tags			sessions
//	@Produce		json
//	@Param			id		path		string	true	"Session ID"
//	@Param			span_id	path		string	true	"Span ID"
//	@Success		200		{object}	store.TraceEvent
//	@Failure		404		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				getTraceSpan
//	@Router			/sessions/{id}/traces/{span_id} [get]
func (h *TraceHandler) GetBySpan(c *gin.Context) error {
	ev, err := h.traces.GetBySpan(c.Request.Context(), c.Param("id"), c.Param("span_id"))
	if err != nil {
		return err
	}
	if base := h.settings.S3Config(c.Request.Context()).PublicBaseURL; base != "" {
		fillAttachmentURLs(base, ev.Attachments)
	}
	c.JSON(http.StatusOK, ev)
	return nil
}

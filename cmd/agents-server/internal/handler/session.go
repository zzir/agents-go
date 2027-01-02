package handler

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// RunStopper stops a session's live run and its background tasks; implemented
// by the bridge runner. Deletion must stop execution before removing data.
type RunStopper interface {
	StopSessionTree(sessionID string)
	// EndSessionDelete lifts the deleting mark once the store delete has ended,
	// committed or not.
	EndSessionDelete(sessionID string)
	// ReleaseSessionBinding releases the cached sandbox instance behind a
	// deleted session's workspace binding when no other session references it.
	ReleaseSessionBinding(workspaceID string)
	// ForgetSessionTrust drops a deleted session's exec_command trust grants.
	ForgetSessionTrust(sessionID string)
	// WithSessionTreeFenced runs fn with the session tree at rest and fenced
	// against new runs; bridge.ErrSessionBusy when a run is live on any of them.
	WithSessionTreeFenced(ctx context.Context, sessionID string, fn func() error) error
}

// SessionActions runs explicit operations on an idle session.
type SessionActions interface {
	SessionNotes(context.Context, string, string, string) (bridge.NoteReview, error)
	DecideNotes(context.Context, string, string, string, string, bool) error
	SessionSummary(context.Context, string, string, bool) (bridge.SummaryView, error)
	CompactSession(ctx context.Context, sessionID string) (compacted bool, beforeItems, afterItems int, err error)
}

// SessionStatuser derives conversations' statuses and announces a change this
// handler made to one (the bridge's Runner).
type SessionStatuser interface {
	SessionStatuses(ctx context.Context, ownerID string, ids []string) (bridge.SessionStates, error)
	PublishBranchChange(ctx context.Context, sessionID, leaf string)
}

// SessionDeps is what a SessionHandler runs on. Every field is required;
// NewSessionHandler refuses a nil.
type SessionDeps struct {
	Sessions *store.SessionStore
	Traces   *store.TraceStore
	Agents   *store.AgentConfigStore
	// Profiles serves the Context report: the build's snapshot of what a run sends.
	Profiles *store.ContextProfileStore
	// Users resolves the account a session is reassigned to; Workspaces answers
	// whether that account owns a bound session's workspace (SetOwner's gate).
	Users      *store.UserStore
	Workspaces *store.WorkspaceStore
	// Stopper stops the session tree before a delete's cascade; Actions covers
	// manual session actions. Both the bridge Runner.
	Stopper RunStopper
	Actions SessionActions
	// Statuses derives the status each listed session carries.
	Statuses SessionStatuser
	// Settings resolves the attachment public base URL for message views.
	Settings *settings.Reader
	// IMChanged refreshes the owner's review counts after deleting a Slack session.
	IMChanged func(ownerID, accountID string)
}

// SessionHandler serves CRUD endpoints for chat sessions and their entries.
type SessionHandler struct {
	SessionDeps
	titles imTitleCache
}

// NewSessionHandler returns a handler over d. It panics on a missing
// dependency: that is a wiring error, not a runtime condition.
func NewSessionHandler(d SessionDeps) *SessionHandler {
	switch {
	case d.Sessions == nil, d.Traces == nil, d.Agents == nil,
		d.Profiles == nil, d.Users == nil, d.Workspaces == nil:
		panic("handler: SessionDeps has a nil store")
	case d.Stopper == nil, d.Actions == nil, d.Statuses == nil, d.Settings == nil, d.IMChanged == nil:
		panic("handler: SessionDeps has a nil stopper, compactor, statuses, settings or IM notification")
	}
	return &SessionHandler{SessionDeps: d}
}

// sessionView is a session with its derived status.
type sessionView struct {
	Cursor string `json:"cursor,omitempty"`
	store.Session
	IMSource *imSessionSource `json:"im_source,omitempty"`
	// Status is idle, running, requires_action, awaiting_requester or failed.
	Status string `json:"status"`
	// LiveRunID is the session's own executing run; a run paused for approval
	// is not live.
	LiveRunID string `json:"live_run_id,omitempty"`
	// PendingCount is how many decisions the session and its background tasks wait on.
	PendingCount int `json:"pending_count"`
	// OldestPendingAt is when the longest-waiting decision was asked for.
	OldestPendingAt *time.Time `json:"oldest_pending_at,omitempty"`
}

// sessionDetail is a session view with the decisions it waits on.
type sessionDetail struct {
	sessionView
	// Pending lists the decisions waited on, oldest first.
	Pending []bridge.PendingCall `json:"pending"`
}

func newSessionView(sess store.Session, st bridge.SessionState) sessionView {
	w := st.Wire(sess.ID)
	return sessionView{
		Session: sess, Status: w.Status, LiveRunID: w.LiveRunID,
		PendingCount: w.PendingCount, OldestPendingAt: w.OldestPendingAt,
	}
}

// List responds with the caller's sessions, each with its derived status;
// `?all=true` is the admin's view of every owner's non-IM sessions.
//
//	@Summary		List sessions
//	@Description	Newest first by updated_at. Pinned sessions come whole with the first page; limit counts the unpinned ones and before (the last unpinned cursor for this query) continues after it. q matches the name, first user message, IM agent or place, case-insensitively. Without limit the whole list is returned.
//	@Tags			sessions
//	@Produce		json
//	@Param			all			query		bool	false	"Every owner's ordinary chat sessions, excluding IM and protected management chats (admin only)"
//	@Param			attention	query		bool	false	"Only sessions requiring action or reporting failure"
//	@Param			origin		query		string	false	"Session origin, including pinned sessions (default all)"	Enums(all, chat, im)
//	@Param			limit		query		int		false	"Unpinned sessions per page (0 = all)"
//	@Param			before		query		string	false	"Continue with the cursor for this query"
//	@Param			q			query		string	false	"Match the name, first user message, IM agent or place"
//	@Success		200			{array}		sessionView
//	@Failure		400			{object}	ErrorResponse	"Invalid limit or origin"
//	@Failure		403			{object}	ErrorResponse	"all=true by a member"
//	@Failure		404			{object}	ErrorResponse	"before names no visible session in this origin"
//	@Failure		500			{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				listSessions
//	@Router			/sessions [get]
func (h *SessionHandler) List(c *gin.Context) error {
	u, _ := server.CurrentUser(c)
	owner := u.ID
	if c.Query("all") == "true" {
		if err := requireAdmin(c); err != nil {
			return err
		}
		owner = store.EveryOwner
	}
	limit, err := queryInt(c, "limit")
	if err != nil {
		return err
	}
	origin := c.DefaultQuery("origin", "all")
	switch origin {
	case "all", "chat", "im":
	default:
		return badRequest("origin must be all, chat or im")
	}
	ctx := c.Request.Context()
	page := store.SessionPage{
		Origin: origin, Limit: limit, Before: c.Query("before"), Query: strings.TrimSpace(c.Query("q")),
		IMHeads: h.imHeads,
	}
	var states bridge.SessionStates
	if c.Query("attention") == "true" {
		states, err = h.Statuses.SessionStatuses(ctx, owner, nil)
		if err != nil {
			return err
		}
		page.IDs = states.AttentionIDs()
	}
	cursor := func(row store.Session) string {
		digest := sha256.Sum256(fmt.Appendf(nil, "%q", []string{u.ID, owner, origin, page.Query, strconv.Itoa(limit), c.Query("attention"), row.Instance, row.UpdatedAt.UTC().Format(time.RFC3339Nano)}))
		return fmt.Sprintf("%s.%x", row.ID, digest[:16])
	}
	if page.Before != "" {
		id, _, ok := strings.Cut(page.Before, ".")
		if !ok || !store.IsID(id) {
			return errNotFound
		}
		row, err := h.Sessions.Get(ctx, id)
		if err != nil {
			return err
		}
		if row.Pinned || cursor(*row) != page.Before {
			return errNotFound
		}
		page.Before = id
	}
	sessions, err := h.Sessions.ListPage(ctx, owner, page)
	if err != nil {
		return err // an unknown cursor → 404
	}
	if page.IDs == nil {
		ids := make([]string, len(sessions))
		for i := range sessions {
			ids[i] = sessions[i].ID
		}
		states, err = h.Statuses.SessionStatuses(ctx, owner, ids)
		if err != nil {
			return err
		}
	}
	views := make([]sessionView, 0, len(sessions)) // an empty list, never JSON null
	for _, sess := range sessions {
		view := newSessionView(sess, states.Of(sess.ID))
		if !sess.Pinned && limit > 0 {
			view.Cursor = cursor(sess)
		}
		views = append(views, view)
	}
	if err := h.describeIM(ctx, owner, views); err != nil {
		return err
	}
	c.JSON(http.StatusOK, views)
	return nil
}

// sessionCreateReq is the request body for Create.
type sessionCreateReq struct {
	Name string `json:"name"`
	// AgentConfigID optionally binds the session to an agent up front.
	AgentConfigID string `json:"agent_config_id"`
}

// Create persists a new session, defaulting its name when omitted.
//
//	@Summary	Create session
//	@Tags		sessions
//	@Accept		json
//	@Produce	json
//	@Param		session	body		sessionCreateReq	false	"The name defaults to New Session. Set agent_config_id to bind an agent."
//	@Success	201		{object}	store.Session
//	@Failure	400		{object}	ErrorResponse
//	@Failure	403		{object}	ErrorResponse	"an admin binding a member's private agent"
//	@Failure	500		{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			createSession
//	@Router		/sessions [post]
func (h *SessionHandler) Create(c *gin.Context) error {
	if err := rejectCreateReview(c); err != nil {
		return err
	}
	var req sessionCreateReq
	if err := bindOptional(c, &req); err != nil {
		return err
	}
	req.Name = cmp.Or(req.Name, store.DefaultSessionName)
	if err := nameFits(req.Name); err != nil {
		return err
	}
	ctx := c.Request.Context()
	u, _ := server.CurrentUser(c)
	if req.AgentConfigID != "" {
		// A foreign private agent reads as absent to a member, 403 to an admin
		// — decisions §5.29.
		ac, err := h.Agents.Runnable(ctx, req.AgentConfigID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err == nil {
			if rerr := runnableRow(c, ac.Scope, ac.OwnerID); rerr != nil {
				return rerr
			}
		}
		if err != nil || !store.Visible(ac.Scope, ac.OwnerID, u.ID, false) {
			return badRequest("agent_config_id does not reference an existing agent")
		}
	}
	sess := &store.Session{
		ID:            store.NewID(),
		OwnerID:       u.ID,
		Name:          req.Name,
		AgentConfigID: req.AgentConfigID,
	}
	if err := h.Sessions.Create(ctx, sess); err != nil {
		return err
	}
	created(c, sess.ID, sess)
	return nil
}

// Get responds with the session identified by the id path parameter, its
// derived status and the decisions it waits on.
//
//	@Summary	Get session
//	@Tags		sessions
//	@Produce	json
//	@Param		id	path		string	true	"Session ID"
//	@Success	200	{object}	sessionDetail
//	@Failure	404	{object}	ErrorResponse
//	@Failure	500	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			getSession
//	@Router		/sessions/{id} [get]
func (h *SessionHandler) Get(c *gin.Context) error {
	sess, err := gatedSession(c, h.Sessions)
	if err != nil {
		return err
	}
	states, err := h.Statuses.SessionStatuses(c.Request.Context(), store.EveryOwner, []string{sess.ID})
	if err != nil {
		return err
	}
	st := states.Of(sess.ID)
	views := []sessionView{newSessionView(*sess, st)}
	u, _ := server.CurrentUser(c)
	if err := h.describeIM(c.Request.Context(), u.ID, views); err != nil {
		return err
	}
	c.JSON(http.StatusOK, sessionDetail{sessionView: views[0], Pending: nonNilList(st.Pending)})
	return nil
}

// sessionPatchReq is the request body for Patch; absent fields are unchanged.
// The workspace binding is NOT patchable (decisions §5.28).
type sessionPatchReq struct {
	// Detect stale clients attempting to rebind a shared session.
	AgentConfigID *string `json:"agent_config_id" swaggerignore:"true"`
	WorkspaceID   *string `json:"workspace_id" swaggerignore:"true"`
	OwnerID       *string `json:"owner_id" swaggerignore:"true"`
	Name          *string `json:"name"`
	Pinned        *bool   `json:"pinned"`
}

// Patch applies a partial update (rename and/or pin) to the session identified
// by the id path parameter.
//
//	@Summary		Update session (partial)
//	@Description	Applies a partial update; absent fields are unchanged.
//	@Tags			sessions
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string			true	"Session ID"
//	@Param			session	body		sessionPatchReq	true	"Fields to change"
//	@Success		200		{object}	store.Session
//	@Failure		400		{object}	ErrorResponse
//	@Failure		404		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Security		BearerAuth
//
//	@Param			Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID				patchSession
//	@Router			/sessions/{id} [patch]
func (h *SessionHandler) Patch(c *gin.Context) error {
	sess, err := gatedSession(c, h.Sessions)
	if err != nil {
		return err
	}
	if sess.Detached() || sess.IsIM() && sess.Hidden {
		return conflict("a detached Slack transcript is read-only")
	}
	var req sessionPatchReq
	if err := decodeObject(c, &req); err != nil {
		return badRequest(err.Error())
	}
	if req.AgentConfigID != nil || req.WorkspaceID != nil || req.OwnerID != nil {
		if sess.IsIM() {
			return bridge.ErrIMBinding
		}
		return badRequest("session bindings are immutable")
	}
	if req.Name == nil && req.Pinned == nil {
		return badRequest("name or pinned is required")
	}
	if err := requireReview(c, sess.Instance, sess.EditVersion, ""); err != nil {
		return err
	}
	if req.Name != nil && *req.Name == "" {
		return badRequest("name cannot be empty")
	}
	if req.Name != nil {
		if err := nameFits(*req.Name); err != nil {
			return err
		}
	}
	ctx := c.Request.Context()
	id := c.Param("id")
	sess, err = h.Sessions.Patch(ctx, id, req.Name, req.Pinned)
	if err != nil {
		return err
	}
	if sess.IsIM() && req.Name == nil {
		views := []sessionView{{Session: *sess}}
		if err := h.describeIM(ctx, sess.OwnerID, views); err != nil {
			return err
		}
		sess.Name = views[0].Name
	}
	c.JSON(http.StatusOK, sess)
	return nil
}

// SetOwner reassigns the session tree to another account (admin); refused while
// a run or task is live in it (invariant 82) or to a non-owner of its workspace
// (invariant 52).
//
//	@Summary	Reassign session owner (admin)
//	@Tags		sessions
//	@Accept		json
//	@Param		id		path	string			true	"Session ID"
//	@Param		body	body	SetOwnerRequest	true	"The new owner"
//	@Success	204		"reassigned"
//	@Failure	400		{object}	ErrorResponse	"malformed body, or no such user"
//	@Failure	403		{object}	ErrorResponse
//	@Failure	404		{object}	ErrorResponse
//	@Failure	409		{object}	ErrorResponse	"a run or a background task is live on the session, or it is bound to a workspace the new owner does not own"
//	@Security	BearerAuth
//
//	@Param		Expected-Revision		header	string	true	"Original configuration revision"
//	@Param		Expected-Set-Revision	header	string	true	"Reviewed dependency set"
//
//	@ID			setSessionOwner
//	@Router		/sessions/{id}/owner [put]
func (h *SessionHandler) SetOwner(c *gin.Context) error {
	return setOwner(c, func(ctx context.Context, id, userID string) error {
		sess, err := h.Sessions.Get(ctx, id)
		if err != nil {
			return err
		}
		if !ownsSession(c, sess) && h.Sessions.Protected(ctx, id) {
			return errNotFound
		}
		if sess.IsIM() {
			if !ownsSession(c, sess) {
				return errNotFound
			}
			return conflict("Slack sessions cannot change owner")
		}
		if err := requireReview(c, sess.Instance, sess.EditVersion, sess.SetRevision); err != nil {
			return err
		}
		ctx = c.Request.Context()
		if _, err := h.Users.ByID(ctx, userID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return store.ErrNoSuchUser
			}
			return err
		}
		// A workspace-bound session transfers only to the workspace's owner — invariant 52.
		if sess.WorkspaceID != "" {
			ws, perr := h.Workspaces.Get(ctx, sess.WorkspaceID)
			if perr != nil && !errors.Is(perr, store.ErrNotFound) {
				return perr
			}
			if perr != nil || ws.OwnerID != userID {
				return conflict("the session is bound to a workspace the new owner does not own")
			}
		}
		// At rest and hub-fenced for the write — invariant 82.
		return fencedError(h.Stopper.WithSessionTreeFenced(ctx, id, func() error {
			return h.Sessions.SetOwner(ctx, id, userID)
		}))
	})
}

// fencedError words the 409 of a fenced write refused by a live run or task;
// any other failure passes through.
func fencedError(err error) error {
	if _, busy := errors.AsType[bridge.ErrSessionBusy](err); busy {
		return conflict("a run or a background task is live on this session; stop it first")
	}
	return err
}

// SetOwnerRequest is the body of PUT /sessions/:id/owner.
type SetOwnerRequest struct {
	UserID string `json:"user_id"`
}

// Delete removes the session identified by the id path parameter together
// with its entries and traces (one transaction in the store).
//
//	@Summary	Delete session
//	@Tags		sessions
//	@Param		id	path	string	true	"Session ID"
//	@Success	204	"deleted"
//	@Failure	404	{object}	ErrorResponse
//	@Failure	500	{object}	ErrorResponse
//	@Security	BearerAuth
//
//	@Param		Expected-Revision		header	string	true	"Original configuration revision"
//	@Param		Expected-Set-Revision	header	string	true	"Reviewed dependency set"
//
//	@ID			deleteSession
//	@Router		/sessions/{id} [delete]
func (h *SessionHandler) Delete(c *gin.Context) error {
	id := c.Param("id")
	// Read the binding before the cascade erases it; the release below needs it.
	var boundWorkspace string
	sess, err := h.Sessions.Get(c.Request.Context(), id)
	if err != nil {
		return err
	}
	// Management, not reading: the owner or an admin.
	if u, _ := server.CurrentUser(c); !ownsSession(c, sess) && (sess.IsIM() || u.Role != store.RoleAdmin || h.Sessions.Protected(c.Request.Context(), id)) {
		return errNotFound
	}
	if err := requireReview(c, sess.Instance, sess.EditVersion, sess.SetRevision); err != nil {
		return err
	}
	boundWorkspace = sess.WorkspaceID
	// Stop the live run and every task before the cascade, or one keeps
	// writing into deleted rows.
	if sess.IsIM() {
		// Refuse to delete unfinished Slack work without cancelling it.
		err = fencedError(h.Stopper.WithSessionTreeFenced(c.Request.Context(), id, func() error {
			return h.Sessions.Delete(c.Request.Context(), id)
		}))
	} else {
		ctx, release, claimErr := h.Sessions.ClaimDeletion(c.Request.Context(), id, !ownsSession(c, sess))
		if claimErr != nil {
			return claimErr
		}
		defer release()
		h.Stopper.StopSessionTree(id)
		err = h.Sessions.Delete(ctx, id)
		h.Stopper.EndSessionDelete(id)
	}
	if err != nil {
		return err
	}
	// After the cascade, so the reference count no longer includes this session.
	if boundWorkspace != "" {
		h.Stopper.ReleaseSessionBinding(boundWorkspace)
	}
	h.Stopper.ForgetSessionTrust(id)
	if sess.IMAccountID != "" {
		h.IMChanged(sess.OwnerID, sess.IMAccountID)
	}
	c.Status(http.StatusNoContent)
	return nil
}

type forkReq struct {
	MessageID *string `json:"message_id"`
	Exclusive bool    `json:"exclusive"`
	Label     string  `json:"label"`
}

// Fork creates a new session by copying the source's entries up to message_id.
//
//	@Summary		Fork session
//	@Description	Copies entries (and their traces) into a new session. message_id bounds the copy; omit it to copy everything. exclusive=true excludes the boundary entry itself.
//	@Tags			sessions
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string	true	"Source session ID"
//	@Param			fork	body		forkReq	false	"{message_id?: string, exclusive?: bool, label?: string}"
//	@Success		201		{object}	store.Session
//	@Failure		400		{object}	ErrorResponse
//	@Failure		404		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				forkSession
//	@Router			/sessions/{id}/fork [post]
func (h *SessionHandler) Fork(c *gin.Context) error {
	srcID := c.Param("id")
	ctx := c.Request.Context()

	src, err := gatedSession(c, h.Sessions)
	if err != nil {
		return err
	}

	var req forkReq
	// An empty body means "fork everything".
	if err := bindOptional(c, &req); err != nil {
		return err
	}

	label := req.Label
	label = cmp.Or(label, "fork")
	var upTo string
	if req.MessageID != nil {
		upTo = *req.MessageID
	}

	if src.Detached() || (src.IsIM() && src.Hidden) {
		return conflict("a detached Slack transcript is read-only")
	}
	views := []sessionView{{Session: *src}}
	if err := h.describeIM(ctx, src.OwnerID, views); err != nil {
		return err
	}
	dst := &store.Session{
		ID:            store.NewID(),
		OwnerID:       src.OwnerID,
		Name:          branchName(views[0].Name, label),
		AgentConfigID: src.AgentConfigID,
		// The workspace binding is copied: a fork continues over the same files.
		WorkspaceID: src.WorkspaceID,
	}
	if src.IsIM() {
		// A private fork takes no shared workspace or Slack binding.
		dst.WorkspaceID = ""
	}
	// One transaction creates the session and copies its entries.
	srcEntries, err := h.Sessions.OpenEntries(ctx, srcID)
	if err != nil {
		return err
	}
	runIDs, err := srcEntries.ForkSession(ctx, dst, upTo, req.Exclusive)
	if err != nil {
		// A source deleted meanwhile is a 404 (storeError).
		return err
	}
	// Traces are a best-effort copy: a failure is logged, the fork stands.
	if err := h.Traces.ForkBySession(ctx, srcID, dst.ID, runIDs); err != nil {
		logging.Ctx(ctx).Warn("fork: copying traces to the new session failed; session forked without traces", "error", err, "src_session", srcID, "dst_session", dst.ID)
	}
	created(c, dst.ID, dst)
	return nil
}

// Messages responds with the session entries for the id path parameter.
//
//	@Summary		List session entries
//	@Description	Returns every entry of the session, oldest first. Update entries are folded into their targets server-side.
//	@Tags			sessions
//	@Produce		json
//	@Param			id	path		string	true	"Session ID"
//	@Success		200	{array}		store.EntryView
//	@Failure		500	{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				listSessionMessages
//	@Router			/sessions/{id}/messages [get]
func (h *SessionHandler) Messages(c *gin.Context) error {
	ctx := c.Request.Context()
	es, err := h.Sessions.OpenEntries(ctx, c.Param("id"))
	if err != nil {
		return err
	}
	entries, err := es.GetEntries(ctx)
	if err != nil {
		return err
	}
	h.messageURLs(ctx, entries)
	c.JSON(http.StatusOK, entries)
	return nil
}

// MessagePage returns a transcript window or the changes since a previous read.
//
//	@Summary		Page through session entries
//	@Description	Returns the newest entries in append order. Pass before for an older page or after for additions. Replace cached entries and both cursors on reset. A complete run or a projection spanning multiple pages can exceed the limit.
//	@Tags			sessions
//	@Produce		json
//	@Param			id		path		string	true	"Session ID"
//	@Param			limit	query		int		false	"Target number of entries"	minimum(1)	maximum(500)	default(100)
//	@Param			before	query		string	false	"Older-page cursor from the previous response"
//	@Param			after	query		string	false	"Refresh cursor from the previous response"
//	@Success		200		{object}	store.MessagePage
//	@Failure		400		{object}	ErrorResponse
//	@Failure		404		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				getSessionMessagePage
//	@Router			/sessions/{id}/messages/page [get]
func (h *SessionHandler) MessagePage(c *gin.Context) error {
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "100"))
	if err != nil || limit < 1 || limit > 500 {
		return badRequest("limit must be between 1 and 500")
	}
	before, after := c.Query("before"), c.Query("after")
	if before != "" && after != "" {
		return badRequest("use either before or after")
	}
	if before != "" && !store.IsID(before) || after != "" && after != "empty" && !store.IsID(after) {
		return badRequest("invalid message cursor")
	}
	sess, err := gatedSession(c, h.Sessions)
	if err != nil {
		return err
	}
	ctx := c.Request.Context()
	page, err := h.Sessions.MessagePage(ctx, sess, before, after, limit)
	if err != nil {
		return err
	}
	h.messageURLs(ctx, page.Entries)
	c.JSON(http.StatusOK, page)
	return nil
}

func (h *SessionHandler) messageURLs(ctx context.Context, entries []store.EntryView) {
	var base string
	for i := range entries {
		if len(entries[i].Attachments) == 0 {
			continue
		}
		if base == "" {
			base = h.Settings.String(ctx, settings.KeyS3PublicBaseURL)
			if base == "" {
				return
			}
		}
		fillAttachmentURLs(base, entries[i].Attachments)
	}
}

// Context responds with the session's context-window report.
//
//	@Summary		Session context usage
//	@Description	What the session's active branch occupies of its model's context window: the last call's provider token counts, the session totals, the per-call growth curve, the compaction estimate, and the heaviest entries still in context. Window figures are the provider's; compaction figures and item sizes are character estimates — the two are not the same ruler.
//	@Tags			sessions
//	@Produce		json
//	@Param			id	path		string	true	"Session ID"
//	@Success		200	{object}	store.ContextReport
//	@Failure		404	{object}	ErrorResponse
//	@Failure		500	{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				getSessionContext
//	@Router			/sessions/{id}/context [get]
func (h *SessionHandler) Context(c *gin.Context) error {
	ctx := c.Request.Context()
	sess, err := gatedSession(c, h.Sessions)
	if err != nil {
		return err
	}
	es, err := h.Sessions.OpenEntries(ctx, sess.ID)
	if err != nil {
		return err
	}
	rep, err := es.ContextReport(ctx)
	if err != nil {
		return err
	}
	// The window and the compaction threshold are the agent's; a session with
	// no agent bound still reports its usage, without a denominator.
	if sess.AgentConfigID != "" {
		if ac, err := h.Agents.Runnable(ctx, sess.AgentConfigID); err == nil {
			rep.Model = ac.Model
			rep.ContextWindow = ac.ContextWindow
			rep.CompactionEnabled = ac.Compaction.Enabled
			rep.CompactionMode = ac.Compaction.Mode
			if ac.Compaction.Enabled {
				// Same fallback rule as NewCompactionAdapter (<= 0), so the
				// drawn threshold is the one that fires.
				rep.CompactionThreshold = ac.Compaction.Threshold
				if rep.CompactionThreshold <= 0 {
					rep.CompactionThreshold = store.DefaultCompactionThresholdTokens
				}
			}
		}
	}
	// What the last run put in front of the conversation; absent until a run
	// has built the agent.
	if prof, err := h.Profiles.Get(ctx, sess.ID); err != nil {
		logging.Ctx(ctx).Warn("context report: prompt profile unreadable", "error", err)
	} else if prof != nil {
		rep.Prompt = prof
	}
	c.JSON(http.StatusOK, rep)
	return nil
}

// CompactResponse reports what a manual compaction pass did. Compacted false
// means the guards found nothing to fold.
type CompactResponse struct {
	Compacted   bool `json:"compacted"`
	BeforeItems int  `json:"before_items,omitempty"`
	AfterItems  int  `json:"after_items,omitempty"`
}

// Compact runs one forced compaction pass on the session, outside any run.
//
//	@Summary		Compact session history
//	@Description	Runs one pass on the active branch using the agent's compaction mode (summary, reset or hybrid), regardless of the token threshold. Returns compacted=false if nothing was folded, 409 during a live run, or 400 if no agent is bound or compaction is unavailable.
//	@Tags			sessions
//	@Produce		json
//	@Param			id	path		string	true	"Session ID"
//	@Success		200	{object}	CompactResponse
//	@Failure		400	{object}	ErrorResponse
//	@Failure		404	{object}	ErrorResponse
//	@Failure		409	{object}	ErrorResponse	"session already has an active run"
//	@Failure		500	{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				compactSession
//	@Router			/sessions/{id}/compact [post]
func (h *SessionHandler) Compact(c *gin.Context) error {
	compacted, before, after, err := h.Actions.CompactSession(c.Request.Context(), c.Param("id"))
	if err != nil {
		if errors.Is(err, bridge.ErrCompactionUnavailable) {
			return badRequest(err.Error())
		}
		return err // a live run → 409, not-found → 404, anything else → 500
	}
	c.JSON(http.StatusOK, CompactResponse{Compacted: compacted, BeforeItems: before, AfterItems: after})
	return nil
}

type branchResult struct {
	Leaf         string `json:"leaf"`
	PreviousLeaf string `json:"previous_leaf"`
}
type branchReq struct {
	EntryID string `json:"entry_id"`
}

// Branch moves the session's active branch to an entry.
//
//	@Summary		Switch active branch
//	@Description	Moves the session's active branch to entry_id, so the next run continues from there. Appends a leaf entry rather than deleting anything — the abandoned attempt stays recorded and can be switched back to.
//	@Tags			sessions
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string		true	"Session ID"
//	@Param			branch	body		branchReq	true	"{entry_id}"
//	@Success		200		{object}	branchResult
//	@Failure		400		{object}	ErrorResponse
//	@Failure		409		{object}	ErrorResponse	"a run or a background task is live on the session"
//	@Failure		500		{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				branchSession
//	@Router			/sessions/{id}/branch [post]
func (h *SessionHandler) Branch(c *gin.Context) error {
	if sess, err := gatedSession(c, h.Sessions); err != nil {
		return err
	} else if sess.IsIM() {
		return conflict("fork a private conversation before changing a Slack thread's history")
	}
	var req branchReq
	if err := c.ShouldBindJSON(&req); err != nil || req.EntryID == "" {
		return badRequest("entry_id is required")
	}
	id := c.Param("id")
	ctx := c.Request.Context()
	es, err := h.Sessions.OpenEntries(ctx, id)
	if err != nil {
		return err
	}
	// A live run keeps appending to the branch it started on, so the move
	// happens with the session fenced — invariant 82.
	var leaf, previousLeaf string
	err = h.Stopper.WithSessionTreeFenced(ctx, id, func() error {
		// The leaf before the switch, so the client can roll back.
		var err error
		if previousLeaf, err = es.Leaf(ctx); err != nil {
			return err
		}
		if err := es.Branch(ctx, req.EntryID); err != nil {
			return badRequest(err.Error())
		}
		leaf, err = es.Leaf(ctx)
		return err
	})
	if err != nil {
		return fencedError(err)
	}
	h.Statuses.PublishBranchChange(ctx, id, leaf)
	c.JSON(http.StatusOK, branchResult{Leaf: leaf, PreviousLeaf: previousLeaf})
	return nil
}

var branchSuffixRe = regexp.MustCompile(`\s*\((fork|regen)(?:\s+(\d+))?\)$`)

func branchName(name, label string) string {
	base := branchSuffixRe.ReplaceAllString(name, "")
	m := branchSuffixRe.FindStringSubmatch(name)
	n := 1
	if m != nil && m[1] == label && m[2] != "" {
		n, _ = strconv.Atoi(m[2])
	}
	if m != nil && m[1] == label {
		n++
	}
	suffix := " (" + label + ")"
	if n > 1 {
		suffix = fmt.Sprintf(" (%s %d)", label, n)
	}
	// The suffix must fit inside the cap a rename is held to.
	return store.ClipRunes(base, maxNameLen-len([]rune(suffix))) + suffix
}

// RefreshSummary creates a fresh result for the caller.
//
//	@Summary	Generate session summary
//	@Tags		sessions
//	@Produce	json
//	@Param		id	path		string	true	"Session ID"
//	@Success	200	{object}	bridge.SummaryView
//	@Security	BearerAuth
//	@ID			refreshSessionSummary
//	@Router		/sessions/{id}/summary [post]
func (h *SessionHandler) RefreshSummary(c *gin.Context) error {
	return h.Summary(c)
}

// Summary reads or refreshes the display summary for a personal session.
//
//	@Summary	Session summary
//	@Tags		sessions
//	@Produce	json
//	@Param		id	path		string	true	"Session ID"
//	@Success	200	{object}	bridge.SummaryView
//	@Security	BearerAuth
//	@ID			getSessionSummary
//	@Router		/sessions/{id}/summary [get]
func (h *SessionHandler) Summary(c *gin.Context) error {
	c.Header("Cache-Control", "no-store")
	u, _ := server.CurrentUser(c)
	view, err := h.Actions.SessionSummary(c.Request.Context(), c.Param("id"), u.ID, c.Request.Method == http.MethodPost)
	if err != nil {
		return systemTaskError(err)
	}
	c.JSON(http.StatusOK, view)
	return nil
}

func systemTaskError(err error) error {
	switch {
	case errors.Is(err, memory.ErrConflict):
		return conflict("The memory file changed. Request a fresh proposal.")
	case errors.Is(err, store.ErrMemoryScope):
		return badRequest("Choose session or user memory.")
	case errors.Is(err, store.ErrMemoryForbidden):
		return forbidden("Personal memory proposals are disabled for this agent.")
	case errors.Is(err, bridge.ErrLongNoteMessage):
		return badRequest(err.Error())
	case errors.Is(err, memory.ErrTooLarge), errors.Is(err, memory.ErrLimit):
		return badRequest("The proposal exceeds the memory quota. The personal index must fit in 8 KiB.")
	case errors.Is(err, bridge.ErrSystemUnavailable):
		return unavailable(bridge.ErrSystemUnavailable.Error())
	case errors.Is(err, bridge.ErrSensitiveNotes):
		return badRequest("Remove credentials from the target file before curating.")
	case errors.Is(err, memory.ErrInvalid):
		return badRequest("Session notes must fit in 16 KiB.")
	case errors.Is(err, bridge.ErrSystemDisabled):
		return badRequest(err.Error())
	case errors.Is(err, store.ErrSessionChanged), errors.Is(err, bridge.ErrSessionAwaitingApproval):
		return conflict(err.Error())
	default:
		return err
	}
}

// GenerateNotes creates a fresh result for the caller.
//
//	@Summary	Generate session memory proposal
//	@Tags		sessions
//	@Produce	json
//	@Param		id		path		string	true	"Session ID"
//	@Param		scope	query		string	false	"POST destination (default session)"	Enums(session,user)
//	@Success	200		{object}	bridge.NoteReview
//	@Security	BearerAuth
//	@ID			generateSessionMemoryProposal
//	@Router		/sessions/{id}/memory-proposal [post]
func (h *SessionHandler) GenerateNotes(c *gin.Context) error {
	return h.Notes(c)
}

// Notes reads or generates a single proposed session memory change.
//
//	@Summary	Session memory proposal
//	@Tags		sessions
//	@Produce	json
//	@Param		id	path		string	true	"Session ID"
//	@Success	200	{object}	bridge.NoteReview
//	@Security	BearerAuth
//	@ID			getSessionMemoryProposal
//	@Router		/sessions/{id}/memory-proposal [get]
func (h *SessionHandler) Notes(c *gin.Context) error {
	c.Header("Cache-Control", "no-store")
	u, _ := server.CurrentUser(c)
	var scope string
	if c.Request.Method == http.MethodPost {
		scope = c.DefaultQuery("scope", store.MemoryScopeSession)
		if scope == "" {
			return badRequest("Missing memory scope.")
		}
	}
	v, err := h.Actions.SessionNotes(c.Request.Context(), c.Param("id"), u.ID, scope)
	if err != nil {
		return systemTaskError(err)
	}
	c.JSON(http.StatusOK, v)
	return nil
}

type noteDecision struct {
	// Scope must match the displayed destination for approval. Omission selects session.
	Scope   string `json:"scope,omitempty" enums:"session,user"`
	Approve *bool  `json:"approve" binding:"required"`
}

// DecideNotes resolves the displayed session proposal.
//
//	@Summary	Decide session memory proposal
//	@Tags		sessions
//	@Accept		json
//	@Param		id			path	string			true	"Session ID"
//	@Param		proposal	path	string			true	"Proposal ID"
//	@Param		decision	body	noteDecision	true	"Approve or discard the proposal"
//	@Success	204
//	@Security	BearerAuth
//	@ID			decideSessionMemoryProposal
//	@Router		/sessions/{id}/memory-proposal/{proposal}/decision [post]
func (h *SessionHandler) DecideNotes(c *gin.Context) error {
	var req noteDecision
	if err := c.ShouldBindJSON(&req); err != nil || req.Approve == nil {
		return badRequest("set approve to true or false")
	}
	u, _ := server.CurrentUser(c)
	if req.Scope == "" {
		req.Scope = store.MemoryScopeSession
	}
	if err := h.Actions.DecideNotes(c.Request.Context(), c.Param("id"), u.ID, c.Param("proposal"), req.Scope, *req.Approve); err != nil {
		return systemTaskError(err)
	}
	c.Status(http.StatusNoContent)
	return nil
}

package handler

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// MemoryHandler serves the memory tree and its file operations.
type MemoryHandler struct {
	store    *store.MemoryStore
	sessions *store.SessionStore
	agents   *store.AgentConfigStore
}

// NewMemoryHandler returns a handler over the store and scope owners.
func NewMemoryHandler(memories *store.MemoryStore, sessions *store.SessionStore, agents *store.AgentConfigStore) *MemoryHandler {
	return &MemoryHandler{store: memories, sessions: sessions, agents: agents}
}

// MemoryScope describes a visible root, including an empty one.
type MemoryScope struct {
	Avatar      string `json:"avatar,omitempty"`
	AgentScope  string `json:"agent_scope,omitempty"`
	AccountID   string `json:"account_id,omitempty"`
	AccountName string `json:"account_name,omitempty"`
	DM          bool   `json:"dm,omitempty"`
	ChannelID   string `json:"channel_id,omitempty"`
	ScopeKind   string `json:"scope_kind"`
	ScopeID     string `json:"scope_id"`
	Name        string `json:"name"`
	CanWrite    bool   `json:"can_write"`
	CanDelete   bool   `json:"can_delete"`
}

// MemoryFile includes an opaque version for conditional edits and deletes.
type MemoryFile struct {
	*store.Memory
	Version string `json:"version"`
}

// SessionMemoryInfo describes one file without loading its body.
type SessionMemoryInfo struct {
	ID        string    `json:"id"`
	Key       string    `json:"key"`
	Bytes     int       `json:"bytes"`
	WrittenBy string    `json:"written_by"`
	UpdatedAt time.Time `json:"updated_at"`
	Version   string    `json:"version"`
}

// MemoryPage lists the files of one scope in path order.
type MemoryPage struct {
	Files []SessionMemoryInfo `json:"files"`
	// Next is the after cursor for the next page, absent on the last page.
	Next      string `json:"next,omitempty"`
	CanWrite  bool   `json:"can_write"`
	CanDelete bool   `json:"can_delete"`
}

type memoryReq struct {
	// ScopeKind is global, user, agent, im_agent, chat or session.
	ScopeKind string `json:"scope_kind"`
	// ScopeID identifies the agent, Slack connection, place or session. Omit it for global or personal memory.
	ScopeID string `json:"scope_id"`
	// Key is a relative path of at most 200 characters.
	Key      string `json:"key"`
	Content  string `json:"content"`
	Metadata string `json:"metadata"`
	// Version pins the current file, required for a rename.
	Version string `json:"version,omitempty"`
	// CreateOnly refuses an existing key on POST.
	CreateOnly bool `json:"create_only,omitempty"`
}

type memoryDeleteReq struct {
	ScopeKind string `json:"scope_kind"`
	ScopeID   string `json:"scope_id"`
	// Key is a directory ending in /. A connection owner may use / to clear a chat or IM agent.
	Key string `json:"key"`
	// Expected must enumerate every file under Key at its confirmed version.
	Expected []memory.Version `json:"expected"`
}

func (h *MemoryHandler) bind(c *gin.Context) (memoryReq, error) {
	var req memoryReq
	if err := c.ShouldBindJSON(&req); err != nil {
		return req, badRequest(err.Error())
	}
	if err := memory.ValidKey(req.Key); err != nil {
		return req, badRequest(err.Error())
	}
	if req.Content == "" {
		return req, badRequest("content is required")
	}
	return req, nil
}

// List responds with the configuration memories the caller may see.
//
//	@Summary		List memories
//	@Description	Returns full bodies for compatibility. Use /memories/scopes and /memories/files for a directory listing. Session memory is read separately.
//	@Tags			memories
//	@Produce		json
//	@Param			scope_kind	query		string	false	"global, user or agent"
//	@Param			scope_id	query		string	false	"An agent id or the caller's user id"
//	@Success		200			{array}		store.Memory
//	@Failure		400			{object}	ErrorResponse
//	@Failure		500			{object}	ErrorResponse
//	@Security		BearerAuth
//	@Router			/memories [get]
func (h *MemoryHandler) List(c *gin.Context) error {
	kind := c.Query("scope_kind")
	switch kind {
	case "", store.MemoryScopeGlobal, store.MemoryScopeAgent, store.MemoryScopeUser:
	default:
		return badRequest("scope_kind must be global, user or agent")
	}
	u, _ := server.CurrentUser(c)
	memories, err := h.store.ListConfig(c.Request.Context(), u.ID, u.Role == store.RoleAdmin, kind, c.Query("scope_id"))
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, nonNilList(memories))
	return nil
}

// Scopes lists the roots of the memory tree.
//
//	@Summary	List memory scopes and permissions
//	@Tags		memories
//	@Produce	json
//	@Success	200	{array}		MemoryScope
//	@Failure	500	{object}	ErrorResponse
//	@Security	BearerAuth
//	@Router		/memories/scopes [get]
func (h *MemoryHandler) Scopes(c *gin.Context) error {
	u, _ := server.CurrentUser(c)
	admin := u.Role == store.RoleAdmin
	agents, orphans, err := h.store.MemoryAgents(c.Request.Context(), u.ID, admin)
	if err != nil {
		return err
	}
	out := []MemoryScope{
		{ScopeKind: store.MemoryScopeGlobal, Name: "Global", CanWrite: admin, CanDelete: admin},
		{ScopeKind: store.MemoryScopeUser, ScopeID: u.ID, Name: "Personal", CanWrite: true, CanDelete: true},
	}
	for _, ac := range agents {
		write := editableRow(c, ac.Scope, ac.OwnerID) == nil
		out = append(out, MemoryScope{ScopeKind: store.MemoryScopeAgent, ScopeID: ac.ID, Name: ac.Name, Avatar: ac.Avatar, AgentScope: ac.Scope, CanWrite: write, CanDelete: write})
	}
	for _, id := range orphans {
		out = append(out, MemoryScope{ScopeKind: store.MemoryScopeAgent, ScopeID: id, Name: "Deleted agent " + id, CanDelete: true})
	}
	connections, err := h.store.IMMemoryConnections(c.Request.Context(), u.ID)
	if err != nil {
		return err
	}
	for _, a := range connections {
		out = append(out, MemoryScope{ScopeKind: store.MemoryScopeIMAgent, ScopeID: a.ID, Name: a.Name, AccountID: a.ID, AccountName: a.Name, CanWrite: true, CanDelete: true})
	}
	chats, err := h.store.ChatMemoryScopes(c.Request.Context(), u.ID)
	if err != nil {
		return err
	}
	for _, p := range chats {
		out = append(out, MemoryScope{ScopeKind: store.MemoryScopeChat, ScopeID: p.ID, Name: p.Name, AccountID: p.AccountID, AccountName: p.AccountName, ChannelID: p.ChannelID, DM: p.DM, CanWrite: true, CanDelete: true})
	}
	c.JSON(http.StatusOK, out)
	return nil
}

// Files lists one scope's files.
//
//	@Summary	List memory file metadata
//	@Tags		memories
//	@Produce	json
//	@Param		scope_kind	query		string	true	"global, user, agent, im_agent, chat or session"
//	@Param		scope_id	query		string	false	"Agent ID, Slack connection ID, Slack place ID, session ID or the caller's user ID"
//	@Param		limit		query		int		false	"Page size, 1 to 200 (default 100)"
//	@Param		after		query		string	false	"Next cursor from the preceding page"
//	@Success	200			{object}	MemoryPage
//	@Failure	400			{object}	ErrorResponse
//	@Failure	404			{object}	ErrorResponse
//	@Failure	500			{object}	ErrorResponse
//	@Security	BearerAuth
//	@Router		/memories/files [get]
func (h *MemoryHandler) Files(c *gin.Context) error {
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "100"))
	if err != nil || limit < 1 || limit > 200 {
		return badRequest("limit must be between 1 and 200")
	}
	sc, write, del, err := h.access(c, c.Query("scope_kind"), c.Query("scope_id"))
	if err != nil {
		return err
	}
	files, err := h.listFiles(c, sc, c.Query("after"), limit+1)
	if err != nil {
		return err
	}
	page := MemoryPage{Files: files, CanWrite: write, CanDelete: del}
	if len(files) > limit {
		page.Next = files[limit-1].Key
		page.Files = files[:limit]
	}
	c.JSON(http.StatusOK, page)
	return nil
}

func (h *MemoryHandler) listFiles(c *gin.Context, sc store.MemoryScope, after string, limit int) ([]SessionMemoryInfo, error) {
	files, err := h.store.ListFiles(c.Request.Context(), sc, after, limit)
	if err != nil {
		return nil, err
	}
	out := make([]SessionMemoryInfo, len(files))
	for i, f := range files {
		out[i] = SessionMemoryInfo(f)
	}
	return out, nil
}

// Create writes a memory under its scope and key.
//
//	@Summary		Create memory
//	@Description	An existing key is replaced unless create_only is true.
//	@Tags			memories
//	@Accept			json
//	@Produce		json
//	@Param			memory	body		memoryReq	true	"Memory"
//	@Success		201		{object}	MemoryFile
//	@Failure		400		{object}	ErrorResponse
//	@Failure		403		{object}	ErrorResponse
//	@Failure		404		{object}	ErrorResponse
//	@Failure		409		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Security		BearerAuth
//	@Router			/memories [post]
func (h *MemoryHandler) Create(c *gin.Context) error {
	req, err := h.bind(c)
	if err != nil {
		return err
	}
	m, err := h.scopeRow(c, req.ScopeKind, req.ScopeID)
	if err != nil {
		return err
	}
	change := memory.Change{Op: "write", Key: req.Key, Text: req.Content}
	switch {
	case req.CreateOnly && req.Version != "":
		return badRequest("create_only and version cannot both be set")
	case req.CreateOnly:
		change.Expected = []memory.Version{}
	case req.Version != "":
		change.Expected = []memory.Version{{Key: req.Key, Version: req.Version}}
	}
	m.Content, m.Metadata = req.Content, req.Metadata
	if err := h.apply(c, m, change); err != nil {
		return err
	}
	created(c, m.ID, MemoryFile{Memory: m, Version: m.Version()})
	return nil
}

// Get responds with one memory.
//
//	@Summary	Get memory
//	@Tags		memories
//	@Produce	json
//	@Param		id	path		string	true	"Memory ID"
//	@Success	200	{object}	MemoryFile
//	@Failure	404	{object}	ErrorResponse
//	@Failure	500	{object}	ErrorResponse
//	@Security	BearerAuth
//	@Router		/memories/{id} [get]
func (h *MemoryHandler) Get(c *gin.Context) error {
	m, err := h.byID(c)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, MemoryFile{Memory: m, Version: m.Version()})
	return nil
}

// Update replaces a file's content and metadata, optionally renaming it.
//
//	@Summary		Update memory
//	@Description	The scope is fixed. Pass the current version to reject stale edits or rename within that scope.
//	@Tags			memories
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string		true	"Memory ID"
//	@Param			memory	body		memoryReq	true	"Memory"
//	@Success		200		{object}	MemoryFile
//	@Failure		400		{object}	ErrorResponse
//	@Failure		403		{object}	ErrorResponse
//	@Failure		404		{object}	ErrorResponse
//	@Failure		409		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Security		BearerAuth
//	@Router			/memories/{id} [put]
func (h *MemoryHandler) Update(c *gin.Context) error {
	m, err := h.byID(c)
	if err != nil {
		return err
	}
	req, err := h.bind(c)
	if err != nil {
		return err
	}
	if req.ScopeKind == store.MemoryScopeUser && req.ScopeID == "" {
		u, _ := server.CurrentUser(c)
		req.ScopeID = u.ID
	}
	if req.ScopeKind != m.ScopeKind || req.ScopeID != m.ScopeID || req.CreateOnly {
		return badRequest("a memory update must keep its scope and cannot be create_only")
	}
	change := memory.Change{Op: "write", Key: m.Key, Text: req.Content}
	if req.Key != m.Key {
		if req.Version == "" {
			return badRequest("renaming requires the current version")
		}
		change.Op, change.To = "move", req.Key
	}
	change.Expected = pinFile(m, req.Version)
	m.Content, m.Metadata = req.Content, req.Metadata
	if err := h.apply(c, m, change); err != nil {
		return err
	}
	c.JSON(http.StatusOK, MemoryFile{Memory: m, Version: m.Version()})
	return nil
}

func pinFile(m *store.Memory, version string) []memory.Version {
	if version == "" {
		version = m.Version()
	}
	return []memory.Version{{Key: m.Key, Version: version}}
}

// Delete removes a memory.
//
//	@Summary		Delete memory
//	@Description	Who may write the scope may delete. Only an admin can remove an orphaned agent memory.
//	@Tags			memories
//	@Param			id		path	string	true	"Memory ID"
//	@Param			version	query	string	false	"Refuse a changed file"
//	@Success		204
//	@Failure		403	{object}	ErrorResponse
//	@Failure		404	{object}	ErrorResponse
//	@Failure		409	{object}	ErrorResponse
//	@Failure		500	{object}	ErrorResponse
//	@Security		BearerAuth
//	@Router			/memories/{id} [delete]
func (h *MemoryHandler) Delete(c *gin.Context) error {
	m, err := h.byID(c)
	if err != nil {
		return err
	}
	change := memory.Change{Op: "delete", Key: m.Key, Expected: pinFile(m, c.Query("version"))}
	if err := h.apply(c, m, change); err != nil {
		return err
	}
	c.Status(http.StatusNoContent)
	return nil
}

// DeleteDirectory removes exactly the confirmed subtree.
//
//	@Summary	Delete a memory directory
//	@Tags		memories
//	@Accept		json
//	@Param		body	body	memoryDeleteReq	true	"Directory and confirmed file versions"
//	@Success	204
//	@Failure	400	{object}	ErrorResponse
//	@Failure	403	{object}	ErrorResponse
//	@Failure	404	{object}	ErrorResponse
//	@Failure	409	{object}	ErrorResponse
//	@Failure	500	{object}	ErrorResponse
//	@Security	BearerAuth
//	@Router		/memories/delete-directory [post]
func (h *MemoryHandler) DeleteDirectory(c *gin.Context) error {
	var req memoryDeleteReq
	if err := c.ShouldBindJSON(&req); err != nil {
		return badRequest(err.Error())
	}
	if !strings.HasSuffix(req.Key, "/") || len(req.Expected) == 0 {
		return badRequest("a directory ending in / and its file versions are required")
	}
	m, err := h.scopeRow(c, req.ScopeKind, req.ScopeID)
	if err != nil {
		return err
	}
	slices.SortFunc(req.Expected, func(a, b memory.Version) int { return strings.Compare(a.Key, b.Key) })
	if err := h.apply(c, m, memory.Change{Op: "delete", Key: req.Key, Expected: req.Expected}); err != nil {
		return err
	}
	c.Status(http.StatusNoContent)
	return nil
}

// ListSession lists a session's own memory, the keys and sizes.
//
//	@Summary	List session memory
//	@Tags		sessions
//	@Produce	json
//	@Param		id	path		string	true	"Session ID"
//	@Success	200	{array}		SessionMemoryInfo
//	@Failure	404	{object}	ErrorResponse
//	@Failure	500	{object}	ErrorResponse
//	@Security	BearerAuth
//	@Router		/sessions/{id}/memory [get]
func (h *MemoryHandler) ListSession(c *gin.Context) error {
	sc, _, _, err := h.access(c, store.MemoryScopeSession, c.Param("id"))
	if err != nil {
		return err
	}
	files, err := h.listFiles(c, sc, "", 0)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, files)
	return nil
}

// ReadSession responds with one session memory in full.
//
//	@Summary	Read session memory
//	@Tags		sessions
//	@Produce	json
//	@Param		id	path		string	true	"Session ID"
//	@Param		key	path		string	true	"Relative memory path"
//	@Success	200	{object}	MemoryFile
//	@Failure	404	{object}	ErrorResponse
//	@Failure	500	{object}	ErrorResponse
//	@Security	BearerAuth
//	@Router		/sessions/{id}/memory/{key} [get]
func (h *MemoryHandler) ReadSession(c *gin.Context) error {
	sc, _, _, err := h.access(c, store.MemoryScopeSession, c.Param("id"))
	if err != nil {
		return err
	}
	m, err := h.store.GetByKey(c.Request.Context(), sc, strings.TrimPrefix(c.Param("key"), "/"))
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, MemoryFile{Memory: m, Version: m.Version()})
	return nil
}

// access resolves the authorized scope and its write and delete permissions.
func (h *MemoryHandler) access(c *gin.Context, kind, id string) (store.MemoryScope, bool, bool, error) {
	u, ok := server.CurrentUser(c)
	admin := u.Role == store.RoleAdmin
	sc := store.MemoryScope{Kind: kind, ID: id}
	if !ok {
		return sc, false, false, errNotFound
	}
	ctx := c.Request.Context()
	if (kind == store.MemoryScopeSession || kind == store.MemoryScopeAgent) && id == "" {
		return sc, false, false, badRequest("scope_id is required")
	}
	switch kind {
	case store.MemoryScopeGlobal:
		if id != "" {
			return sc, false, false, badRequest("a global memory has no scope_id")
		}
		return sc, admin, admin, nil
	case store.MemoryScopeUser:
		if id != "" && id != u.ID {
			return sc, false, false, errNotFound
		}
		sc.ID = u.ID
	case store.MemoryScopeSession:
		sess, err := h.sessions.Get(ctx, id)
		if err != nil {
			return sc, false, false, err
		}
		if sess.OwnerID != u.ID {
			return sc, false, false, errNotFound
		}
		sc.Gen = sess.Gen
		if sess.Detached() || (sess.IsIM() && sess.Hidden) {
			return sc, false, false, nil
		}
	case store.MemoryScopeChat, store.MemoryScopeIMAgent:
		owns := h.store.OwnsChat
		if kind == store.MemoryScopeIMAgent {
			owns = h.store.OwnsIMConnection
		}
		owned, err := owns(ctx, u.ID, id)
		if err != nil {
			return sc, false, false, err
		}
		if !owned {
			return sc, false, false, errNotFound
		}
	case store.MemoryScopeAgent:
		ac, err := h.agents.Runnable(ctx, id)
		if err != nil {
			if admin && errors.Is(err, store.ErrNotFound) && store.IsID(id) {
				files, ferr := h.store.ListFiles(ctx, sc, "", 1)
				if ferr != nil {
					return sc, false, false, ferr
				}
				if len(files) > 0 {
					return sc, false, true, nil
				}
			}
			return sc, false, false, err
		}
		if err := visibleRow(c, ac.Scope, ac.OwnerID); err != nil {
			return sc, false, false, err
		}
		write := editableRow(c, ac.Scope, ac.OwnerID) == nil
		return sc, write, write, nil
	default:
		return sc, false, false, badRequest("scope_kind must be global, user, agent, im_agent, chat or session")
	}
	return sc, true, true, nil
}

func (h *MemoryHandler) scopeRow(c *gin.Context, kind, id string) (*store.Memory, error) {
	sc, _, _, err := h.access(c, kind, id)
	if err != nil {
		return nil, err
	}
	return &store.Memory{ScopeKind: sc.Kind, ScopeID: sc.ID, Gen: sc.Gen}, nil
}

func (h *MemoryHandler) byID(c *gin.Context) (*store.Memory, error) {
	m, err := h.store.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		return nil, err
	}
	sc, _, _, err := h.access(c, m.ScopeKind, m.ScopeID)
	if err != nil {
		return nil, err
	}
	if sc.Gen != m.Gen || sc.ID != m.ScopeID {
		return nil, errNotFound
	}
	return m, nil
}

func (h *MemoryHandler) apply(c *gin.Context, m *store.Memory, change memory.Change) error {
	u, _ := server.CurrentUser(c)
	m.OwnerID, m.WrittenBy = u.ID, store.MemoryWrittenByUser
	err := h.store.ApplyAs(c.Request.Context(), m, u.Role == store.RoleAdmin, change)
	switch {
	case errors.Is(err, memory.ErrInvalid), errors.Is(err, store.ErrMemoryScope), errors.Is(err, store.ErrMemoryLimit), errors.Is(err, store.ErrMemoryTooLarge):
		return badRequest(err.Error())
	case errors.Is(err, memory.ErrConflict):
		return conflict(err.Error())
	case errors.Is(err, memory.ErrNotFound):
		return errNotFound
	case errors.Is(err, store.ErrMemoryForbidden):
		return forbidden(err.Error())
	default:
		return err
	}
}

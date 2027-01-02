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
	Version string `json:"revision"`
}

// SessionMemoryInfo describes one file without loading its body.
type SessionMemoryInfo struct {
	ID        string    `json:"id"`
	Key       string    `json:"key"`
	Bytes     int       `json:"bytes"`
	WrittenBy string    `json:"written_by"`
	UpdatedAt time.Time `json:"updated_at"`
	Version   string    `json:"revision"`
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
}

type memoryReview struct {
	Key      string `json:"key"`
	Revision string `json:"revision"`
}

type memoryDeleteReq struct {
	ScopeKind string `json:"scope_kind"`
	ScopeID   string `json:"scope_id"`
	// Key is a directory ending in /. A connection owner may use / to clear a chat or IM agent.
	Key string `json:"key"`
	// Expected must enumerate every file under Key at its confirmed version.
	Expected []memoryReview `json:"expected"`
}

func (h *MemoryHandler) bind(c *gin.Context) (memoryReq, error) {
	var req memoryReq
	if err := decodeObject(c, &req); err != nil {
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

// Scopes lists the roots of the memory tree.
//
//	@Summary	List memory scopes and permissions
//	@Tags		memories
//	@Produce	json
//	@Success	200	{array}		MemoryScope
//	@Failure	500	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			listMemoryScopes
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
//	@ID			listMemoryFiles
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
		out[i] = SessionMemoryInfo{ID: f.ID, Key: f.Key, Bytes: f.Bytes, WrittenBy: f.WrittenBy, UpdatedAt: f.UpdatedAt, Version: f.Version}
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
//	@ID				createMemory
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
	if err := rejectCreateReview(c); err != nil {
		return err
	}
	change.Expected = []memory.Version{}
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
//	@ID			getMemory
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
//
//	@Param			Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID				replaceMemory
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
	if req.ScopeKind != m.ScopeKind || req.ScopeID != m.ScopeID {
		return badRequest("a memory update must keep its scope")
	}
	change := memory.Change{Op: "write", Key: m.Key, Text: req.Content}
	if req.Key != m.Key {
		change.Op, change.To = "move", req.Key
	}
	if err := requireReview(c, m.ID, m.EditVersion, ""); err != nil {
		return err
	}
	change.Expected = pinFile(m)
	m.Content, m.Metadata = req.Content, req.Metadata
	if err := h.apply(c, m, change); err != nil {
		return err
	}
	c.JSON(http.StatusOK, MemoryFile{Memory: m, Version: m.Version()})
	return nil
}

func pinFile(m *store.Memory) []memory.Version {
	return []memory.Version{{Key: m.Key, Version: m.Version()}}
}

// Delete removes a memory.
//
//	@Summary		Delete memory
//	@Description	Who may write the scope may delete. Only an admin can remove an orphaned agent memory.
//	@Tags			memories
//	@Param			id	path	string	true	"Memory ID"
//	@Success		204
//	@Failure		403	{object}	ErrorResponse
//	@Failure		404	{object}	ErrorResponse
//	@Failure		409	{object}	ErrorResponse
//	@Failure		500	{object}	ErrorResponse
//	@Security		BearerAuth
//
//	@Param			Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID				deleteMemory
//	@Router			/memories/{id} [delete]
func (h *MemoryHandler) Delete(c *gin.Context) error {
	m, err := h.byID(c)
	if err != nil {
		return err
	}
	if err := requireReview(c, m.ID, m.EditVersion, ""); err != nil {
		return err
	}
	change := memory.Change{Op: "delete", Key: m.Key, Expected: pinFile(m)}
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
//	@ID			deleteMemoryDirectory
//	@Router		/memories/delete-directory [post]
func (h *MemoryHandler) DeleteDirectory(c *gin.Context) error {
	var req memoryDeleteReq
	if err := decodeObject(c, &req); err != nil {
		return badRequest(err.Error())
	}
	if !strings.HasSuffix(req.Key, "/") || len(req.Expected) == 0 {
		return badRequest("a directory ending in / and its file versions are required")
	}
	m, err := h.scopeRow(c, req.ScopeKind, req.ScopeID)
	if err != nil {
		return err
	}
	versions := make([]memory.Version, 0, len(req.Expected))
	seen := map[string]bool{}
	for _, item := range req.Expected {
		if _, err := store.ParseRevision([]string{item.Revision}); err != nil || seen[item.Key] || item.Key == "" {
			return badRequest("Expected distinct keys and valid revisions.")
		}
		seen[item.Key] = true
		versions = append(versions, memory.Version{Key: item.Key, Version: item.Revision})
	}
	slices.SortFunc(versions, func(a, b memory.Version) int { return strings.Compare(a.Key, b.Key) })
	if err := h.apply(c, m, memory.Change{Op: "delete", Key: req.Key, Expected: versions}); err != nil {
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
//	@ID			listSessionMemories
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
//	@ID			getSessionMemory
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
	sc, write, del, err := h.access(c, m.ScopeKind, m.ScopeID)
	if err != nil {
		return nil, err
	}
	if c.Request.Method == http.MethodPut && !write || c.Request.Method == http.MethodDelete && !del {
		if del && !write {
			return nil, errNotFound
		}
		return nil, forbidden("memory is read-only")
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
		if c.Request.Method != http.MethodPost || change.Op == "delete" {
			return store.ErrRevisionConflict
		}
		return conflict(err.Error())
	case errors.Is(err, memory.ErrNotFound):
		return errNotFound
	case errors.Is(err, store.ErrMemoryForbidden):
		return forbidden(err.Error())
	default:
		return err
	}
}

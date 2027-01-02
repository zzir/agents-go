package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/sandboxes"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// SandboxHandler serves CRUD endpoints and the health check for sandboxes
// (decisions §5.36).
type SandboxHandler struct {
	store   *store.SandboxStore
	manager *sandboxes.Manager
	// workspaces and terminals are what a content change retires (bump).
	workspaces *store.WorkspaceStore
	terminals  *TerminalHandler
}

// NewSandboxHandler returns a handler over the sandbox store; the manager runs
// the health check, and a content change retires the workspaces' instances and
// terminals.
func NewSandboxHandler(s *store.SandboxStore, workspaces *store.WorkspaceStore, m *sandboxes.Manager, terminals *TerminalHandler) *SandboxHandler {
	if s == nil || workspaces == nil || m == nil || terminals == nil {
		panic("handler: NewSandboxHandler needs the stores, the manager and the terminal handler")
	}
	return &SandboxHandler{store: s, manager: m, workspaces: workspaces, terminals: terminals}
}

// bump moves the runtime generation of every workspace on the sandbox and
// retires what each was serving (decisions §5.33). A failure answers 500: the
// row is already written.
func (h *SandboxHandler) bump(ctx context.Context, sandboxID string) error {
	gens, err := h.workspaces.BumpRuntimeGen(ctx, sandboxID)
	if err != nil {
		return err
	}
	for _, g := range gens {
		h.manager.RetireWorkspace(g.ID, g.RuntimeGen)
		h.terminals.CloseWorkspaceTerminals(g.ID, g.RuntimeGen)
	}
	return nil
}

// List responds with all sandboxes, secrets masked.
//
//	@Summary	List sandboxes
//	@Tags		sandboxes
//	@Produce	json
//	@Success	200	{array}		store.Sandbox
//	@Failure	500	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			listSandboxes
//	@Router		/sandboxes [get]
func (h *SandboxHandler) List(c *gin.Context) error {
	rows, err := h.store.List(c.Request.Context())
	if err != nil {
		return err
	}
	for i := range rows {
		rows[i] = sanitizeSandboxConfig(rows[i])
	}
	c.JSON(http.StatusOK, nonNilList(rows))
	return nil
}

type sandboxReq struct {
	Name   string          `json:"name"`
	Type   string          `json:"type"`
	Config json.RawMessage `json:"config" swaggertype:"object"`
	// Prompt is appended to the instructions of every agent in a session bound
	// to a workspace on this sandbox; an edit reaches the next run, retiring nothing.
	Prompt string `json:"prompt,omitempty"`
}

func (r sandboxReq) toSandbox() *store.Sandbox {
	return &store.Sandbox{Name: r.Name, Type: r.Type, Config: r.Config, Prompt: r.Prompt}
}

// validate enforces the POLICY layer of a sandbox write: a name, and a type
// this build carries. Field-level validation is store.NormalizeSandboxConfig's.
func (h *SandboxHandler) validate(req *sandboxReq) error {
	if req.Name == "" {
		return badRequest("name is required")
	}
	if req.Type == "" {
		return badRequest("type is required")
	}
	if !slices.Contains(store.SandboxTypes, req.Type) {
		return badRequest("type must be one of " + strings.Join(store.SandboxTypes, ", ") + ", got " + req.Type)
	}
	return nil
}

// Create persists a new sandbox from the request body.
//
//	@Summary		Create sandbox
//	@Description	type "docker" config: host ("" = local daemon, tcp://, or ssh://user@host with ssh_* auth), image (required), runtime, user ("" = root), network (docker network name; "" = no network), memory_mb/cpus caps, max_read_file_bytes. type "e2b" config: api_url, domain, api_key, data_plane_auth, headers (sent with every request, for a service that authenticates with its own header), template_id (required — build it on the service first), user ("" = the template's default account, "user"), timeout_seconds, auto_pause, allow_internet, max_read_file_bytes. ssh_password, api_key and the headers values are write-only, ******** mask semantics. Top-level optional "prompt" (both types) is appended to the agent instructions of every session bound to a workspace on this sandbox — no workspace, no sandbox tools, no prompt; editing it reaches the next run without retiring the container. Every returned row carries "supports" — the type's capability flags (rebuild, public_host), derived and read-only.
//	@Tags			sandboxes
//	@Accept			json
//	@Produce		json
//	@Param			sandbox	body		sandboxReq	true	"Sandbox"
//	@Success		201		{object}	store.Sandbox
//	@Failure		400		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				createSandbox
//	@Router			/sandboxes [post]
func (h *SandboxHandler) Create(c *gin.Context) error {
	if err := rejectCreateReview(c); err != nil {
		return err
	}
	var req sandboxReq
	if err := decodeObject(c, &req, "name", "type", "config"); err != nil {
		return badRequest(err.Error())
	}
	if err := h.validate(&req); err != nil {
		return err
	}
	sb := req.toSandbox()
	// No stored config yet: mask sentinels resolve to empty.
	restored, err := restoreSandboxConfig(sb.Config, nil)
	if err != nil {
		return badRequest(err.Error())
	}
	sb.Config = restored
	canonical, err := store.NormalizeSandboxConfig(sb.Type, sb.Config)
	if err != nil {
		return badRequest(err.Error())
	}
	sb.Config = canonical
	if err := h.store.Create(c.Request.Context(), sb); err != nil {
		return err
	}
	view := sanitizeSandboxConfig(*sb)
	created(c, view.ID, view)
	return nil
}

// Get responds with one sandbox, secrets masked.
//
//	@Summary	Get sandbox
//	@Tags		sandboxes
//	@Produce	json
//	@Param		id	path		string	true	"Sandbox id"
//	@Success	200	{object}	store.Sandbox
//	@Failure	404	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			getSandbox
//	@Router		/sandboxes/{id} [get]
func (h *SandboxHandler) Get(c *gin.Context) error {
	sb, err := h.store.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, sanitizeSandboxConfig(*sb))
	return nil
}

// Update overwrites the sandbox; a masked credential keeps the stored value,
// and an identity change is 409 while any workspace lives on it — decisions §5.36.
//
//	@Summary		Update sandbox
//	@Description	Send the original Expected-Revision. Editing the top-level "prompt" is NOT a content change: it retires no container and severs no terminal, reaching bound sessions at their next run (unlike an image change).
//	@Tags			sandboxes
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string		true	"Sandbox id"
//	@Param			sandbox	body		sandboxReq	true	"Sandbox"
//	@Success		200		{object}	store.Sandbox
//	@Failure		400		{object}	ErrorResponse
//	@Failure		404		{object}	ErrorResponse
//	@Failure		409		{object}	ErrorResponse	"identity change refused (workspaces live on it), or the row changed concurrently — re-read and retry"
//	@Failure		500		{object}	ErrorResponse
//	@Security		BearerAuth
//
//	@Param			Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID				replaceSandbox
//	@Router			/sandboxes/{id} [put]
func (h *SandboxHandler) Update(c *gin.Context) error {
	var req sandboxReq
	if err := decodeObject(c, &req, "name", "type", "config"); err != nil {
		return badRequest(err.Error())
	}
	if err := h.validate(&req); err != nil {
		return err
	}
	id := c.Param("id")
	ctx := c.Request.Context()
	// A transient Get failure must abort: an empty prev would wipe the stored
	// credential.
	prev, err := h.store.Get(ctx, id)
	if err != nil {
		return err
	}
	if err := requireReview(c, prev.ID, prev.Revision, ""); err != nil {
		return err
	}
	ctx = c.Request.Context()
	sb := req.toSandbox()
	// A mask must not ride to a new destination (invariant 9); only refuse
	// when a credential is actually stored — a mask over nothing resolves to "".
	if strings.Contains(string(sb.Config), SecretMask) && storedSandboxSecret(prev.Config) &&
		store.SandboxDestinationChanged(prev.Type, prev.Config, sb.Config) {
		return badRequest("the destination changed: the stored credential belongs to the previous one — replace it or clear it")
	}
	restored, err := restoreSandboxConfig(sb.Config, prev.Config)
	if err != nil {
		return badRequest(err.Error())
	}
	sb.Config = restored
	// Normalize after the mask restore: the canonical form carries the real secret.
	canonical, err := store.NormalizeSandboxConfig(sb.Type, sb.Config)
	if err != nil {
		return badRequest(err.Error())
	}
	sb.Config = canonical
	expected := prev.Revision
	contentChanged := prev.Type != sb.Type || !store.SandboxContentEqual(sb.Type, prev.Config, sb.Config)
	if store.SandboxIdentityChanged(prev, sb) {
		workspaces, uerr := h.store.UpdateIdentityIfUnreferenced(ctx, id, sb, expected)
		if uerr != nil {
			return uerr
		}
		if workspaces > 0 {
			return conflict(fmt.Sprintf("%d workspace(s) live on this sandbox; %s, or create a new sandbox for the new location",
				workspaces, store.SandboxFrozenFields(prev.Type)))
		}
	} else if err := h.store.Update(ctx, id, sb, expected); err != nil {
		return err
	}
	// Invalidate from what the CAS guarantees, not a re-read; only a content
	// change retires.
	if contentChanged {
		// WithoutCancel: a disconnect must not skip the generation bump.
		if err := h.bump(context.WithoutCancel(ctx), id); err != nil {
			return err
		}
	}
	sb.CreatedAt = prev.CreatedAt
	sb.Revision = expected + 1
	sb.PublicRevision = store.Revision{ID: id, Counter: sb.Revision}.String()
	c.JSON(http.StatusOK, sanitizeSandboxConfig(*sb))
	return nil
}

// Delete removes the sandbox; one still carrying workspaces is 409, decided
// under the sandbox row's lock.
//
//	@Summary	Delete sandbox
//	@Tags		sandboxes
//	@Param		id	path	string	true	"Sandbox id"
//	@Success	204	"deleted"
//	@Failure	404	{object}	ErrorResponse
//	@Failure	409	{object}	ErrorResponse	"workspaces live on this sandbox"
//	@Failure	500	{object}	ErrorResponse
//	@Security	BearerAuth
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			deleteSandbox
//	@Router		/sandboxes/{id} [delete]
func (h *SandboxHandler) Delete(c *gin.Context) error {
	sb, err := h.store.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		return err
	}
	if err := requireReview(c, sb.ID, sb.Revision, ""); err != nil {
		return err
	}
	workspaces, err := h.store.DeleteIfUnreferenced(c.Request.Context(), c.Param("id"))
	if err != nil {
		return err
	}
	if workspaces > 0 {
		return conflict(fmt.Sprintf("%d workspace(s) live on this sandbox; delete them first", workspaces))
	}
	c.Status(http.StatusNoContent)
	return nil
}

// Test runs a fixed health-check command to verify the sandbox works.
//
//	@Summary		Test sandbox
//	@Description	Runs "echo ok" in a throw-away sandbox — a container for a docker sandbox, a provisioned-and-destroyed instance for a remote service. 200 with ok=false means the service answered and the command did not.
//	@Tags			sandboxes
//	@Produce		json
//	@Param			id	path		string	true	"Sandbox id"
//	@Success		200	{object}	sandboxTestResp
//	@Failure		404	{object}	ErrorResponse
//	@Failure		502	{object}	ErrorResponse	"sandbox unreachable"
//	@Security		BearerAuth
//
//	@Param			Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID				testSandbox
//	@Router			/sandboxes/{id}/test [post]
func (h *SandboxHandler) Test(c *gin.Context) error {
	ctx := c.Request.Context()
	sb, err := h.store.Get(ctx, c.Param("id"))
	if err != nil {
		return err
	}
	if err := requireReview(c, sb.ID, sb.Revision, ""); err != nil {
		return err
	}
	// 200 with ok=false means the service answered and the command did not;
	// an unreachable daemon or bad credential is 502.
	if err := h.manager.Check(ctx, sb); err != nil {
		if errors.Is(err, sandboxes.ErrHealthCommandFailed) {
			c.JSON(http.StatusOK, sandboxTestResp{OK: false, Detail: err.Error()})
			return nil
		}
		return upstream(err.Error())
	}
	c.JSON(http.StatusOK, sandboxTestResp{OK: true})
	return nil
}

// sandboxTestResp is the Test response: whether the health-check command
// succeeded, with failure detail when it didn't.
type sandboxTestResp struct {
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

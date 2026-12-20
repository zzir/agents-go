package handler

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/mcpservers"
	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/mcp"
)

// McpServerHandler serves CRUD and connection endpoints for MCP servers.
type McpServerHandler struct {
	store   *store.McpServerStore
	manager *mcpservers.Manager
	oauth   *mcpservers.OAuthCoordinator
	// baseURL is the configured public origin (--base-url); empty means derive
	// from the direct connection.
	baseURL string
}

// mcpOAuthCallbackPath is the MCP OAuth redirect route, relative to the API
// group. It must stay a path server.TokenAuth exempts (a redirect carries no bearer).
const mcpOAuthCallbackPath = "/mcp-servers/oauth/callback"

// NewMcpServerHandler returns a handler backed by the given store and
// connection manager.
func NewMcpServerHandler(s *store.McpServerStore, m *mcpservers.Manager, oc *mcpservers.OAuthCoordinator, baseURL string) *McpServerHandler {
	return &McpServerHandler{store: s, manager: m, oauth: oc, baseURL: baseURL}
}

// MCP server lifecycle states reported to the UI. Exactly one is derived per
// server (see status); the frontend renders it verbatim.
const (
	mcpStatusDisabled     = "disabled"     // enabled=false; only the toggle applies
	mcpStatusConnected    = "connected"    // live connection established
	mcpStatusAuthorizing  = "authorizing"  // OAuth popup pending user action
	mcpStatusConnecting   = "connecting"   // handshake in flight
	mcpStatusNeedsAuth    = "needs_auth"   // OAuth without a token: user must authorize
	mcpStatusDisconnected = "disconnected" // enabled but no live connection
)

type mcpServerListItem struct {
	store.McpServerConfig
	// Status is the single derived lifecycle state: disabled, connecting,
	// authorizing, needs_auth, disconnected, or connected.
	Status string `json:"status"`
	// HasOAuthToken reports whether a persisted OAuth token exists. It gates
	// the "clear auth" action independently of the lifecycle status.
	HasOAuthToken bool `json:"has_oauth_token,omitempty"`
}

// listItem assembles the API view of a server: sanitized config plus the
// derived lifecycle status.
func (h *McpServerHandler) listItem(cfg *store.McpServerConfig) mcpServerListItem {
	return mcpServerListItem{
		McpServerConfig: sanitizeMcpConfig(*cfg),
		Status:          h.status(cfg),
		HasOAuthToken:   cfg.OAuthToken != "",
	}
}

// status derives the one lifecycle state the UI renders. Order matters:
// disabled wins; authorizing before connecting (an OAuth flow holds the connect slot).
func (h *McpServerHandler) status(cfg *store.McpServerConfig) string {
	switch {
	case !cfg.Enabled:
		return mcpStatusDisabled
	case h.manager.IsConnected(cfg.ID):
		return mcpStatusConnected
	case h.oauth.IsAuthorizing(cfg.ID):
		return mcpStatusAuthorizing
	case h.manager.IsConnecting(cfg.ID):
		return mcpStatusConnecting
	case mcpservers.IsOAuthConfig(cfg) && cfg.OAuthToken == "":
		return mcpStatusNeedsAuth
	default:
		return mcpStatusDisconnected
	}
}

// List responds with all MCP server configurations and their connection state.
//
//	@Summary	List MCP servers
//	@Tags		mcp-servers
//	@Produce	json
//	@Success	200	{array}		mcpServerListItem
//	@Failure	500	{object}	ErrorResponse
//	@Security	BearerAuth
//	@Router		/mcp-servers [get]
func (h *McpServerHandler) List(c *gin.Context) error {
	configs, err := listVisible(c, h.store.CrudStore)
	if err != nil {
		return err
	}
	items := make([]mcpServerListItem, len(configs))
	for i := range configs {
		items[i] = h.listItem(&configs[i])
	}
	c.JSON(http.StatusOK, items)
	return nil
}

// mcpServerReq is the request body for both Create and Update.
type mcpServerReq struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	// Config is the connection settings object (store.HTTPMcpConfig).
	Config json.RawMessage `json:"config"`
	// Scope on create only: "global" (admin) or the "private" default.
	Scope string `json:"scope,omitempty"`
}

func (r *mcpServerReq) toModel() *store.McpServerConfig {
	return &store.McpServerConfig{
		Name:    r.Name,
		Enabled: r.Enabled,
		Config:  r.Config,
		Scope:   r.Scope,
	}
}

func (r *mcpServerReq) validate() error {
	if r.Name == "" {
		return badRequest("name is required")
	}
	// Validate the config at save, not at the first connect.
	var hc store.HTTPMcpConfig
	if len(r.Config) > 0 {
		if err := json.Unmarshal(r.Config, &hc); err != nil {
			return badRequest("config is not valid JSON: " + err.Error())
		}
	}
	if hc.Endpoint == "" {
		return badRequest("config.endpoint is required")
	}
	if u, err := url.Parse(hc.Endpoint); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return badRequest("config.endpoint must be an absolute http(s) URL")
	}
	switch hc.AuthMode {
	case "", "header", "oauth":
	default:
		return badRequest(`config.auth_mode must be "header" or "oauth"`)
	}
	if hc.MaxRetryAttempts < -1 {
		return badRequest("config.max_retry_attempts must be -1 (unlimited), 0 (off), or a retry count")
	}
	if hc.RetryBackoffMs < 0 {
		return badRequest("config.retry_backoff_ms cannot be negative")
	}
	if v := hc.ProtocolVersion; v != "" && !slices.Contains(mcp.ProtocolVersions(), v) {
		return badRequest("config.protocol_version must be one of " + strings.Join(mcp.ProtocolVersions(), ", "))
	}
	return nil
}

// Create persists a new MCP server configuration from the request body.
//
//	@Summary		Create MCP server
//	@Description	config is {endpoint, headers, auth_mode, oauth_*, protocol_version, …} (streamable HTTP); endpoint must be an absolute http(s) URL; protocol_version pins the MCP protocol version (empty = latest). Header values and oauth_client_secret are write-only (******** mask semantics).
//	@Tags			mcp-servers
//	@Accept			json
//	@Produce		json
//	@Param			server	body		mcpServerReq	true	"MCP server configuration"
//	@Success		201		{object}	mcpServerListItem
//	@Failure		400		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Security		BearerAuth
//	@Router			/mcp-servers [post]
func (h *McpServerHandler) Create(c *gin.Context) error {
	var req mcpServerReq
	if err := c.ShouldBindJSON(&req); err != nil {
		return badRequest(err.Error())
	}
	if err := req.validate(); err != nil {
		return err
	}
	cfg := req.toModel()
	if err := stampCreateScope(c, &cfg.Scope, &cfg.OwnerID); err != nil {
		return err
	}
	// No stored config yet: mask sentinels resolve to empty.
	restored, err := restoreMcpConfig(cfg.Config, nil)
	if err != nil {
		return badRequest(err.Error())
	}
	cfg.Config = restored
	if err := h.store.Create(c.Request.Context(), cfg); err != nil {
		return err // duplicate name -> 409
	}
	// A new enabled server connects in the background, as an update does (invariant 6).
	h.manager.Reconcile(cfg, h.oauth)
	created(c, cfg.ID, h.listItem(cfg))
	return nil
}

// Get responds with the MCP server configuration identified by the id path parameter.
//
//	@Summary	Get MCP server
//	@Tags		mcp-servers
//	@Produce	json
//	@Param		id	path		string	true	"MCP server ID"
//	@Success	200	{object}	mcpServerListItem
//	@Failure	404	{object}	ErrorResponse
//	@Failure	500	{object}	ErrorResponse
//	@Security	BearerAuth
//	@Router		/mcp-servers/{id} [get]
func (h *McpServerHandler) Get(c *gin.Context) error {
	cfg, err := gatedRow(c, h.store.CrudStore, mcpScope, visibleRow)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, h.listItem(cfg))
	return nil
}

// mcpScope reads a server's (scope, owner) pair for the scoped-CRUD gates.
func mcpScope(m *store.McpServerConfig) (string, string) { return m.Scope, m.OwnerID }

// Update overwrites the MCP server configuration identified by the id path
// parameter and responds with the updated item.
//
//	@Summary		Update MCP server
//	@Description	Full replace; flipping enabled disconnects/reconnects the server. Masked secrets keep their stored values.
//	@Tags			mcp-servers
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string			true	"MCP server ID"
//	@Param			server	body		mcpServerReq	true	"MCP server configuration"
//	@Success		200		{object}	mcpServerListItem
//	@Failure		400		{object}	ErrorResponse
//	@Failure		404		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Security		BearerAuth
//	@Router			/mcp-servers/{id} [put]
func (h *McpServerHandler) Update(c *gin.Context) error {
	var req mcpServerReq
	if err := c.ShouldBindJSON(&req); err != nil {
		return badRequest(err.Error())
	}
	if err := req.validate(); err != nil {
		return err
	}
	ctx := c.Request.Context()
	id := c.Param("id")
	cur, err := gatedRow(c, h.store.CrudStore, mcpScope, editableRow)
	if err != nil {
		return err
	}
	cfg := req.toModel()
	// Masked header values / oauth_client_secret resolve against the stored
	// row inside the transaction; scope and owner never move on an update.
	err = h.store.Update(ctx, id, cfg, ownershipGuard(cur.Scope, cur.OwnerID, mcpScope,
		func(prev *store.McpServerConfig) error {
			cfg.Scope, cfg.OwnerID = prev.Scope, prev.OwnerID
			if maskAcrossDestination(cfg.Config, prev.Config, "endpoint") {
				return badRequest("endpoint changed: the stored secrets belong to the previous endpoint — replace them or clear them")
			}
			restored, rerr := restoreMcpConfig(cfg.Config, prev.Config)
			if rerr != nil {
				return badRequest(rerr.Error())
			}
			cfg.Config = restored
			// A grant is bound to endpoint + auth mode + client id; when any
			// moved, drop it in the same transaction — invariant 55.
			if oauthIdentityChanged(cfg.Config, prev.Config) {
				cfg.OAuthToken = ""
			}
			return nil
		}))
	if err != nil {
		return err // duplicate name -> 409, not-found -> 404
	}
	updated, err := h.store.Get(ctx, id)
	if err != nil {
		return err
	}
	// Reconcile the live connection with the persisted config; the response
	// usually reads "connecting".
	h.manager.Reconcile(updated, h.oauth)
	c.JSON(http.StatusOK, h.listItem(updated))
	return nil
}

// oauthIdentityChanged reports whether an update moved a field the persisted
// OAuth grant is bound to (endpoint, auth mode, client id); unparseable is false.
func oauthIdentityChanged(next, prev json.RawMessage) bool {
	var n, p store.HTTPMcpConfig
	if json.Unmarshal(next, &n) != nil || json.Unmarshal(prev, &p) != nil {
		return false
	}
	return n.Endpoint != p.Endpoint || n.AuthMode != p.AuthMode || n.OAuthClientID != p.OAuthClientID
}

// Delete disconnects and removes the MCP server identified by the id path parameter.
//
//	@Summary	Delete MCP server
//	@Tags		mcp-servers
//	@Param		id	path	string	true	"MCP server ID"
//	@Success	204	"deleted"
//	@Failure	404	{object}	ErrorResponse
//	@Failure	500	{object}	ErrorResponse
//	@Security	BearerAuth
//	@Router		/mcp-servers/{id} [delete]
func (h *McpServerHandler) Delete(c *gin.Context) error {
	// Row first, then disconnect: a failed delete must not strand a persisted
	// server offline.
	if err := deleteOwned(c, h.store.CrudStore, mcpScope, h.store.DeleteOwnedBy); err != nil {
		return err
	}
	_ = h.manager.Disconnect(c.Param("id"))
	c.Status(http.StatusNoContent)
	return nil
}

// SetScope promotes an MCP server to global or demotes it back to its author's
// private set; agents still referencing a demoted server lose its tools (invariant 13).
//
//	@Summary	Change an MCP server's scope
//	@Tags		mcp-servers
//	@Accept		json
//	@Param		id		path	string		true	"MCP server ID"
//	@Param		scope	body	scopeReq	true	"global or private"
//	@Success	204
//	@Failure	400	{object}	ErrorResponse
//	@Failure	409	{object}	ErrorResponse	"name collision in the target scope"
//	@Security	BearerAuth
//	@Router		/mcp-servers/{id}/scope [post]
func (h *McpServerHandler) SetScope(c *gin.Context) error {
	return setScope(c, h.store.CrudStore, "MCP server", mcpScope, nil, h.store.SetScope)
}

// SetOwner transfers the MCP server to another account (admin).
//
//	@Summary	Reassign an MCP server's owner (admin)
//	@Tags		mcp-servers
//	@Accept		json
//	@Param		id		path	string			true	"MCP server ID"
//	@Param		body	body	SetOwnerRequest	true	"The new owner"
//	@Success	204
//	@Failure	400	{object}	ErrorResponse	"malformed body, or no such user"
//	@Failure	409	{object}	ErrorResponse	"name collision in the target owner's namespace"
//	@Security	BearerAuth
//	@Router		/mcp-servers/{id}/owner [put]
func (h *McpServerHandler) SetOwner(c *gin.Context) error {
	return setOwner(c, h.store.SetOwner)
}

// mcpConnectResp is the Connect response: status "connected", or
// "authorization_required" with the URL to open in a popup.
type mcpConnectResp struct {
	Status       string `json:"status"`
	AuthorizeURL string `json:"authorize_url,omitempty"`
}

// Connect opens a connection to the MCP server identified by the id path parameter.
//
//	@Summary		Connect MCP server
//	@Description	Establishes the connection. OAuth-enabled servers may answer with status "authorization_required" and an authorize_url to open in a browser popup. Disabled servers cannot be connected (409).
//	@Tags			mcp-servers
//	@Produce		json
//	@Param			id	path		string	true	"MCP server ID"
//	@Success		200	{object}	mcpConnectResp
//	@Failure		404	{object}	ErrorResponse
//	@Failure		409	{object}	ErrorResponse	"server is disabled"
//	@Failure		502	{object}	ErrorResponse
//	@Security		BearerAuth
//	@Router			/mcp-servers/{id}/connect [post]
func (h *McpServerHandler) Connect(c *gin.Context) error {
	cfg, err := gatedRow(c, h.store.CrudStore, mcpScope, editableRow)
	if err != nil {
		return err
	}
	// A disabled server never gains a live connection — invariant 5.
	if !cfg.Enabled {
		return conflict("server is disabled; enable it before connecting")
	}

	var hc store.HTTPMcpConfig
	if err := json.Unmarshal(cfg.Config, &hc); err == nil && hc.AuthMode == "oauth" {
		redirectURI := h.externalOrigin(c.Request) + server.APIPrefix + mcpOAuthCallbackPath
		result, err := h.oauth.ConnectWithOAuth(c.Request.Context(), h.manager, cfg, &hc, redirectURI)
		if err != nil {
			return upstream(err.Error())
		}
		if result.Connected {
			c.JSON(http.StatusOK, mcpConnectResp{Status: "connected"})
		} else {
			c.JSON(http.StatusOK, mcpConnectResp{
				Status:       "authorization_required",
				AuthorizeURL: result.AuthorizeURL,
			})
		}
		return nil
	}

	if err := h.manager.Connect(c.Request.Context(), cfg); err != nil {
		return upstream(err.Error())
	}
	c.JSON(http.StatusOK, mcpConnectResp{Status: "connected"})
	return nil
}

// externalOrigin is the browser-facing origin for the OAuth redirect_uri: --base-url,
// else the direct connection — Forwarded headers are never read, so a proxy needs it.
func (h *McpServerHandler) externalOrigin(r *http.Request) string {
	if h.baseURL != "" {
		return h.baseURL
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// ClearOAuth disconnects the MCP server and removes its persisted OAuth token:
// the "sign out" for OAuth-enabled servers.
//
//	@Summary	Clear MCP OAuth token
//	@Tags		mcp-servers
//	@Param		id	path	string	true	"MCP server ID"
//	@Success	204	"token cleared"
//	@Failure	404	{object}	ErrorResponse
//	@Failure	500	{object}	ErrorResponse
//	@Security	BearerAuth
//	@Router		/mcp-servers/{id}/oauth-token [delete]
func (h *McpServerHandler) ClearOAuth(c *gin.Context) error {
	id := c.Param("id")
	if _, err := gatedRow(c, h.store.CrudStore, mcpScope, editableRow); err != nil {
		return err
	}
	if err := h.manager.Disconnect(id); err != nil {
		return err
	}
	if err := h.store.ClearOAuthToken(c.Request.Context(), id); err != nil {
		return err
	}
	c.Status(http.StatusNoContent)
	return nil
}

// OAuthCallback delivers the authorization code to the pending connection and
// renders the popup result page.
//
//	@Summary		MCP OAuth callback
//	@Description	Browser-facing redirect target of the OAuth flow (no auth token required). Renders an HTML result page, not JSON.
//	@Tags			mcp-servers
//	@Produce		html
//	@Param			state	query		string	true	"OAuth state"
//	@Param			code	query		string	true	"Authorization code"
//	@Param			iss		query		string	false	"RFC 9207 issuer identifier"
//	@Param			error	query		string	false	"Provider error, e.g. access_denied"
//	@Success		200		{string}	string	"HTML result page"
//	@Failure		400		{string}	string	"missing state or code parameter"
//	@Router			/mcp-servers/oauth/callback [get]
func (h *McpServerHandler) OAuthCallback(c *gin.Context) error {
	// The request logger redacts the query, so the outcome is logged here.
	log := logging.Ctx(c.Request.Context())
	// A denial redirect carries no code: check error before requiring one.
	if errMsg := c.Query("error"); errMsg != "" {
		log.Warn("mcp oauth callback: authorization server returned an error", "error", errMsg)
		writeOAuthCallbackPage(c, "error", errMsg)
		return nil
	}
	state := c.Query("state")
	code := c.Query("code")
	if state == "" || code == "" {
		log.Warn("mcp oauth callback: missing state or code parameter")
		c.String(http.StatusBadRequest, "missing state or code parameter")
		return nil
	}
	if err := h.oauth.HandleCallback(state, code, c.Query("iss")); err != nil {
		log.Warn("mcp oauth callback: could not deliver authorization code", "error", err)
		writeOAuthCallbackPage(c, "error", err.Error())
		return nil
	}
	log.Info("mcp oauth callback: authorization code delivered to the pending connection")
	writeOAuthCallbackPage(c, "success", "")
	return nil
}

// oauthCallbackScript is the static popup script (read status, notify the
// opener, close). It must stay constant so its CSP hash below stays valid.
const oauthCallbackScript = `var s=document.body.getAttribute("data-status")||"error";
if(window.opener){window.opener.postMessage({type:"mcp-oauth-done",status:s},location.origin);}
setTimeout(function(){window.close();},1500);`

var oauthCallbackScriptHash = func() string {
	sum := sha256.Sum256([]byte(oauthCallbackScript))
	return base64.StdEncoding.EncodeToString(sum[:])
}()

// writeOAuthCallbackPage renders the OAuth popup result page with its own CSP
// allowing the static script above by hash; errMsg is HTML-escaped.
func writeOAuthCallbackPage(c *gin.Context, status, errMsg string) {
	msg := "Authorization successful. You can close this window."
	if status != "success" {
		msg = "Authorization failed: " + errMsg
	}
	page := `<!DOCTYPE html><html><body data-status="` + status + `"><p id="msg">` +
		html.EscapeString(msg) +
		`</p><script>` + oauthCallbackScript + `</script></body></html>`
	c.Header("Content-Security-Policy",
		"default-src 'self'; script-src 'sha256-"+oauthCallbackScriptHash+"'; frame-ancestors 'none'")
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.String(http.StatusOK, page)
}

type mcpToolInfo struct {
	// Name is the tool as an agent sees it: the server's prefix and the tool's
	// own name.
	Name        string `json:"name"`
	Description string `json:"description"`
	// OriginalName is the tool's own name on the server, the form
	// read_only_tools lists.
	OriginalName string `json:"original_name"`
	// ReadOnlyHint is the server's own claim that the tool only observes; a
	// hint, never trusted on its own.
	ReadOnlyHint bool `json:"read_only_hint,omitempty"`
	// BlockedInIM identifies tools excluded by the Slack tool policy even
	// when the team server is explicitly granted to an IM agent.
	BlockedInIM bool `json:"blocked_in_im"`
}

// Tools responds with the tools exposed by the connected MCP server. A
// disconnected server is a 409: the request is fine, the server state isn't.
//
//	@Summary	List MCP server tools
//	@Tags		mcp-servers
//	@Produce	json
//	@Param		id	path		string	true	"MCP server ID"
//	@Success	200	{array}		mcpToolInfo
//	@Failure	409	{object}	ErrorResponse	"server not connected"
//	@Failure	502	{object}	ErrorResponse
//	@Security	BearerAuth
//	@Router		/mcp-servers/{id}/tools [get]
func (h *McpServerHandler) Tools(c *gin.Context) error {
	id := c.Param("id")
	// Distinguish "no such server" (404) from "exists but not connected" (409):
	// querying the manager alone can't tell them apart.
	if _, err := gatedRow(c, h.store.CrudStore, mcpScope, visibleRow); err != nil {
		return err
	}
	srv := h.manager.Get(id)
	if srv == nil {
		return conflict("server not connected")
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), mcpListTimeout)
	defer cancel()
	tools, err := srv.ListTools(ctx, nil, nil)
	if err != nil {
		return upstream(err.Error())
	}
	items := make([]mcpToolInfo, len(tools))
	prefix := mcpservers.ToolPrefix(srv.Name())
	for i, t := range tools {
		items[i] = mcpToolInfo{
			Name: t.Name, Description: t.Description, OriginalName: strings.TrimPrefix(t.Name, prefix),
			ReadOnlyHint: t.ReadOnly, BlockedInIM: mcpservers.BlockedInIM(srv.Name(), t.Name),
		}
	}
	c.JSON(http.StatusOK, items)
	return nil
}

// mcpListTimeout bounds one tools/list made on a request's behalf: this
// listing and the playground's tool surface.
const mcpListTimeout = 2 * time.Second

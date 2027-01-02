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

const (
	mcpOAuthCallbackPath  = "/mcp-servers/oauth/callback"
	mcpClientMetadataPath = "/mcp-servers/oauth/client-metadata.json"
)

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
	mcpStatusNeedsAuth    = "needs_auth"   // OAuth without a grant for this client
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
	// Connection is the current handshake snapshot. Only connected servers have one.
	Connection *mcpConnectionInfo `json:"connection,omitempty"`
}

type mcpConnectionInfo struct {
	ProtocolVersion string `json:"protocol_version"`
	ServerName      string `json:"server_name,omitempty"`
	ServerVersion   string `json:"server_version,omitempty"`
	// Capabilities lists advertised features and notification support.
	Capabilities []string `json:"capabilities"`
}

// Only expose known handshake fields. Do not fetch a fresh discovery result
// or forward server instructions or arbitrary extension settings.
func connectionInfo(live *mcp.Server) *mcpConnectionInfo {
	init := live.Session().InitializeResult()
	info := &mcpConnectionInfo{ProtocolVersion: init.ProtocolVersion, Capabilities: []string{}}
	if impl := init.ServerInfo; impl != nil {
		info.ServerName, info.ServerVersion = impl.Name, impl.Version
	}
	caps := init.Capabilities
	if caps == nil {
		return info
	}
	if caps.Tools != nil {
		info.Capabilities = append(info.Capabilities, "tools")
		if caps.Tools.ListChanged {
			info.Capabilities = append(info.Capabilities, "tools.listChanged")
		}
	}
	if caps.Prompts != nil {
		info.Capabilities = append(info.Capabilities, "prompts")
		if caps.Prompts.ListChanged {
			info.Capabilities = append(info.Capabilities, "prompts.listChanged")
		}
	}
	if caps.Resources != nil {
		info.Capabilities = append(info.Capabilities, "resources")
		if caps.Resources.ListChanged {
			info.Capabilities = append(info.Capabilities, "resources.listChanged")
		}
		if caps.Resources.Subscribe {
			info.Capabilities = append(info.Capabilities, "resources.subscribe")
		}
	}
	if caps.Completions != nil {
		info.Capabilities = append(info.Capabilities, "completions")
	}
	return info
}

// listItem assembles the API view of a server: sanitized config plus the
// derived lifecycle status.
func (h *McpServerHandler) listItem(cfg *store.McpServerConfig) mcpServerListItem {
	live := h.manager.Get(cfg.ID)
	item := mcpServerListItem{
		McpServerConfig: sanitizeMcpConfig(*cfg),
		Status:          h.status(cfg, live != nil),
		HasOAuthToken:   cfg.OAuthToken != "",
	}
	if item.Status == mcpStatusConnected {
		item.Connection = connectionInfo(live)
	}
	return item
}

// status derives the one lifecycle state the UI renders. Order matters:
// disabled wins; authorizing before connecting (an OAuth flow holds the connect slot).
func (h *McpServerHandler) status(cfg *store.McpServerConfig, connected bool) string {
	switch {
	case !cfg.Enabled:
		return mcpStatusDisabled
	case connected:
		return mcpStatusConnected
	case h.oauth.IsAuthorizing(cfg.ID):
		return mcpStatusAuthorizing
	case h.manager.IsConnecting(cfg.ID):
		return mcpStatusConnecting
	case mcpservers.IsOAuthConfig(cfg) && !h.oauth.HasMatchingGrant(cfg.OAuthToken):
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
//	@ID			listMcpServers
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

// McpServerInput holds the editable fields of an MCP server.
type McpServerInput struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	// Config is the connection settings object (store.HTTPMcpConfig).
	// Hosted Slack MCP requires OAuth or static headers with Authorization.
	Config store.McpConfigJSON `json:"config"`
}
type mcpServerReq struct {
	McpServerInput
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
	if err := mcpservers.ValidateSlackConfig(&hc); err != nil {
		return badRequest(err.Error())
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
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(r.Config, &fields); err != nil {
		return badRequest("config must be an object")
	}
	if _, ok := fields["enabled_tools"]; ok && hc.EnabledTools == nil {
		return badRequest("config.enabled_tools must be an array")
	}
	for _, name := range hc.EnabledTools {
		if strings.TrimSpace(name) == "" {
			return badRequest("config.enabled_tools must contain nonempty tool names")
		}
	}
	// Drop obsolete exemptions even on a direct API update. Keep unrelated
	// config keys (including credential masks) intact.
	if trusted := mcpservers.TrustedReadTools(hc); !slices.Equal(trusted, hc.ReadOnlyTools) {
		delete(fields, "read_only_tools")
		if len(trusted) > 0 {
			fields["read_only_tools"], _ = json.Marshal(trusted)
		}
		r.Config, _ = json.Marshal(fields)
	}
	return nil
}

// Create persists a new MCP server configuration from the request body.
//
//	@Summary		Create MCP server
//	@Description	config is {endpoint, headers, auth_mode, oauth_*, protocol_version, enabled_tools, read_only_tools, …} (streamable HTTP); endpoint must be an absolute http(s) URL. Omit enabled_tools for all tools or supply an array of original names ([] for none). Only enabled tools other than known writes can be trusted in read_only_tools. Header values and oauth_client_secret are write-only (******** mask semantics).
//	@Tags			mcp-servers
//	@Accept			json
//	@Produce		json
//	@Param			server	body		mcpServerReq	true	"MCP server configuration"
//	@Success		201		{object}	mcpServerListItem
//	@Failure		400		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				createMcpServer
//	@Router			/mcp-servers [post]
func (h *McpServerHandler) Create(c *gin.Context) error {
	if err := rejectCreateReview(c); err != nil {
		return err
	}
	var req mcpServerReq
	if err := decodeObject(c, &req, "name", "config"); err != nil {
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
//	@ID			getMcpServer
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
//	@Description	Full replace. Send the original Expected-Revision. Changing enabled disconnects or reconnects the server. Masked secrets keep their stored values.
//	@Tags			mcp-servers
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string			true	"MCP server ID"
//	@Param			server	body		McpServerInput	true	"MCP server configuration"
//	@Success		200		{object}	mcpServerListItem
//	@Failure		400		{object}	ErrorResponse
//	@Failure		404		{object}	ErrorResponse
//	@Failure		409		{object}	ErrorResponse	"configuration changed or duplicate name"
//	@Failure		500		{object}	ErrorResponse
//	@Security		BearerAuth
//
//	@Param			Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID				replaceMcpServer
//	@Router			/mcp-servers/{id} [put]
func (h *McpServerHandler) Update(c *gin.Context) error {
	var req mcpServerReq
	if err := decodeObject(c, &req.McpServerInput, "name", "config"); err != nil {
		return badRequest(err.Error())
	}
	if err := req.validate(); err != nil {
		return err
	}
	id := c.Param("id")
	cur, err := gatedRow(c, h.store.CrudStore, mcpScope, editableRow)
	if err != nil {
		return err
	}
	if err := reviewScoped(c, cur, false); err != nil {
		return err
	}
	ctx := c.Request.Context()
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
			// A grant is bound to endpoint + auth mode + client id + scopes; when any
			// moved, drop it in the same transaction — invariant 55.
			if oauthIdentityChanged(cfg.Config, prev.Config) {
				cfg.OAuthToken = ""
			}
			return nil
		}))
	if err != nil {
		return err // duplicate name -> 409, not-found -> 404
	}
	h.manager.Reconcile(cfg, h.oauth)
	c.JSON(http.StatusOK, h.listItem(cfg))
	return nil
}

// oauthIdentityChanged reports whether an update moved a field the persisted
// OAuth grant is bound to (endpoint, auth mode, client id, scope set).
func oauthIdentityChanged(next, prev json.RawMessage) bool {
	var n, p store.HTTPMcpConfig
	if json.Unmarshal(next, &n) != nil || json.Unmarshal(prev, &p) != nil {
		return false
	}
	return n.Endpoint != p.Endpoint || n.AuthMode != p.AuthMode || n.OAuthClientID != p.OAuthClientID ||
		!slices.Equal(mcpservers.OAuthScopes(n), mcpservers.OAuthScopes(p))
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
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			deleteMcpServer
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
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			setMcpServerScope
//	@Router		/mcp-servers/{id}/scope [post]
func (h *McpServerHandler) SetScope(c *gin.Context) error {
	return setScope(c, h.store.CrudStore, "MCP server", mcpScope, nil, func(ctx context.Context, id, scope, owner string) error {
		if err := h.store.SetScope(ctx, id, scope, owner); err != nil {
			return err
		}
		return h.afterMove(ctx, id)
	})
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
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			setMcpServerOwner
//	@Router		/mcp-servers/{id}/owner [put]
func (h *McpServerHandler) SetOwner(c *gin.Context) error {
	return setOwner(c, func(ctx context.Context, id, owner string) error {
		row, err := h.store.Get(ctx, id)
		if err != nil {
			return err
		}
		if err := reviewScoped(c, row, false); err != nil {
			return err
		}
		ctx = c.Request.Context()
		if err := h.store.SetOwner(ctx, id, owner); err != nil {
			return err
		}
		return h.afterMove(ctx, id)
	})
}

// A grant refresh is bound to the saved row's version. Rebuild the token
// source after a transfer, and cancel any previous owner's pending login.
func (h *McpServerHandler) afterMove(ctx context.Context, id string) error {
	row, err := h.store.Get(ctx, id)
	if err != nil {
		return err
	}
	if mcpservers.IsOAuthConfig(row) {
		h.manager.Reconcile(row, h.oauth)
	}
	return nil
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
//
//	@Param			Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID				connectMcpServer
//	@Router			/mcp-servers/{id}/connect [post]
func (h *McpServerHandler) Connect(c *gin.Context) error {
	cfg, err := gatedRow(c, h.store.CrudStore, mcpScope, editableRow)
	if err != nil {
		return err
	}
	if err := reviewScoped(c, cfg, false); err != nil {
		return err
	}
	if err := cfg.CheckScope(); err != nil {
		return err
	}
	// A disabled server never gains a live connection — invariant 5.
	if !cfg.Enabled {
		return conflict("server is disabled; enable it before connecting")
	}

	var hc store.HTTPMcpConfig
	if err := json.Unmarshal(cfg.Config, &hc); err == nil && hc.AuthMode == "oauth" {
		redirectURI := mcpCallbackURL(h.externalOrigin(c.Request))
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

func mcpCallbackURL(origin string) string {
	return strings.TrimSuffix(origin, "/") + server.APIPrefix + mcpOAuthCallbackPath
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
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			clearMcpOAuth
//	@Router		/mcp-servers/{id}/oauth-token [delete]
func (h *McpServerHandler) ClearOAuth(c *gin.Context) error {
	id := c.Param("id")
	cfg, err := gatedRow(c, h.store.CrudStore, mcpScope, editableRow)
	if err != nil {
		return err
	}
	if err := reviewScoped(c, cfg, false); err != nil {
		return err
	}
	if err := h.store.ClearOAuthToken(c.Request.Context(), id); err != nil {
		return err
	}
	_ = h.manager.Disconnect(id)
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
//	@Param			state	query		string	false	"OAuth state"
//	@Param			code	query		string	false	"Authorization code"
//	@Param			iss		query		string	false	"RFC 9207 issuer identifier"
//	@Param			error	query		string	false	"Provider error, e.g. access_denied"
//	@Success		200		{string}	string	"HTML result page"
//	@Failure		400		{string}	string	"missing state or code parameter"
//	@ID				completeMcpOAuth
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
	// Enabled reflects the server's tool selection, independent of IM policy.
	Enabled bool `json:"enabled"`
	// WriteTool marks a known write that cannot be trusted as read-only.
	WriteTool bool `json:"write_tool"`
	// ReadOnlyHint is the server's own claim that the tool only observes; a
	// hint, never trusted on its own.
	ReadOnlyHint bool `json:"read_only_hint,omitempty"`
	// BlockedInIM identifies tools unavailable through IM. All hosted Slack tools are private.
	BlockedInIM bool `json:"blocked_in_im"`
}

// Tools responds with the tools exposed by the connected MCP server. A
// disconnected server is a 409: the request is fine, the server state isn't.
//
//	@Summary	List the complete MCP server catalog, including disabled tools
//	@Tags		mcp-servers
//	@Produce	json
//	@Param		id	path		string	true	"MCP server ID"
//	@Success	200	{array}		mcpToolInfo
//	@Failure	409	{object}	ErrorResponse	"server not connected"
//	@Failure	502	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			listMcpTools
//	@Router		/mcp-servers/{id}/tools [get]
func (h *McpServerHandler) Tools(c *gin.Context) error {
	id := c.Param("id")
	// Distinguish "no such server" (404) from "exists but not connected" (409):
	// querying the manager alone can't tell them apart.
	row, err := gatedRow(c, h.store.CrudStore, mcpScope, visibleRow)
	if err != nil {
		return err
	}
	var hc store.HTTPMcpConfig
	if err := store.DecodeConfig(row.Config, &hc); err != nil {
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
	blocked := row.Scope != store.ScopeGlobal || store.IsSlackEndpoint(hc.Endpoint)
	for i, t := range tools {
		name := strings.TrimPrefix(t.Name, prefix)
		items[i] = mcpToolInfo{
			Name: t.Name, Description: t.Description, OriginalName: name,
			Enabled: mcpservers.ToolEnabled(hc, name), WriteTool: mcpservers.KnownWrite(name),
			ReadOnlyHint: t.ReadOnly, BlockedInIM: blocked || mcpservers.BlockedInIM(srv.Name(), t.Name),
		}
	}
	c.JSON(http.StatusOK, items)
	return nil
}

// mcpListTimeout bounds one tools/list made on a request's behalf: this
// listing and the playground's tool surface.
const mcpListTimeout = 2 * time.Second

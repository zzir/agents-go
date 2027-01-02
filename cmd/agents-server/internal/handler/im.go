package handler

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// IMService synchronizes the connection after commits and reports safe status.
type IMService interface {
	Sync(ctx context.Context, id string) error
	Status(id string) (status, safeError string)
	FileScope(a *store.IMAccount, scope string) *bool
	VerifyFileReceipt(ctx context.Context, a *store.IMAccount, p *store.IMOutbound, ts string) bool
	VerifyRootReceipt(ctx context.Context, a *store.IMAccount, p *store.IMOutbound, ts string) bool
	VerifyIMVision(ctx context.Context, ownerID, agentID string) (*store.AgentConfig, *store.Provider, error)
	Wake(id string)
	MemoryProposalsChanged(ownerID string)
}

// IMHandler manages Slack installations and delivery decisions.
type IMHandler struct {
	st        *store.Stores
	svc       IMService
	encrypted bool
}

// NewIMHandler binds the configuration API to the running connector.
func NewIMHandler(st *store.Stores, svc IMService, encrypted bool) *IMHandler {
	return &IMHandler{st: st, svc: svc, encrypted: encrypted}
}

// IMAccount omits all owner settings for other administrators.
type IMAccount struct {
	ID       string `json:"id"`
	Owned    bool   `json:"owned"`
	Enabled  bool   `json:"enabled"`
	Revision string `json:"revision"`
	Status   string `json:"status" enums:"disabled,connecting,connected,error"`
	*IMSettings
}

// NewIMConnection adopts an exact definition revision into an empty private connection.
type NewIMConnection struct {
	Name               string `json:"name" minLength:"1" maxLength:"35"`
	DefinitionID       string `json:"definition_id"`
	DefinitionRevision string `json:"definition_revision"`
}

// IMDefinitionRevision identifies both sides of a reviewed update.
type IMDefinitionRevision struct {
	DefinitionRevision string `json:"definition_revision"`
}

type imConnectionInput struct {
	Enabled             bool     `json:"enabled"`
	Name                string   `json:"name" minLength:"1" maxLength:"35"`
	WorkspaceID         string   `json:"workspace_id"`
	Access              string   `json:"access" enums:"listed,members"`
	Members             []string `json:"members"`
	Channels            []string `json:"channels"`
	Approvers           []string `json:"approvers"`
	DMApprover          string   `json:"dm_approver"`
	GuardrailContact    string   `json:"guardrail_contact"`
	FollowupTools       bool     `json:"followup_tools"`
	TieredApprovals     bool     `json:"tiered_approvals"`
	UnifiedApprovals    bool     `json:"unified_approvals"`
	AllowScheduledPeers bool     `json:"allow_scheduled_peers"`
	FileReplies         bool     `json:"file_replies"`
	ImageReading        bool     `json:"image_reading"`
	VerifyImageModel    bool     `json:"verify_image_model,omitempty"`
	ImageModel          string   `json:"image_model,omitempty"`
	ImageProvider       string   `json:"image_provider,omitempty"`
	Peers               []string `json:"peers"`
	MCPServers          []string `json:"mcp_servers"`
	TaskAgents          []string `json:"task_agents"`
	TaskWorkflows       []string `json:"task_workflows"`
	TaskCommands        bool     `json:"task_commands"`
	Concurrency         int      `json:"concurrency"`
	Instructions        string   `json:"instructions"`
	BotToken            string   `json:"bot_token"`
	AppToken            string   `json:"app_token"`
}

// IMSettings contains the owner's editable policy and server-reported identity.
type IMSettings struct {
	// DefinitionID identifies the source of the installed copy.
	DefinitionID       string `json:"definition_id"`
	DefinitionName     string `json:"definition_name"`
	DefinitionRevision string `json:"definition_revision"`
	OwnerID            string `json:"owner_id"`
	Name               string `json:"name" minLength:"1" maxLength:"35"`
	Description        string `json:"description" maxLength:"300"`
	AgentConfigID      string `json:"agent_config_id"`
	WorkspaceID        string `json:"workspace_id"`
	// ResponseMode defaults to passive. Active can join new discussions without a mention.
	ResponseMode string `json:"response_mode" enums:"passive,active"`
	// Access defaults to listed. An empty member list then grants nobody access.
	Access  string   `json:"access" enums:"listed,members"`
	Members []string `json:"members"`
	// Channels restricts the internal channels the bot has joined. Empty allows all of them.
	Channels  []string `json:"channels"`
	Approvers []string `json:"approvers"`
	// DMApprover receives private approval requests. Empty disables notifications.
	DMApprover string `json:"dm_approver"`
	// GuardrailContact is a Slack member ID displayed for blocked requests. Empty refers to the administrator.
	GuardrailContact string `json:"guardrail_contact"`
	// FollowupTools enables scheduling and cancellation tools on direct Slack requests.
	FollowupTools bool `json:"followup_tools"`
	// TieredApprovals lets members confirm enabled follow-ups and limits the scope of memory reviews.
	TieredApprovals bool `json:"tiered_approvals"`
	// UnifiedApprovals routes channel and scheduled reviews to the DM approver, including eligible channel memory previews.
	UnifiedApprovals    bool     `json:"unified_approvals"`
	AllowScheduledPeers bool     `json:"allow_scheduled_peers"`
	FileReplies         bool     `json:"file_replies"`
	CanUpload           *bool    `json:"can_upload,omitempty"`
	ImageReading        bool     `json:"image_reading"`
	CanReadFiles        *bool    `json:"can_read_files,omitempty"`
	VerifyImageModel    bool     `json:"verify_image_model,omitempty"`
	VisionVerified      bool     `json:"vision_verified"`
	ImageModel          string   `json:"image_model,omitempty"`
	ImageProvider       string   `json:"image_provider,omitempty"`
	Peers               []string `json:"peers"`
	MCPServers          []string `json:"mcp_servers"`
	// TaskAgents and TaskWorkflows are explicit allowlists, empty by default.
	TaskAgents    []string `json:"task_agents"`
	TaskWorkflows []string `json:"task_workflows"`
	TaskCommands  bool     `json:"task_commands"`
	// Concurrency limits simultaneous runs in different threads. Defaults to 4.
	Concurrency  int    `json:"concurrency"`
	Instructions string `json:"instructions"`
	// BotToken is masked when configured. Send the mask to retain it or an empty string to clear it.
	BotToken string `json:"bot_token"`
	// AppToken is masked when configured. Send the mask to retain it or an empty string to clear it.
	AppToken string `json:"app_token"`
	// Verified is set only after both tokens have proved the same installation.
	Verified  bool   `json:"verified"`
	TeamID    string `json:"team_id"`
	AppID     string `json:"app_id"`
	BotID     string `json:"bot_id"`
	BotUserID string `json:"bot_user_id"`
	Error     string `json:"error"`
	Queued    int    `json:"queued"`
	Awaiting  int    `json:"awaiting"`
	// MemoryPending counts reviewable memory proposals after complete reply delivery.
	MemoryPending   int        `json:"memory_pending"`
	MemoryExpiresAt *time.Time `json:"memory_expires_at,omitempty"`
	Uncertain       int        `json:"uncertain"`
}

// IMOverview counts only the caller's requests and delivery decisions.
type IMOverview struct {
	Accounts    []IMAccount          `json:"accounts"`
	Policy      *store.IMSitePolicy  `json:"policy,omitempty"`
	Suspensions []store.IMSuspension `json:"suspensions,omitempty"`
	Remaining   *int                 `json:"remaining,omitempty"`
	// Encrypted reports whether a storage key protects new credentials.
	Encrypted     bool `json:"encrypted"`
	Disconnected  int  `json:"disconnected"`
	Awaiting      int  `json:"awaiting"`
	MemoryPending int  `json:"memory_pending"`
	Uncertain     int  `json:"uncertain"`
}

// IMHistory is the execution and delivery record for an attached thread.
type IMHistory struct {
	// Summary reports the latest run and unresolved deliveries across the session when run_ids is set.
	Summary      *store.IMHistorySummary `json:"summary,omitempty"`
	Place        *store.IMPlace          `json:"place"`
	Conversation *store.IMConversation   `json:"conversation,omitempty"`
	Runs         []store.IMRun           `json:"runs"`
	Deliveries   []store.IMOutbound      `json:"deliveries"`
	// Replies maps run IDs to committed Slack replies. Check deliveries for each part's status.
	Replies map[string]IMReply `json:"replies,omitempty"`
	// Followups maps the original request run IDs to their one-time schedules.
	Followups map[string]store.IMFollowupReceipt `json:"followups,omitempty"`
}

// IMResolution applies to a single physical message, without rerunning the agent.
type IMResolution struct {
	Action string `json:"action" enums:"retry,posted,abandon"`
	// PostedTS is the verified Slack message timestamp, required for posted.
	PostedTS string `json:"posted_ts,omitempty"`
}

type imManifestRequest struct {
	ImageReading bool   `json:"image_reading"`
	Name         string `json:"name" minLength:"1" maxLength:"35"`
	Description  string `json:"description" minLength:"1" maxLength:"300"`
	FileReplies  bool   `json:"file_replies"`
}

func (h *IMHandler) owned(c *gin.Context) (*store.IMAccount, error) {
	a, err := h.st.IM.GetAccount(c.Request.Context(), c.Param("id"))
	if err != nil {
		return nil, err
	}
	u, ok := server.CurrentUser(c)
	if !ok || a.OwnerID != u.ID {
		return nil, errNotFound
	}
	return a, nil
}

func (h *IMHandler) view(c *gin.Context, a *store.IMAccount) (IMAccount, error) {
	u, _ := server.CurrentUser(c)
	status, reason := h.svc.Status(a.ID)
	out := IMAccount{ID: a.ID, Enabled: a.Enabled, Owned: a.OwnerID == u.ID, Revision: store.Revision{ID: a.ID, Counter: int64(a.Version)}.String(), Status: status}
	if !out.Owned {
		return out, nil
	}
	queued, awaiting, uncertain, err := h.st.IM.Counts(c.Request.Context(), a.ID)
	if err != nil {
		return IMAccount{}, err
	}
	memoryPending, expiresAt, err := h.st.IM.MemoryReviewSummary(c.Request.Context(), u.ID, a.ID)
	if err != nil {
		return IMAccount{}, err
	}
	out.IMSettings = &IMSettings{
		MemoryPending: memoryPending, MemoryExpiresAt: expiresAt,
		GuardrailContact: a.GuardrailContact, TieredApprovals: a.TieredApprovals, FollowupTools: a.FollowupTools,
		DefinitionID: a.DefinitionID, DefinitionName: a.DefinitionName, DefinitionRevision: store.Revision{ID: a.DefinitionID, Counter: int64(a.DefinitionVersion)}.String(),
		ImageReading: a.ImageReading, CanReadFiles: h.svc.FileScope(a, "files:read"),
		FileReplies: a.FileReplies, CanUpload: h.svc.FileScope(a, "files:write"),
		OwnerID: a.OwnerID, Name: a.Name, Description: a.Description, AgentConfigID: a.AgentConfigID, WorkspaceID: a.WorkspaceID,
		ResponseMode: a.ResponseMode, Access: a.Access, Members: nonNilList(a.Members), Channels: nonNilList(a.Channels), Approvers: nonNilList(a.Approvers), DMApprover: a.DMApprover, UnifiedApprovals: a.UnifiedApprovals,
		TaskAgents: nonNilList(a.TaskAgents), TaskWorkflows: nonNilList(a.TaskWorkflows), TaskCommands: a.TaskCommands,
		AllowScheduledPeers: a.AllowScheduledPeers, Peers: nonNilList(a.Peers), MCPServers: nonNilList(a.MCPServers), Concurrency: a.Concurrency, Instructions: a.Instructions,
		BotToken: maskSecret(a.BotToken), AppToken: maskSecret(a.AppToken), Verified: a.Verified, TeamID: a.TeamID, AppID: a.AppID,
		BotID: a.BotID, BotUserID: a.BotUserID, Error: reason, Queued: queued, Awaiting: awaiting, Uncertain: uncertain,
	}
	h.describeVision(c.Request.Context(), a, out.IMSettings)
	return out, nil
}

func (h *IMHandler) describeVision(ctx context.Context, a *store.IMAccount, out *IMSettings) {
	if a.AgentConfigID == "" {
		return
	}
	ac, err := h.st.AgentConfigs.Runnable(ctx, a.AgentConfigID)
	if err != nil || !store.Visible(ac.Scope, ac.OwnerID, a.OwnerID, false) || ac.ProviderID == "" {
		return
	}
	pv, err := h.st.Providers.Get(ctx, ac.ProviderID)
	if err != nil || !store.RefVisible(pv.Scope, pv.OwnerID, ac.Scope, ac.OwnerID) {
		return
	}
	out.ImageModel, out.ImageProvider = ac.Model, pv.Name
	out.VisionVerified = a.MatchesImageModel(ac, pv)
}

// A browser cannot attest to a model or change a verified endpoint by
// echoing its display fields. Only the explicit test sends a synthetic image.
func (h *IMHandler) bindVision(ctx context.Context, a *store.IMAccount, req *imConnectionInput) error {
	if !store.IsID(a.AgentConfigID) {
		return badRequest("choose an agent for image reading")
	}
	if a.ID != "" {
		prev, err := h.st.IM.GetAccount(ctx, a.ID)
		if err != nil {
			return err
		}
		if prev.OwnerID != a.OwnerID {
			return errNotFound
		}
		if prev.Version != a.Version {
			return store.ErrRevisionConflict
		}
		if !req.VerifyImageModel && prev.ImageReading && prev.AgentConfigID == a.AgentConfigID {
			a.ImageProviderID, a.ImageModel, a.ImageProviderUpdatedAt = prev.ImageProviderID, prev.ImageModel, prev.ImageProviderUpdatedAt
			return nil
		}
	}
	if !req.VerifyImageModel {
		return badRequest("verify the primary image model before enabling image reading")
	}
	var target IMSettings
	h.describeVision(ctx, a, &target)
	if target.ImageModel == "" || target.ImageModel != req.ImageModel || target.ImageProvider != req.ImageProvider {
		return conflict("review the current image model and provider before verifying")
	}
	ac, pv, err := h.svc.VerifyIMVision(ctx, a.OwnerID, a.AgentConfigID)
	if err != nil || ac == nil || pv == nil || ac.ID != a.AgentConfigID || pv.ID == "" || ac.ProviderID != pv.ID {
		return badRequest("image verification failed. Check the agent's Vision setting and the primary model's image support, then try again")
	}
	if ac.Model != req.ImageModel || pv.Name != req.ImageProvider {
		return conflict("the primary image model changed during verification")
	}
	a.ImageProviderID, a.ImageModel, a.ImageProviderUpdatedAt = pv.ID, ac.Model, pv.UpdatedAt
	return nil
}

// List returns the caller's accounts and emergency stop controls.
//
//	@Summary	List Slack accounts and connection status
//	@Tags		im
//	@Produce	json
//	@Success	200	{object}	IMOverview
//	@Failure	403	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			listImConnections
//	@Router		/im/accounts [get]
func (h *IMHandler) List(c *gin.Context) error {
	u, ok := server.CurrentUser(c)
	if !ok {
		return errNotFound
	}
	ctx := c.Request.Context()
	var rows []store.IMAccount
	var err error
	if u.Role == store.RoleAdmin {
		rows, err = h.st.IM.IMAccounts(ctx)
	} else {
		rows, err = h.st.IM.OwnedAccounts(ctx, u.ID)
	}
	if err != nil {
		return err
	}
	out := IMOverview{Encrypted: h.encrypted, Accounts: make([]IMAccount, 0, len(rows))}
	p, left, err := h.st.IM.Policy(ctx, u.ID)
	if err != nil {
		return err
	}
	if u.Role == store.RoleAdmin {
		out.Policy = &p
		out.Suspensions, err = h.st.IM.Suspensions(ctx)
		if err != nil {
			return err
		}
	} else {
		out.Remaining = &left
	}
	for i := range rows {
		a, err := h.view(c, &rows[i])
		if err != nil {
			return err
		}
		out.Accounts = append(out.Accounts, a)
		if a.Owned {
			if a.Enabled && a.Status != "connected" {
				out.Disconnected++
			}
			out.Awaiting += a.Awaiting
			out.MemoryPending += a.MemoryPending
			out.Uncertain += a.Uncertain
		}
	}
	c.JSON(http.StatusOK, out)
	return nil
}

// Get returns the owner's account configuration.
//
//	@Summary	Get a Slack account
//	@Tags		im
//	@Produce	json
//	@Param		id	path		string	true	"Account ID"
//	@Success	200	{object}	IMAccount
//	@Failure	404	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			getImConnection
//	@Router		/im/accounts/{id} [get]
func (h *IMHandler) Get(c *gin.Context) error {
	a, err := h.owned(c)
	if err != nil {
		return err
	}
	out, err := h.view(c, a)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, out)
	return nil
}

// Create adopts a definition. Credentials and permissions are configured in a separate step.
//
//	@Summary	Create a disabled private Slack connection
//	@Tags		im
//	@Accept		json
//	@Produce	json
//	@Param		account		body		NewIMConnection	true	"Connection name and reviewed definition"
//	@Success	201			{object}	IMAccount
//	@Failure	400,403,409	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			createImConnection
//	@Router		/im/accounts [post]
func (h *IMHandler) Create(c *gin.Context) error {
	if err := rejectCreateReview(c); err != nil {
		return err
	}
	var req NewIMConnection
	if !decodeIMSettings(c, &req) {
		return badRequest("choose an IM definition and a connection name")
	}
	u, _ := server.CurrentUser(c)
	v, err := definitionCounter(req.DefinitionID, req.DefinitionRevision)
	if err != nil {
		return err
	}
	a, err := h.st.IM.CreateConnection(c.Request.Context(), u.ID, req.Name, req.DefinitionID, v)
	if err != nil {
		return definitionError(err)
	}
	out, err := h.view(c, a)
	if err != nil {
		return err
	}
	created(c, a.ID, out)
	return nil
}

// ApplyDefinition pins a reviewed revision without accepting any policy or token changes.
//
//	@Summary	Apply an IM definition revision to one owned connection
//	@Tags		im
//	@Accept		json
//	@Produce	json
//	@Param		id				path		string					true	"Connection ID"
//	@Param		revision		body		IMDefinitionRevision	true	"Current connection version and reviewed definition revision"
//	@Success	200				{object}	IMAccount
//	@Failure	400,403,404,409	{object}	ErrorResponse
//	@Security	BearerAuth
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			applyImDefinition
//	@Router		/im/accounts/{id}/apply-definition [post]
func (h *IMHandler) ApplyDefinition(c *gin.Context) error {
	var req IMDefinitionRevision
	prev, err := h.owned(c)
	if err != nil {
		return err
	}
	if err := requireReview(c, prev.ID, int64(prev.Version), ""); err != nil {
		return err
	}
	if !decodeIMSettings(c, &req) {
		return badRequest("review a definition revision")
	}
	v, err := definitionCounter(prev.DefinitionID, req.DefinitionRevision)
	if err != nil {
		return err
	}
	ctx, id := c.Request.Context(), prev.ID
	if err := h.st.IM.ApplyDefinition(ctx, prev.OwnerID, id, prev.Version, v); err != nil {
		return definitionError(err)
	}
	if err := h.svc.Sync(context.WithoutCancel(ctx), id); err != nil {
		return syncPending()
	}
	return h.Get(c)
}

// Update replaces the policy and schedules verification for enabled accounts.
//
//	@Summary	Replace a Slack account at the supplied version
//	@Tags		im
//	@Accept		json
//	@Produce	json
//	@Param		id				path		string				true	"Account ID"
//	@Param		account			body		imConnectionInput	true	"Account settings"
//	@Success	200				{object}	IMAccount
//	@Failure	400,403,404,409	{object}	ErrorResponse
//	@Security	BearerAuth
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			replaceImConnection
//	@Router		/im/accounts/{id} [put]
func (h *IMHandler) Update(c *gin.Context) error {
	id := c.Param("id")
	var req imConnectionInput
	if decodeObject(c, &req, "name", "enabled", "bot_token", "app_token") != nil {
		return badRequest("invalid account settings")
	}
	prev, err := h.owned(c)
	if err != nil {
		return err
	}
	if err := requireReview(c, id, int64(prev.Version), ""); err != nil {
		return err
	}
	a := &store.IMAccount{
		DefinitionID: prev.DefinitionID, DefinitionName: prev.DefinitionName, DefinitionVersion: prev.DefinitionVersion,
		ImageReading:     req.ImageReading,
		FileReplies:      req.FileReplies,
		GuardrailContact: req.GuardrailContact, TieredApprovals: req.TieredApprovals, FollowupTools: req.FollowupTools,
		ID: id, OwnerID: prev.OwnerID, Version: prev.Version, Enabled: req.Enabled,
		Name: req.Name, Description: prev.Description, AgentConfigID: prev.AgentConfigID, WorkspaceID: req.WorkspaceID,
		ResponseMode: prev.ResponseMode, Access: req.Access, Members: req.Members, Channels: req.Channels, Approvers: req.Approvers, DMApprover: req.DMApprover, UnifiedApprovals: req.UnifiedApprovals, AllowScheduledPeers: req.AllowScheduledPeers, Peers: req.Peers,
		MCPServers: req.MCPServers, Concurrency: req.Concurrency, Instructions: req.Instructions,
		TaskAgents: req.TaskAgents, TaskWorkflows: req.TaskWorkflows, TaskCommands: req.TaskCommands,
		BotToken: strings.TrimSpace(req.BotToken), AppToken: strings.TrimSpace(req.AppToken),
	}
	ctx := c.Request.Context()
	if a.ImageReading {
		if err := h.bindVision(ctx, a, &req); err != nil {
			return err
		}
	}
	if err := h.st.IM.SaveAccount(ctx, a, SecretMask); err != nil {
		if errors.Is(err, store.ErrIMAccess) {
			return badRequest(err.Error())
		}
		return err
	}
	if err := h.svc.Sync(context.WithoutCancel(ctx), a.ID); err != nil {
		return syncPending()
	}
	out, err := h.view(c, a)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, out)
	return nil
}

// Reject unknown policy fields instead of silently saving a different audience or schedule.
func decodeIMSettings(c *gin.Context, dst any) bool {
	return decodeObject(c, dst) == nil
}

// Disable stops the owner's connection.
//
//	@Summary	Disable a Slack account immediately
//	@Tags		im
//	@Param		id	path	string	true	"Account ID"
//	@Success	204
//	@Failure	403,404	{object}	ErrorResponse
//	@Security	BearerAuth
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			disableImConnection
//	@Router		/im/accounts/{id}/disable [post]
func (h *IMHandler) Disable(c *gin.Context) error {
	a, err := h.owned(c)
	if err != nil {
		return err
	}
	if err := requireReview(c, a.ID, int64(a.Version), ""); err != nil {
		return err
	}
	ctx, id := c.Request.Context(), a.ID
	if err := h.st.IM.Disable(ctx, id); err != nil {
		return err
	}
	if err := h.svc.Sync(context.WithoutCancel(ctx), id); err != nil {
		return syncPending()
	}
	c.Status(http.StatusNoContent)
	return nil
}

func (h *IMHandler) syncDisabled(ctx context.Context, owner string) error {
	rows, err := h.st.IM.OwnedAccounts(ctx, owner)
	if err != nil {
		return err
	}
	for _, a := range rows {
		if !a.Enabled {
			err = errors.Join(err, h.svc.Sync(ctx, a.ID))
		}
	}
	return err
}

// Policy applies site limits for member bots.
//
//	@Summary	Set member Slack workspace and provider policy
//	@Tags		im
//	@Accept		json
//	@Param		policy	body	imPolicyInput	true	"New restrictions"
//	@Success	204
//	@Failure	400,403,409	{object}	ErrorResponse
//	@Security	BearerAuth
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			replaceImPolicy
//	@Router		/im/policy [put]
func (h *IMHandler) Policy(c *gin.Context) error {
	var p imPolicyInput
	if decodeObject(c, &p, "teams", "providers", "limit", "hours") != nil {
		return badRequest("invalid site policy")
	}
	u, _ := server.CurrentUser(c)
	current, _, err := h.st.IM.Policy(c.Request.Context(), u.ID)
	if err != nil {
		return err
	}
	if err := requireReview(c, current.Instance, int64(current.Version)+1, ""); err != nil {
		return err
	}
	current.Teams, current.Providers, current.Limit, current.Hours = p.Teams, p.Providers, p.Limit, p.Hours
	ids, err := h.st.IM.SetPolicy(c.Request.Context(), u.ID, current)
	if err != nil {
		return err
	}
	for _, id := range ids {
		err = errors.Join(err, h.svc.Sync(context.WithoutCancel(c.Request.Context()), id))
	}
	if err != nil {
		return syncPending()
	}
	c.Status(http.StatusNoContent)
	return nil
}

// IMIntervention is an administrator's decision on one connection or suspension.
type IMIntervention struct {
	ID string `json:"id"`

	Action string `json:"action" enums:"suspend,lift,release"`
	Reason string `json:"reason"`
}

// Intervene manages a restriction without accessing conversation data.
//
//	@Summary	Suspend or release an installation or lift a suspension
//	@Tags		im
//	@Accept		json
//	@Param		intervention	body	IMIntervention	true	"Reviewed action and reason"
//	@Success	204
//	@Failure	400,403,404,409	{object}	ErrorResponse
//	@Security	BearerAuth
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			interveneImConnection
//	@Router		/im/intervention [post]
func (h *IMHandler) Intervene(c *gin.Context) error {
	var d IMIntervention
	if !decodeIMSettings(c, &d) || strings.TrimSpace(d.Reason) == "" || len(d.Reason) > 240 {
		return badRequest("include a reason of up to 240 bytes")
	}
	ctx := c.Request.Context()
	u, _ := server.CurrentUser(c)
	if !store.IsID(d.ID) || (d.Action != "suspend" && d.Action != "release" && d.Action != "lift") {
		return badRequest("choose a connection and suspend, release or lift")
	}
	server.SetAuditDetail(c, d.Action+" "+d.ID+" "+strings.TrimSpace(d.Reason))
	v, err := commandVersion(c, d.ID)
	if err != nil {
		return err
	}
	if err := h.st.IM.Intervene(ctx, u.ID, d.ID, v, d.Action); err != nil {
		return err
	}
	if d.Action != "lift" {
		if err := h.svc.Sync(context.WithoutCancel(ctx), d.ID); err != nil {
			return syncPending()
		}
	}
	c.Status(http.StatusNoContent)
	return nil
}

// Delete detaches history and removes the disabled account and location memory.
//
//	@Summary	Delete an idle, disabled Slack account
//	@Tags		im
//	@Param		id	path	string	true	"Account ID"
//	@Success	204
//	@Failure	400,403,404,409	{object}	ErrorResponse
//	@Security	BearerAuth
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			deleteImConnection
//	@Router		/im/accounts/{id} [delete]
func (h *IMHandler) Delete(c *gin.Context) error {
	a, err := h.owned(c)
	if err != nil {
		return err
	}
	if err := requireReview(c, a.ID, int64(a.Version), ""); err != nil {
		return err
	}
	v := a.Version
	u, _ := server.CurrentUser(c)
	if err := h.st.IM.DeleteAccount(c.Request.Context(), c.Param("id"), u.ID, v); err != nil {
		return err
	}
	c.Status(http.StatusNoContent)
	return nil
}

// Preview builds a manifest without saving credentials or configuration.
//
//	@Summary	Generate a Slack manifest from a draft
//	@Tags		im
//	@Accept		json
//	@Produce	json
//	@Param		draft	body		imManifestRequest	true	"Name and description"
//	@Success	200		{object}	object
//	@Failure	400,403	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			previewImManifest
//	@Router		/im/manifest [post]
func (h *IMHandler) Preview(c *gin.Context) error {
	var req imManifestRequest
	if !decodeIMSettings(c, &req) {
		return badRequest("invalid manifest settings")
	}
	return renderManifest(c, req.Name, req.Description, slack.ManifestOptions{Replies: req.FileReplies, Images: req.ImageReading})
}

// Manifest builds a manifest from the owner's saved configuration.
//
//	@Summary	Get the Slack app manifest for this account
//	@Tags		im
//	@Produce	json
//	@Param		id			path		string	true	"Account ID"
//	@Success	200			{object}	object
//	@Failure	400,403,404	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			getImManifest
//	@Router		/im/accounts/{id}/manifest [get]
func (h *IMHandler) Manifest(c *gin.Context) error {
	a, err := h.owned(c)
	if err != nil {
		return err
	}
	return renderManifest(c, a.Name, a.Description, slack.ManifestOptions{Replies: a.FileReplies, Images: a.ImageReading})
}

func renderManifest(c *gin.Context, name, description string, options slack.ManifestOptions) error {
	data, err := slack.AppManifest(name, description, options)
	if err != nil {
		return badRequest(err.Error())
	}
	// Data commits the uncompressed Content-Length before gzip chooses its threshold.
	c.JSON(http.StatusOK, data)
	return nil
}

// Deliveries lists recent attempts with unresolved messages first.
//
//	@Summary	List an account's delivery records
//	@Tags		im
//	@Produce	json
//	@Param		id		path		string	true	"Account ID"
//	@Success	200		{array}		store.IMOutbound
//	@Failure	403,404	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			listImDeliveries
//	@Router		/im/accounts/{id}/deliveries [get]
func (h *IMHandler) Deliveries(c *gin.Context) error {
	a, err := h.owned(c)
	if err != nil {
		return err
	}
	rows, err := h.st.IM.Deliveries(c.Request.Context(), a.ID, "")
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, nonNilList(rows))
	return nil
}

var slackMessageTS = regexp.MustCompile(`^[0-9]{1,12}\.[0-9]{1,6}$`)

// Resolve records the owner's decision about an ambiguous or failed delivery.
//
//	@Summary	Confirm, retry or abandon one delivery
//	@Tags		im
//	@Accept		json
//	@Param		id			path	string			true	"Account ID"
//	@Param		message_id	path	string			true	"Delivery ID"
//	@Param		decision	body	IMResolution	true	"Delivery decision"
//	@Success	204
//	@Failure	400,403,404,409	{object}	ErrorResponse
//	@Security	BearerAuth
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			resolveImDelivery
//	@Router		/im/accounts/{id}/deliveries/{message_id} [post]
func (h *IMHandler) Resolve(c *gin.Context) error {
	a, err := h.owned(c)
	if err != nil {
		return err
	}
	msg := c.Param("message_id")
	if !store.IsID(msg) {
		return errNotFound
	}
	var req IMResolution
	if err := decodeObject(c, &req, "action"); err != nil {
		return badRequest("a delivery decision and version are required")
	}
	v, err := commandVersion(c, msg)
	if err != nil {
		return err
	}
	switch req.Action {
	case "posted":
		if !slackMessageTS.MatchString(req.PostedTS) {
			return badRequest("posted_ts must be a Slack message timestamp")
		}
		p, err := h.st.IM.GetPost(c.Request.Context(), msg)
		if err != nil {
			return err
		}
		if p.AccountID != a.ID {
			return errNotFound
		}
		if p.Version != v {
			return store.ErrRevisionConflict
		}
		if p.Status != "unknown" {
			return store.ErrIMConflict
		}
		if (p.Root || p.Kind == "approval_dm") && !h.svc.VerifyRootReceipt(c.Request.Context(), a, p, req.PostedTS) {
			return conflict("the post could not be verified in the original Slack conversation")
		}
		if p.File != nil && p.File.Stage != "fallback" && !h.svc.VerifyFileReceipt(c.Request.Context(), a, p, req.PostedTS) {
			return conflict("the file share could not be verified in the original Slack thread")
		}
	case "retry", "abandon":
		if req.PostedTS != "" {
			return badRequest("posted_ts is only valid for posted")
		}
	default:
		return badRequest("unknown delivery decision")
	}
	if err := h.st.IM.ResolvePost(c.Request.Context(), a, msg, v, req.Action, req.PostedTS); err != nil {
		return err
	}
	server.SetAuditDetail(c, "delivery="+msg+" action="+req.Action)
	h.svc.Wake(a.ID)
	c.Status(http.StatusNoContent)
	return nil
}

// Emoji serves the local dictionary independently of message history, so
// streaming replies can use it before any delivery has been recorded.
//
//	@Summary	Get common emoji for Slack conversations
//	@Tags		im
//	@Produce	json
//	@Success	200	{object}	map[string]string
//	@Failure	403	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			listImEmoji
//	@Router		/im/emoji [get]
func (h *IMHandler) Emoji(c *gin.Context) error {
	c.Header("Cache-Control", "private, max-age=86400")
	c.JSON(http.StatusOK, slack.Emoji())
	return nil
}

// History returns the run provenance and deliveries for an owned Slack session.
//
//	@Summary	Get the Slack thread, replies, follow-ups and delivery history for a session
//	@Tags		im
//	@Produce	json
//	@Param		id		path		string	true	"Session ID"
//	@Param		run_ids	query		string	false	"Up to 100 comma-separated run IDs. Empty selects only thread metadata and summary. Omit for full history."
//	@Success	200		{object}	IMHistory
//	@Failure	400		{object}	ErrorResponse
//	@Failure	404		{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			getImHistory
//	@Router		/im/sessions/{id} [get]
func (h *IMHandler) History(c *gin.Context) error {
	sess, err := gatedSession(c, h.st.Sessions)
	if err != nil {
		return err
	}
	if !ownsSession(c, sess) || !sess.IsIM() || sess.Detached() || sess.IMAccountID == "" || sess.IMPlaceID == "" {
		return errNotFound
	}
	ctx := c.Request.Context()
	a, err := h.st.IM.GetAccount(ctx, sess.IMAccountID)
	if err != nil {
		return err
	}
	if a.OwnerID != sess.OwnerID {
		return errNotFound
	}
	place, err := h.st.IM.GetPlace(ctx, sess.IMPlaceID)
	if err != nil {
		return err
	}
	if place.AccountID != a.ID {
		return errNotFound
	}
	var conv *store.IMConversation
	if sess.IMKind == "thread" {
		conv, err = h.st.IM.Conversation(ctx, sess.ID)
		if err != nil {
			return err
		}
		if conv.PlaceID != place.ID || conv.SessionGen != sess.Gen {
			return errNotFound
		}
	}
	var runIDs []string
	var summary *store.IMHistorySummary
	if raw, scoped := c.GetQuery("run_ids"); scoped {
		runIDs = []string{}
		if raw != "" {
			runIDs = strings.SplitN(raw, ",", 101)
		}
		if len(runIDs) > 100 {
			return badRequest("request at most 100 run IDs")
		}
		for _, id := range runIDs {
			if !store.IsID(id) {
				return badRequest("invalid run ID")
			}
		}
		summary, err = h.st.IM.HistorySummary(ctx, sess)
		if err != nil {
			return err
		}
	}
	runs, err := h.st.IM.History(ctx, sess.ID, runIDs...)
	if err != nil {
		return err
	}
	posts, err := h.st.IM.Deliveries(ctx, a.ID, sess.ID, runIDs...)
	if err != nil {
		return err
	}
	followups, err := h.st.IM.FollowupReceipts(ctx, sess, runs)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, IMHistory{
		Summary: summary,
		Place:   place, Conversation: conv, Runs: nonNilList(runs), Deliveries: nonNilList(posts),
		Replies: imReplyHistory(sess, runs, posts), Followups: followups,
	})
	return nil
}

type imPolicyInput struct {
	Teams     []string `json:"teams"`
	Providers []string `json:"providers"`
	Limit     int      `json:"limit"`
	Hours     int      `json:"hours"`
}

func definitionCounter(id, raw string) (int, error) {
	r, err := store.ParseRevision([]string{raw})
	if err != nil || r.ID != id {
		return 0, badRequest("review the selected definition revision")
	}
	return imVersion(r.Counter)
}

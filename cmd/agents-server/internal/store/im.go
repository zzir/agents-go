package store

import (
	"context"
	"time"

	"github.com/uptrace/bun"
)

// IMAccount binds a Slack installation to its creator and its run policy.
type IMAccount struct {
	bun.BaseModel `bun:"table:im_accounts,alias:im_accounts"`

	ID                  string     `bun:"id,pk,type:uuid" json:"id"`
	OwnerID             string     `bun:"owner_id,type:uuid,nullzero" json:"owner_id"`
	Name                string     `bun:"name" json:"name"`
	Description         string     `bun:"description" json:"description"`
	Enabled             bool       `bun:"enabled" json:"enabled"`
	Verified            bool       `bun:"verified" json:"verified"`
	Version             int        `bun:"version" json:"version"`
	AgentConfigID       string     `bun:"agent_config_id,type:uuid,nullzero" json:"agent_config_id"`
	WorkspaceID         string     `bun:"workspace_id,type:uuid,nullzero" json:"workspace_id"`
	DefinitionID        string     `bun:"definition_id,scanonly" json:"definition_id"`
	DefinitionName      string     `bun:"definition_name,scanonly" json:"definition_name"`
	DefinitionVersion   int        `bun:"definition_version,scanonly" json:"definition_version"`
	ResponseMode        string     `bun:"response_mode,scanonly" json:"response_mode"`
	Access              string     `bun:"access" json:"access"`
	Members             StringList `bun:"members,type:text" json:"members"`
	Channels            StringList `bun:"channels,type:text" json:"channels"`
	Approvers           StringList `bun:"approvers,type:text" json:"approvers"`
	DMApprover          string     `bun:"dm_approver,scanonly" json:"dm_approver"`
	GuardrailContact    string     `bun:"guardrail_contact,scanonly" json:"guardrail_contact"`
	FollowupTools       bool       `bun:"followup_tools,scanonly" json:"followup_tools"`
	TieredApprovals     bool       `bun:"tiered_approvals,scanonly" json:"tiered_approvals"`
	UnifiedApprovals    bool       `bun:"unified_approvals,scanonly" json:"unified_approvals"`
	AllowScheduledPeers bool       `json:"allow_scheduled_peers"`
	FileReplies         bool       `bun:"file_replies,scanonly" json:"file_replies"`
	Peers               StringList `bun:"peers,type:text" json:"peers"`
	MCPServers          StringList `bun:"mcp_servers,type:text" json:"mcp_servers"`
	TaskAgents          StringList `bun:"task_agents,type:text" json:"task_agents"`
	TaskWorkflows       StringList `bun:"task_workflows,type:text" json:"task_workflows"`
	TaskCommands        bool       `bun:"task_commands" json:"task_commands"`
	Concurrency         int        `bun:"concurrency" json:"concurrency"`
	Instructions        string     `bun:"instructions" json:"instructions"`
	BotToken            string     `bun:"bot_token" json:"-"`
	AppToken            string     `bun:"app_token" json:"-"`
	TeamID              string     `bun:"team_id" json:"team_id"`
	AppID               string     `bun:"app_id" json:"app_id"`
	BotID               string     `bun:"bot_id" json:"bot_id"`
	BotUserID           string     `bun:"bot_user_id" json:"bot_user_id"`
	CreatedAt           time.Time  `bun:"created_at" json:"created_at"`
	UpdatedAt           time.Time  `bun:"updated_at" json:"updated_at"`

	// Only the model that passed this installation's image check can receive a Slack image.
	ImageReading           bool      `bun:"image_reading,scanonly" json:"image_reading"`
	ImageModel             string    `bun:"image_model,scanonly" json:"image_model,omitempty"`
	ImageProviderID        string    `bun:"image_provider_id,scanonly" json:"image_provider_id,omitempty"`
	ImageProviderUpdatedAt time.Time `bun:"image_provider_updated_at,scanonly" json:"-"`
}

// IMPlace keeps chat memory addressable after the last thread is deleted.
type IMPlace struct {
	bun.BaseModel `bun:"table:im_places,alias:im_places"`

	ID        string `bun:"id,pk,type:uuid" json:"id"`
	AccountID string `bun:"account_id,type:uuid,nullzero" json:"account_id"`
	ChannelID string `bun:"channel_id" json:"channel_id"`
	Name      string `bun:"name" json:"name"`
	UserID    string `bun:"user_id" json:"user_id"`
	DM        bool   `bun:"dm" json:"dm"`
}

// IMConversation maps a thread root to exactly one session generation.
type IMConversation struct {
	bun.BaseModel `bun:"table:im_conversations,alias:im_conversations"`

	ID         string `bun:"id,pk,type:uuid" json:"id"`
	PlaceID    string `bun:"place_id,type:uuid,nullzero" json:"place_id"`
	SessionID  string `bun:"session_id,type:uuid,nullzero" json:"session_id"`
	SessionGen string `bun:"session_gen" json:"session_gen"`
	ThreadTS   string `bun:"thread_ts" json:"thread_ts"`
	SeenTS     string `bun:"seen_ts" json:"seen_ts"`
	Gap        bool   `bun:"gap" json:"gap"`
}

// IMInbound is the durable receipt written before a Socket Mode acknowledgement.
type IMInbound struct {
	bun.BaseModel `bun:"table:im_inbound,alias:im_inbound"`

	ID          string `bun:"id,pk,type:uuid" json:"id"`
	AccountID   string `bun:"account_id,type:uuid,nullzero" json:"account_id"`
	Version     int    `bun:"version" json:"version"`
	BotID       string `bun:"bot_id"`
	BotUser     string
	BotAppID    string `bun:"bot_app_id"`
	SenderID    string `bun:"sender_id"`
	Generation  string
	ParentID    string `bun:"parent_id"`
	RelayLimit  int    `bun:"-"`
	EventType   string
	ActionID    string
	ActionValue string
	MessageTS   string
	EventID     string     `bun:"event_id" json:"event_id"`
	ChannelID   string     `bun:"channel_id" json:"channel_id"`
	ThreadTS    string     `bun:"thread_ts" json:"thread_ts"`
	TS          string     `bun:"ts" json:"ts"`
	UserID      string     `bun:"user_id" json:"user_id"`
	DM          bool       `bun:"dm" json:"dm"`
	Text        string     `bun:"text" json:"text"`
	Files       StringList `bun:"files,type:text" json:"files"`
	Status      string     `bun:"status" json:"status"`
	Reason      string     `bun:"reason" json:"reason"`
	SessionID   string     `bun:"session_id,type:uuid,nullzero" json:"session_id"`
	RunID       string     `bun:"run_id,type:uuid,nullzero" json:"run_id"`
	CreatedAt   time.Time  `bun:"created_at" json:"created_at"`
	UpdatedAt   time.Time  `bun:"updated_at" json:"updated_at"`

	// Private attachment references in Slack message order.
	ImageFileIDs imImageIDs `bun:"image_file_id,scanonly" json:"-"`
}

// IMRun keeps the original author, input and reply destination across pauses.
type IMRun struct {
	bun.BaseModel `bun:"table:im_runs,alias:im_runs"`

	ID            string       `bun:"id,pk,type:uuid" json:"id"`
	SessionID     string       `bun:"session_id,type:uuid,nullzero" json:"session_id"`
	SessionGen    string       `bun:"session_gen" json:"session_gen"`
	AccountID     string       `bun:"account_id,type:uuid,nullzero" json:"account_id"`
	PlaceID       string       `bun:"place_id,type:uuid,nullzero" json:"place_id"`
	AgentConfigID string       `bun:"agent_config_id,type:uuid,nullzero" json:"agent_config_id"`
	InboundID     string       `bun:"inbound_id,type:uuid,nullzero" json:"inbound_id"`
	ScheduleRunID string       `bun:"schedule_run_id,type:uuid,nullzero" json:"schedule_run_id,omitempty"`
	AllowRelay    bool         `json:"allow_relay,omitempty"`
	Withheld      bool         `json:"-"`
	Proactive     bool         `json:"proactive,omitempty"`
	Generation    string       `json:"generation,omitempty"`
	ParentID      string       `bun:"parent_id" json:"parent_id,omitempty"`
	SenderID      string       `bun:"sender_id" json:"sender_id,omitempty"`
	Source        string       `bun:"source" json:"source"`
	Initiator     string       `bun:"initiator" json:"initiator"`
	Destination   string       `bun:"destination" json:"destination"`
	ChannelID     string       `bun:"channel_id" json:"channel_id"`
	ThreadTS      string       `bun:"thread_ts" json:"thread_ts"`
	Status        string       `bun:"status" json:"status"`
	InputID       string       `bun:"input_id" json:"input_id"`
	Input         string       `bun:"input" json:"input"`
	Original      string       `bun:"original" json:"original"`
	Injections    IMInjections `bun:"injections,type:text" json:"injections,omitempty"`
	Version       int          `bun:"version" json:"version"`
	Pause         int          `bun:"pause" json:"pause"`
	CoveredTS     string       `json:"-"`
	Gap           bool         `json:"-"`
	Result        string       `bun:"result" json:"-"`
	ImageStatus   string       `bun:"image_status,scanonly" json:"image_status,omitempty"`
	RequestZone   string       `bun:"request_zone,scanonly" json:"-"`
	CreatedAt     time.Time    `bun:"created_at" json:"created_at"`
	UpdatedAt     time.Time    `bun:"updated_at" json:"updated_at"`
}

// DirectRequest identifies a member's mention or DM, excluding unsolicited work.
func (r *IMRun) DirectRequest() bool {
	return r != nil && r.Source == "slack" && r.Destination == "thread" && !r.Proactive && r.Initiator != "" &&
		r.InboundID != "" && r.ScheduleRunID == "" && r.ThreadTS != "" && r.ParentID == ""
}

// IMOutbound tracks one physical post, including the ambiguous interval before a receipt.
type IMOutbound struct {
	bun.BaseModel `bun:"table:im_outbound,alias:im_outbound"`

	// Approval is written alongside this post, never exposed in delivery history.
	ScheduleRunID string      `bun:"schedule_run_id,type:uuid,nullzero" json:"schedule_run_id,omitempty"`
	Root          bool        `json:"root,omitempty"`
	Approval      *IMApproval `bun:"-" json:"-"`
	FollowupID    string      `bun:"-" json:"-"`
	ID            string      `bun:"id,pk,type:uuid" json:"id"`
	AccountID     string      `bun:"account_id,type:uuid,nullzero" json:"account_id"`
	RunID         string      `bun:"run_id,type:uuid,nullzero" json:"run_id"`
	InboundID     string      `bun:"inbound_id,type:uuid,nullzero" json:"inbound_id"`
	SessionID     string      `bun:"session_id,type:uuid,nullzero" json:"session_id"`
	Version       int         `bun:"version" json:"-"`
	Revision      string      `bun:"-" json:"revision"`
	ChannelID     string      `bun:"channel_id" json:"channel_id"`
	ThreadTS      string      `bun:"thread_ts" json:"thread_ts"`
	PostedTS      string      `bun:"posted_ts" json:"posted_ts"`
	Kind          string      `bun:"kind" json:"kind"`
	Status        string      `bun:"status" json:"status"`
	Error         string      `bun:"error" json:"error"`
	Part          int         `bun:"part" json:"part"`
	Parts         int         `bun:"parts" json:"parts"`
	Pause         int         `bun:"pause" json:"pause"`
	Attempts      int         `bun:"attempts" json:"attempts"`
	Text          string      `bun:"text" json:"-"`
	UserID        string      `bun:"user_id" json:"-"`
	Targets       StringList  `bun:"targets,type:text" json:"-"`
	Generation    string      `json:"generation,omitempty"`
	StopToken     string      `bun:"stop_token" json:"-"`
	RetryAt       time.Time   `bun:"retry_at" json:"retry_at"`
	CreatedAt     time.Time   `bun:"created_at" json:"created_at"`
	UpdatedAt     time.Time   `bun:"updated_at" json:"updated_at"`

	// Only the first fragment carries the file transfer or fallback record.
	File *IMFileDelivery `bun:"rel:has-one,join:id=outbound_id" json:"file,omitempty"`

	// Archived deliveries may be reconciled but never resent.
	Archived bool `bun:"archived,scanonly" json:"archived,omitempty"`

	// ApprovalStatus is the shared decision state, independent of delivery status.
	ApprovalStatus string `bun:"approval_status,scanonly" json:"approval_status,omitempty"`

	// Cached place name for account deliveries. Fall back to channel_id when absent.
	TargetName string `bun:"target_name,scanonly" json:"target_name,omitempty"`
	DM         bool   `bun:"dm,scanonly" json:"dm,omitempty"`
}

// AfterScanRow exposes a receipt bound to this particular delivery.
func (p *IMOutbound) AfterScanRow(context.Context) error {
	p.Revision = Revision{p.ID, int64(p.Version)}.String()
	return nil
}

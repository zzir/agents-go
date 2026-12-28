package slack

// Button action IDs for the server's single-run controls.
const (
	StopAction           = "stop"
	CancelFollowupAction = "cancel_followup"
	ApproveAction        = "approve"
	RejectAction         = "reject"
	ApproveAgentAction   = "approve_agent"
	ApproveChatAction    = "approve_chat"
)

// ReviewAction includes the destination buttons used only in reviewer DMs.
func ReviewAction(id string) bool {
	return id == ApproveAction || id == RejectAction || id == ApproveAgentAction || id == ApproveChatAction
}

// Event is the accepted, credential-free subset of a Socket Mode delivery.
type Event struct {
	Type, EventID, EventTS           string
	ChannelID, ThreadTS, TS, UserID  string
	BotID, BotUser, BotAppID         string
	Text                             string
	Files                            []string
	ImageFileIDs                     []string `json:"-"`
	DM, Ordinary                     bool
	ActionID, ActionValue, MessageTS string
}

// HistoryQuery uses exclusive time bounds. Exclude contains known message
// timestamps. ExcludeFiles applies only to shares by this installation.
type HistoryQuery struct {
	ChannelID, ThreadTS, After, Before string
	Exclude                            map[string]bool
	ExcludeFiles                       map[string]bool
	// ContextFor restricts authors to human candidates and this installation.
	// The caller still verifies current membership and delivery receipts.
	ContextFor *Identity
}

// History contains the newest messages in chronological order.
type History struct {
	Messages  []Message
	Truncated bool
}

// Message contains the author, content and optional delivery reference of a thread item.
type Message struct {
	TS, UserID, BotID, AppID, Text, Ref string
	Files                               []string
}

// Post describes a thread reply or a direct approval notice.
// Control tokens and peer mentions are mutually exclusive.
type Post struct {
	ChannelID, ThreadTS, Markdown, Ref string
	StopToken, ApprovalToken           string
	FollowupID                         string
	ConfirmPost                        bool
	ChannelMemory                      bool
	// Mentions contains approved Slack bot user IDs on the last reply only.
	Mentions []string
	// Review metadata is restricted to PostApprovalDM. Keep preview text out of notifications.
	Requester, WorkbenchURL, ReviewChannel, ReviewPreview string
	ScheduledReview                                       bool
	MemoryChoice                                          bool
	AgentMemory                                           bool
}

// Root is the first fragment of a scheduled message. It must carry a delivery reference.
type Root struct {
	ChannelID, Markdown, Ref string
	Mentions                 []string
}

// Status describes this agent's state. Slack applies the title and initiator on creation.
type Status struct {
	ChannelID, ThreadTS, State, Title, InitiatorUserID string
}

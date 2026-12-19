package slack

// StopAction identifies the fallback button for a specific run.
const StopAction = "stop"

// Event is the accepted, credential-free subset of a Socket Mode delivery.
type Event struct {
	Type, EventID, EventTS                          string
	ChannelID, ThreadTS, TS, UserID, BotID, BotUser string
	Text                                            string
	Files                                           []string
	DM                                              bool
	ActionID, ActionValue, MessageTS                string
}

// HistoryQuery uses exclusive time bounds. Exclude contains known message timestamps.
type HistoryQuery struct {
	ChannelID, ThreadTS, After, Before string
	Exclude                            map[string]bool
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

// Post targets a thread. StopToken adds a stop button instead of rendered Markdown.
type Post struct {
	ChannelID, ThreadTS, Markdown, Ref, StopToken string
}

// Status describes this agent's state. Slack applies the title and initiator on creation.
type Status struct {
	ChannelID, ThreadTS, State, Title, InitiatorUserID string
}

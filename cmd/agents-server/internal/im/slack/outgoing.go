package slack

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

const refType = "workbench_delivery"

type metadata struct {
	NextCursor string `json:"next_cursor"`
	Warnings   []string
}

// Post requires a thread root even for errors and control messages.
func (c *Client) Post(ctx context.Context, p Post) (string, error) {
	if p.ChannelID == "" || !timestamp.MatchString(p.ThreadTS) || strings.TrimSpace(p.Markdown) == "" {
		return "", &Error{Code: "invalid_arguments"}
	}
	text := inert(p.Markdown)
	if utf8.RuneCountInString(text) > maxChars {
		return "", &Error{Code: "msg_too_long"}
	}
	args := map[string]any{"channel": p.ChannelID, "thread_ts": p.ThreadTS, "unfurl_links": false, "unfurl_media": false}
	if p.Ref != "" {
		args["metadata"] = map[string]any{"event_type": refType, "event_payload": map[string]string{"ref": p.Ref}}
	}
	if p.StopToken == "" {
		args["markdown_text"] = text
	} else {
		args["text"] = text
		args["mrkdwn"] = false
		args["blocks"] = []any{
			map[string]any{"type": "section", "text": map[string]string{"type": "plain_text", "text": text}},
			map[string]any{"type": "actions", "elements": []any{map[string]any{
				"type": "button", "action_id": StopAction, "value": p.StopToken,
				"text": map[string]string{"type": "plain_text", "text": "Stop"},
			}}},
		}
	}
	var result struct {
		Channel, TS string
		Message     wireMessage
	}
	err := c.api(ctx, "chat.postMessage", args, &result)
	// Retry without optional metadata only when Slack explicitly rejected it.
	if e, ok := errors.AsType[*Error](err); ok && p.Ref != "" && ctx.Err() == nil {
		switch e.Code {
		case "metadata_must_be_sent_from_app", "invalid_metadata_schema", "invalid_metadata_format", "metadata_too_large":
			delete(args, "metadata")
			err = c.api(ctx, "chat.postMessage", args, &result)
		}
	}
	if err != nil {
		return "", err
	}
	if result.Channel != p.ChannelID || !timestamp.MatchString(result.TS) ||
		(result.Message.ThreadTS != "" && result.Message.ThreadTS != p.ThreadTS) ||
		(result.Message.TS != "" && result.Message.TS != result.TS) {
		return "", transient("receipt_mismatch", true)
	}
	return result.TS, nil
}

// Ephemeral targets only the requesting member inside the original thread.
func (c *Client) Ephemeral(ctx context.Context, channelID, threadTS, userID, text string) error {
	if channelID == "" || !timestamp.MatchString(threadTS) || userID == "" || text == "" {
		return &Error{Code: "invalid_arguments"}
	}
	return c.api(ctx, "chat.postEphemeral", map[string]any{"channel": channelID, "thread_ts": threadTS, "user": userID, "text": inert(text), "mrkdwn": false}, nil)
}

// Update replaces the contents of a posted control message and removes buttons.
func (c *Client) Update(ctx context.Context, channelID, messageTS, text string) error {
	if channelID == "" || !timestamp.MatchString(messageTS) || text == "" {
		return &Error{Code: "invalid_arguments"}
	}
	return c.api(ctx, "chat.update", map[string]any{"channel": channelID, "ts": messageTS, "text": inert(text), "blocks": []any{}, "mrkdwn": false}, nil)
}

// SetStatus reports whether the installation supports native stop events.
func (c *Client) SetStatus(ctx context.Context, s Status) (bool, error) {
	if s.ChannelID == "" || !timestamp.MatchString(s.ThreadTS) || (s.State != "processing" && s.State != "active" && s.State != "suspended") {
		return false, &Error{Code: "invalid_arguments"}
	}
	args := map[string]string{"channel_id": s.ChannelID, "thread_ts": s.ThreadTS, "status": s.State}
	if s.Title != "" {
		title := []rune(inert(s.Title))
		args["title"] = string(title[:min(len(title), 200)])
	}
	if s.InitiatorUserID != "" {
		args["initiator_user_id"] = s.InitiatorUserID
	}
	var result struct {
		AgentStatus string `json:"agent_status"`
		Warning     string
		Meta        metadata `json:"response_metadata"`
	}
	if err := c.api(ctx, "agents.sessions.setStatus", args, &result); err != nil {
		return false, err
	}
	if result.AgentStatus != "" && result.AgentStatus != s.State {
		return false, transient("status_mismatch", false)
	}
	const missing = "missing_agent_session_stopped_event_subscription"
	return !strings.Contains(result.Warning, missing) && !slices.Contains(result.Meta.Warnings, missing), nil
}

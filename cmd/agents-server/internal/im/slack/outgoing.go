package slack

import (
	"context"
	"errors"
	"net/url"
	"regexp"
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
	if !timestamp.MatchString(p.ThreadTS) || p.Requester != "" || p.WorkbenchURL != "" || p.ReviewChannel != "" || p.ReviewPreview != "" || p.ScheduledReview || p.MemoryChoice || p.AgentMemory || p.ChannelMemory || p.ConfirmPost && p.ApprovalToken == "" {
		return "", &Error{Code: "invalid_arguments"}
	}
	return c.post(ctx, p)
}

// PostRoot creates a scheduled thread. An absent thread on Post never selects this path.
func (c *Client) PostRoot(ctx context.Context, root Root) (string, error) {
	if strings.TrimSpace(root.Ref) == "" || !destinationID.MatchString(root.ChannelID) {
		return "", &Error{Code: "invalid_arguments"}
	}
	return c.post(ctx, Post{ChannelID: root.ChannelID, Markdown: root.Markdown, Ref: root.Ref, Mentions: root.Mentions})
}

var destinationID = regexp.MustCompile(`^[CDG][A-Za-z0-9_-]+$`)

func isDMID(id string) bool {
	return strings.HasPrefix(id, "D") && destinationID.MatchString(id)
}

// PostApprovalDM opens a separate notice in a verified reviewer's DM.
// A missing approval token leaves the decision in the workbench.
func (c *Client) PostApprovalDM(ctx context.Context, p Post) (string, error) {
	if !isDMID(p.ChannelID) || p.ThreadTS != "" || strings.TrimSpace(p.Ref) == "" || (!p.ScheduledReview && !mentionID.MatchString(p.Requester)) ||
		(p.ScheduledReview && p.Requester != "") ||
		p.ConfirmPost || ((p.MemoryChoice || p.AgentMemory || p.ChannelMemory) && p.ReviewPreview == "") ||
		(p.ReviewChannel != "" && (!destinationID.MatchString(p.ReviewChannel) || isDMID(p.ReviewChannel))) ||
		(p.ReviewPreview != "" && (p.ReviewChannel == "" || p.ApprovalToken == "" || p.ScheduledReview || utf8.RuneCountInString(p.ReviewPreview) > 2600)) ||
		p.StopToken != "" || p.FollowupID != "" || len(p.Mentions) != 0 {
		return "", &Error{Code: "invalid_arguments"}
	}
	if raw := p.WorkbenchURL; raw != "" {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil ||
			u.RawQuery != "" || strings.ContainsAny(raw, " <>|&@") {
			return "", &Error{Code: "invalid_arguments"}
		}
	}
	return c.post(ctx, p)
}

func (c *Client) post(ctx context.Context, p Post) (string, error) {
	if p.ChannelID == "" || strings.TrimSpace(p.Markdown) == "" {
		return "", &Error{Code: "invalid_arguments"}
	}
	text := inert(p.Markdown)
	if utf8.RuneCountInString(text) > maxChars {
		return "", &Error{Code: "msg_too_long"}
	}
	args := map[string]any{"channel": p.ChannelID, "unfurl_links": false, "unfurl_media": false}
	if p.ThreadTS != "" {
		args["thread_ts"] = p.ThreadTS
	}
	if p.Ref != "" {
		args["metadata"] = map[string]any{"event_type": refType, "event_payload": map[string]string{"ref": p.Ref}}
	}
	if err := p.format(args, text); err != nil {
		return "", err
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
	thread := p.ThreadTS
	if thread == "" {
		thread = result.TS
	}
	if result.Channel != p.ChannelID || !timestamp.MatchString(result.TS) ||
		(result.Message.ThreadTS != "" && result.Message.ThreadTS != thread) ||
		(result.Message.TS != "" && result.Message.TS != result.TS) {
		return "", transient("receipt_mismatch", true)
	}
	return result.TS, nil
}

func (p Post) format(args map[string]any, text string) error {
	control := p.StopToken != "" || p.ApprovalToken != ""
	switch {
	case p.FollowupID != "":
		if control || len(p.Mentions) > 0 || p.ThreadTS == "" || len(p.FollowupID) > 2000 {
			return &Error{Code: "invalid_arguments"}
		}
		args["blocks"] = []any{
			map[string]string{"type": "markdown", "text": text},
			map[string]any{"type": "actions", "elements": []any{button("Cancel follow-up", CancelFollowupAction, p.FollowupID)}},
		}
		args["text"], args["mrkdwn"] = text, false
	case (control && len(p.Mentions) > 0) || (p.StopToken != "" && p.ApprovalToken != ""):
		return &Error{Code: "invalid_arguments"}
	case control || p.Requester != "" || p.ScheduledReview:
		if utf8.RuneCountInString(text) > 3000 || len(p.StopToken) > 2000 || len(p.ApprovalToken) > 2000 {
			return &Error{Code: "invalid_blocks"}
		}
		var blocks []any
		fallback := text
		if p.Requester != "" || p.ScheduledReview {
			// Only fixed labels and verified IDs enter Slack markup.
			header := "Scheduled request"
			if !p.ScheduledReview {
				header = "Requested by <@" + p.Requester + ">"
				fallback = "Requested by " + p.Requester + "\n" + text
			}
			if p.ReviewChannel != "" {
				header += " · <#" + p.ReviewChannel + ">"
			}
			if p.WorkbenchURL != "" {
				header += " · <" + p.WorkbenchURL + "|Open in workbench>"
				fallback += "\n" + p.WorkbenchURL
			}
			if utf8.RuneCountInString(header) > 3000 {
				return &Error{Code: "invalid_blocks"}
			}
			blocks = append(blocks, map[string]any{"type": "section", "text": map[string]any{"type": "mrkdwn", "text": header, "verbatim": true}})
		}
		blocks = append(blocks, map[string]any{"type": "section", "text": map[string]string{"type": "plain_text", "text": text}})
		if p.ReviewPreview != "" {
			blocks = append(blocks, map[string]any{"type": "section", "text": map[string]any{"type": "plain_text", "emoji": false, "text": p.ReviewPreview}})
		}
		if control {
			var buttons []any
			if p.ApprovalToken != "" {
				switch {
				case p.ConfirmPost:
					buttons = []any{button("Confirm post", ApproveAction, p.ApprovalToken)}
				case p.ChannelMemory:
					buttons = []any{button("Channel only", ApproveChatAction, p.ApprovalToken)}
				case p.MemoryChoice:
					buttons = []any{button("Channel only", ApproveChatAction, p.ApprovalToken), button("Save to Agent", ApproveAgentAction, p.ApprovalToken)}
				case p.AgentMemory:
					buttons = []any{button("Save to Agent", ApproveAgentAction, p.ApprovalToken)}
				default:
					buttons = []any{button("Approve", ApproveAction, p.ApprovalToken)}
				}
				decline := "Reject"
				if p.ConfirmPost {
					decline = "Decline"
				}
				buttons = append(buttons, button(decline, RejectAction, p.ApprovalToken))
			} else {
				buttons = []any{button("Stop", StopAction, p.StopToken)}
			}
			blocks = append(blocks, map[string]any{"type": "actions", "elements": buttons})
		}
		args["text"] = fallback
		args["mrkdwn"] = false
		args["blocks"] = blocks
	case len(p.Mentions) > 0:
		mentions, err := peerTags(p.Mentions)
		if err != nil {
			return err
		}
		// Keep the actual mention in a dedicated mrkdwn section. The model's text stays inert.
		args["blocks"] = []any{
			map[string]string{"type": "markdown", "text": text},
			map[string]any{"type": "section", "text": map[string]any{"type": "mrkdwn", "text": mentions, "verbatim": true}},
		}
		fallback := []rune(text)
		args["text"] = mentions + "\n" + string(fallback[:min(len(fallback), 3999-len(mentions))])
	default:
		args["markdown_text"] = text
	}
	return nil
}

func button(label, action, token string) map[string]any {
	return map[string]any{"type": "button", "action_id": action, "value": token,
		"text": map[string]string{"type": "plain_text", "text": label}}
}

// UpdateFollowup preserves the checked reply when retiring its one-time control.
func (c *Client) UpdateFollowup(ctx context.Context, channel, ts, text, note string) error {
	if channel == "" || !timestamp.MatchString(ts) || text == "" {
		return &Error{Code: "invalid_arguments"}
	}
	text = inert(text)
	blocks := []any{map[string]string{"type": "markdown", "text": text}}
	if note != "" {
		blocks = append(blocks, map[string]any{"type": "section", "text": map[string]string{"type": "plain_text", "text": inert(note)}})
		text += "\n" + inert(note)
	}
	return c.api(ctx, "chat.update", map[string]any{"channel": channel, "ts": ts, "text": text, "blocks": blocks, "mrkdwn": false}, nil)
}

// Only verified user IDs reach Slack markup. Never interpolate a display name.
var mentionID = regexp.MustCompile(`^[UW][A-Za-z0-9_-]+$`)

func peerTags(ids []string) (string, error) {
	seen := make(map[string]bool)
	var tags strings.Builder
	for _, id := range ids {
		if !mentionID.MatchString(id) {
			return "", &Error{Code: "invalid_user"}
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		if tags.Len() > 0 {
			tags.WriteByte(' ')
		}
		tags.WriteString("<@" + id + ">")
		if tags.Len() > 3000 {
			return "", &Error{Code: "invalid_blocks"}
		}
	}
	return tags.String(), nil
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
	return c.UpdateApproval(ctx, channelID, messageTS, text, "")
}

// UpdateApproval preserves approval controls while a review is pending.
func (c *Client) UpdateApproval(ctx context.Context, channelID, messageTS, text, token string) error {
	if channelID == "" || !timestamp.MatchString(messageTS) || text == "" {
		return &Error{Code: "invalid_arguments"}
	}
	args := map[string]any{"channel": channelID, "ts": messageTS, "text": inert(text), "blocks": []any{}, "mrkdwn": false}
	if token != "" {
		if err := (Post{ApprovalToken: token}).format(args, inert(text)); err != nil {
			return err
		}
	}
	return c.api(ctx, "chat.update", args, nil)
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

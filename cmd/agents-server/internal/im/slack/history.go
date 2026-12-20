package slack

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
)

// CheckThread verifies the parent itself, even when there are no new replies.
// A reply or a tombstone must never become a new scheduled destination.
func (c *Client) CheckThread(ctx context.Context, channel, root string) error {
	if !destinationID.MatchString(channel) || !timestamp.MatchString(root) {
		return &Error{Code: "invalid_arguments"}
	}
	var page struct{ Messages []wireMessage }
	if err := c.api(ctx, "conversations.replies", url.Values{
		"channel": {channel}, "ts": {root}, "limit": {"1"},
	}, &page); err != nil {
		return err
	}
	if len(page.Messages) > 0 {
		m := page.Messages[0]
		if m.TS == root && (m.ThreadTS == "" || m.ThreadTS == root) && (m.Channel == "" || m.Channel == channel) {
			switch m.Subtype {
			case "", "file_share", "bot_message":
				return nil
			}
		}
	}
	return &Error{Code: "thread_not_found"}
}

// History pages forward over the open interval, retaining the newest unseen messages.
func (c *Client) History(ctx context.Context, q HistoryQuery) (History, error) {
	if q.ChannelID == "" || !timestamp.MatchString(q.ThreadTS) ||
		q.After != "" && !timestamp.MatchString(q.After) || q.Before != "" && !timestamp.MatchString(q.Before) {
		return History{}, &Error{Code: "invalid_arguments"}
	}
	if q.Before != "" && (compareTS(q.Before, q.ThreadTS) <= 0 || q.After != "" && compareTS(q.Before, q.After) <= 0) {
		return History{}, nil
	}
	return c.history(ctx, q)
}

// RootHistory looks for scheduled first-post receipts. It returns delivery
// references and sender IDs only, never unrelated channel content.
func (c *Client) RootHistory(ctx context.Context, channelID, after string) (History, error) {
	if !destinationID.MatchString(channelID) || after != "" && !timestamp.MatchString(after) {
		return History{}, &Error{Code: "invalid_arguments"}
	}
	return c.history(ctx, HistoryQuery{ChannelID: channelID, After: after})
}

func (c *Client) history(ctx context.Context, q HistoryQuery) (History, error) {
	var result History
	seen := make(map[string]bool)
	err := c.historyPages(ctx, q, func(messages []wireMessage, more bool) bool {
		for _, m := range messages {
			thread := q.ThreadTS
			if thread == "" {
				thread = m.TS
			}
			if !timestamp.MatchString(m.TS) || seen[m.TS] || q.Exclude[m.TS] ||
				(m.ThreadTS != "" && m.ThreadTS != thread) || (m.Channel != "" && m.Channel != q.ChannelID) ||
				compareTS(m.TS, thread) < 0 || (q.After != "" && compareTS(m.TS, q.After) <= 0) ||
				(q.Before != "" && compareTS(m.TS, q.Before) >= 0) {
				continue
			}
			switch m.Subtype {
			case "", "file_share", "thread_broadcast", "bot_message":
			default:
				continue
			}
			if len(m.Files) == 1 && q.ExcludeFiles[m.Files[0].ID] &&
				m.matchesFileShare(c.identity.Load(), q.ChannelID, q.ThreadTS, m.Files[0].ID) {
				continue
			}
			seen[m.TS] = true
			msg := Message{TS: m.TS, UserID: m.User, BotID: m.BotID, AppID: m.AppID}
			// An unrelated app may attach metadata of any shape to a message.
			if m.Metadata.Type == refType {
				var payload struct{ Ref string }
				if user, app, ok := m.sender(); ok && json.Unmarshal(m.Metadata.Payload, &payload) == nil {
					msg.UserID, msg.AppID, msg.Ref = user, app, payload.Ref
				}
			}
			if q.ThreadTS != "" {
				msg.Text, msg.Files = m.Text, m.files()
			} else if msg.Ref == "" || m.Subtype == "thread_broadcast" {
				continue
			}
			result.Messages = append(result.Messages, msg)
		}
		result.trim()
		// conversations.history pages newest first, unlike replies.
		if more && q.ThreadTS == "" && len(result.Messages) == 50 {
			result.Truncated = true
			return true
		}
		return false
	})
	if err != nil {
		return History{}, err
	}
	return result, nil
}

// historyPages shares bounded pagination with file receipt checks. A receipt
// may be beyond the small context window exposed to the model.
func (c *Client) historyPages(ctx context.Context, q HistoryQuery, done func([]wireMessage, bool) bool) error {
	params := url.Values{
		"channel": {q.ChannelID}, "limit": {"200"},
		"inclusive": {"false"}, "include_all_metadata": {"true"},
	}
	method := "conversations.history"
	if q.ThreadTS != "" {
		method = "conversations.replies"
		params.Set("ts", q.ThreadTS)
	}
	if q.After != "" {
		params.Set("oldest", q.After)
	}
	if q.Before != "" {
		params.Set("latest", q.Before)
	}
	for range 20 {
		var page struct {
			Messages []wireMessage
			HasMore  bool     `json:"has_more"`
			Meta     metadata `json:"response_metadata"`
		}
		if err := c.api(ctx, method, params, &page); err != nil {
			return err
		}
		more := page.Meta.NextCursor != "" || page.HasMore
		if done(page.Messages, more) || !more {
			return nil
		}
		if page.Meta.NextCursor == "" || params.Get("cursor") == page.Meta.NextCursor {
			return transient("history_incomplete", false)
		}
		params.Set("cursor", page.Meta.NextCursor)
	}
	return &Error{Code: "history_page_limit"}
}

func (h *History) trim() {
	slices.SortFunc(h.Messages, func(a, b Message) int { return compareTS(a.TS, b.TS) })
	remaining := 64 << 10
	for i := len(h.Messages) - 1; i >= 0; i-- {
		m := h.Messages[i]
		remaining -= len(m.Text) + len(m.UserID) + len(m.BotID) + len(m.TS)
		for _, name := range m.Files {
			remaining -= len(name)
		}
		if remaining < 0 || len(h.Messages)-i > 50 {
			h.Truncated = true
			h.Messages = slices.Delete(h.Messages, 0, i+1)
			break
		}
	}
}

// Slack emits decimal Unix timestamps. Compare seconds first, then the fractional part.
func compareTS(a, b string) int {
	as, af, _ := strings.Cut(a, ".")
	bs, bf, _ := strings.Cut(b, ".")
	if len(as) != len(bs) {
		return len(as) - len(bs)
	}
	if as != bs {
		return strings.Compare(as, bs)
	}
	return strings.Compare(strings.TrimRight(af, "0"), strings.TrimRight(bf, "0"))
}

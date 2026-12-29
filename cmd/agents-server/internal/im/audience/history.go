package audience

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"slices"
	"strings"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// History verifies each speaker except the requester already checked by Authorize.
// Scheduled work passes no requester, so every speaker is checked.
func History(ctx context.Context, db *store.IMStore, client *slack.Client, a *store.IMAccount, requester string, dm bool, q slack.HistoryQuery) (slack.History, error) {
	if !dm && !a.AllowsChannel(q.ChannelID) {
		return slack.History{}, store.ErrIMAccess
	}
	q.ContextFor = &slack.Identity{TeamID: a.TeamID, BotID: a.BotID, BotUserID: a.BotUserID, AppID: a.AppID}
	h, err := client.History(ctx, q)
	if err != nil {
		return slack.History{}, err
	}
	var stamps []string
	for _, m := range h.Messages {
		if m.BotID != "" {
			stamps = append(stamps, m.TS)
		}
	}
	replies, err := db.AttachedReplies(ctx, a.ID, q.ChannelID, q.ThreadTS, stamps)
	if err != nil {
		return slack.History{}, err
	}
	verified := map[string]bool{requester: true}
	keep := h.Messages[:0]
	for _, m := range h.Messages {
		switch {
		case m.BotID != "":
			if !slices.Contains(replies, m.TS) {
				continue
			}
		case !a.AllowsMember(m.UserID) || m.UserID == a.BotUserID || dm && m.UserID != requester:
			continue
		default:
			if _, ok := verified[m.UserID]; !ok {
				u, err := client.User(ctx, m.UserID)
				// An incomplete profile cannot establish membership. A failed lookup
				// means the history itself is incomplete and must not advance SeenTS.
				if e, ok := errors.AsType[*slack.Error](err); ok && e.Code != "user_incomplete" && (e.Retryable || e.Terminal) {
					return slack.History{}, err
				}
				verified[m.UserID] = err == nil && u.Member(a.TeamID)
			}
			if !verified[m.UserID] {
				continue
			}
		}
		keep = append(keep, m)
	}
	h.Messages = keep
	return h, ctx.Err()
}

// Prefix formats the newest complete messages as quoted model input.
func Prefix(history slack.History) string {
	var lines []string
	budget := 64 << 10
	for i := len(history.Messages) - 1; i >= 0; i-- {
		m := history.Messages[i]
		entry := fmt.Sprintf("<external source=\"slack\">[%s · %s] %s</external>\n", html.EscapeString(cmp.Or(m.UserID, m.BotID, "unknown")), m.TS, html.EscapeString(slack.Input(m.Text, "", m.Files)))
		if len(entry) > budget {
			history.Truncated = true
			break
		}
		budget -= len(entry)
		lines = append(lines, entry)
	}
	if history.Truncated {
		lines = append(lines, "[Older Slack messages omitted.]\n")
	}
	slices.Reverse(lines)
	return strings.Join(lines, "")
}

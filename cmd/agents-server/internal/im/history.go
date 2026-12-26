package im

import (
	"context"
	"errors"
	"slices"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Keep an unread notice without retaining file names or IDs on automatic receipts.
func markUnread(text string, files []string) string {
	if len(files) == 0 {
		return text
	}
	return "[Unread attachment]\n" + text
}

// The requester has already passed authorize for this turn. A scheduled
// follow-up has no requester, so verify every historical speaker.
func (s *Service) modelHistory(ctx context.Context, client *slack.Client, a *store.IMAccount, requester string, dm bool, q slack.HistoryQuery) (slack.History, error) {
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
	replies, err := s.db.AttachedReplies(ctx, a.ID, q.ChannelID, q.ThreadTS, stamps)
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

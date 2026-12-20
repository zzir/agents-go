package handler

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// A first-run receipt is immutable. Keep only the short display name, never
// a raw message or injected history. Every lookup first rechecks ownership,
// generation, manual overrides and the current workspace's bot labels.
type imTitleKey struct {
	owner, session, gen, run, team, bot, name  string
	agent, place, originalAgent, originalPlace string
}

type imTitleValue struct {
	bots map[string]string
	name string
}

type imTitleCache struct {
	mu    sync.Mutex
	names map[imTitleKey]imTitleValue
}

func titleKey(owner string, h store.IMSessionHead) imTitleKey {
	return imTitleKey{owner, h.ID, h.Gen, h.TitleRunID, h.TeamID, h.BotUserID, h.Name,
		h.Agent, h.Place, h.OriginalAgent, h.OriginalPlace}
}

// imHeads supplies the same titles to detail, list and search. Even when a
// client asks for all sessions, only one batch of receipts is held at a time.
func (h *SessionHandler) imHeads(ctx context.Context, owner string, ids []string) ([]store.IMSessionHead, error) {
	heads, err := h.Sessions.IMSessionHeads(ctx, owner, ids)
	if err != nil {
		return nil, err
	}
	var missing []string
	byRun := make(map[string]*store.IMSessionHead)
	c := &h.titles
	c.mu.Lock()
	for i := range heads {
		head := &heads[i]
		if head.Source == "schedule" {
			head.Name = imDisplayName(head.Name, *head)
		} else if head.TitleRunID != "" {
			if v, ok := c.names[titleKey(owner, *head)]; ok && maps.Equal(v.bots, head.BotNames) {
				head.Name = v.name
				continue
			}
			missing = append(missing, head.TitleRunID)
			byRun[head.TitleRunID] = head
		}
	}
	c.mu.Unlock()

	for runs := range slices.Chunk(missing, 64) {
		captions, err := h.Sessions.IMTitleCaptions(ctx, owner, runs)
		if err != nil {
			return nil, err
		}
		var attachments []string
		for id, text := range captions {
			head := byRun[id]
			if head.Source == "slack" && strings.Contains(head.Name, " · ") && slack.Input(text, head.BotUserID, nil) == "" {
				attachments = append(attachments, id)
			}
		}
		receipts, err := h.Sessions.IMTitleReceipts(ctx, owner, attachments)
		if err != nil {
			return nil, err
		}
		for id, text := range captions {
			head := byRun[id]
			key := titleKey(owner, *head)
			source := *head
			source.Original, source.Input = text, receipts[id]
			head.Name = strings.Clone(imDisplayName(head.Name, source))
			c.mu.Lock()
			if c.names == nil || len(c.names) >= 4096 {
				c.names = make(map[imTitleKey]imTitleValue)
			}
			c.names[key] = imTitleValue{head.BotNames, head.Name}
			c.mu.Unlock()
		}
	}
	return heads, nil
}

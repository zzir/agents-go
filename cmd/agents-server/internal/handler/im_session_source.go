package handler

import (
	"cmp"
	"context"
	"regexp"
	"strings"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// imSessionSource is display metadata only. The thread binding, permissions
// and delivery controls are still resolved by the IM endpoints.
type imSessionSource struct {
	Agent     string `json:"agent"`
	Place     string `json:"place"`
	DM        bool   `json:"dm"`
	Scheduled bool   `json:"scheduled,omitempty"`
}

func (h *SessionHandler) describeIM(ctx context.Context, owner string, views []sessionView) error {
	var ids []string
	for i := range views {
		if views[i].IsIM() && !views[i].Detached() && views[i].OwnerID == owner {
			ids = append(ids, views[i].ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	heads, err := h.imHeads(ctx, owner, ids)
	if err != nil {
		return err
	}
	byID := make(map[string]*sessionView, len(ids))
	for i := range views {
		byID[views[i].ID] = &views[i]
	}
	for _, head := range heads {
		v := byID[head.ID]
		if v == nil || v.Gen != head.Gen {
			continue
		}
		place := head.Place
		if !head.DM && place != "" && !strings.HasPrefix(place, "#") {
			place = "#" + place
		}
		v.IMSource = &imSessionSource{Agent: head.Agent, Place: place, DM: head.DM, Scheduled: head.Source == "schedule"}
		if v.IMKind == "thread" || v.IMKind == "schedule" {
			v.Name = head.Name
		}
	}
	return nil
}

// Older versions clipped the entire "agent · place · first line" string
// or generated a bare topic with Slack addresses and emoji shortcodes.
// Only project a replacement when that exact name can be reconstructed.
// No splitting on separators, rewriting the row, or reordering recents.
func imDisplayName(name string, h store.IMSessionHead) string {
	if h.Manual {
		return name
	}
	agent := cmp.Or(h.OriginalAgent, h.Agent)
	place := cmp.Or(h.OriginalPlace, h.Place)
	var first, topic string
	switch h.Source {
	case "schedule":
		first, topic, place = h.ScheduleName, h.ScheduleName, h.TargetName
	case "slack", "peer":
		if h.Original == "" && h.Input == "" {
			return name
		}
		text := slack.Input(h.Original, h.BotUserID, nil)
		first, _, _ = strings.Cut(text, "\n")
		topic = slack.NamedTopic(h.Original, h.BotUserID, agent, h.BotNames)
		if text == "" && h.Input != "" {
			first, topic = legacyAttachment(h.Input)
		} else if topic != "" && (name == store.ClipName(slack.LegacyTopic(h.Original, h.BotUserID, agent)) ||
			(len(h.BotNames) != 0 && name == store.ClipName(slack.Topic(h.Original, h.BotUserID, agent)))) {
			return store.ClipName(topic)
		}
	default:
		return name
	}
	if first != "" && topic != "" && place != "" && name == store.ClipName(agent+" · "+place+" · "+first) {
		return store.ClipName(topic)
	}
	return name
}

var imageTitle = regexp.MustCompile(`^\[(Image|[1-9][0-9]* images) attached to this request only\]$`)

// Called only for a receipt with an empty original caption. The earlier
// context is escaped and precedes the server's last sender header.
func legacyAttachment(input string) (first, topic string) {
	const end = " UTC]\n"
	i := strings.LastIndex(input, end)
	if i < 0 {
		return "", ""
	}
	body := input[i+len(end):]
	first, _, _ = strings.Cut(body, "\n")
	if m := imageTitle.FindStringSubmatch(body); m != nil {
		return first, m[1]
	}
	var files []string
	for _, line := range strings.Split(body, "\n") {
		file, ok := strings.CutPrefix(line, "[Unread attachment · ")
		if !ok || !strings.HasSuffix(file, "]") {
			return "", ""
		}
		files = append(files, strings.TrimSuffix(file, "]"))
	}
	return first, slack.FileTopic(files, false)
}

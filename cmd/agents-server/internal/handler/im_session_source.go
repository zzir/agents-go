package handler

import (
	"context"
	"strings"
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

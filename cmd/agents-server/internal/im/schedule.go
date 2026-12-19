package im

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func (s *Service) proactivePaused(ctx context.Context) bool {
	return s.runner.Deps.SettingReader.Bool(ctx, settings.KeyIMPauseProactive)
}

// A channel schedule has no human principal. Never infer this capability
// merely from a missing user on a message event.
func authorizedTarget(ctx context.Context, client *slack.Client, a *store.IMAccount, channel, user string, proactive bool) (slack.Channel, slack.User, error) {
	if user != "" {
		return authorize(ctx, client, a, channel, user)
	}
	if !proactive || channel == "" || len(a.Channels) > 0 && !slices.Contains(a.Channels, channel) {
		return slack.Channel{}, slack.User{}, store.ErrIMAccess
	}
	ch, err := client.Channel(ctx, channel)
	if err == nil && (ch.DM || !ch.Allowed(a.TeamID, "")) {
		err = store.ErrIMAccess
	}
	return ch, slack.User{}, err
}

// ValidateSchedule resolves the destination with the verified installation.
func (s *Service) ValidateSchedule(ctx context.Context, a *store.IMAccount, t *store.IMSchedule) error {
	client := s.connected(a)
	if client == nil {
		return store.ErrIMAccess
	}
	if t.DM {
		if t.UserID == "" || (a.Access != "members" && !slices.Contains(a.Members, t.UserID)) {
			return store.ErrIMAccess
		}
		u, err := client.User(ctx, t.UserID)
		if err != nil {
			return err
		}
		if !u.Member(a.TeamID) {
			return store.ErrIMAccess
		}
		t.ChannelID, err = client.OpenDM(ctx, t.UserID)
		if err != nil {
			return err
		}
		t.AllowRelay = false
	} else {
		t.UserID = ""
	}
	ch, u, err := authorizedTarget(ctx, client, a, t.ChannelID, t.UserID, true)
	if err != nil {
		return err
	}
	if ch.DM != t.DM {
		return store.ErrIMAccess
	}
	t.TargetName = "#" + cmp.Or(ch.Name, ch.ID)
	if ch.DM {
		t.TargetName = u.Name
	}
	return nil
}

func (s *Service) schedules(ctx context.Context, c *connection, a *store.IMAccount) error {
	rows, err := s.db.QueuedSchedules(ctx, a.ID)
	if err != nil {
		return err
	}
	if len(rows) > 0 && s.OnScheduleChanged != nil {
		defer s.OnScheduleChanged(a.OwnerID, a.ID)
	}
	for i := range rows {
		t := &rows[i]
		reason := ""
		switch {
		case t.Version != a.Version:
			reason = "configuration changed"
		case s.proactivePaused(ctx):
			reason = "proactive messages paused"
		case t.Deadline != nil && !time.Now().Before(*t.Deadline):
			reason = "deadline passed"
		default:
			ch, _, err := authorizedTarget(ctx, c.client, a, t.ChannelID, t.UserID, true)
			if e, ok := errors.AsType[*slack.Error](err); ok && e.Retryable {
				continue
			}
			if err != nil || ch.DM != t.DM {
				reason = "target unavailable"
			}
		}
		if reason != "" {
			if err := s.db.SkipSchedule(ctx, t.ID, reason); err != nil {
				return err
			}
			continue
		}
		r, err := s.db.BeginSchedule(ctx, t)
		if errors.Is(err, store.ErrIMConflict) {
			return nil
		}
		if errors.Is(err, store.ErrIMAccess) || errors.Is(err, store.ErrNotFound) {
			if err := s.db.SkipSchedule(ctx, t.ID, "schedule changed"); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		_, err = s.runner.StartIMRun(r.ID, r.SessionID, r.AgentConfigID, a.WorkspaceID, r.Input, func() error { return s.checkRun(ctx, r) })
		if err != nil {
			if err := s.db.Settle(context.WithoutCancel(ctx), r.ID, "failed", "launch unavailable", nil); err != nil {
				return err
			}
		}
		s.changed(ctx, a.ID, r.SessionID)
	}
	return nil
}

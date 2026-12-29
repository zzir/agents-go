package im

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/audience"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/followup"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func (s *Service) proactivePaused(ctx context.Context) bool {
	return s.runner.Deps.SettingReader.Bool(ctx, settings.KeyIMPauseProactive)
}

// ValidateSchedule resolves the destination with the verified installation.
func (s *Service) ValidateSchedule(ctx context.Context, a *store.IMAccount, t *store.IMSchedule) error {
	client := s.connected(a)
	if client == nil {
		return &slack.Error{Code: "disconnected", Retryable: true}
	}
	if t.RunAt != nil {
		if t.DM != (t.UserID != "") || t.AllowRelay || t.SessionID == "" || t.SessionGen == "" {
			return store.ErrIMAccess
		}
		ch, _, err := audience.Target(ctx, client, a, t.ChannelID, t.UserID, true)
		if err != nil {
			return err
		}
		if ch.DM != t.DM {
			return store.ErrIMAccess
		}
		return client.CheckThread(ctx, t.ChannelID, t.ThreadTS)
	}
	if t.DM {
		if !a.AllowsMember(t.UserID) {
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
	ch, u, err := audience.Target(ctx, client, a, t.ChannelID, t.UserID, true)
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
	if len(rows) > 0 && s.OnAccountChanged != nil {
		defer s.OnAccountChanged(a.OwnerID, a.ID)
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
			ch, u, err := audience.Target(ctx, c.client, a, t.ChannelID, t.UserID, true)
			if e, ok := errors.AsType[*slack.Error](err); ok && e.Retryable {
				continue
			}
			switch {
			case err != nil || ch.DM != t.DM:
				reason = "target unavailable"
			case t.DM:
				t.TargetName = u.Name
			case ch.Name != "":
				t.TargetName = "#" + ch.Name
			}
		}
		if reason != "" {
			if err := s.db.SkipSchedule(ctx, t.ID, reason); err != nil {
				return err
			}
			continue
		}
		if t.FireKey == "once" && !t.PostToChannel {
			err := s.followup(ctx, c, a, t)
			if _, busy := errors.AsType[bridge.ErrSessionBusy](err); busy || errors.Is(err, bridge.ErrSessionAwaitingApproval) || errors.Is(err, store.ErrIMConflict) {
				continue
			}
			if e, ok := errors.AsType[*slack.Error](err); ok && e.Retryable {
				continue
			}
			if errors.Is(err, store.ErrIMAccess) || errors.Is(err, store.ErrNotFound) || errors.Is(err, bridge.ErrIMBinding) {
				err = s.db.SkipSchedule(ctx, t.ID, "original thread unavailable")
			}
			if err != nil {
				return err
			}
			continue
		}
		if t.PostToChannel {
			err := followup.CheckChannelPost(ctx, s.db, c.client, a, t.ID, t.ChannelID, t.ThreadTS)
			if errors.Is(err, store.ErrIMAccess) || errors.Is(err, store.ErrNotFound) {
				if err := s.db.SkipSchedule(ctx, t.ID, "original thread unavailable"); err != nil {
					return err
				}
				continue
			}
			if e, ok := errors.AsType[*slack.Error](err); ok && e.Retryable {
				continue
			}
			if err != nil {
				return err
			}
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
		_, err = s.runner.StartIMRun(r.ID, r.SessionID, r.AgentConfigID, a.WorkspaceID, r.Input, func() error { return s.CheckRun(ctx, r) })
		if err != nil {
			if err := s.settle(context.WithoutCancel(ctx), settlement{run: r, status: "failed", result: "launch unavailable"}); err != nil {
				return err
			}
			continue
		}
		s.changed(ctx, a.ID, r.SessionID)
	}
	return nil
}

// A follow-up reserves an existing thread, so it must claim inside the hub
// reservation like an inbound request. A busy thread keeps its pending tick.
func (s *Service) followup(ctx context.Context, c *connection, a *store.IMAccount, t *store.IMScheduleRun) error {
	r, err := followup.Prepare(ctx, s.db, c.client, a, t)
	if err != nil || r == nil {
		return err
	}
	claimed := false
	_, err = s.runner.StartIMRun(r.ID, r.SessionID, a.AgentConfigID, a.WorkspaceID, r.Input, func() error {
		if err := s.db.ClaimFollowup(ctx, t, r); err != nil {
			return err
		}
		claimed = true
		return nil
	})
	if claimed {
		if err != nil {
			return s.settle(context.WithoutCancel(ctx), settlement{run: r, status: "failed", result: "launch unavailable"})
		}
		s.changed(ctx, a.ID, r.SessionID)
	}
	return err
}

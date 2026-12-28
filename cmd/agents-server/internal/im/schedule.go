package im

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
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
	if !proactive || !a.AllowsChannel(channel) {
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
		return &slack.Error{Code: "disconnected", Retryable: true}
	}
	if t.RunAt != nil {
		if t.DM != (t.UserID != "") || t.AllowRelay || t.SessionID == "" || t.SessionGen == "" {
			return store.ErrIMAccess
		}
		ch, _, err := authorizedTarget(ctx, client, a, t.ChannelID, t.UserID, true)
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
			ch, u, err := authorizedTarget(ctx, c.client, a, t.ChannelID, t.UserID, true)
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
			_, err := s.checkFollowupRequester(ctx, c.client, a, t.ID, t.ChannelID)
			if err == nil {
				err = checkParent(ctx, c.client, t.ChannelID, t.ThreadTS)
			}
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
		_, err = s.runner.StartIMRun(r.ID, r.SessionID, r.AgentConfigID, a.WorkspaceID, r.Input, func() error { return s.checkRun(ctx, r) })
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
	if busy, err := s.db.ThreadBusy(ctx, a.ID, t.ChannelID, t.ThreadTS); err != nil || busy {
		return err
	}
	conv, err := s.db.Conversation(ctx, t.SessionID)
	if err != nil {
		return err
	}
	if conv.SessionGen != t.SessionGen || conv.ThreadTS != t.ThreadTS || t.DM != (t.UserID != "") {
		return store.ErrIMAccess
	}
	if err := checkParent(ctx, c.client, t.ChannelID, t.ThreadTS); err != nil {
		return err
	}
	requester, err := s.checkFollowupRequester(ctx, c.client, a, t.ID, t.ChannelID)
	if err != nil {
		return err
	}
	author := "workbench owner"
	if requester != "" {
		author = "Slack member " + requester
	}
	input := "[Scheduled follow-up · " + author + "]\n" + t.Brief
	covered := ""
	if !t.DM && !t.FixedMessage {
		exclude, files, err := s.db.HistoryExclusions(ctx, a.ID, t.ChannelID, t.ThreadTS)
		if err != nil {
			return err
		}
		h, err := s.modelHistory(ctx, c.client, a, "", false, slack.HistoryQuery{
			ChannelID: t.ChannelID, ThreadTS: t.ThreadTS, After: conv.SeenTS, Exclude: exclude, ExcludeFiles: files,
		})
		if err != nil {
			if e, ok := errors.AsType[*slack.Error](err); ok && e.Retryable {
				return err
			}
			return store.ErrIMAccess
		}
		if len(h.Messages) > 0 {
			covered = h.Messages[len(h.Messages)-1].TS
		}
		input = historyPrefix(h) + input
	}
	if t.Silent {
		input += "\n\nIf the check succeeded and there is nothing to report, call reply_to_chat with exactly NOTHING_TO_REPORT."
	}
	now := time.Now().UTC()
	r := &store.IMRun{
		ID: store.NewID(), SessionID: t.SessionID, SessionGen: t.SessionGen, AccountID: a.ID, PlaceID: conv.PlaceID,
		AgentConfigID: a.AgentConfigID, InputID: t.ID, ScheduleRunID: t.ID, Source: "followup", Proactive: true,
		Destination: "thread", ChannelID: t.ChannelID, ThreadTS: t.ThreadTS, Initiator: t.UserID,
		Status: "running", Original: t.Brief, Input: input, CoveredTS: covered, Version: a.Version, CreatedAt: now, UpdatedAt: now,
	}
	claimed := false
	_, err = s.runner.StartIMRun(r.ID, r.SessionID, a.AgentConfigID, a.WorkspaceID, input, func() error {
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

func checkParent(ctx context.Context, client *slack.Client, channel, thread string) error {
	err := client.CheckThread(ctx, channel, thread)
	if e, ok := errors.AsType[*slack.Error](err); ok && !e.Retryable {
		return store.ErrIMAccess
	}
	return err
}

package im

import (
	"context"
	"errors"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Scheduled channel work normally has no member principal. A check created
// from Slack also depends on the requesting member's continuing access.
func checkRequester(ctx context.Context, client *slack.Client, a *store.IMAccount, channel, user string) error {
	ch, _, err := authorize(ctx, client, a, channel, user)
	if err == nil {
		err = checkChannelMember(ctx, client, ch, user)
	}
	if e, ok := errors.AsType[*slack.Error](err); ok && !e.Retryable {
		return store.ErrIMAccess
	}
	return err
}

func checkChannelMember(ctx context.Context, client *slack.Client, ch slack.Channel, user string) error {
	if ch.DM {
		return nil
	}
	member, err := client.IsMember(ctx, ch.ID, user)
	if err == nil && !member {
		return store.ErrIMAccess
	}
	return err
}

func (s *Service) checkFollowupRequester(ctx context.Context, client *slack.Client, a *store.IMAccount, tickID, channel string) (string, error) {
	requester, err := s.db.FollowupRequester(ctx, tickID)
	if err != nil || requester == "" {
		return "", err
	}
	return requester, checkRequester(ctx, client, a, channel, requester)
}

// Root delivery already validates its destination. Only a one-time channel
// post has an additional source thread whose access must still be valid.
func (s *Service) checkChannelOrigin(ctx context.Context, client *slack.Client, a *store.IMAccount, r *store.IMRun) error {
	parent, err := s.db.ChannelFollowupOrigin(ctx, r)
	if err != nil || parent == "" {
		return err
	}
	if _, err := s.checkFollowupRequester(ctx, client, a, r.ScheduleRunID, r.ChannelID); err != nil {
		return err
	}
	return checkParent(ctx, client, r.ChannelID, parent)
}

func (s *Service) followupAccount(ctx context.Context, r *store.IMRun) (*store.IMAccount, error) {
	if !r.DirectRequest() || r.Withheld {
		return nil, store.ErrIMAccess
	}
	a, err := s.db.CheckAccount(ctx, r.AccountID, r.Version)
	if err != nil {
		return nil, err
	}
	client := s.connected(a)
	if client == nil {
		return nil, store.ErrIMAccess
	}
	if err := checkRequester(ctx, client, a, r.ChannelID, r.Initiator); err != nil {
		return nil, err
	}
	return a, checkParent(ctx, client, r.ChannelID, r.ThreadTS)
}

func (s *Service) scheduleChanged(ctx context.Context, a *store.IMAccount, id string) {
	if s.OnScheduleChanged != nil {
		s.OnScheduleChanged(ctx, &store.IMSchedule{ID: id, OwnerID: a.OwnerID, AccountID: a.ID})
	} else if s.OnAccountChanged != nil {
		s.OnAccountChanged(a.OwnerID, a.ID)
	}
}

// ScheduleFollowup binds either delivery mode to the original conversation.
func (s *Service) ScheduleFollowup(ctx context.Context, r *store.IMRun, t *store.IMSchedule) error {
	a, err := s.followupAccount(ctx, r)
	if err != nil {
		return err
	}
	dst, err := s.db.FollowupTarget(ctx, a.OwnerID, r.SessionID)
	if err != nil {
		return err
	}
	dst.Name, dst.Brief, dst.Silent = t.Name, t.Brief, t.Silent
	dst.PostToChannel, dst.FixedMessage = t.PostToChannel, t.FixedMessage
	dst.RunAt, dst.TimeZone, dst.Enabled = t.RunAt, t.TimeZone, true
	if err = s.db.SaveRequestedFollowup(ctx, r, dst); err != nil {
		return err
	}
	*t = *dst
	s.scheduleChanged(ctx, a, t.ID)
	return nil
}

// CancelFollowup follows the agent's ordinary tool approval policy.
func (s *Service) CancelFollowup(ctx context.Context, r *store.IMRun, id string) error {
	a, err := s.followupAccount(ctx, r)
	if err != nil {
		return err
	}
	if err = s.db.CancelRequestedFollowup(ctx, r, id); err != nil {
		return err
	}
	s.scheduleChanged(ctx, a, id)
	s.Wake(a.ID)
	return nil
}

func (s *Service) cancelFollowupClick(ctx context.Context, client *slack.Client, a *store.IMAccount, in *store.IMInbound) error {
	err := s.db.CancelFollowupClick(ctx, in)
	if errors.Is(err, store.ErrIMAccess) || errors.Is(err, store.ErrNotFound) {
		if err := s.db.Reject(ctx, *in, "follow-up unavailable", nil); err != nil {
			return err
		}
		return client.Ephemeral(ctx, in.ChannelID, in.ThreadTS, in.UserID, "Only the requester can cancel a pending follow-up in this thread.")
	}
	if err != nil {
		return err
	}
	s.scheduleChanged(ctx, a, in.ActionValue)
	s.wakeApprovalClock()
	s.Wake(a.ID)
	return nil
}

// Remove a stale button without replacing the checked business reply.
// A lost edit acknowledgement can safely replay the same edit.
func (s *Service) retireFollowupControls(ctx context.Context, client *slack.Client, a *store.IMAccount) {
	controls, err := s.db.FinishedFollowupControls(ctx, a)
	if err != nil {
		return
	}
	for _, p := range controls {
		ch, err := client.Channel(ctx, p.ChannelID)
		if err != nil || !allowedConversation(a, ch, p.UserID) {
			continue
		}
		if _, err = s.db.CheckAccount(ctx, a.ID, a.Version); err != nil {
			return
		}
		var note string
		switch p.Status {
		case "cancelled":
			note = "Follow-up cancelled."
		case "skipped":
			note = "Follow-up skipped."
		case "changed":
			note = "Follow-up changed in the workbench."
		}
		if err = client.UpdateFollowup(ctx, p.ChannelID, p.PostedTS, p.Text, note); err == nil {
			_ = s.db.RetireFollowupControl(ctx, p.OutboundID)
		}
	}
}

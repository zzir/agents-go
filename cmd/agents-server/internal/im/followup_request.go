package im

import (
	"context"
	"errors"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/audience"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/followup"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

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
	if err := followup.CheckRequester(ctx, client, a, r.ChannelID, r.Initiator); err != nil {
		return nil, err
	}
	return a, audience.CheckThread(ctx, client, r.ChannelID, r.ThreadTS)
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

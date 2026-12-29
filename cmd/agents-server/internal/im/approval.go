package im

import (
	"context"
	"errors"
	"strings"

	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/audience"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/review"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func (s *Service) approvalPosts(ctx context.Context, r *store.IMRun) ([]store.IMOutbound, error) {
	a, err := s.db.GetAccount(ctx, r.AccountID)
	if err != nil {
		return nil, err
	}
	if !r.PrivateReview(a) && (r.Destination != "thread" || r.Source == "followup" || s.automaticReply(ctx, r)) {
		return nil, nil
	}
	return review.Posts(ctx, s.runner, s.baseURL, a, r)
}

func (s *Service) approvalAction(ctx context.Context, client *slack.Client, a *store.IMAccount, in *store.IMInbound) error {
	err := s.decide(ctx, client, a, in)
	if err == nil {
		s.Wake(a.ID)
		return nil
	}
	if errors.Is(err, store.ErrIMRequesterOnly) {
		if err := s.db.Reject(ctx, *in, "requester confirmation only", nil); err != nil {
			return err
		}
		return client.Ephemeral(ctx, in.ChannelID, in.ThreadTS, in.UserID, "Only the requester can confirm or decline this channel post.")
	}
	if e, ok := errors.AsType[*slack.Error](err); ok && !e.Retryable || errors.Is(err, store.ErrIMAccess) || errors.Is(err, store.ErrNotFound) || errors.Is(err, bridge.ErrIMBinding) {
		return s.db.Reject(ctx, *in, "invalid approval", nil)
	}
	return err
}

func (s *Service) decide(ctx context.Context, client *slack.Client, a *store.IMAccount, in *store.IMInbound) error {
	if in.Reason != "" || !slack.ReviewAction(in.ActionID) {
		return store.ErrIMAccess
	}
	card, err := s.db.ApprovalForClick(ctx, a, in)
	if err != nil {
		return err
	}
	ch, err := client.Channel(ctx, in.ChannelID)
	if err != nil {
		return err
	}
	if in.ThreadTS == in.MessageTS && !ch.DM || !audience.Allowed(a, ch, in.UserID) {
		return store.ErrIMAccess
	}
	user, err := client.User(ctx, in.UserID)
	if err != nil {
		return err
	}
	if !user.Member(a.TeamID) {
		return store.ErrIMAccess
	}
	if err := audience.CheckMember(ctx, client, ch, in.UserID); err != nil {
		return err
	}
	if in.ThreadTS == in.MessageTS {
		run, err := s.db.GetRun(ctx, card.RunID)
		if err != nil {
			return err
		}
		if a.DMApprover != in.UserID || run.SessionGen != card.SessionGen || run.Version != a.Version || run.AccountID != a.ID ||
			(!run.CanNotifyDM(in.UserID) && !run.PrivateReview(a)) {
			return store.ErrIMAccess
		}
		if err := s.checkReviewSource(ctx, client, run, in.UserID); err != nil {
			return err
		}
		if card.MemoryReview() {
			err = s.db.DecideSlackMemory(ctx, a, card, in, in.ActionID != slack.RejectAction)
			if err == nil {
				s.MemoryProposalsChanged(a.OwnerID)
			} else if errors.Is(err, memory.ErrConflict) || errors.Is(err, memory.ErrNotFound) || errors.Is(err, memory.ErrInvalid) || errors.Is(err, store.ErrMemoryLimit) || errors.Is(err, store.ErrMemoryTooLarge) {
				_ = client.Ephemeral(ctx, in.ChannelID, in.ThreadTS, in.UserID, "Memory was not changed. Reject this proposal or review it in the workbench.")
				return store.ErrIMAccess
			}
			return err
		}
	}
	pending, call, err := s.runner.Deps.PendingApprovals.FindCall(ctx, card.RunID, card.CallID)
	if err != nil {
		return err
	}
	if pending.SessionID != card.SessionID || call.ApprovalID != card.ApprovalID {
		return store.ErrNotFound
	}
	return s.runner.ResolveSlackCall(ctx, pending, call, in, in.ActionID != slack.RejectAction)
}

// Changing an existing card is idempotent, including after a lost edit
// receipt. Never post a second approval or address a different installation.
func (s *Service) updateApprovalCards(ctx context.Context, client *slack.Client, a *store.IMAccount) {
	rows, err := s.db.CardUpdates(ctx, a)
	if err != nil {
		return
	}
	for _, u := range rows {
		if ctx.Err() != nil {
			return
		}
		ch, err := client.Channel(ctx, u.ChannelID)
		if err != nil || u.Direct && !ch.DM || !audience.Allowed(a, ch, u.UserID) {
			continue
		}
		text, token := review.Edit(ctx, s.db, client, a, u)
		if text == "" {
			continue
		}
		if _, err := s.db.CheckAccount(ctx, a.ID, a.Version); err != nil {
			return
		}
		if err := client.UpdateApproval(ctx, u.ChannelID, u.PostedTS, text, token); err == nil {
			_ = s.db.CardUpdated(ctx, u)
		}
	}
}

// sendApprovalDM sends an independent notice. Neither the requester nor
// their transcript, session binding or reply destination changes.
func (s *Service) sendApprovalDM(ctx context.Context, client *slack.Client, a *store.IMAccount, r *store.IMRun, p *store.IMOutbound) error {
	memoryCard := p.Pause == 0
	if (!r.CanNotifyDM(a.DMApprover) && !r.PrivateReview(a)) || p.UserID != a.DMApprover || r.Version != a.Version ||
		p.SessionID != r.SessionID || memoryCard && r.Status != "completed" || !memoryCard && (r.Status != "paused" || r.Pause != p.Pause) {
		return s.db.Receipt(ctx, p, "cancelled", "", "expired", 0)
	}
	channel, err := s.reviewerChannel(ctx, client, a, r, p)
	if err != nil {
		if e, ok := errors.AsType[*slack.Error](err); ok && e.Retryable {
			return err
		}
		return s.db.Receipt(ctx, p, "failed", "", "reviewer DM unavailable", 0)
	}
	if _, err := s.db.CheckAccount(ctx, a.ID, a.Version); err != nil {
		return err
	}
	button, call, err := s.db.DMApprovalForPost(ctx, p)
	if errors.Is(err, store.ErrNotFound) {
		return s.db.Receipt(ctx, p, "cancelled", "", "expired", 0)
	}
	if err != nil {
		return err
	}
	notice := slack.Post{ChannelID: channel, Requester: r.Initiator, ApprovalToken: button, Markdown: p.Text, Ref: p.ID}
	link := "/#/session/" + r.SessionID
	if !strings.HasPrefix(r.ChannelID, "D") {
		notice.ReviewChannel = r.ChannelID
	}
	if r.Source == "schedule" || r.Source == "followup" || r.Initiator == "" || r.Source == "wake" && r.Proactive && !s.automaticReply(ctx, r) {
		notice.ScheduledReview, notice.Requester = true, ""
		link = "/#/im/scheduled"
	}
	if memoryCard {
		proposal, err := s.db.MemoryReviewForPost(ctx, a, p)
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrIMAccess) {
			return s.db.Receipt(ctx, p, "cancelled", "", "expired", 0)
		}
		if err != nil {
			return err
		}
		if err := review.ProposalPreview(&notice, a, proposal); err != nil {
			return err
		}
		link = "/#/im"
	} else if call != nil {
		err := review.ToolPreview(ctx, s.runner, &notice, a, r, call, p.UserID)
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrIMAccess) {
			return s.db.Receipt(ctx, p, "cancelled", "", "expired", 0)
		}
		if err != nil {
			return err
		}
	}
	if s.baseURL != "" {
		notice.WorkbenchURL = s.baseURL + link
	}
	p.ChannelID = channel
	if err := s.db.Sending(ctx, p, a.Version); err != nil {
		return err
	}
	ts, err := client.PostApprovalDM(ctx, notice)
	return s.outbox().RecordPost(ctx, p, ts, err)
}

func (s *Service) checkReviewSource(ctx context.Context, client *slack.Client, r *store.IMRun, reviewer string) error {
	if err := s.CheckRun(ctx, r); err != nil {
		return err
	}
	if !strings.HasPrefix(r.ChannelID, "D") {
		member, err := client.IsMember(ctx, r.ChannelID, reviewer)
		if err != nil {
			return err
		}
		if !member {
			return store.ErrIMAccess
		}
	}
	return nil
}

func (s *Service) reviewerChannel(ctx context.Context, client *slack.Client, a *store.IMAccount, r *store.IMRun, p *store.IMOutbound) (string, error) {
	if err := s.checkReviewSource(ctx, client, r, p.UserID); err != nil {
		return "", err
	}
	user, err := client.User(ctx, p.UserID)
	if err != nil {
		return "", err
	}
	if !user.Member(a.TeamID) {
		return "", store.ErrIMAccess
	}
	channel := p.ChannelID
	if channel == "" {
		channel, err = client.OpenDM(ctx, user.ID)
		if err != nil {
			return "", err
		}
	}
	ch, err := client.Channel(ctx, channel)
	if err != nil {
		return "", err
	}
	if !ch.DM || !ch.Allowed(a.TeamID, user.ID) || !strings.HasPrefix(channel, "D") || (channel == r.ChannelID && r.Initiator != user.ID) {
		return "", store.ErrIMAccess
	}
	return channel, nil
}

package im

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/audience"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/delivery"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/followup"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/review"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// RecordOutcome settles the exact segment before the hub releases the session.
func (s *Service) RecordOutcome(out *bridge.RunOutcome) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r, err := s.db.GetRun(ctx, out.RunID)
	if err != nil && !errors.Is(err, store.ErrNotFound) && ctx.Err() == nil {
		r, err = s.db.GetRun(ctx, out.RunID)
	}
	if errors.Is(err, store.ErrNotFound) {
		return
	}
	if err != nil {
		// Abandoned approvals can lack a hub record. Keep only the ID until verified.
		s.deferSettlement(ctx, settlement{run: &store.IMRun{ID: out.RunID}})
		return
	}
	_ = s.settle(ctx, s.planOutcome(ctx, r, out))
}

// Proactive wakes inherit the original audience. If the parent is gone,
// keep diagnostics and approval details in the workbench.
func (s *Service) automaticReply(ctx context.Context, r *store.IMRun) bool {
	if !r.Proactive {
		return false
	}
	if r.Source != "wake" {
		return r.Source == "slack"
	}
	parent, err := s.db.GetRun(ctx, r.ParentID)
	return err != nil || parent.AccountID != r.AccountID || parent.SessionID != r.SessionID ||
		parent.SessionGen != r.SessionGen || parent.Source == "slack"
}

const interruptedReply = "I was interrupted. Check what changed before trying again."

func (s *Service) planOutcome(ctx context.Context, r *store.IMRun, out *bridge.RunOutcome) settlement {
	status, kind, text := "completed", "reply", out.ChatReply
	if r.Destination == "local" {
		text = out.FinalText
	}
	switch {
	case out.Interrupted:
		status, kind, text = "paused", "approval", "Waiting for approval."
	case out.Cancelled:
		status, kind, text = "cancelled", "stopped", "Stopped."
		if out.CancelReason == "expired" {
			status, text = "expired", "The approval request expired."
		}
		if s.ctx != nil && s.ctx.Err() != nil {
			status, kind, text = "interrupted", "error", interruptedReply
		}
	case r.DirectRequest() && out.ErrCode == string(agents.CodeGuardrailTripwire):
		status, kind, text = "failed", "guardrail", review.GuardrailNotice(out.GuardrailStage)
	case out.ErrCode == bridge.CodeIMImage:
		status, kind, text = "failed", "error", imageNotice(r.ImageStatus)
		if r.ImageStatus == "pending" {
			_ = s.db.SetImageStatus(ctx, r, "failed")
		}
		if r.ImageStatus == "sent" {
			text = "The primary model received the image input earlier, but I could not continue. Check for side effects before trying again."
		}
	case out.ErrCode != "" || out.ErrMessage != "":
		status, kind, text = "failed", "error", "I couldn’t finish. Check what changed before trying again."
	case r.Destination != "local" && strings.TrimSpace(text) == "":
		if r.DirectRequest() && out.MemoryReview {
			return settlement{run: r, status: "completed"}
		}
		status, kind, text = "failed", "error", "I couldn’t prepare a reply. Please try again."
	}
	if status == "completed" && r.ImageStatus != "" && r.ImageStatus != "sent" {
		text = imageNotice(r.ImageStatus) + "\n\n" + text
	}
	var posts []store.IMOutbound
	switch {
	case status == "paused" && r.Destination != "local":
		var err error
		posts, err = s.approvalPosts(ctx, r)
		if err != nil {
			logging.Ctx(ctx).Warn("IM approval notice unavailable", "run_id", r.ID)
		}
		if r.DirectRequest() && (len(posts) == 0 || posts[0].Kind == "approval_dm") {
			state := store.RequestWorkbench
			if len(posts) > 0 {
				state = store.RequestWaiting
			}
			posts = append(posts, store.IMOutbound{Kind: "approval_status", Text: state})
		}
	case r.DirectRequest() && r.Status == "paused" && (status == "expired" || status == "cancelled"):
		// The original card or status message is updated when the pause closes.
		posts = nil
	case status != "completed" && s.automaticReply(ctx, r):
		// Never interrupt a discussion with diagnostics for an unsolicited answer.
		posts = nil
	case out.Cancelled && out.MemoryReview && !strings.HasPrefix(r.ChannelID, "D"):
		posts = nil
	case r.Source == "followup" && status != "completed":
		// Scheduled checks, including their approvals, stay private until a result is ready.
		posts = nil
	case r.Destination != "local":
		posts = s.outbox().ReplyPosts(ctx, r, kind, text)
	}
	return settlement{run: r, status: status, result: text, posts: posts}
}

func (s *Service) send(ctx context.Context, c *connection, a *store.IMAccount, p *store.IMOutbound) error {
	var r *store.IMRun
	var err error
	reject := func(status, reason string) error {
		err := s.db.Receipt(ctx, p, status, "", reason, 0)
		if err == nil && (p.Kind == "reply" || p.ScheduleRunID != "") {
			s.broadcastChanged(ctx, p.AccountID, p.SessionID, p.ScheduleRunID)
		}
		return err
	}
	proactive := p.ScheduleRunID != ""
	if p.RunID != "" {
		r, err = s.db.GetRun(ctx, p.RunID)
		if err != nil {
			return err
		}
		if p.Kind == "approval_dm" {
			return s.sendApprovalDM(ctx, c.client, a, r, p)
		}
		if r.Source == "followup" && (p.Root || p.ChannelID != r.ChannelID || p.ThreadTS != r.ThreadTS ||
			p.SessionID != r.SessionID || p.ScheduleRunID != r.ScheduleRunID || p.UserID != r.Initiator) {
			return reject("cancelled", "original thread changed")
		}
		switch r.Source {
		case "wake", "peer", "followup":
			err = s.checkAccess(ctx, r, p)
		case "schedule":
			err = followup.CheckOrigin(ctx, s.db, c.client, a, r)
		}
		if errors.Is(err, store.ErrIMAccess) || errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrIMRelay) {
			return reject("cancelled", "original access expired")
		}
		if err != nil {
			return err
		}
		if r.Withheld {
			return reject("cancelled", "withheld")
		}
		proactive = r.Proactive
		if proactive && s.proactivePaused(ctx) {
			return reject("cancelled", "proactive messages paused")
		}
	}
	ch, u, err := audience.Target(ctx, c.client, a, p.ChannelID, p.UserID, proactive)
	if errors.Is(err, store.ErrIMAccess) && p.Kind == "denied" && u.Member(a.TeamID) && ch.Allowed(a.TeamID, p.UserID) {
		err = nil
	}
	if err != nil {
		if e, ok := errors.AsType[*slack.Error](err); ok && e.Retryable {
			return err
		}
		return reject("failed", "access unavailable")
	}
	var mentions []string
	if r != nil {
		if p.Kind == "stopped" && r.Generation != "" {
			g, err := s.db.Relay(ctx, a, p.ChannelID, p.ThreadTS)
			if err == nil && g.Generation == r.Generation && g.Stopped && g.StopRunID != r.ID {
				return reject("cancelled", "stop already acknowledged")
			}
		}
		if !ch.DM && p.File == nil {
			mentions = s.postMentions(ctx, a, r, p)
		}
		if r.Version != a.Version && (p.Error != "manual" || p.Kind == "approval_status") {
			return reject("failed", "configuration changed")
		}
		if (p.Kind == "stop" && r.Status != "running") || (p.Kind == "approval" && (r.Status != "paused" || p.Pause != r.Pause)) {
			return reject("cancelled", "expired")
		}
	}
	if _, err := s.db.CheckAccount(ctx, a.ID, a.Version); err != nil {
		return err
	}
	var button string
	if p.Kind == "approval" {
		button, err = s.db.ThreadApprovalToken(ctx, p)
		if err != nil {
			return err
		}
	}
	if p.Root && (p.ScheduleRunID == "" || p.Part != 1 || p.ThreadTS != "" || ch.DM != (p.UserID != "") || p.Kind != "reply") {
		return store.ErrIMAccess
	}
	if p.Kind == "disclosure" {
		if !ch.DM || !a.ImageReading {
			return reject("cancelled", "image notice no longer needed")
		}
		p.Text = dmImageNotice
	}
	text := review.PostText(ctx, c.client, a, r, p)
	if err := s.db.Sending(ctx, p, a.Version); err != nil {
		if errors.Is(err, store.ErrIMImageNoticeObsolete) {
			return reject("cancelled", "image notice no longer needed")
		}
		return err
	}
	if p.File != nil && p.File.Stage != "fallback" {
		return s.outbox().SendFile(ctx, c.client, a, r, p)
	}
	var ts string
	switch {
	case p.Root:
		root := slack.Root{ChannelID: p.ChannelID, Markdown: p.Text, Ref: p.ID, Mentions: mentions}
		ts, err = c.client.PostRoot(ctx, root)
	case !ch.DM && (p.Kind == "denied" || p.Kind == "refusal"):
		err = c.client.Ephemeral(ctx, p.ChannelID, p.ThreadTS, p.UserID, p.Text)
		if err == nil {
			ts = "ephemeral"
		}
	default:
		ts, err = c.client.Post(ctx, slack.Post{ApprovalToken: button, ConfirmPost: a.TieredApprovals && button != "", FollowupID: p.FollowupID, Mentions: mentions, ChannelID: p.ChannelID, ThreadTS: p.ThreadTS, Markdown: text, Ref: p.ID, StopToken: p.StopToken})
	}
	return s.outbox().RecordPost(ctx, p, ts, err)
}

func (s *Service) outbox() delivery.Outbox {
	return delivery.Outbox{DB: s.db, Connected: s.connected, Changed: s.executionChanged}
}

// FileScope reports a verified grant, or nil when the installation cannot confirm it.
func (s *Service) FileScope(a *store.IMAccount, scope string) *bool {
	return s.outbox().FileScope(a, scope)
}

// VerifyFileReceipt checks the Slack evidence supplied for an uncertain file share.
func (s *Service) VerifyFileReceipt(ctx context.Context, a *store.IMAccount, p *store.IMOutbound, ts string) bool {
	return s.outbox().VerifyFileReceipt(ctx, a, p, ts)
}

// VerifyRootReceipt checks the Slack evidence supplied for an uncertain root post.
func (s *Service) VerifyRootReceipt(ctx context.Context, a *store.IMAccount, p *store.IMOutbound, ts string) bool {
	return s.outbox().VerifyRootReceipt(ctx, a, p, ts)
}

package im

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func (s *Service) outcome(out *bridge.RunOutcome) {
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
		// This hook also sees non-IM runs. Never queue text without a verified segment.
		s.deferSettlement(ctx, settlement{run: &store.IMRun{ID: out.RunID}})
		return
	}
	_ = s.settle(ctx, s.planOutcome(ctx, r, out))
}

func (s *Service) planOutcome(ctx context.Context, r *store.IMRun, out *bridge.RunOutcome) settlement {
	status, kind, text := "completed", "reply", out.FinalText
	switch {
	case out.Interrupted:
		status, kind, text = "paused", "approval", "Waiting for approval."
	case out.Cancelled:
		status, kind, text = "cancelled", "stopped", "Stopped."
		if out.CancelReason == "expired" {
			status, text = "expired", "The approval request expired."
		}
		if s.ctx != nil && s.ctx.Err() != nil {
			status, kind, text = "interrupted", "error", "Interrupted during shutdown. Check for side effects before trying again. Reference "+out.RunID
		}
	case out.ErrCode == bridge.CodeIMImage:
		status, kind, text = "failed", "error", imageNotice(r.ImageStatus)
		if r.ImageStatus == "pending" {
			_ = s.db.SetImageStatus(ctx, r, "failed")
		}
		if r.ImageStatus == "sent" {
			text = "The primary model received the image input earlier, but I could not continue. Check for side effects before trying again."
		}
	case out.ErrCode != "" || out.ErrMessage != "":
		status, kind, text = "failed", "error", "I could not complete this request. Check for side effects before retrying. Reference "+out.RunID
	case strings.TrimSpace(text) == "":
		text = "The run completed without a text reply. Reference " + out.RunID
	}
	if status == "completed" && r.ImageStatus != "" && r.ImageStatus != "sent" {
		text = imageNotice(r.ImageStatus) + "\n\n" + text
	}
	var posts []store.IMOutbound
	switch {
	case r.Source == "followup" && status != "completed":
		// Scheduled checks, including their approvals, stay private until a result is ready.
		posts = nil
	case r.Destination == "thread" && status == "paused":
		var err error
		posts, err = s.approvalPosts(ctx, r)
		if err != nil {
			logging.Ctx(ctx).Warn("IM approval notice unavailable", "run_id", r.ID)
			posts = []store.IMOutbound{{Kind: kind, Text: "Waiting for workbench approval."}}
		}
	case r.Destination != "local":
		body := text
		if r.Digest && status == "completed" {
			body, _ = store.DigestBody(text)
		}
		var omitted int
		posts, omitted = s.replyPosts(ctx, r, kind, body)
		if r.Digest && omitted > 0 {
			// A truncated report must never confirm the interval.
			text = "Report too long.\n" + body
		}
	}
	return settlement{run: r, status: status, result: text, posts: posts}
}

func (s *Service) send(ctx context.Context, c *connection, a *store.IMAccount, p *store.IMOutbound) error {
	if a.Personal() && (p.UserID == "" || p.UserID != a.PersonalUser() || p.Kind == "approval_dm" || len(p.Targets) > 0) {
		return s.db.Receipt(ctx, p, "cancelled", "", "personal destination changed", 0)
	}
	var r *store.IMRun
	var err error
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
			return s.db.Receipt(ctx, p, "cancelled", "", "original thread changed", 0)
		}
		if r.Source == "wake" || r.Source == "peer" || r.Source == "followup" {
			if err := s.checkAccess(ctx, r, p); err != nil {
				if errors.Is(err, store.ErrIMAccess) || errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrIMRelay) {
					return s.db.Receipt(ctx, p, "cancelled", "", "original access expired", 0)
				}
				return err
			}
		}
		if r.Withheld {
			return s.db.Receipt(ctx, p, "cancelled", "", "withheld", 0)
		}
		proactive = r.Proactive
		if proactive && s.proactivePaused(ctx) {
			return s.db.Receipt(ctx, p, "cancelled", "", "proactive messages paused", 0)
		}
	}
	ch, u, err := authorizedTarget(ctx, c.client, a, p.ChannelID, p.UserID, proactive)
	if !a.Personal() && errors.Is(err, store.ErrIMAccess) && p.Kind == "denied" && u.Member(a.TeamID) && ch.Allowed(a.TeamID, p.UserID) {
		err = nil
	}
	if err != nil {
		if e, ok := errors.AsType[*slack.Error](err); ok && e.Retryable {
			return err
		}
		return s.db.Receipt(ctx, p, "failed", "", "access unavailable", 0)
	}
	var mentions []string
	if r != nil {
		if p.Kind == "stopped" && r.Generation != "" {
			g, err := s.db.Relay(ctx, a.TeamID, p.ChannelID, p.ThreadTS)
			if err == nil && g.Generation == r.Generation && g.Stopped && g.StopRunID != r.ID {
				return s.db.Receipt(ctx, p, "cancelled", "", "stop already acknowledged", 0)
			}
		}
		if !ch.DM && p.File == nil {
			mentions = s.postMentions(ctx, a, r, p)
		}
		if r.Version != a.Version && (a.Personal() || p.Error != "manual") {
			return s.db.Receipt(ctx, p, "failed", "", "configuration changed", 0)
		}
		if (p.Kind == "stop" && r.Status != "running") || (p.Kind == "approval" && (r.Status != "paused" || p.Pause != r.Pause)) {
			return s.db.Receipt(ctx, p, "cancelled", "", "expired", 0)
		}
	}
	if _, err := s.db.CheckAccount(ctx, a.ID, a.Version); err != nil {
		return err
	}
	var button string
	if p.Kind == "approval" {
		button, err = s.db.ApprovalToken(ctx, p)
		if err != nil {
			return err
		}
	}
	if p.Root && (p.ScheduleRunID == "" || p.Part != 1 || p.ThreadTS != "" || ch.DM != (p.UserID != "") ||
		(p.Kind != "reply" && (!ch.DM || p.Kind != "disclosure"))) {
		return store.ErrIMAccess
	}
	if !p.Root && p.Kind == "disclosure" {
		// An owner may retry an earlier notice after enabling image reading.
		p.Text = disclosure(a)
	}
	if err := s.db.Sending(ctx, p, a.Version); err != nil {
		if errors.Is(err, store.ErrIMDisclosed) {
			return s.db.Receipt(ctx, p, "cancelled", "", "already disclosed", 0)
		}
		return err
	}
	if p.File != nil && p.File.Stage != "fallback" {
		return s.sendFile(ctx, c.client, a, r, p)
	}
	var ts string
	switch {
	case p.Root:
		root := slack.Root{ChannelID: p.ChannelID, Markdown: p.Text, Ref: p.ID, Mentions: mentions}
		if p.Kind == "disclosure" {
			root.Disclosure = disclosure(a)
		}
		ts, err = c.client.PostRoot(ctx, root)
	case !ch.DM && (p.Kind == "denied" || p.Kind == "refusal"):
		err = c.client.Ephemeral(ctx, p.ChannelID, p.ThreadTS, p.UserID, p.Text)
		if err == nil {
			ts = "ephemeral"
		}
	default:
		ts, err = c.client.Post(ctx, slack.Post{ApprovalToken: button, Mentions: mentions, ChannelID: p.ChannelID, ThreadTS: p.ThreadTS, Markdown: p.Text, Ref: p.ID, StopToken: p.StopToken})
	}
	status, code, delay := deliveryResult(err, p.Attempts)
	if status == "posted" && ts == "" {
		status, code = "unknown", "missing receipt"
	}
	return s.recordReceipt(ctx, p, status, ts, code, delay)
}

// A versioned local write is safe to repeat even if the first commit succeeded.
func (s *Service) recordReceipt(ctx context.Context, p *store.IMOutbound, status, ts, code string, delay time.Duration) error {
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	err := s.db.Receipt(save, p, status, ts, code, delay)
	if err != nil && !errors.Is(err, store.ErrIMConflict) && save.Err() == nil {
		logging.Ctx(save).Warn("Retrying IM receipt write", "message_id", p.ID)
		err = s.db.Receipt(save, p, status, ts, code, delay)
	}
	if err != nil {
		return fmt.Errorf("recording IM receipt: %w", err)
	}
	s.changed(save, p.AccountID, p.SessionID)
	return nil
}

// Allow both Slack requests (including the metadata fallback) and the local write to finish.
func (s *Service) recoverSends(ctx context.Context, now time.Time) {
	rows, err := s.db.StaleSends(ctx, now.Add(-time.Minute))
	if err != nil {
		logging.Ctx(ctx).Warn("IM receipt recovery deferred")
		return
	}
	for i := range rows {
		p := &rows[i]
		if err := s.db.Receipt(ctx, p, "unknown", "", "receipt not recorded", 0); err == nil {
			s.changed(ctx, p.AccountID, p.SessionID)
		} else if !errors.Is(err, store.ErrIMConflict) {
			logging.Ctx(ctx).Warn("IM receipt recovery deferred", "message_id", p.ID)
		}
	}
}

// A lost response is never grounds for a retry. Only the pinned installation
// in the original thread can supply evidence of a successful send.
func (s *Service) reconcile(ctx context.Context, c *connection, a *store.IMAccount) {
	rows, err := s.db.ReceiptChecks(ctx, a.ID, c.reconcileAfter)
	if err != nil {
		return
	}
	for _, p := range rows {
		c.reconcileAfter = p.ID
		if p.File != nil && p.File.Stage != "fallback" {
			if ts, err := s.fileReceipt(ctx, a, &p); err == nil && ts != "" {
				_ = s.recordReceipt(ctx, &p, "posted", ts, "verified", 0)
			}
			continue
		}
		var h slack.History
		if p.Root || p.Kind == "approval_dm" {
			h, err = c.client.RootHistory(ctx, p.ChannelID, "")
		} else {
			h, err = c.client.History(ctx, slack.HistoryQuery{ChannelID: p.ChannelID, ThreadTS: p.ThreadTS, After: p.ThreadTS})
		}
		if err != nil {
			continue
		}
		if ts := matchedReceipt(a, p.ID, h); ts != "" {
			if s.db.Receipt(ctx, &p, "posted", ts, "verified", 0) == nil {
				s.changed(ctx, a.ID, p.SessionID)
			}
		}
	}
}

func matchedReceipt(a *store.IMAccount, id string, h slack.History) string {
	for _, m := range h.Messages {
		if m.Ref == id && m.BotID == a.BotID && m.AppID == a.AppID && (m.UserID == "" || m.UserID == a.BotUserID) {
			return m.TS
		}
	}
	return ""
}

// VerifyRootReceipt validates the destination before an owner-supplied
// timestamp can bind a conversation and release the remaining fragments.
func (s *Service) VerifyRootReceipt(ctx context.Context, a *store.IMAccount, p *store.IMOutbound, ts string) bool {
	client := s.connected(a)
	if client == nil || !a.Enabled || !a.Verified || p.AccountID != a.ID || p.ThreadTS != "" || p.Status != "unknown" {
		return false
	}
	if p.Kind == "approval_dm" {
		if a.Personal() {
			return false
		}
		ch, err := client.Channel(ctx, p.ChannelID)
		if err != nil || !ch.DM || !ch.Allowed(a.TeamID, p.UserID) {
			return false
		}
	} else {
		if !p.Root || p.ScheduleRunID == "" || p.Part != 1 {
			return false
		}
		ch, _, err := authorizedTarget(ctx, client, a, p.ChannelID, p.UserID, true)
		if err != nil || ch.DM != (p.UserID != "") {
			return false
		}
	}
	ok, err := client.RootReceipt(ctx, p.ChannelID, ts, p.ID)
	return err == nil && ok
}

func deliveryResult(err error, attempts int) (string, string, time.Duration) {
	if err == nil {
		return "posted", "", 0
	}
	e, ok := errors.AsType[*slack.Error](err)
	if !ok {
		return "unknown", "transport", 0
	}
	if e.Unknown {
		return "unknown", e.Code, 0
	}
	if e.Retryable && attempts <= 5 {
		return "pending", e.Code, max(e.RetryAfter, time.Second<<min(attempts, 5))
	}
	return "failed", e.Code, 0
}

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
	if errors.Is(err, store.ErrNotFound) {
		return
	}
	if err != nil {
		logging.Ctx(ctx).Error("loading IM outcome", "run_id", out.RunID)
		return
	}
	status, kind, text := "completed", "reply", out.FinalText
	switch {
	case out.Interrupted:
		status, kind, text = "paused", "approval", "Waiting for the workbench owner to review a tool request."
		if s.baseURL != "" {
			text += " " + s.baseURL + "/#/session/" + r.SessionID
		}
	case out.Cancelled:
		status, kind, text = "cancelled", "stopped", "Stopped."
		if s.ctx != nil && s.ctx.Err() != nil {
			status, kind, text = "interrupted", "error", "Interrupted during shutdown. Check for side effects before trying again. Reference "+out.RunID
		}
	case out.ErrCode != "" || out.ErrMessage != "":
		status, kind, text = "failed", "error", "I could not complete this request. Check for side effects before retrying. Reference "+out.RunID
	case strings.TrimSpace(text) == "":
		text = "The run completed without a text reply. Reference " + out.RunID
	}
	var posts []store.IMOutbound
	if r.Destination != "local" {
		parts := slack.Split(text)
		for i, part := range parts {
			posts = append(posts, store.IMOutbound{Kind: kind, Text: part, Part: i + 1, Parts: len(parts)})
		}
	}
	if err := s.db.Settle(ctx, r.ID, status, text, posts); err != nil {
		logging.Ctx(ctx).Error("IM outcome not persisted", "run_id", out.RunID, "error", err)
		return
	}
	s.changed(ctx, r.AccountID, r.SessionID)
}

func (s *Service) send(ctx context.Context, c *connection, a *store.IMAccount, p *store.IMOutbound) error {
	ch, u, err := authorize(ctx, c.client, a, p.ChannelID, p.UserID)
	if errors.Is(err, store.ErrIMAccess) && p.Kind == "denied" && u.Member(a.TeamID) && ch.Allowed(a.TeamID, p.UserID) {
		err = nil
	}
	if err != nil {
		if e, ok := errors.AsType[*slack.Error](err); ok && e.Retryable {
			return err
		}
		return s.db.Receipt(ctx, p, "failed", "", "access unavailable", 0)
	}
	if p.RunID != "" {
		r, err := s.db.GetRun(ctx, p.RunID)
		if err != nil {
			return err
		}
		if r.Version != a.Version && p.Error != "manual" {
			return s.db.Receipt(ctx, p, "failed", "", "configuration changed", 0)
		}
		if (p.Kind == "stop" && r.Status != "running") || (p.Kind == "approval" && (r.Status != "paused" || p.Pause != r.Pause)) {
			return s.db.Receipt(ctx, p, "cancelled", "", "expired", 0)
		}
	}
	if _, err := s.db.CheckAccount(ctx, a.ID, a.Version); err != nil {
		return err
	}
	if err := s.db.Sending(ctx, p, a.Version); err != nil {
		return err
	}
	var ts string
	if !ch.DM && (p.Kind == "denied" || p.Kind == "refusal") {
		err = c.client.Ephemeral(ctx, p.ChannelID, p.ThreadTS, p.UserID, p.Text)
		if err == nil {
			ts = "ephemeral"
		}
	} else {
		ts, err = c.client.Post(ctx, slack.Post{ChannelID: p.ChannelID, ThreadTS: p.ThreadTS, Markdown: p.Text, Ref: p.ID, StopToken: p.StopToken})
	}
	status, code, delay := deliveryResult(err, p.Attempts)
	if status == "posted" && ts == "" {
		status, code = "unknown", "missing receipt"
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := s.db.Receipt(save, p, status, ts, code, delay); err != nil {
		return fmt.Errorf("recording IM receipt: %w", err)
	}
	s.changed(save, a.ID, p.SessionID)
	return nil
}

// A lost response is never grounds for a retry. Only the pinned installation
// in the original thread can supply evidence of a successful send.
func (s *Service) reconcile(ctx context.Context, c *connection, a *store.IMAccount) {
	rows, err := s.db.Deliveries(ctx, a.ID, "")
	if err != nil {
		return
	}
	checked := 0
	for _, p := range rows {
		if p.Status != "unknown" || p.ThreadTS == "" || p.Kind == "denied" || p.Kind == "refusal" {
			continue
		}
		if checked >= 5 {
			break
		}
		checked++
		h, err := c.client.History(ctx, slack.HistoryQuery{ChannelID: p.ChannelID, ThreadTS: p.ThreadTS, After: p.ThreadTS})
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

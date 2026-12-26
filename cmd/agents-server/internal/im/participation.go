package im

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func eligibleChannelMessage(a *store.IMAccount, in *store.IMInbound) bool {
	return !in.DM && in.BotID == "" && in.UserID != a.BotUserID &&
		(a.ResponseMode == "active" || in.TS != in.ThreadTS) &&
		a.AllowsMember(in.UserID) && a.AllowsChannel(in.ChannelID)
}

// A classifier must never stall socket acknowledgements, explicit requests,
// approvals or deliveries from unrelated threads.
func (s *Service) consider(ctx context.Context, c *connection, a *store.IMAccount, in *store.IMInbound) {
	ctx, cancel := context.WithCancel(ctx)
	if _, loaded := c.deciding.LoadOrStore(in.ID, cancel); loaded {
		cancel()
		return
	}
	select {
	case s.decisionSlots <- struct{}{}:
	default:
		cancel()
		c.deciding.Delete(in.ID)
		return
	}
	s.wg.Go(func() {
		defer cancel()
		err := s.decideParticipation(ctx, c, a, in)
		<-s.decisionSlots
		if e, ok := errors.AsType[*slack.Error](err); ok && e.Retryable {
			// Leave the candidate in the bounded queue without tying up a classifier.
			select {
			case <-ctx.Done():
			case <-time.After(min(max(e.RetryAfter, 5*time.Second), 5*time.Minute)):
			}
		}
		c.deciding.Delete(in.ID)
		if err == nil {
			s.Wake(a.ID)
		} else if ctx.Err() == nil {
			logging.Ctx(ctx).Debug("IM participation deferred", "inbound_id", in.ID)
		}
	})
}

func (s *Service) decideParticipation(ctx context.Context, c *connection, a *store.IMAccount, in *store.IMInbound) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Until(in.CreatedAt.Add(time.Second))):
	}
	if pending, err := s.db.CandidatePending(ctx, in); err != nil || !pending {
		return err
	}
	if newer, err := s.db.Superseded(ctx, in); err != nil {
		return err
	} else if newer {
		return s.db.Reject(ctx, *in, "superseded", nil)
	}
	joined, err := s.db.Participated(ctx, in, a.ResponseMode != "active")
	if err != nil {
		return err
	}
	if !joined && a.ResponseMode != "active" {
		return s.db.Reject(ctx, *in, "not participating", nil)
	}
	if muted, err := s.db.ThreadMuted(ctx, in); err != nil {
		return err
	} else if muted {
		return s.db.Reject(ctx, *in, "muted", nil)
	}
	// Reasoning tokens count toward the output limit even for a one-word
	// decision. Repeat all access checks before a single larger retry.
	decisionCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var decision string
	for _, budget := range []int64{4096, 8192} {
		if decisionCtx.Err() != nil {
			break
		}
		if _, err := s.db.CheckAccount(decisionCtx, a.ID, a.Version); err != nil {
			return err
		}
		if s.proactivePaused(decisionCtx) {
			return s.db.Reject(ctx, *in, "paused", nil)
		}
		ch, _, err := authorize(decisionCtx, c.client, a, in.ChannelID, in.UserID)
		if err != nil || ch.DM {
			return s.db.Reject(ctx, *in, "access unavailable", nil)
		}
		thread := ""
		if in.ThreadTS != in.TS {
			h, err := s.modelHistory(decisionCtx, c.client, a, in.UserID, false, slack.HistoryQuery{ChannelID: in.ChannelID, ThreadTS: in.ThreadTS, Before: in.TS})
			if e, ok := errors.AsType[*slack.Error](err); ok && e.Retryable {
				return err
			}
			if err != nil {
				return s.db.Reject(ctx, *in, "history unavailable", nil)
			}
			thread = decisionContext(h)
		}
		// A pause or an authorized mention can retire this candidate during Slack I/O.
		if pending, err := s.db.CandidatePending(ctx, in); err != nil || !pending {
			return err
		}
		if s.proactivePaused(ctx) {
			return s.db.Reject(ctx, *in, "paused", nil)
		}
		var truncated bool
		decision, truncated = s.runner.DecideParticipation(decisionCtx, a, thread, clipSlackText(in.Text, 3000), joined, budget)
		if !truncated {
			break
		}
	}
	switch decision {
	case "reply":
		if newer, err := s.db.Superseded(ctx, in); err != nil {
			return err
		} else if newer {
			return s.db.Reject(ctx, *in, "superseded", nil)
		}
		return s.db.PromoteCandidate(ctx, in)
	case "stop":
		return s.db.Reject(ctx, *in, "thread muted", nil)
	case "skip":
		return s.db.Reject(ctx, *in, "not needed", nil)
	default:
		logging.Ctx(ctx).Warn("IM participation decision unavailable", "account_id", a.ID)
		return s.db.Reject(ctx, *in, "decision unavailable", nil)
	}
}

func clipSlackText(text string, limit int) string {
	chars := []rune(text)
	return string(chars[:min(limit, len(chars))])
}

func decisionContext(h slack.History) string {
	messages := h.Messages[max(0, len(h.Messages)-8):]
	var lines []string
	for _, m := range messages {
		speaker := "member"
		if m.BotID != "" {
			speaker = "assistant"
		}
		lines = append(lines, speaker+": "+clipSlackText(markUnread(m.Text, m.Files), 600))
	}
	return strings.Join(lines, "\n")
}

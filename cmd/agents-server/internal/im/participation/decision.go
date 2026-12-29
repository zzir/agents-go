// Package participation decides whether an ordinary channel message should enter the IM queue.
package participation

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/audience"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Eligible applies the same local policy on receipt and before dispatch.
func Eligible(a *store.IMAccount, in *store.IMInbound) bool {
	return !in.DM && in.BotID == "" && in.UserID != a.BotUserID &&
		(a.ResponseMode == "active" || in.TS != in.ThreadTS) &&
		a.AllowsMember(in.UserID) && a.AllowsChannel(in.ChannelID)
}

// MarkUnread preserves the attachment notice without storing file names or IDs.
func MarkUnread(text string, files []string) string {
	if len(files) == 0 {
		return text
	}
	return "[Unread attachment]\n" + text
}

// Decide promotes or retires one candidate. A transient history error keeps it queued.
func Decide(ctx context.Context, runner *bridge.Runner, client *slack.Client, a *store.IMAccount, in *store.IMInbound, paused func(context.Context) bool) error {
	db := runner.Deps.IM
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Until(in.CreatedAt.Add(time.Second))):
	}
	if pending, err := db.CandidatePending(ctx, in); err != nil || !pending {
		return err
	}
	if newer, err := db.Superseded(ctx, in); err != nil {
		return err
	} else if newer {
		return db.Reject(ctx, *in, "superseded", nil)
	}
	joined, err := db.Participated(ctx, in, a.ResponseMode != "active")
	if err != nil {
		return err
	}
	if !joined && a.ResponseMode != "active" {
		return db.Reject(ctx, *in, "not participating", nil)
	}
	if muted, err := db.ThreadMuted(ctx, in); err != nil {
		return err
	} else if muted {
		return db.Reject(ctx, *in, "muted", nil)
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
		if _, err := db.CheckAccount(decisionCtx, a.ID, a.Version); err != nil {
			return err
		}
		if paused(decisionCtx) {
			return db.Reject(ctx, *in, "paused", nil)
		}
		ch, _, err := audience.Authorize(decisionCtx, client, a, in.ChannelID, in.UserID)
		if err != nil || ch.DM {
			return db.Reject(ctx, *in, "access unavailable", nil)
		}
		thread := ""
		if in.ThreadTS != in.TS {
			h, err := audience.History(decisionCtx, db, client, a, in.UserID, false, slack.HistoryQuery{ChannelID: in.ChannelID, ThreadTS: in.ThreadTS, Before: in.TS})
			if e, ok := errors.AsType[*slack.Error](err); ok && e.Retryable {
				return err
			}
			if err != nil {
				return db.Reject(ctx, *in, "history unavailable", nil)
			}
			thread = DecisionContext(h)
		}
		// A pause or an authorized mention can retire this candidate during Slack I/O.
		if pending, err := db.CandidatePending(ctx, in); err != nil || !pending {
			return err
		}
		if paused(ctx) {
			return db.Reject(ctx, *in, "paused", nil)
		}
		var truncated bool
		decision, truncated = runner.DecideParticipation(decisionCtx, a, thread, clipSlackText(in.Text, 3000), joined, budget)
		if !truncated {
			break
		}
	}
	switch decision {
	case "reply":
		if newer, err := db.Superseded(ctx, in); err != nil {
			return err
		} else if newer {
			return db.Reject(ctx, *in, "superseded", nil)
		}
		return db.PromoteCandidate(ctx, in)
	case "stop":
		return db.Reject(ctx, *in, "thread muted", nil)
	case "skip":
		return db.Reject(ctx, *in, "not needed", nil)
	default:
		logging.Ctx(ctx).Warn("IM participation decision unavailable", "account_id", a.ID)
		return db.Reject(ctx, *in, "decision unavailable", nil)
	}
}

func clipSlackText(text string, limit int) string {
	chars := []rune(text)
	return string(chars[:min(limit, len(chars))])
}

// DecisionContext bounds classifier input and omits attachment names.
func DecisionContext(h slack.History) string {
	messages := h.Messages[max(0, len(h.Messages)-8):]
	var lines []string
	for _, m := range messages {
		speaker := "member"
		if m.BotID != "" {
			speaker = "assistant"
		}
		lines = append(lines, speaker+": "+clipSlackText(MarkUnread(m.Text, m.Files), 600))
	}
	return strings.Join(lines, "\n")
}

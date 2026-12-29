// Package delivery plans file delivery and records or verifies Slack receipts.
package delivery

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/audience"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Outbox uses the service's live installation lookup and change notifications.
type Outbox struct {
	DB        *store.IMStore
	Connected func(*store.IMAccount) *slack.Client
	Changed   func(ctx context.Context, accountID, sessionID, scheduleRunID string)
}

// RecordPost persists the result of one Slack message attempt, even after cancellation.
func (o Outbox) RecordPost(ctx context.Context, p *store.IMOutbound, ts string, err error) error {
	status, code, delay := deliveryResult(err, p.Attempts)
	if status == "posted" && ts == "" {
		status, code = "unknown", "missing receipt"
	}
	return o.recordReceipt(ctx, p, status, ts, code, delay)
}

// A versioned local write is safe to repeat even if the first commit succeeded.
func (o Outbox) recordReceipt(ctx context.Context, p *store.IMOutbound, status, ts, code string, delay time.Duration) error {
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	err := o.DB.Receipt(save, p, status, ts, code, delay)
	if err != nil && !errors.Is(err, store.ErrIMConflict) && save.Err() == nil {
		logging.Ctx(save).Warn("Retrying IM receipt write", "message_id", p.ID)
		err = o.DB.Receipt(save, p, status, ts, code, delay)
	}
	if err != nil {
		return fmt.Errorf("recording IM receipt: %w", err)
	}
	o.Changed(save, p.AccountID, p.SessionID, p.ScheduleRunID)
	return nil
}

// RecoverSends marks abandoned sends uncertain after allowing both Slack requests and the local write to finish.
func (o Outbox) RecoverSends(ctx context.Context, now time.Time) {
	rows, err := o.DB.StaleSends(ctx, now.Add(-time.Minute))
	if err != nil {
		logging.Ctx(ctx).Warn("IM receipt recovery deferred")
		return
	}
	for i := range rows {
		p := &rows[i]
		if err := o.DB.Receipt(ctx, p, "unknown", "", "receipt not recorded", 0); err == nil {
			o.Changed(ctx, p.AccountID, p.SessionID, p.ScheduleRunID)
		} else if !errors.Is(err, store.ErrIMConflict) {
			logging.Ctx(ctx).Warn("IM receipt recovery deferred", "message_id", p.ID)
		}
	}
}

// Reconcile looks for receipts from the pinned installation without resending.
// It returns the last inspected post ID for the next drain.
func (o Outbox) Reconcile(ctx context.Context, client *slack.Client, a *store.IMAccount, after string) string {
	rows, err := o.DB.ReceiptChecks(ctx, a.ID, after)
	if err != nil {
		return after
	}
	for _, p := range rows {
		after = p.ID
		if p.File != nil && p.File.Stage != "fallback" {
			if ts, err := o.fileReceipt(ctx, a, &p); err == nil && ts != "" {
				_ = o.recordReceipt(ctx, &p, "posted", ts, "verified", 0)
			}
			continue
		}
		var h slack.History
		if p.Root || p.Kind == "approval_dm" {
			h, err = client.RootHistory(ctx, p.ChannelID, "")
		} else {
			h, err = client.History(ctx, slack.HistoryQuery{ChannelID: p.ChannelID, ThreadTS: p.ThreadTS, After: p.ThreadTS})
		}
		if err != nil {
			continue
		}
		if ts := matchedReceipt(a, p.ID, h); ts != "" {
			if o.DB.Receipt(ctx, &p, "posted", ts, "verified", 0) == nil {
				o.Changed(ctx, a.ID, p.SessionID, p.ScheduleRunID)
			}
		}
	}
	return after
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
func (o Outbox) VerifyRootReceipt(ctx context.Context, a *store.IMAccount, p *store.IMOutbound, ts string) bool {
	client := o.Connected(a)
	if client == nil || !a.Enabled || !a.Verified || p.AccountID != a.ID || p.ThreadTS != "" || p.Status != "unknown" {
		return false
	}
	if p.Kind == "approval_dm" {
		ch, err := client.Channel(ctx, p.ChannelID)
		if err != nil || !ch.DM || !ch.Allowed(a.TeamID, p.UserID) {
			return false
		}
	} else {
		if !p.Root || p.ScheduleRunID == "" || p.Part != 1 {
			return false
		}
		ch, _, err := audience.Target(ctx, client, a, p.ChannelID, p.UserID, true)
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

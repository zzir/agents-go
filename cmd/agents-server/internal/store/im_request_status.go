package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/uptrace/bun"
)

// An approval_status post stores a fixed state key in Text. Only the Slack
// renderer resolves display names. No call, preview or capability is attached.
const (
	RequestWaiting       = "request_waiting"
	RequestWorkbench     = "request_workbench"
	RequestNotified      = "request_notified"
	RequestNotifiedOwner = "request_notified_owner"
	RequestFailed        = "request_failed"
	RequestUncertain     = "request_uncertain"
	RequestApproved      = "request_approved"
	RequestSaving        = "request_saving"
	RequestSaved         = "request_saved"
	RequestSaveFailed    = "request_save_failed"
	RequestRejected      = "request_rejected"
	RequestExpired       = "request_expired"
	RequestStopped       = "request_stopped"
)

// Reuse one physical post across consecutive private pauses of the same run.
func pauseRequest(ctx context.Context, tx bun.Tx, r *IMRun, post *IMOutbound) error {
	if !r.DirectRequest() || r.Withheld || r.Pause < 1 || post.Approval != nil ||
		(post.Text != RequestWaiting && post.Text != RequestWorkbench) {
		return ErrIMAccess
	}
	var current IMOutbound
	err := lockRow(ctx, tx, &current, "run_id=? AND kind='approval_status'", r.ID)
	if errors.Is(err, ErrNotFound) {
		return insertPost(ctx, tx, post)
	}
	if err != nil {
		return err
	}
	return changeRequest(ctx, tx, &current, r.Pause, post.Text)
}

func finishRequest(ctx context.Context, tx bun.Tx, r *IMRun, state string) error {
	if !r.DirectRequest() {
		return nil
	}
	var p IMOutbound
	err := lockRow(ctx, tx, &p, "run_id=? AND kind='approval_status'", r.ID)
	if errors.Is(err, ErrNotFound) || err == nil && p.Pause != r.Pause {
		return nil
	}
	if err != nil {
		return err
	}
	if (state == RequestSaved || state == RequestSaveFailed) && p.Text != RequestSaving {
		return nil
	}
	return changeRequest(ctx, tx, &p, r.Pause, state)
}

// A shared status follows the latest pause. A requester's own DM can have a
// separate approval card for each decision, including earlier sibling pauses.
func finishMemoryRequest(ctx context.Context, tx bun.Tx, r *IMRun, saved bool) error {
	if !r.DirectRequest() || r.Pause == 0 {
		return nil
	}
	state, card := RequestSaveFailed, "unchanged"
	q := tx.NewUpdate().Model((*IMApproval)(nil)).Where("run_id=? AND status='saving'", r.ID)
	if saved {
		state, card = RequestSaved, "saved"
		q = q.Where("pause=?", r.Pause)
	}
	if _, err := q.Set("status=?", card).Exec(ctx); err != nil {
		return err
	}
	return finishRequest(ctx, tx, r, state)
}

// A reviewer can receive several cards for the same pause. Never confirm
// delivery until all have receipts, or let a late receipt undo a decision.
func reviewReceipt(ctx context.Context, tx bun.Tx, dm *IMOutbound) error {
	var p IMOutbound
	err := lockRow(ctx, tx, &p, "run_id=? AND kind='approval_status'", dm.RunID)
	if errors.Is(err, ErrNotFound) {
		return queueRequesterDMEdit(ctx, tx, dm)
	}
	if err != nil {
		return err
	}
	if dm.Pause != p.Pause {
		return nil
	}
	switch p.Text {
	case RequestWaiting, RequestUncertain, RequestFailed:
	default:
		return nil
	}
	var cards []struct {
		Status  string
		Buttons bool
	}
	if err := tx.NewRaw(`SELECT p.status, d.buttons FROM im_outbound p
		JOIN im_approval_dms d ON d.outbound_id=p.id
		WHERE p.run_id=? AND p.pause=? AND p.kind='approval_dm'`, dm.RunID, dm.Pause).Scan(ctx, &cards); err != nil {
		return err
	}
	if len(cards) == 0 {
		return nil
	}
	state := RequestNotified
	for _, c := range cards {
		switch c.Status {
		case "failed", "cancelled":
			return changeRequest(ctx, tx, &p, p.Pause, RequestFailed)
		case "unknown":
			state = RequestUncertain
		case "posted":
			if !c.Buttons && state == RequestNotified {
				state = RequestNotifiedOwner
			}
		default:
			if state != RequestUncertain {
				state = RequestWaiting
			}
		}
	}
	return changeRequest(ctx, tx, &p, p.Pause, state)
}

// A private requester already has a disclosure card. Add the delivery
// receipt to that card and keep the decision binding intact.
func queueRequesterDMEdit(ctx context.Context, tx bun.Tx, post *IMOutbound) error {
	var receipt struct {
		OriginalID string
		Status     string
		Buttons    bool
	}
	err := tx.NewRaw(`SELECT d.original_id, dm.status, d.buttons FROM im_approval_dms d
		JOIN im_outbound dm ON dm.id=d.outbound_id
		WHERE (d.outbound_id=? OR d.original_id=?) AND d.outbound_id<>d.original_id`, post.ID, post.ID).Scan(ctx, &receipt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var state string
	switch receipt.Status {
	case "posted":
		state = RequestNotified
		if !receipt.Buttons {
			state = RequestNotifiedOwner
		}
	case "failed", "cancelled":
		state = RequestFailed
	case "unknown":
		state = RequestUncertain
	default:
		return nil
	}
	_, err = tx.NewUpdate().Model((*IMCardUpdate)(nil)).Set("status=?", state).
		Where("outbound_id=? AND original_id=?", receipt.OriginalID, receipt.OriginalID).Exec(ctx)
	return err
}

func changeRequest(ctx context.Context, tx bun.Tx, p *IMOutbound, pause int, state string) error {
	if p.Text == state && p.Pause == pause {
		return nil
	}
	// Fence a queued send but preserve the receipt version of an in-flight post.
	now := time.Now().UTC()
	q := tx.NewUpdate().Model(p).WherePK().Set("text=?", state).Set("pause=?", pause).Set("updated_at=?", now)
	if p.Status == "pending" {
		q = q.Set("version=version+1")
	} else if p.Status == "failed" && p.Pause != pause {
		// A definite failure left no Slack message. Never resend an uncertain post.
		q = q.Set("status='pending'").Set("version=version+1").Set("attempts=0").Set("error=''").Set("retry_at=?", now)
	}
	if _, err := q.Exec(ctx); err != nil {
		return err
	}
	if p.Status == "posted" {
		return queueRequestEdit(ctx, tx, p.ID)
	}
	return nil
}

// Only a receipt from Slack or a verified history match can authorize an edit.
func queueRequestEdit(ctx context.Context, tx bun.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO im_card_updates
		(outbound_id, account_id, team_id, app_id, channel_id, user_id, posted_ts, direct, memory, status)
		SELECT p.id, a.id, a.team_id, a.app_id, p.channel_id, p.user_id, p.posted_ts, FALSE, FALSE, p.text
		FROM im_outbound p JOIN im_accounts a ON a.id=p.account_id
		WHERE p.id=? AND p.kind='approval_status' AND p.status='posted' AND p.posted_ts<>'' AND p.error<>'confirmed'
		ON CONFLICT (outbound_id) DO UPDATE SET status=EXCLUDED.status`, id)
	return err
}

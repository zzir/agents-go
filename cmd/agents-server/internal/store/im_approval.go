package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/uptrace/bun"
)

// IMApproval ties one public notice to one exact interruption. Only Slack
// receives Token. OutboundID supplies the immutable audience and receipt.
type IMApproval struct {
	bun.BaseModel `bun:"table:im_approvals,alias:ia"`

	Token      string `bun:"token,pk" json:"-"`
	OutboundID string `bun:"outbound_id,type:uuid"`
	AccountID  string `bun:"account_id,type:uuid"`
	SessionID  string `bun:"session_id,type:uuid"`
	RunID      string `bun:"run_id,type:uuid"`
	TeamID     string
	AppID      string
	Version    int
	SessionGen string
	Pause      int
	ApprovalID string
	CallID     string
	Buttons    bool
	Status     string
	DecidedBy  string
	DecidedAt  time.Time `bun:"decided_at,nullzero"`
	Updated    bool
}

// IMDecision binds the exact proposal shown to the decision maker. Click
// is absent for an authenticated workbench owner.
type IMDecision struct {
	Pending   *PendingApproval
	Call      PendingToolCall
	Approve   bool
	Click     *IMInbound
	ExpiresAt time.Time
}

func insertApproval(ctx context.Context, tx bun.Tx, r *IMRun, p *IMOutbound) error {
	card := p.Approval
	if card == nil {
		return nil
	}
	if p.Kind != "approval" || card.ApprovalID == "" || card.CallID == "" {
		return ErrIMConflict
	}
	var a IMAccount
	if err := tx.NewSelect().Model(&a).Column("team_id", "app_id", "version").Where("id=?", r.AccountID).Scan(ctx); err != nil {
		return err
	}
	if a.Version != r.Version {
		return ErrIMConflict
	}
	card.AccountID, card.TeamID, card.AppID, card.Version = r.AccountID, a.TeamID, a.AppID, r.Version
	card.SessionID, card.SessionGen, card.RunID, card.Pause = r.SessionID, r.SessionGen, r.ID, r.Pause
	card.OutboundID, card.Token, card.Status = p.ID, NewTriggerSecret(), "pending"
	_, err := tx.NewInsert().Model(card).Exec(ctx)
	return err
}

// ApprovalToken returns a one-time button value only for a live, public proposal.
func (s *IMStore) ApprovalToken(ctx context.Context, p *IMOutbound) (string, error) {
	var card IMApproval
	err := s.db.NewSelect().Model(&card).Where("outbound_id=? AND account_id=? AND run_id=? AND pause=? AND status='pending'", p.ID, p.AccountID, p.RunID, p.Pause).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !card.Buttons {
		return "", nil
	}
	return card.Token, err
}

// ApprovalForClick checks the exact posted message, including its audience.
// A click can arrive before the sender has recorded Slack's acknowledgement.
func (s *IMStore) ApprovalForClick(ctx context.Context, a *IMAccount, in *IMInbound) (*IMApproval, error) {
	return approvalForClick(ctx, s.db, a, in)
}

func approvalForClick(ctx context.Context, db bun.IDB, a *IMAccount, in *IMInbound) (*IMApproval, error) {
	if in.EventType != "action" || in.ActionValue == "" || in.MessageTS == "" || in.AccountID != a.ID || in.Version != a.Version || !slices.Contains(a.Approvers, in.UserID) {
		return nil, ErrIMAccess
	}
	var card IMApproval
	err := db.NewSelect().Model(&card).
		Where("token=? AND account_id=? AND team_id=? AND app_id=? AND version=?", in.ActionValue, a.ID, a.TeamID, a.AppID, a.Version).
		Where("status='pending' AND buttons=?", true).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var post IMOutbound
	err = db.NewSelect().Model(&post).
		Where("id=? AND kind='approval' AND run_id=? AND session_id=? AND pause=?", card.OutboundID, card.RunID, card.SessionID, card.Pause).
		Where("account_id=? AND channel_id=? AND thread_ts=?", a.ID, in.ChannelID, in.ThreadTS).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if post.Status == "sending" || post.Status == "unknown" {
		return nil, ErrIMConflict
	}
	if post.Status != "posted" || post.PostedTS != in.MessageTS {
		return nil, ErrIMAccess
	}
	return &card, nil
}

func claimDecision(ctx context.Context, tx bun.Tx, a *IMAccount, r *IMRun, d IMDecision) error {
	if d.Pending == nil || d.Pending.SessionID != r.SessionID || d.Pending.RunID != r.ID || d.Call.ApprovalID == "" || d.Call.ToolCallID == "" {
		return ErrIMAccess
	}
	var pending PendingApproval
	if err := lockRow(ctx, tx, &pending, "run_id=?", r.ID); err != nil {
		return err
	}
	if !pending.CreatedAt.Equal(d.Pending.CreatedAt) || pending.SessionID != d.Pending.SessionID ||
		!bytes.Equal(pending.ToolCalls, d.Pending.ToolCalls) || pending.State != d.Pending.State ||
		!slices.ContainsFunc(pending.ParsedToolCalls(), func(c PendingToolCall) bool {
			return c.ApprovalID == d.Call.ApprovalID && c.ToolCallID == d.Call.ToolCallID
		}) {
		return ErrNotFound
	}
	actor := a.OwnerID
	if in := d.Click; in != nil {
		card, err := approvalForClick(ctx, tx, a, in)
		if err != nil {
			return err
		}
		if r.Destination != "thread" || r.ChannelID != in.ChannelID || r.ThreadTS != in.ThreadTS ||
			card.SessionID != r.SessionID || card.SessionGen != r.SessionGen || card.RunID != r.ID ||
			card.Pause != r.Pause || card.ApprovalID != d.Call.ApprovalID || card.CallID != d.Call.ToolCallID {
			return ErrIMAccess
		}
		actor = in.UserID
		action := "reject"
		if d.Approve {
			action = "approve"
		}
		res, err := tx.NewUpdate().Model((*IMInbound)(nil)).
			Set("status='completed'").Set("updated_at=?", time.Now().UTC()).Set("action_value=''").
			Set("session_id=?", r.SessionID).Set("run_id=?", r.ID).
			Where("id=? AND status='received' AND event_type='action' AND action_id=? AND action_value=?", in.ID, action, card.Token).
			Where("account_id=? AND version=? AND user_id=? AND channel_id=? AND thread_ts=? AND message_ts=?", a.ID, a.Version, actor, r.ChannelID, r.ThreadTS, in.MessageTS).Exec(ctx)
		if err != nil {
			return err
		}
		if err := requireRows(res); err != nil {
			return err
		}
	}
	now := time.Now().UTC()
	if !d.ExpiresAt.IsZero() && !now.Before(d.ExpiresAt) {
		return ErrNotFound
	}
	if err := claimPending(ctx, tx, &pending); err != nil {
		return err
	}
	status := "rejected"
	if d.Approve {
		status = "approved"
	}
	res, err := tx.NewUpdate().Model((*IMApproval)(nil)).Set("status=?", status).Set("decided_at=?", now).Set("decided_by=?", actor).
		Where("run_id=? AND pause=? AND call_id=? AND approval_id=? AND status='pending'", r.ID, r.Pause, d.Call.ToolCallID, d.Call.ApprovalID).Exec(ctx)
	if err != nil {
		return err
	}
	if d.Click != nil {
		return requireRows(res)
	}
	return nil
}

func retireApprovals(ctx context.Context, tx bun.Tx, runID, status string) error {
	_, err := tx.NewUpdate().Model((*IMApproval)(nil)).Set("status=?", status).Set("decided_at=?", time.Now().UTC()).
		Where("run_id=? AND status='pending'", runID).Exec(ctx)
	return err
}

// IMCardUpdate targets an existing Slack message, never a new post.
type IMCardUpdate struct {
	OutboundID string
	Status     string
	ChannelID  string
	UserID     string
	PostedTS   string
}

// CardUpdates leaves unresolved receipts alone until reconciliation. A manual
// timestamp alone cannot authorize an edit of another message from the bot.
func (s *IMStore) CardUpdates(ctx context.Context, a *IMAccount) ([]IMCardUpdate, error) {
	var rows []IMCardUpdate
	err := s.db.NewSelect().Model((*IMApproval)(nil)).
		ColumnExpr("ia.outbound_id, ia.status, p.channel_id, p.user_id, p.posted_ts").
		Join("JOIN im_outbound AS p ON p.id=ia.outbound_id AND p.account_id=ia.account_id").
		Where("ia.account_id=? AND ia.team_id=? AND ia.app_id=?", a.ID, a.TeamID, a.AppID).
		Where("ia.status<>'pending' AND ia.updated=? AND p.kind='approval' AND p.status='posted' AND p.error<>'confirmed'", false).
		OrderExpr("ia.decided_at").Scan(ctx, &rows)
	return rows, err
}

// CardUpdated acknowledges an idempotent edit.
func (s *IMStore) CardUpdated(ctx context.Context, u IMCardUpdate) error {
	_, err := s.db.NewUpdate().Model((*IMApproval)(nil)).Set("updated=?", true).
		Where("outbound_id=? AND status=?", u.OutboundID, u.Status).Exec(ctx)
	return err
}

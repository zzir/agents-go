package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/uptrace/bun"
)

// SlackReviewable restricts Slack decisions independently of card presentation.
func (c PendingToolCall) SlackReviewable() bool {
	switch c.ToolName {
	case "schedule_followup", "cancel_followup", "read_file", "list_files", "history_read", "history_search":
		return true
	default:
		return c.MemoryTool()
	}
}

// IMApproval ties a review to its receipt. Tool pauses start at one.
// Independent memory reviews use pause zero and the proposal ID as ApprovalID.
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

	// Only the IM service supplies a fixed summary for a second audience.
	DMText    string `bun:"-" json:"-"`
	DMButtons bool   `bun:"-" json:"-"`
}

// MemoryReview identifies a decision independent of a paused tool call.
func (c *IMApproval) MemoryReview() bool { return c.Pause == 0 }

// MemoryTool identifies the built-in calls whose reviews stay out of channels.
func (c PendingToolCall) MemoryTool() bool {
	switch c.ToolName {
	case "memory_view", "memory_search", "memory_write", "memory_append", "memory_edit", "memory_move", "memory_delete":
		return true
	}
	return false
}

// IMDecision binds the exact proposal shown to the decision maker. Click
// is absent for an authenticated workbench owner.
type IMDecision struct {
	Pending     *PendingApproval
	Call        PendingToolCall
	Approve     bool
	MemoryScope string
	Click       *IMInbound
	ExpiresAt   time.Time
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
	if _, err := tx.NewInsert().Model(card).Exec(ctx); err != nil {
		return err
	}
	return insertApprovalDM(ctx, tx, r, p)
}

// ThreadApprovalToken returns the button value only for a live original-thread card.
func (s *IMStore) ThreadApprovalToken(ctx context.Context, p *IMOutbound) (string, error) {
	if p.Kind != "approval" {
		return "", nil
	}
	var card IMApproval
	err := s.db.NewSelect().Model(&card).Where("outbound_id=? AND account_id=? AND run_id=? AND pause=? AND status='pending'", p.ID, p.AccountID, p.RunID, p.Pause).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !card.Buttons {
		return "", nil
	}
	return card.Token, err
}

// ErrIMRequesterOnly identifies a real confirmation clicked by another member.
var ErrIMRequesterOnly = errors.New("only the requester may confirm the channel post")

// ApprovalForClick checks the exact posted message, including its audience.
// A click can arrive before the sender has recorded Slack's acknowledgement.
func (s *IMStore) ApprovalForClick(ctx context.Context, a *IMAccount, in *IMInbound) (*IMApproval, error) {
	return approvalForClick(ctx, s.db, a, in)
}

func approvalForClick(ctx context.Context, db bun.IDB, a *IMAccount, in *IMInbound) (*IMApproval, error) {
	if in.EventType != "action" || in.ActionValue == "" || in.MessageTS == "" || in.AccountID != a.ID || in.Version != a.Version {
		return nil, ErrIMAccess
	}
	if isDMApproval(in) {
		return dmApprovalForClick(ctx, db, a, in)
	}
	if !a.TieredApprovals && !slices.Contains(a.Approvers, in.UserID) {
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
	if a.TieredApprovals {
		if post.UserID != in.UserID {
			return nil, ErrIMRequesterOnly
		}
		if !a.AllowsMember(in.UserID) || !a.AllowsChannel(in.ChannelID) || strings.HasPrefix(in.ChannelID, "D") {
			return nil, ErrIMAccess
		}
	}
	return &card, nil
}

func isDMApproval(in *IMInbound) bool {
	return strings.HasPrefix(in.ChannelID, "D") && in.ThreadTS == in.MessageTS
}

func claimDecision(ctx context.Context, tx bun.Tx, a *IMAccount, r *IMRun, d IMDecision) error {
	if d.Pending == nil || d.Pending.SessionID != r.SessionID || d.Pending.RunID != r.ID || d.Call.ApprovalID == "" || d.Call.ToolCallID == "" {
		return ErrIMAccess
	}
	var pending PendingApproval
	if err := lockRow(ctx, tx, &pending, "run_id=?", r.ID); err != nil {
		return err
	}
	call, err := pending.findCall(d.Call.ToolCallID)
	if err != nil || call.ApprovalID != d.Call.ApprovalID ||
		!pending.CreatedAt.Equal(d.Pending.CreatedAt) || pending.SessionID != d.Pending.SessionID ||
		!bytes.Equal(pending.ToolCalls, d.Pending.ToolCalls) || pending.State != d.Pending.State {
		return ErrNotFound
	}
	if d.Approve && call.MemoryPreview != nil {
		if !call.MemoryTool() || !call.MemoryPreview.AllowsTarget(d.MemoryScope) {
			return ErrIMAccess
		}
	} else if d.MemoryScope != "" {
		return ErrIMAccess
	}
	if d.Approve && call.ToolName == "cancel_followup" && r.DirectRequest() {
		available, err := cancellationAvailable(ctx, tx, r, *call)
		if err != nil {
			return err
		}
		if !available {
			return ErrNotFound
		}
	}
	if d.Click != nil && !call.SlackReviewable() {
		return ErrIMAccess
	}
	if call.RequesterConfirmation {
		if !r.DirectRequest() || call.ToolName != "schedule_followup" || call.FollowupAt == nil ||
			(d.Approve && d.Click == nil) {
			return ErrIMAccess
		}
	}
	actor := a.OwnerID
	if in := d.Click; in != nil {
		a.TieredApprovals, err = tieredApprovals(ctx, tx, a.ID)
		if err != nil {
			return err
		}
		if call.RequesterConfirmation {
			if !a.TieredApprovals || isDMApproval(in) || in.UserID != r.Initiator || !a.AllowsMember(r.Initiator) {
				return ErrIMAccess
			}
		} else if a.TieredApprovals && (!isDMApproval(in) || d.MemoryScope == MemoryScopeAgent) {
			return ErrIMAccess
		}
		if d.MemoryScope != in.MemoryTarget() {
			return ErrIMAccess
		}
		card, err := approvalForClick(ctx, tx, a, in)
		if err != nil {
			return err
		}
		validAudience := r.ChannelID == in.ChannelID && r.ThreadTS == in.ThreadTS
		if isDMApproval(in) {
			_, _, allowed := r.reviewCall(a, in.UserID, *call)
			validAudience = allowed && validReviewAudience(r, in.UserID, in.ChannelID)
		} else if r.Destination != "thread" || r.Source == "followup" || (call.MemoryTool() && !strings.HasPrefix(r.ChannelID, "D")) {
			return ErrIMAccess
		}
		if card.MemoryReview() || !validAudience ||
			card.SessionID != r.SessionID || card.SessionGen != r.SessionGen || card.RunID != r.ID ||
			card.Pause != r.Pause || card.ApprovalID != d.Call.ApprovalID || card.CallID != d.Call.ToolCallID {
			return ErrIMAccess
		}
		actor = in.UserID
		if err := consumeClick(ctx, tx, in, r.SessionID, r.ID, d.Approve); err != nil {
			return err
		}
	}
	now := time.Now().UTC()
	for _, other := range pending.ParsedToolCalls() {
		if other.ToolName == "schedule_followup" && other.FollowupAt != nil && !now.Before(*other.FollowupAt) {
			return ErrNotFound
		}
	}
	if !d.ExpiresAt.IsZero() && !now.Before(d.ExpiresAt) {
		return ErrNotFound
	}
	if err := claimPending(ctx, tx, &pending); err != nil {
		return err
	}
	status := "rejected"
	if d.Approve {
		status = "approved"
		if call.MemoryPreview != nil && r.DirectRequest() && strings.HasPrefix(r.ChannelID, "D") && !r.PrivateReview(a) {
			status = "saving"
		}
	}
	if call.RequesterConfirmation {
		status = "declined"
		if d.Approve {
			status = "confirmed"
		}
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

// MemoryTarget is present only on a scope-specific reviewer button.
func (in *IMInbound) MemoryTarget() string {
	switch in.ActionID {
	case "approve_agent":
		return MemoryScopeAgent
	case "approve_chat":
		return MemoryScopeChat
	}
	return ""
}

func consumeClick(ctx context.Context, tx bun.Tx, in *IMInbound, sessionID, runID string, approve bool) error {
	action := "reject"
	if approve {
		action = "approve"
		if target := in.MemoryTarget(); target != "" {
			if !isDMApproval(in) {
				return ErrIMAccess
			}
			action += "_" + target
		}
	}
	res, err := tx.NewUpdate().Model((*IMInbound)(nil)).
		Set("status='completed'").Set("updated_at=?", time.Now().UTC()).Set("action_value=''").
		Set("session_id=?", sessionID).Set("run_id=?", runID).
		Where("id=? AND status='received' AND reason='' AND event_type='action' AND action_id=? AND action_value=?", in.ID, action, in.ActionValue).
		Where("account_id=? AND version=? AND user_id=? AND channel_id=? AND thread_ts=? AND message_ts=?", in.AccountID, in.Version, in.UserID, in.ChannelID, in.ThreadTS, in.MessageTS).Exec(ctx)
	if err != nil {
		return err
	}
	if err := requireRows(res); err != nil {
		return err
	}
	return nil
}

func retireApprovals(ctx context.Context, tx bun.Tx, runID, status string) error {
	_, err := tx.NewUpdate().Model((*IMApproval)(nil)).Set("status=?", status).Set("decided_at=?", time.Now().UTC()).
		Where("run_id=? AND status='pending'", runID).Exec(ctx)
	return err
}

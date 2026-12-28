package store

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/agents/memory"
)

// Private requests have a separate, explicit reviewer. An installation's
// existing channel approvers never inherit access to other members' DMs.
type imDMApprover struct {
	bun.BaseModel `bun:"table:im_dm_approvers"`

	AccountID string `bun:"account_id,pk,type:uuid"`
	UserID    string
}

// An existing private-request reviewer gets no additional access without an explicit grant.
type imUnifiedReviewer struct {
	bun.BaseModel `bun:"table:im_unified_reviewers"`
	AccountID     string `bun:"account_id,pk,type:uuid"`
	UserID        string
}

var imMemberID = regexp.MustCompile(`^[UW][A-Z0-9]{1,63}$`)

func saveDMApprover(ctx context.Context, tx bun.Tx, a *IMAccount) error {
	if _, err := tx.NewDelete().Model((*imUnifiedReviewer)(nil)).Where("account_id=?", a.ID).Exec(ctx); err != nil {
		return err
	}
	if a.UnifiedApprovals {
		if _, err := tx.NewInsert().Model(&imUnifiedReviewer{AccountID: a.ID, UserID: a.DMApprover}).Exec(ctx); err != nil {
			return err
		}
	}
	d := &imDMApprover{AccountID: a.ID, UserID: a.DMApprover}
	if d.UserID == "" {
		_, err := tx.NewDelete().Model(d).WherePK().Exec(ctx)
		return err
	}
	_, err := tx.NewInsert().Model(d).On("CONFLICT (account_id) DO UPDATE").Set("user_id=EXCLUDED.user_id").Exec(ctx)
	return err
}

// CanNotifyDM limits the second audience to human-initiated private requests.
// The reviewer never gains access to the underlying conversation.
func (r *IMRun) CanNotifyDM(reviewer string) bool {
	return reviewer != "" && reviewer != r.Initiator && r.Initiator != "" && r.Source == "slack" &&
		r.Destination == "thread" && strings.HasPrefix(r.ChannelID, "D") && r.ThreadTS != "" && !r.Proactive && !r.Withheld
}

// PrivateReview routes non-local requests to the designated reviewer only.
// Another member's DM retains its own disclosure and separate review receipt.
func (r *IMRun) PrivateReview(a *IMAccount) bool {
	return a.UnifiedApprovals && r.privateReviewFor(a.DMApprover)
}

func (r *IMRun) privateReviewFor(reviewer string) bool {
	if reviewer == "" || r.Withheld || r.ChannelID == "" || r.CanNotifyDM(reviewer) {
		return false
	}
	if r.Source == "schedule" {
		return r.Destination == "root" && r.ScheduleRunID != "" && r.Proactive
	}
	if r.Destination != "thread" || r.ThreadTS == "" {
		return false
	}
	switch r.Source {
	case "slack":
		return r.Initiator != ""
	case "followup", "peer":
		return true
	case "wake":
		return !strings.HasPrefix(r.ChannelID, "D") || r.Initiator == reviewer
	}
	return false
}

// DMReview returns the new memory text for an authorized channel review.
// The IM service builds follow-up previews separately from verified requests.
func (r *IMRun) DMReview(a *IMAccount, call PendingToolCall) (path, text string, ok bool) {
	if !r.PrivateReview(a) && !r.CanNotifyDM(a.DMApprover) {
		return "", "", false
	}
	return r.reviewCall(a, a.DMApprover, call)
}

// During a claim, dmApprovalForClick verifies the reviewer grant in SQL.
func (r *IMRun) reviewCall(a *IMAccount, reviewer string, call PendingToolCall) (path, text string, ok bool) {
	switch call.ToolName {
	case "schedule_followup", "cancel_followup":
		return "", "", !a.TieredApprovals && r.DirectRequest()
	case "memory_view", "memory_search", "read_file", "list_files":
		return "", "", !a.TieredApprovals
	case "memory_write", "memory_append":
		p := call.MemoryPreview
		if a.TieredApprovals && (p == nil || !strings.HasPrefix(p.Path, MemoryScopeChat+"/")) {
			return "", "", false
		}
		if r.Source != "slack" || strings.HasPrefix(r.ChannelID, "D") ||
			!a.AllowsChannel(r.ChannelID) || !a.AllowsMember(reviewer) || p == nil || p.Version == "" {
			return "", "", false
		}
		kind, change, err := memory.ParseChange(call.ToolName, call.Arguments)
		if err == nil {
			return p.slackAddition(call.ToolName, kind, change, p.Version == newMemoryVersion)
		}
	}
	return "", "", false
}

// A DM has its own capability and delivery receipt. For a private-only request
// the original and DM point to the same physical message.
type imApprovalDM struct {
	bun.BaseModel `bun:"table:im_approval_dms,alias:ad"`

	OutboundID string `bun:"outbound_id,pk,type:uuid"`
	OriginalID string `bun:"original_id,type:uuid"`
	Token      string `json:"-"`
	Buttons    bool
}

func insertApprovalDM(ctx context.Context, tx bun.Tx, r *IMRun, original *IMOutbound) error {
	card := original.Approval
	if card.DMText == "" {
		return nil
	}
	var reviewer imDMApprover
	if err := tx.NewSelect().Model(&reviewer).Where("account_id=?", r.AccountID).Scan(ctx); err != nil {
		return err
	}
	if !r.CanNotifyDM(reviewer.UserID) {
		return ErrIMAccess
	}
	// Resolve the DM through Slack after settlement. No network call may
	// delay the original notice or hold a database transaction.
	post := &IMOutbound{Kind: "approval_dm", Text: card.DMText, UserID: reviewer.UserID,
		AccountID: r.AccountID, RunID: r.ID, SessionID: r.SessionID, Pause: r.Pause, Part: original.Part, Parts: original.Parts}
	if err := insertPost(ctx, tx, post); err != nil {
		return err
	}
	_, err := tx.NewInsert().Model(&imApprovalDM{OutboundID: post.ID, OriginalID: original.ID, Token: NewTriggerSecret(), Buttons: card.DMButtons}).Exec(ctx)
	return err
}

func insertPrivateReview(ctx context.Context, tx bun.Tx, r *IMRun, p *IMOutbound) error {
	var a IMAccount
	if err := selectAccounts(tx, &a).Where("im_accounts.id=?", r.AccountID).Scan(ctx); err != nil {
		return err
	}
	if !r.PrivateReview(&a) || a.Version != r.Version || p.Approval == nil ||
		p.Approval.ApprovalID == "" || p.Approval.CallID == "" || p.Kind != "approval_dm" {
		return ErrIMAccess
	}
	p.AccountID, p.SessionID, p.RunID, p.UserID = a.ID, r.SessionID, r.ID, a.DMApprover
	if err := insertPost(ctx, tx, p); err != nil {
		return err
	}
	card := p.Approval
	card.AccountID, card.TeamID, card.AppID, card.Version = a.ID, a.TeamID, a.AppID, a.Version
	card.SessionID, card.SessionGen, card.RunID, card.Pause = r.SessionID, r.SessionGen, r.ID, p.Pause
	card.OutboundID, card.Token, card.Status = p.ID, NewTriggerSecret(), "pending"
	if _, err := tx.NewInsert().Model(card).Exec(ctx); err != nil {
		return err
	}
	_, err := tx.NewInsert().Model(&imApprovalDM{OutboundID: p.ID, OriginalID: p.ID, Token: NewTriggerSecret(), Buttons: card.DMButtons}).Exec(ctx)
	return err
}

func deleteApprovalDMs(ctx context.Context, tx bun.Tx, field, id string) error {
	posts := tx.NewSelect().Model((*IMOutbound)(nil)).Column("id").Where("?=? AND kind='approval_dm'", bun.Ident(field), id)
	_, err := tx.NewDelete().Model((*imApprovalDM)(nil)).Where("outbound_id IN (?)", posts).Exec(ctx)
	return err
}

// DMApprovalForPost reloads the exact call behind a button at send time.
// Independent proposals and notices without buttons have no paused call.
func (s *IMStore) DMApprovalForPost(ctx context.Context, p *IMOutbound) (string, *PendingToolCall, error) {
	var dm imApprovalDM
	var pending PendingApproval
	var approvalID, callID string
	err := s.db.NewSelect().Model(&dm).
		ColumnExpr("ad.token, ad.buttons, ia.approval_id, ia.call_id, pa.tool_calls").
		Join("JOIN im_approvals ia ON ia.outbound_id=ad.original_id").
		Join("LEFT JOIN pending_approvals pa ON pa.run_id=ia.run_id AND pa.session_id=ia.session_id AND ia.pause>0 AND ad.buttons").
		Where("ad.outbound_id=? AND ia.account_id=? AND ia.run_id=? AND ia.pause=? AND ia.status='pending'", p.ID, p.AccountID, p.RunID, p.Pause).
		Where("ia.session_id=?", p.SessionID).
		Scan(ctx, &dm.Token, &dm.Buttons, &approvalID, &callID, &pending.ToolCalls)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, ErrNotFound
	}
	if err != nil || !dm.Buttons {
		return "", nil, err
	}
	if p.Pause == 0 {
		return dm.Token, nil, nil
	}
	_, call, err := matchCall([]PendingApproval{pending}, callID)
	if err != nil || call.ApprovalID != approvalID {
		return "", nil, ErrNotFound
	}
	return dm.Token, call, nil
}

// Check the recipient again under the same installation lock as the claim.
// A recipient need not have permission to ask questions, or to see the source DM.
func dmApprovalForClick(ctx context.Context, db bun.IDB, a *IMAccount, in *IMInbound) (*IMApproval, error) {
	var card IMApproval
	var receipt struct{ Status, PostedTS string }
	err := db.NewSelect().Model((*imApprovalDM)(nil)).
		ColumnExpr("p.status, p.posted_ts, ad.original_id").
		Join("JOIN im_outbound p ON p.id=ad.outbound_id AND p.kind='approval_dm'").
		Join("JOIN im_approvals ia ON ia.outbound_id=ad.original_id AND ia.account_id=p.account_id AND ia.run_id=p.run_id AND ia.session_id=p.session_id AND ia.pause=p.pause").
		Join("JOIN im_dm_approvers d ON d.account_id=p.account_id AND d.user_id=p.user_id").
		Where("ia.status='pending' AND ia.version=? AND ia.team_id=? AND ia.app_id=?", a.Version, a.TeamID, a.AppID).
		Where("(ad.original_id<>ad.outbound_id OR EXISTS (SELECT 1 FROM im_unified_reviewers u WHERE u.account_id=p.account_id AND u.user_id=p.user_id))").
		Where("ad.token=? AND ad.buttons AND p.account_id=? AND p.user_id=? AND p.channel_id=? AND p.thread_ts=''",
			in.ActionValue, a.ID, in.UserID, in.ChannelID).
		Scan(ctx, &receipt.Status, &receipt.PostedTS, &card.OutboundID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if receipt.Status == "sending" || receipt.Status == "unknown" {
		return nil, ErrIMConflict
	}
	if receipt.Status != "posted" || receipt.PostedTS != in.MessageTS {
		return nil, ErrIMAccess
	}
	err = db.NewSelect().Model(&card).
		Where("outbound_id=? AND account_id=? AND team_id=? AND app_id=? AND version=? AND status='pending'",
			card.OutboundID, a.ID, a.TeamID, a.AppID, a.Version).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &card, err
}

// An approval in the same DM is a separate root for the reviewer themself.
func validReviewAudience(r *IMRun, user, channel string) bool {
	if r.CanNotifyDM(user) {
		return r.ChannelID != channel
	}
	if !r.privateReviewFor(user) {
		return false
	}
	return !strings.HasPrefix(r.ChannelID, "D") || (r.Initiator == user) == (channel == r.ChannelID)
}

func checkReviewSend(ctx context.Context, tx bun.Tx, a *IMAccount, r *IMRun, p *IMOutbound) error {
	if r.Version != a.Version || !validReviewAudience(r, p.UserID, p.ChannelID) {
		return ErrIMAccess
	}
	var card IMApproval
	err := tx.NewSelect().Model(&card).
		Join("JOIN im_approval_dms ad ON ad.original_id=ia.outbound_id").
		Where("ad.outbound_id=? AND ia.account_id=? AND ia.run_id=? AND ia.pause=?", p.ID, a.ID, r.ID, p.Pause).
		Where("ia.status='pending' AND ia.version=? AND ia.team_id=? AND ia.app_id=? AND ia.session_gen=?", a.Version, a.TeamID, a.AppID, r.SessionGen).
		Where("(ad.original_id<>ad.outbound_id OR EXISTS (SELECT 1 FROM im_unified_reviewers u WHERE u.account_id=ia.account_id AND u.user_id=?))", p.UserID).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if card.MemoryReview() {
		if r.Status != "completed" || !a.AllowsMember(p.UserID) {
			return ErrIMAccess
		}
		_, err := reviewProposal(ctx, tx, a.OwnerID, card.ApprovalID, r.ID)
		return err
	}
	if r.Status != "paused" || r.Pause != p.Pause {
		return ErrIMAccess
	}
	return nil
}

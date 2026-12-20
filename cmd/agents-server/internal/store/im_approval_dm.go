package store

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"

	"github.com/uptrace/bun"
)

// Private requests have a separate, explicit reviewer. An installation's
// existing channel approvers never inherit access to other members' DMs.
type imDMApprover struct {
	bun.BaseModel `bun:"table:im_dm_approvers"`

	AccountID string `bun:"account_id,pk,type:uuid"`
	UserID    string
}

var dmApproverID = regexp.MustCompile(`^[UW][A-Z0-9]{1,63}$`)

func saveDMApprover(ctx context.Context, tx bun.Tx, a *IMAccount) error {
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

// imApprovalDM is a second receipt for one IMApproval. Each audience gets
// its own capability and edit acknowledgement. Only the original has a decision.
type imApprovalDM struct {
	bun.BaseModel `bun:"table:im_approval_dms,alias:ad"`

	OutboundID string `bun:"outbound_id,pk,type:uuid"`
	OriginalID string `bun:"original_id,type:uuid"`
	Token      string `json:"-"`
	Buttons    bool
	Updated    bool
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

func deleteApprovalDMs(ctx context.Context, tx bun.Tx, field, id string) error {
	posts := tx.NewSelect().Model((*IMOutbound)(nil)).Column("id").Where("?=? AND kind='approval_dm'", bun.Ident(field), id)
	_, err := tx.NewDelete().Model((*imApprovalDM)(nil)).Where("outbound_id IN (?)", posts).Exec(ctx)
	return err
}

func (s *IMStore) dmApprovalToken(ctx context.Context, p *IMOutbound) (string, error) {
	var dm imApprovalDM
	err := s.db.NewSelect().Model(&dm).
		Join("JOIN im_approvals ia ON ia.outbound_id=ad.original_id").
		Where("ad.outbound_id=? AND ia.account_id=? AND ia.run_id=? AND ia.pause=? AND ia.status='pending'", p.ID, p.AccountID, p.RunID, p.Pause).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil || !dm.Buttons {
		return "", err
	}
	return dm.Token, nil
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

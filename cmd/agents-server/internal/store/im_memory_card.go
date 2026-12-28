package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/agents/memory"
)

// SlackPreview includes an entire new note or appended text. Never forward the
// existing file, a partial diff or a path for a workbench-only change.
func (p *IMMemoryProposal) SlackPreview() (path, text string, ok bool) {
	if p.Change.Expected == nil {
		return "", "", false
	}
	return p.Preview.slackAddition(p.ToolName, p.Scope.Mount(), p.Change, len(p.Change.Expected) == 0)
}

func (p *MemoryPreview) slackAddition(tool, kind string, c memory.Change, newFile bool) (path, text string, ok bool) {
	if p.Error != "" || p.Path != kind+"/"+c.Key || (kind != MemoryScopeChat && kind != MemoryScopeSession && kind != MemoryScopeAgent) ||
		c.Key == "" || strings.TrimSpace(c.Text) == "" || utf8.RuneCountInString(c.Key) > 200 || utf8.RuneCountInString(c.Text) > 1800 ||
		strings.ContainsAny(c.Key, "\r\n\t") || strings.IndexFunc(c.Key+c.Text, func(r rune) bool {
		return unicode.Is(unicode.Cf, r) || unicode.IsControl(r) && r != '\n' && r != '\t'
	}) >= 0 {
		return "", "", false
	}
	switch {
	case tool == "memory_write" && c.Op == "write" && newFile && p.Before == "" && p.After == c.Text:
	case tool == "memory_append" && c.Op == "append" && p.After == p.Before+c.Text:
	default:
		return "", "", false
	}
	return p.Path, c.Text, true
}

func reviewProposal(ctx context.Context, db bun.IDB, owner, id, runID string) (*IMMemoryProposal, error) {
	var p IMMemoryProposal
	q := reviewableMemory(db, &p, owner).ColumnExpr("mp.*, l.id AS place_id").Where("mp.id=?", id)
	if runID != "" {
		q = q.Where("mp.run_id=?", runID)
	}
	err := q.Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &p, err
}

// QueueMemoryReviews runs after delivery. A failed DM never rolls back a reply
// receipt or prevents the owner from deciding in the workbench.
func (s *IMStore) QueueMemoryReviews(ctx context.Context, a *IMAccount) error {
	if !a.UnifiedApprovals || !a.AllowsMember(a.DMApprover) || a.ResponseMode != "active" {
		return nil
	}
	var rows []IMMemoryProposal
	err := reviewableMemory(s.db, &rows, a.OwnerID).Where("mp.account_id=? AND mp.version=?", a.ID, a.Version).
		Where("NOT EXISTS (SELECT 1 FROM im_approvals ia WHERE ia.run_id=mp.run_id AND ia.pause=0 AND ia.call_id=mp.call_id)").
		OrderExpr("mp.created_at,mp.id").Limit(10).Scan(ctx)
	if err != nil {
		return err
	}
	for i := range rows {
		p := &rows[i]
		err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if err := p.checkRun(ctx, tx, a.OwnerID, "completed"); err != nil {
				return err
			}
			if err := lockRow(ctx, tx, p, "id=?", p.ID); err != nil {
				return err
			}
			var r IMRun
			if err := shareRow(ctx, tx, &r, "id=?", p.RunID); err != nil {
				return err
			}
			exists, err := tx.NewSelect().Model((*IMApproval)(nil)).Where("run_id=? AND pause=0 AND call_id=?", p.RunID, p.CallID).Exists(ctx)
			if err != nil || exists || !time.Now().Before(p.ExpiresAt) {
				return err
			}
			var part int
			if err := tx.NewSelect().Model((*IMOutbound)(nil)).ColumnExpr("COALESCE(MAX(part),0)+1").
				Where("run_id=? AND kind='approval_dm' AND pause=0", r.ID).Scan(ctx, &part); err != nil {
				return err
			}
			path, _, buttons := p.SlackPreview()
			if a.TieredApprovals && !strings.HasPrefix(path, MemoryScopeChat+"/") {
				buttons = false
			}
			post := &IMOutbound{Kind: "approval_dm", Text: "Memory review", Part: part, Parts: part,
				Approval: &IMApproval{ApprovalID: p.ID, CallID: p.CallID, DMButtons: buttons}}
			return insertPrivateReview(ctx, tx, &r, post)
		})
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	return nil
}

// MemoryReviewForPost never exposes the preview through delivery history.
func (s *IMStore) MemoryReviewForPost(ctx context.Context, a *IMAccount, post *IMOutbound) (*IMMemoryProposal, error) {
	if !a.UnifiedApprovals || post.UserID != a.DMApprover || !a.AllowsMember(post.UserID) || post.Kind != "approval_dm" || post.Pause != 0 {
		return nil, ErrIMAccess
	}
	var card IMApproval
	err := s.db.NewSelect().Model(&card).Where("outbound_id=? AND account_id=? AND version=? AND run_id=? AND pause=0 AND status='pending'", post.ID, a.ID, a.Version, post.RunID).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return reviewProposal(ctx, s.db, a.OwnerID, card.ApprovalID, post.RunID)
}

func (s *IMStore) expireMemoryCards(ctx context.Context, account string) error {
	now := time.Now().UTC()
	res, err := s.db.NewUpdate().Model((*IMApproval)(nil)).Set("status='expired'").Set("decided_at=?", now).
		Where("account_id=? AND pause=0 AND status='pending'", account).
		Where("NOT EXISTS (SELECT 1 FROM im_memory_proposals mp JOIN sessions s ON s.id=mp.session_id WHERE mp.run_id=ia.run_id AND mp.call_id=ia.call_id AND s.gen=ia.session_gen AND mp.expires_at>?)", now).Exec(ctx)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return nil
	}
	_, err = s.db.NewUpdate().Model((*IMOutbound)(nil)).Set("status='cancelled'").Set("version=version+1").
		Where("account_id=? AND kind='approval_dm' AND pause=0 AND status IN ('pending','failed')", account).
		Where("id IN (SELECT outbound_id FROM im_approvals WHERE account_id=? AND pause=0 AND status='expired')", account).Exec(ctx)
	return err
}

// DecideSlackMemory uses the same atomic claim and version check as the owner.
func (s *IMStore) DecideSlackMemory(ctx context.Context, a *IMAccount, card *IMApproval, in *IMInbound, approve bool) error {
	if !card.MemoryReview() || !isDMApproval(in) || !a.UnifiedApprovals || in.UserID != a.DMApprover || !a.AllowsMember(in.UserID) {
		return ErrIMAccess
	}
	return s.decideMemory(ctx, a.OwnerID, card.ApprovalID, approve, in.MemoryTarget(), in)
}

func (p *IMMemoryProposal) decideCard(ctx context.Context, tx bun.Tx, owner string, approve bool, in *IMInbound) error {
	actor := owner
	if in != nil {
		var a IMAccount
		if err := selectAccounts(tx, &a).Where("im_accounts.id=?", p.AccountID).Scan(ctx); err != nil {
			return err
		}
		card, err := approvalForClick(ctx, tx, &a, in)
		if err != nil {
			return err
		}
		if a.TieredApprovals && (in.MemoryTarget() == MemoryScopeAgent || p.Scope.Mount() != MemoryScopeChat) {
			return ErrIMAccess
		}
		if _, _, ok := p.SlackPreview(); !ok || !card.MemoryReview() || !isDMApproval(in) || !a.UnifiedApprovals ||
			a.DMApprover != in.UserID || !a.AllowsMember(in.UserID) || card.ApprovalID != p.ID || card.CallID != p.CallID ||
			card.RunID != p.RunID || card.SessionID != p.SessionID {
			return ErrIMAccess
		}
		if err := consumeClick(ctx, tx, in, p.SessionID, p.RunID, approve); err != nil {
			return err
		}
		actor = in.UserID
	}
	status := "rejected"
	if approve {
		status = "approved"
	}
	res, err := tx.NewUpdate().Model((*IMApproval)(nil)).Set("status=?", status).Set("decided_at=?", time.Now().UTC()).Set("decided_by=?", actor).
		Where("run_id=? AND pause=0 AND call_id=? AND approval_id=? AND status='pending'", p.RunID, p.CallID, p.ID).Exec(ctx)
	if err != nil {
		return err
	}
	if in != nil {
		if err := requireRows(res); err != nil {
			return err
		}
	}
	_, err = tx.NewUpdate().Model((*IMOutbound)(nil)).Set("status='cancelled'").Set("version=version+1").
		Where("run_id=? AND kind='approval_dm' AND pause=0 AND status IN ('pending','failed')", p.RunID).
		Where("id IN (SELECT outbound_id FROM im_approvals WHERE run_id=? AND pause=0 AND approval_id=?)", p.RunID, p.ID).Exec(ctx)
	return err
}

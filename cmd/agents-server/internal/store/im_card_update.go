package store

import (
	"context"
	"strings"

	"github.com/uptrace/bun"
)

// IMCardUpdate retains only the destination of a verified Slack card and
// the state needed to replace it. It never contains a preview or button token.
type IMCardUpdate struct {
	bun.BaseModel `bun:"table:im_card_updates,alias:cu"`

	OutboundID string `bun:"outbound_id,pk,type:uuid"`
	OriginalID string `bun:"original_id,type:uuid,nullzero"`
	AccountID  string `bun:"account_id,type:uuid"`
	TeamID     string
	AppID      string
	ChannelID  string
	UserID     string
	PostedTS   string
	Direct     bool
	Memory     bool
	Status     string `bun:"status,nullzero"`
}

// The delivery receipt and the decision can arrive in either order.
// An unverified operator timestamp never authorizes a channel edit.
func trackCard(ctx context.Context, tx bun.Tx, outbound string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO im_card_updates
		(outbound_id, original_id, account_id, team_id, app_id, channel_id, user_id, posted_ts, direct, memory)
		SELECT p.id, ia.outbound_id, ia.account_id, ia.team_id, ia.app_id, p.channel_id, p.user_id,
		       p.posted_ts, p.kind='approval_dm', ia.pause=0
		FROM im_outbound p
		LEFT JOIN im_approval_dms ad ON ad.outbound_id=p.id
		JOIN im_approvals ia ON ia.outbound_id=COALESCE(ad.original_id,p.id) AND ia.account_id=p.account_id
		WHERE p.id=? AND p.status='posted' AND p.posted_ts<>''
		AND ((p.kind='approval' AND p.error<>'confirmed') OR (p.kind='approval_dm' AND ad.outbound_id IS NOT NULL))`, outbound)
	return err
}

// Freeze the final decision before deleting its source. An undecided
// proposal loses its authority with the session.
func detachCardUpdates(ctx context.Context, tx bun.Tx, session string) error {
	_, err := tx.ExecContext(ctx, `UPDATE im_card_updates SET original_id=NULL,
		status=(SELECT CASE WHEN ia.status='pending' THEN 'expired' ELSE ia.status END
		        FROM im_approvals ia WHERE ia.outbound_id=im_card_updates.original_id)
		WHERE original_id IN (SELECT outbound_id FROM im_approvals WHERE session_id=?)`, session)
	return err
}

// The reviewer confirms the decision. The requester's DM waits for the write.
const cardStatus = `CASE WHEN cu.direct AND ia.status IN ('saving','saved','unchanged') THEN 'approved'
	WHEN ia.status='saving' THEN NULL ELSE COALESCE(NULLIF(ia.status,'pending'),cu.status) END`

// CardUpdates selects only confirmed destinations on this installation.
func (s *IMStore) CardUpdates(ctx context.Context, a *IMAccount) ([]IMCardUpdate, error) {
	if err := s.expireMemoryCards(ctx, a.ID); err != nil {
		return nil, err
	}
	var rows []IMCardUpdate
	err := s.db.NewSelect().Model(&rows).
		ColumnExpr("cu.outbound_id, cu.original_id, cu.account_id, cu.team_id, cu.app_id, cu.channel_id, cu.user_id, cu.posted_ts, cu.direct, cu.memory, "+cardStatus+" AS status").
		Join("LEFT JOIN im_approvals ia ON ia.outbound_id=cu.original_id AND ia.account_id=cu.account_id").
		Where("cu.account_id=? AND cu.team_id=? AND cu.app_id=?", a.ID, a.TeamID, a.AppID).
		Where(cardStatus + " IS NOT NULL").
		OrderExpr("ia.decided_at, cu.outbound_id").Scan(ctx)
	return rows, err
}

// CardUpdated acknowledges an idempotent edit, including after session deletion.
func (s *IMStore) CardUpdated(ctx context.Context, u IMCardUpdate) error {
	if u.OriginalID != "" && strings.HasPrefix(u.Status, "request_") {
		// Keep the verified destination for the final decision.
		_, err := s.db.NewUpdate().Model(&u).WherePK().Set("status=NULL").
			Where("original_id=? AND status=?", u.OriginalID, u.Status).Exec(ctx)
		return err
	}
	q := s.db.NewDelete().Model(&u).WherePK().
		Where("account_id=? AND team_id=? AND app_id=? AND channel_id=? AND posted_ts=?", u.AccountID, u.TeamID, u.AppID, u.ChannelID, u.PostedTS)
	if strings.HasPrefix(u.Status, "request_") {
		// An earlier acknowledgement must not consume a more recent decision.
		q = q.Where("status=?", u.Status)
	}
	_, err := q.Exec(ctx)
	return err
}

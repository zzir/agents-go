package store

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/schema"
)

const automaticLifetime = 5 * time.Minute

// The receipt heartbeat and settlement time are independent of the promotion budget.
type imAutomaticPromotion struct {
	bun.BaseModel `bun:"table:im_automatic_promotions"`
	InboundID     string `bun:"inbound_id,pk,type:uuid"`
	AccountID     string `bun:"account_id,type:uuid"`
	ChannelID     string `bun:"channel_id"`
	PromotedAt    time.Time
}

// Compare decimal Slack timestamps without floating-point casts. Compare the
// width of the seconds first, then the digits without trailing fractional zeros.
func imTSOrder(v any) schema.QueryWithArgs {
	return bun.SafeQuery("(length(rtrim(?, '0123456789')), rtrim(?, '0'))", v, v)
}

func expireAutomatic(ctx context.Context, db bun.IDB, account string, now time.Time) error {
	q := db.NewUpdate().Model((*IMInbound)(nil)).
		Set("status='rejected'").Set("reason='expired'").Set("text=''").Set("files=NULL").Set("updated_at=?", now).
		Where("event_type IN ('candidate','automatic') AND status IN ('received','queued') AND created_at<=?", now.Add(-automaticLifetime))
	if account != "" {
		q = q.Where("account_id=?", account)
	}
	_, err := q.Exec(ctx)
	return err
}

// Automatic messages are never explicit Slack requests or peer authorizations.
func (in *IMInbound) Automatic() bool {
	return in.EventType == "candidate" || in.EventType == "automatic"
}

// SlackTime returns the event time. Native stops and button actions include
// the validated event timestamp as the final part of their receipt key.
func (in *IMInbound) SlackTime() time.Time {
	seconds, fraction, _ := strings.Cut(in.TS[strings.LastIndexByte(in.TS, ':')+1:], ".")
	sec, _ := strconv.ParseInt(seconds, 10, 64)
	us, _ := strconv.ParseInt((fraction + "000000")[:6], 10, 64)
	return time.Unix(sec, us*1000).UTC()
}

// Participated checks for a confirmed reply. Passive mode only recognizes
// replies to human mentions, excluding automatic, peer and scheduled posts.
func (s *IMStore) Participated(ctx context.Context, in *IMInbound, requireMention bool) (bool, error) {
	return s.participation(in, requireMention, false).Exists(ctx)
}

// MayFollowMention admits a bounded candidate while Slack's send receipt is
// outstanding. Only Participated can authorize classification after delivery.
func (s *IMStore) MayFollowMention(ctx context.Context, in *IMInbound) (bool, error) {
	return s.participation(in, true, true).Exists(ctx)
}

func (s *IMStore) participation(in *IMInbound, requireMention, waitForReceipt bool) *bun.SelectQuery {
	// A confirmed file share can lack a Slack timestamp. In that case use
	// the time the share was confirmed as the earliest safe invitation.
	q := s.db.NewSelect().Model((*IMRun)(nil)).
		Join("JOIN im_outbound AS p ON p.run_id=im_runs.id").
		Join("JOIN im_conversations AS c ON c.session_id=im_runs.session_id").
		Where("im_runs.account_id=? AND im_runs.channel_id=? AND im_runs.thread_ts=?", in.AccountID, in.ChannelID, in.ThreadTS).
		Where("p.kind='reply'").
		WhereGroup(" AND ", func(q *bun.SelectQuery) *bun.SelectQuery {
			q = q.Where("p.status='posted' AND ((p.posted_ts<>'' AND ? < ?) OR (p.posted_ts='' AND p.updated_at<?))", imTSOrder(bun.Ident("p.posted_ts")), imTSOrder(in.TS), in.SlackTime())
			if waitForReceipt {
				q = q.WhereOr("p.status IN ('sending','unknown') AND ? < ?", imTSOrder(bun.Ident("im_runs.generation")), imTSOrder(in.TS))
			}
			return q
		})
	if requireMention {
		q = q.Where("im_runs.source='slack' AND NOT im_runs.proactive AND im_runs.initiator<>'' AND im_runs.generation<>''")
	}
	return q
}

// CandidatePending guards against a stale queue snapshot after another worker
// finishes a decision or an administrator pauses proactive replies.
func (s *IMStore) CandidatePending(ctx context.Context, in *IMInbound) (bool, error) {
	return s.db.NewSelect().Model((*IMInbound)(nil)).
		Where("id=? AND event_type='candidate' AND status='received' AND created_at>?", in.ID, time.Now().UTC().Add(-automaticLifetime)).Exists(ctx)
}

// Superseded follows Slack message time even on retried callbacks. Only an
// authorized human mention receives a generation in Attach.
func (s *IMStore) Superseded(ctx context.Context, in *IMInbound) (bool, error) {
	return s.db.NewSelect().Model((*IMInbound)(nil)).
		Where("account_id=? AND channel_id=? AND thread_ts=?", in.AccountID, in.ChannelID, in.ThreadTS).
		Where("? > ?", imTSOrder(bun.Ident("ts")), imTSOrder(in.TS)).
		Where("(event_type IN ('candidate','automatic') AND user_id=?) OR (event_type='message' AND generation<>'' AND bot_id='' AND NOT dm)", in.UserID).
		Exists(ctx)
}

// ThreadMuted honors a stop across reconnects until a later completed mention.
func (s *IMStore) ThreadMuted(ctx context.Context, in *IMInbound) (bool, error) {
	var events []IMInbound
	err := s.db.NewSelect().Model(&events).Column("ts", "reason").
		Where("account_id=? AND channel_id=? AND thread_ts=? AND bot_id=''", in.AccountID, in.ChannelID, in.ThreadTS).
		Where("reason='thread muted' OR (event_type='message' AND status='completed')").
		Scan(ctx)
	if err != nil {
		return false, err
	}
	var last time.Time
	var muted bool
	for i := range events {
		at := events[i].SlackTime()
		stop := events[i].Reason == "thread muted"
		if at.After(last) || (stop && at.Equal(last)) {
			last, muted = at, stop
		}
	}
	return muted, nil
}

// PromoteCandidate persists a positive decision before the normal ordered drain.
// The installation lock serializes the per-channel budget and version fence.
func (s *IMStore) PromoteCandidate(ctx context.Context, in *IMInbound) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := lockInstallation(ctx, tx, in.AccountID, in.Version); err != nil {
			return err
		}
		now := time.Now().UTC()
		n, err := tx.NewSelect().Model((*imAutomaticPromotion)(nil)).
			Where("account_id=? AND channel_id=? AND promoted_at>?", in.AccountID, in.ChannelID, now.Add(-time.Minute)).Count(ctx)
		if err != nil {
			return err
		}
		q := tx.NewUpdate().Model((*IMInbound)(nil)).Set("updated_at=?", now).
			Where("id=? AND account_id=? AND version=? AND event_type='candidate' AND status='received'", in.ID, in.AccountID, in.Version).
			Where("created_at>?", now.Add(-automaticLifetime))
		if n >= 6 {
			q = q.Set("status='rejected'").Set("reason='automatic reply limit'").Set("text=''").Set("files=NULL")
		} else {
			q = q.Set("event_type='automatic'")
		}
		res, err := q.Exec(ctx)
		if err != nil {
			return err
		}
		if err := requireRows(res); err != nil || n >= 6 {
			return err
		}
		_, err = tx.NewInsert().Model(&imAutomaticPromotion{
			InboundID: in.ID, AccountID: in.AccountID, ChannelID: in.ChannelID, PromotedAt: now,
		}).Exec(ctx)
		return err
	})
}

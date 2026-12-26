package store

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/uptrace/bun"
)

// IMRelay shares a generation across one owner's installations in a thread.
type IMRelay struct {
	bun.BaseModel `bun:"table:im_relays,alias:im_relays"`
	OwnerID       string `bun:"owner_id,pk,type:uuid"`
	TeamID        string `bun:",pk"`
	ChannelID     string `bun:",pk"`
	ThreadTS      string `bun:",pk"`
	Generation    string
	Hops          int
	Stopped       bool
	StopRunID     string `bun:"stop_run_id"`
	UpdatedAt     time.Time
}

func (a *IMAccount) peerQuery(db bun.IDB, rows any) *bun.SelectQuery {
	return db.NewSelect().Model(rows).Where("owner_id=? AND team_id=? AND team_id<>'' AND id<>?", a.OwnerID, a.TeamID, a.ID)
}

// PeerAccounts scopes even alias resolution to the connection owner's workspace.
func (s *IMStore) PeerAccounts(ctx context.Context, a *IMAccount) ([]IMAccount, error) {
	var rows []IMAccount
	err := a.peerQuery(s.db, &rows).
		ExcludeColumn("bot_token", "app_token", "instructions").OrderExpr("name ASC").Scan(ctx)
	return rows, err
}

func (a *IMAccount) checkPeers(ctx context.Context, tx bun.Tx, ids StringList) error {
	if len(ids) == 0 {
		return nil
	}
	for _, id := range ids {
		if !IsID(id) {
			return ErrIMAccess
		}
	}
	n, err := a.peerQuery(tx, (*IMAccount)(nil)).Where("id IN (?)", bun.List(ids)).Count(ctx)
	if err != nil {
		return err
	}
	if n != int64(len(ids)) {
		return ErrIMAccess
	}
	return nil
}

// The original human message timestamp identifies its generation, including
// a single post addressed to several installations. A late request can run
// but cannot roll back this high-water mark or reactivate a stopped chain.
func startRelay(ctx context.Context, tx bun.Tx, a *IMAccount, channel, root, gen string) error {
	r := &IMRelay{OwnerID: a.OwnerID, TeamID: a.TeamID, ChannelID: channel, ThreadTS: root, Generation: gen, UpdatedAt: time.Now().UTC()}
	_, err := tx.NewInsert().Model(r).On("CONFLICT (owner_id,team_id,channel_id,thread_ts) DO UPDATE").
		Set("generation=EXCLUDED.generation").Set("hops=0").Set("stopped=FALSE").Set("stop_run_id=''").Set("updated_at=EXCLUDED.updated_at").
		Where("im_relays.generation < EXCLUDED.generation").Exec(ctx)
	return err
}

// Relay returns the owner's current generation in this workspace and thread.
func (s *IMStore) Relay(ctx context.Context, a *IMAccount, channel, root string) (*IMRelay, error) {
	var r IMRelay
	err := s.db.NewSelect().Model(&r).Where("owner_id=? AND team_id=? AND channel_id=? AND thread_ts=?", a.OwnerID, a.TeamID, channel, root).Scan(ctx)
	return &r, err
}

// ErrIMRelay rejects stale, stopped, unauthorized or over-budget relays.
var ErrIMRelay = errors.New("slack relay unavailable")

// Each accepted bot mention consumes one shared slot, in the transaction
// changing its receipt from received to queued.
func enterRelay(ctx context.Context, tx bun.Tx, a *IMAccount, in *IMInbound) error {
	if in.DM || in.EventType != "message" {
		return nil
	}
	if in.BotID == "" {
		in.Generation = in.TS
		return startRelay(ctx, tx, a, in.ChannelID, in.ThreadTS, in.TS)
	}
	if in.Generation == "" || in.ParentID == "" || !slices.Contains(a.Peers, in.SenderID) {
		return ErrIMRelay
	}
	if in.Status == "queued" {
		return nil
	}
	res, err := tx.NewUpdate().Model((*IMRelay)(nil)).Set("hops=hops+1").Set("updated_at=?", time.Now().UTC()).
		Where("owner_id=? AND team_id=? AND channel_id=? AND thread_ts=? AND generation=? AND NOT stopped AND hops<?", a.OwnerID, a.TeamID, in.ChannelID, in.ThreadTS, in.Generation, in.RelayLimit).Exec(ctx)
	if err != nil {
		return err
	}
	if requireRows(res) != nil {
		return ErrIMRelay
	}
	return nil
}

// PeerPost correlates an event only to an addressed, final, physical post.
// An event can arrive before the sender records its HTTP response.
func (s *IMStore) PeerPost(ctx context.Context, sender string, in *IMInbound) (*IMOutbound, error) {
	var rows []IMOutbound
	err := s.db.NewSelect().Model(&rows).Where("account_id=? AND channel_id=? AND (thread_ts=? OR (root AND thread_ts='' AND ?=?)) AND kind='reply' AND part=parts", sender, in.ChannelID, in.ThreadTS, in.ThreadTS, in.TS).
		Where("((status='posted' AND posted_ts=?) OR status IN ('unknown','sending'))", in.TS).Scan(ctx)
	if err != nil {
		return nil, err
	}
	pending := false
	for _, p := range rows {
		if !slices.Contains(p.Targets, in.AccountID) {
			continue
		}
		if p.Status == "posted" {
			return &p, nil
		}
		pending = true
	}
	if pending {
		return nil, ErrIMConflict
	}
	return nil, ErrIMRelay
}

// StopRelay invalidates queued and running peer work. The target may itself
// be a human request. Other independent human requests keep their replies.
func (s *IMStore) StopRelay(ctx context.Context, r *IMRun) ([]IMRun, error) {
	var peers []IMRun
	if r.Generation == "" || r.Destination != "thread" {
		return nil, nil
	}
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var a IMAccount
		if err := tx.NewSelect().Model(&a).Where("id=?", r.AccountID).Scan(ctx); err != nil {
			return err
		}
		res, err := tx.NewUpdate().Model((*IMRelay)(nil)).Set("stopped=TRUE").Set("stop_run_id=?", r.ID).Set("updated_at=?", time.Now().UTC()).
			Where("owner_id=? AND team_id=? AND channel_id=? AND thread_ts=? AND generation=? AND NOT stopped", a.OwnerID, a.TeamID, r.ChannelID, r.ThreadTS, r.Generation).Exec(ctx)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		accounts := tx.NewSelect().Model((*IMAccount)(nil)).Column("id").Where("owner_id=? AND team_id=?", a.OwnerID, a.TeamID)
		filter := "account_id IN (?) AND channel_id=? AND thread_ts=? AND generation=?"
		if _, err := tx.NewUpdate().Model((*IMInbound)(nil)).Set("status='cancelled'").Set("updated_at=?", time.Now().UTC()).Set("text=''").Set("files=NULL").Where(filter, accounts, r.ChannelID, r.ThreadTS, r.Generation).Where("bot_id<>'' AND status IN ('queued','received')").Exec(ctx); err != nil {
			return err
		}
		return tx.NewSelect().Model(&peers).Where(filter, accounts, r.ChannelID, r.ThreadTS, r.Generation).Where("source='peer' AND id<>? AND status IN ('running','paused')", r.ID).Scan(ctx)
	})
	return peers, err
}

// StaleStops returns only stop buttons with server-verified message IDs.
func (s *IMStore) StaleStops(ctx context.Context, account string) ([]IMOutbound, error) {
	var out []IMOutbound
	err := s.db.NewSelect().Model(&out).ColumnExpr("im_outbound.*").Join("JOIN im_runs AS r ON r.id=im_outbound.run_id").
		Where("im_outbound.account_id=? AND im_outbound.kind='stop' AND im_outbound.status='posted' AND im_outbound.stop_token<>'' AND im_outbound.error<>'confirmed'", account).
		Where("r.status<>'running' OR r.pause<>im_outbound.pause").Limit(20).Scan(ctx)
	return out, err
}

// RetireStop drops a token once the remote button has been removed.
func (s *IMStore) RetireStop(ctx context.Context, p IMOutbound) error {
	_, err := s.db.NewUpdate().Model((*IMOutbound)(nil)).Set("stop_token=''").Where("id=? AND version=? AND kind='stop'", p.ID, p.Version).Exec(ctx)
	return err
}

func checkRelay(ctx context.Context, tx bun.Tx, a *IMAccount, r *IMRun) error {
	if r.Source != "peer" {
		return nil
	}
	var g IMRelay
	if err := rowLock(tx.NewSelect().Model(&g).Where("owner_id=? AND team_id=? AND channel_id=? AND thread_ts=?", a.OwnerID, a.TeamID, r.ChannelID, r.ThreadTS), "SHARE").Scan(ctx); err != nil {
		return err
	}
	if g.Stopped || g.Generation != r.Generation {
		return ErrIMRelay
	}
	return nil
}

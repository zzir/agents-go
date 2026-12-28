package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/agents/session"
)

func lockInstallation(ctx context.Context, tx bun.Tx, id string, version int) (*IMAccount, error) {
	var a IMAccount
	if err := lockRow(ctx, tx, &a, "id = ?", id); err != nil {
		return nil, err
	}
	if !a.Enabled || !a.Verified || a.Version != version || !a.ValidAccess() {
		return nil, ErrIMAccess
	}
	return &a, nil
}

// Receive writes the deduplication key before the connector acknowledges a message.
func (s *IMStore) Receive(ctx context.Context, in *IMInbound) error {
	if in.TS == "" || in.ChannelID == "" || in.ThreadTS == "" {
		return ErrIMAccess
	}
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := lockInstallation(ctx, tx, in.AccountID, in.Version); err != nil {
			return err
		}
		in.ID = NewID()
		in.Status = "received"
		in.CreatedAt = time.Now().UTC()
		in.UpdatedAt = in.CreatedAt
		if in.Automatic() {
			if in.EventType != "candidate" || in.BotID != "" || in.DM || in.UserID == "" {
				return ErrIMAccess
			}
			if paused, err := imProactivePaused(ctx, tx, imPauseKey); err != nil || paused {
				return err
			}
			if err := expireAutomatic(ctx, tx, in.AccountID, in.CreatedAt); err != nil {
				return err
			}
			// Ordinary traffic must never fill the explicit request queue.
			n, err := tx.NewSelect().Model((*IMInbound)(nil)).Where("account_id=? AND event_type IN ('candidate','automatic') AND status IN ('received','queued')", in.AccountID).Count(ctx)
			if err != nil || n >= 32 {
				return err
			}
		}
		if in.EventType == "message" {
			for _, perUser := range []bool{true, false} {
				q := tx.NewSelect().Model((*IMInbound)(nil)).Where("account_id=? AND event_type='message' AND status IN ('received','queued')", in.AccountID)
				limit := 256
				if perUser {
					q = q.Where("user_id=?", in.UserID)
					limit = 32
				}
				n, err := q.Count(ctx)
				if err != nil {
					return err
				}
				if n >= int64(limit) {
					in.Reason = "backlog"
					in.Text = ""
					in.Files = nil
					break
				}
			}
		}
		res, err := tx.NewInsert().Model(in).On("CONFLICT (account_id, channel_id, ts) DO NOTHING").Exec(ctx)
		if err != nil || len(in.ImageFileIDs) == 0 {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
		return receiveImage(ctx, tx, in)
	})
}

// Queue returns one head per thread. Direct requests bypass unclaimed
// automatic work, even when all decision slots are busy.
func (s *IMStore) Queue(ctx context.Context, account string) ([]IMInbound, error) {
	var rows []IMInbound
	err := s.db.NewSelect().Model(&rows).ColumnExpr("im_inbound.*, i.image_file_id").
		Join("LEFT JOIN im_image_inputs AS i ON i.inbound_id=im_inbound.id").
		Where("account_id=? AND status IN ('received','queued')", account).
		OrderExpr("CASE WHEN event_type='message' THEN 1 WHEN event_type IN ('candidate','automatic') THEN 2 ELSE 0 END, created_at, id").Scan(ctx)
	seen := map[string]bool{}
	out := rows[:0]
	for _, row := range rows {
		if len(row.ImageFileIDs) != len(row.Files) {
			row.ImageFileIDs = nil
		}
		key := row.ChannelID + "/" + row.ThreadTS
		if row.EventType == "message" || row.Automatic() {
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		out = append(out, row)
	}
	// Preserve the head of each individual thread, then give human heads priority.
	slices.SortStableFunc(out, func(a, b IMInbound) int {
		priority := func(i IMInbound) int {
			if i.Automatic() {
				return 3
			}
			if i.EventType != "message" {
				return 0
			}
			if i.BotID != "" {
				return 2
			}
			return 1
		}
		return priority(a) - priority(b)
	})
	return out, err
}

// Reject settles a control or refusal and drops its unneeded body.
func (s *IMStore) Reject(ctx context.Context, in IMInbound, reason string, notice *IMOutbound) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := lockInstallation(ctx, tx, in.AccountID, in.Version); err != nil {
			return err
		}
		res, err := tx.NewUpdate().Model((*IMInbound)(nil)).Set("text=''").Set("files=NULL").Set("status='rejected'").Set("action_value=''").Set("reason=?", reason).Set("updated_at=?", time.Now().UTC()).Where("id=? AND event_type=? AND status IN ('queued','received')", in.ID, in.EventType).Exec(ctx)
		if err != nil {
			return err
		}
		if err := requireRows(res); err != nil {
			return err
		}
		if _, err := tx.NewDelete().Model((*imImageInput)(nil)).Where("inbound_id=? AND run_id IS NULL", in.ID).Exec(ctx); err != nil {
			return err
		}
		if notice == nil {
			return nil
		}
		if in.DM {
			exists, err := tx.NewSelect().Model((*IMOutbound)(nil)).Where("account_id=? AND user_id=? AND kind=? AND created_at>=?", in.AccountID, in.UserID, notice.Kind, time.Now().UTC().Truncate(24*time.Hour)).Exists(ctx)
			if err != nil || exists {
				return err
			}
		}
		notice.InboundID = in.ID
		return insertPost(ctx, tx, notice)
	})
}

func ensurePlace(ctx context.Context, tx bun.Tx, p *IMPlace) error {
	var old IMPlace
	err := tx.NewSelect().Model(&old).Where("account_id=? AND channel_id=?", p.AccountID, p.ChannelID).Scan(ctx)
	if err == nil {
		if old.DM != p.DM || (p.DM && old.UserID != p.UserID) {
			return ErrIMAccess
		}
		if p.Name != "" && p.Name != old.Name && p.Name != "#"+p.ChannelID && p.Name != p.UserID {
			if err := rememberIMLabels(ctx, tx, old.AccountID, old.ID); err != nil {
				return err
			}
			old.Name = p.Name
			if _, err := tx.NewUpdate().Model(&old).Column("name").WherePK().Exec(ctx); err != nil {
				return err
			}
		}
		*p = old
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	p.ID = NewID()
	_, err = tx.NewInsert().Model(p).Exec(ctx)
	return err
}

func createIMSession(ctx context.Context, tx bun.Tx, a *IMAccount, p *IMPlace, name string, hidden bool) (*Session, error) {
	gen, err := session.NewGeneration()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	sess := &Session{ID: NewID(), Gen: gen, Name: ClipName(name), OwnerID: a.OwnerID, Hidden: hidden, Origin: "im", IMKind: "thread", IMAccountID: a.ID, IMPlaceID: p.ID, AgentConfigID: a.AgentConfigID, WorkspaceID: a.WorkspaceID, CreatedAt: now, UpdatedAt: now}
	if _, err := tx.NewInsert().Model(sess).Exec(ctx); err != nil {
		return nil, err
	}
	return sess, nil
}

// Attach creates the place, session and thread binding in the same transaction.
func (s *IMStore) Attach(ctx context.Context, in *IMInbound, p *IMPlace, name, imageNotice string) (*IMConversation, error) {
	var conv IMConversation
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		a, err := lockInstallation(ctx, tx, in.AccountID, in.Version)
		if err != nil {
			return err
		}
		if in.ThreadTS == "" || p.AccountID != a.ID || p.ChannelID != in.ChannelID {
			return ErrIMAccess
		}
		if in.EventType == "candidate" || in.Automatic() && (in.DM || p.DM) {
			return ErrIMAccess
		}
		// Only an authorized human mention can displace pending automatic work.
		if in.EventType == "message" && !in.DM && in.BotID == "" && in.Status == "received" {
			if _, err := tx.NewUpdate().Model((*IMInbound)(nil)).
				Set("status='rejected'").Set("reason='superseded'").Set("text=''").Set("files=NULL").Set("updated_at=?", time.Now().UTC()).
				Where("account_id=? AND channel_id=? AND thread_ts=?", a.ID, in.ChannelID, in.ThreadTS).
				Where("? < ?", imTSOrder(bun.Ident("ts")), imTSOrder(in.TS)).
				Where("event_type IN ('candidate','automatic') AND status IN ('received','queued')").Exec(ctx); err != nil {
				return err
			}
		}
		if err := enterRelay(ctx, tx, a, in); err != nil {
			return err
		}
		notify := p.DM && in.Status == "received" && imageNotice != "" && len(in.ImageFileIDs) > 0
		if notify {
			posted, err := dmImageDisclosed(ctx, tx, a.ID, p.ChannelID, true)
			if err != nil {
				return err
			}
			notify = !posted
		}
		if err := ensurePlace(ctx, tx, p); err != nil {
			return err
		}
		err = tx.NewSelect().Model(&conv).Where("place_id=? AND thread_ts=?", p.ID, in.ThreadTS).Scan(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			sess, err := createIMSession(ctx, tx, a, p, name, false)
			if err != nil {
				return err
			}
			conv = IMConversation{ID: NewID(), PlaceID: p.ID, ThreadTS: in.ThreadTS, SessionID: sess.ID, SessionGen: sess.Gen}
			if _, err := tx.NewInsert().Model(&conv).Exec(ctx); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if notify {
			if err := insertPost(ctx, tx, &IMOutbound{AccountID: a.ID, SessionID: conv.SessionID, InboundID: in.ID, ChannelID: p.ChannelID, ThreadTS: in.ThreadTS, UserID: p.UserID, Kind: "disclosure", Text: imageNotice}); err != nil {
				return err
			}
		}
		in.SessionID = conv.SessionID
		res, err := tx.NewUpdate().Model((*IMInbound)(nil)).Set("status='queued'").Set("session_id=?", conv.SessionID).Set("sender_id=?", in.SenderID).Set("generation=?", in.Generation).Set("parent_id=?", in.ParentID).Set("user_id=?", in.UserID).Where("id=? AND status=?", in.ID, in.Status).Exec(ctx)
		if err != nil {
			return err
		}
		return requireRows(res)
	})
	return &conv, err
}

// HistoryExclusions returns the thread's known message timestamps and shared
// file IDs separately. A successful file upload often has no message timestamp.
func (s *IMStore) HistoryExclusions(ctx context.Context, account, channel, root string) (timestamps, files map[string]bool, err error) {
	var inputs []string
	if err := s.db.NewSelect().Model((*IMInbound)(nil)).Column("ts").Where("account_id=? AND channel_id=? AND thread_ts=? AND status NOT IN ('rejected','deleted')", account, channel, root).Scan(ctx, &inputs); err != nil {
		return nil, nil, err
	}
	var posts []struct{ PostedTS, FileID string }
	if err := s.db.NewSelect().Model((*IMOutbound)(nil)).
		ColumnExpr("im_outbound.posted_ts, f.file_id").
		Join("LEFT JOIN im_file_deliveries AS f ON f.outbound_id=im_outbound.id AND f.stage='shared'").
		Where("account_id=? AND channel_id=? AND status='posted' AND (thread_ts=? OR (kind='approval_dm' AND posted_ts=?))", account, channel, root, root).Scan(ctx, &posts); err != nil {
		return nil, nil, err
	}
	timestamps = make(map[string]bool, len(inputs)+len(posts))
	files = make(map[string]bool)
	for _, ts := range inputs {
		timestamps[ts] = true
	}
	for _, p := range posts {
		if p.PostedTS != "" {
			timestamps[p.PostedTS] = true
		}
		if p.FileID != "" {
			files[p.FileID] = true
		}
	}
	return timestamps, files, nil
}

// ThreadBusy keeps the public queue behind undecided calls and missing receipts.
func (s *IMStore) ThreadBusy(ctx context.Context, account, channel, thread string) (bool, error) {
	q := s.db.NewSelect().Model((*IMRun)(nil)).Where("account_id=? AND channel_id=? AND thread_ts=? AND status IN ('running','paused')", account, channel, thread).
		Where("NOT EXISTS (SELECT 1 FROM im_places l WHERE l.id=im_runs.place_id AND l.channel_id IS NULL)")
	if busy, err := q.Exists(ctx); err != nil || busy {
		return busy, err
	}
	return blockingPosts(s.db).Where("account_id=? AND channel_id=? AND thread_ts=?", account, channel, thread).Exists(ctx)
}

// StartLocal records a workbench turn with no Slack delivery obligation.
func (s *IMStore) StartLocal(ctx context.Context, r *IMRun) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		a, err := lockInstallation(ctx, tx, r.AccountID, r.Version)
		if err != nil {
			return err
		}
		if err := a.checkReferences(ctx, tx); err != nil {
			return err
		}
		var sess Session
		if err := shareRow(ctx, tx, &sess, "id=?", r.SessionID); err != nil {
			return err
		}
		if !sess.IsIM() || sess.Hidden || (sess.IMKind != "thread" && sess.IMKind != "derived") ||
			sess.IMAccountID != a.ID || a.OwnerID != sess.OwnerID || a.AgentConfigID != r.AgentConfigID || sess.Gen != r.SessionGen {
			return ErrIMAccess
		}
		busy, err := tx.NewSelect().Model((*IMRun)(nil)).Where("session_id=? AND status IN ('running','paused')", r.SessionID).Exists(ctx)
		if err != nil {
			return err
		}
		if busy {
			return ErrIMConflict
		}
		r.Destination, r.Source, r.Status, r.Initiator = "local", "workbench", "running", sess.OwnerID
		r.AccountID, r.PlaceID, r.SessionGen, r.Version = a.ID, sess.IMPlaceID, sess.Gen, a.Version
		r.CreatedAt = time.Now().UTC()
		r.UpdatedAt = r.CreatedAt
		_, err = tx.NewInsert().Model(r).Exec(ctx)
		return err
	})
}

// Claim runs inside the hub reservation. A pause keeps the thread but frees its compute slot.
func (s *IMStore) Claim(ctx context.Context, r *IMRun) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		a, err := lockInstallation(ctx, tx, r.AccountID, r.Version)
		if err != nil {
			return err
		}
		if err := a.checkReferences(ctx, tx); err != nil {
			return err
		}
		if r.Source == "slack" && r.Proactive {
			if r.Initiator == "" || r.AllowRelay || r.Generation != "" || r.Destination != "thread" {
				return ErrIMAccess
			}
			if paused, err := imProactivePaused(ctx, tx, imPauseKey); err != nil {
				return err
			} else if paused {
				return ErrIMAccess
			}
		}
		if err := checkRelay(ctx, tx, a, r); err != nil {
			return err
		}
		if r.ThreadTS == "" || r.AgentConfigID != a.AgentConfigID {
			return ErrIMAccess
		}
		var sess Session
		if err := shareRow(ctx, tx, &sess, "id=?", r.SessionID); err != nil {
			return err
		}
		if sess.Gen != r.SessionGen || sess.IMAccountID != a.ID || sess.IMPlaceID != r.PlaceID || sess.OwnerID != a.OwnerID {
			return ErrIMAccess
		}
		n, err := tx.NewSelect().Model((*IMRun)(nil)).Where("account_id=? AND destination<>'local' AND status='running'", a.ID).Count(ctx)
		if err != nil {
			return err
		}
		if n >= int64(a.Concurrency) {
			return ErrIMConflict
		}
		if busy, err := tx.NewSelect().Model((*IMRun)(nil)).Where("session_id=? AND status IN ('running','paused')", r.SessionID).Exists(ctx); err != nil {
			return err
		} else if busy {
			return ErrIMConflict
		}
		q := tx.NewUpdate().Model((*IMInbound)(nil))
		if r.Source == "slack" && r.Proactive {
			// A mention may have arrived during history lookup. Yield the slot,
			// keeping this turn queued until the sender passes authorization.
			pending, err := tx.NewSelect().Model((*IMInbound)(nil)).
				Where("account_id=? AND channel_id=? AND thread_ts=?", a.ID, r.ChannelID, r.ThreadTS).
				Where("event_type='message' AND bot_id='' AND NOT dm AND status IN ('received','queued')").Exists(ctx)
			if err != nil {
				return err
			}
			if pending {
				return ErrIMConflict
			}
			q = q.Where("event_type='automatic' AND user_id=? AND bot_id='' AND NOT dm", r.Initiator).
				Where("created_at>?", time.Now().UTC().Add(-automaticLifetime))
		} else {
			q = q.Where("event_type='message'")
		}
		res, err := q.Set("status='running'").Set("run_id=?", r.ID).Where("id=? AND session_id=? AND status='queued' AND account_id=? AND channel_id=? AND thread_ts=?", r.InboundID, r.SessionID, a.ID, r.ChannelID, r.ThreadTS).Exec(ctx)
		if err != nil {
			return err
		}
		if err := requireRows(res); err != nil {
			return err
		}
		r.Status = "running"
		r.CreatedAt = time.Now().UTC()
		r.UpdatedAt = r.CreatedAt
		if err := claimImage(ctx, tx, r); err != nil {
			return err
		}
		if r.DirectRequest() && r.RequestZone != "" {
			if _, err := tx.NewInsert().Model(&imRequestZone{RunID: r.ID, TimeZone: r.RequestZone}).Exec(ctx); err != nil {
				return err
			}
		}
		_, err = tx.NewInsert().Model(r).Exec(ctx)
		return err
	})
}

// Unclaim is only for a launch the runner refused before starting its goroutine.
func (s *IMStore) Unclaim(ctx context.Context, r *IMRun) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := deleteRequestZones(ctx, tx, "id", r.ID); err != nil {
			return err
		}
		res, err := tx.NewDelete().Model((*IMRun)(nil)).Where("id=? AND status='running'", r.ID).Exec(ctx)
		if err != nil {
			return err
		}
		if err := requireRows(res); err != nil {
			return err
		}
		if _, err = tx.NewUpdate().Model((*imImageInput)(nil)).Set("run_id=NULL").Set("image_status=''").Where("run_id=?", r.ID).Exec(ctx); err != nil {
			return err
		}
		_, err = tx.NewUpdate().Model((*IMInbound)(nil)).Set("status='queued'").Set("run_id=NULL").Where("run_id=?", r.ID).Exec(ctx)
		return err
	})
}

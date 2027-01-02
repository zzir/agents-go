package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/uptrace/bun"
)

// Resume validates the exact approval generation before reopening a paused run.
func (s *IMStore) Resume(ctx context.Context, r *IMRun, decision IMDecision) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		a, err := lockInstallation(ctx, tx, r.AccountID, r.Version)
		if err != nil {
			return err
		}
		if err := a.checkReferences(ctx, tx); err != nil {
			return err
		}
		var current IMRun
		if err := lockRow(ctx, tx, &current, "id=?", r.ID); err != nil {
			return err
		}
		if current.Status != "paused" || current.Withheld || current.Version != a.Version || current.AccountID != a.ID ||
			current.Pause != r.Pause || current.SessionID != r.SessionID || current.SessionGen != r.SessionGen {
			return ErrNotFound
		}
		if err := checkRelay(ctx, tx, a, &current); err != nil {
			return err
		}
		if current.Source == "schedule" {
			if _, err := channelFollowupOrigin(ctx, tx, &current); err != nil {
				return err
			}
		}
		if current.Source == "followup" {
			if decision.Click != nil && !isDMApproval(decision.Click) {
				return ErrIMAccess
			}
			if err := checkFollowupRun(ctx, tx, a, &current, "paused"); err != nil {
				return err
			}
		}
		var sess Session
		if err := shareRow(ctx, tx, &sess, "id=?", current.SessionID); err != nil {
			return err
		}
		if !sess.IsIM() || sess.Gen != current.SessionGen || sess.OwnerID != a.OwnerID ||
			sess.IMAccountID != a.ID || sess.IMPlaceID != current.PlaceID || current.AgentConfigID != a.AgentConfigID {
			return ErrIMAccess
		}
		if current.Destination != "local" {
			n, err := tx.NewSelect().Model((*IMRun)(nil)).Where("account_id=? AND destination<>'local' AND status='running'", a.ID).Count(ctx)
			if err != nil {
				return err
			}
			if n >= int64(a.Concurrency) {
				return ErrIMConflict
			}
		}
		if err := claimDecision(ctx, tx, a, &current, decision); err != nil {
			return err
		}
		if err := retireApprovals(ctx, tx, r.ID, "replaced"); err != nil {
			return err
		}
		if err := cancelNotices(ctx, tx, r.ID); err != nil {
			return err
		}
		state := RequestRejected
		if decision.Approve {
			state = RequestApproved
			if decision.Call.MemoryPreview != nil {
				state = RequestSaving
			}
		}
		if err := finishRequest(ctx, tx, &current, state); err != nil {
			return err
		}
		if current.Source == "schedule" || current.Source == "followup" {
			if _, err := tx.NewUpdate().Model((*IMScheduleRun)(nil)).Set("status='running'").Set("updated_at=?", time.Now().UTC()).Where("id=?", current.ScheduleRunID).Exec(ctx); err != nil {
				return err
			}
		}
		res, err := tx.NewUpdate().Model((*IMRun)(nil)).Set("status='running'").Set("updated_at=?", time.Now().UTC()).Where("id=? AND status='paused' AND pause=? AND version=?", r.ID, r.Pause, r.Version).Exec(ctx)
		if err != nil {
			return err
		}
		return requireRows(res)
	})
}

func cancelNotices(ctx context.Context, tx bun.Tx, id string) error {
	_, err := tx.NewUpdate().Model((*IMOutbound)(nil)).Set("status='cancelled'").Set("version=version+1").Where("run_id=? AND kind IN ('approval','approval_dm','stop') AND status IN ('pending','failed')", id).Exec(ctx)
	return err
}

func insertPost(ctx context.Context, tx bun.Tx, p *IMOutbound) error {
	if p.Kind == "approval_dm" {
		if p.UserID == "" || p.Text == "" || p.ChannelID != "" || p.ThreadTS != "" || p.Root || p.ScheduleRunID != "" || p.RunID == "" {
			return ErrIMAccess
		}
	} else if p.ChannelID == "" || p.Text == "" || (p.ThreadTS == "" && (p.ScheduleRunID == "" || p.Kind != "reply" || p.Root != (p.Part == 1))) || (p.Root && p.ThreadTS != "") {
		return ErrIMAccess
	}
	if p.ID == "" {
		p.ID = NewID()
	}
	p.Version, p.Status = 1, "pending"
	p.CreatedAt = time.Now().UTC()
	p.UpdatedAt = p.CreatedAt
	if p.Parts == 0 {
		p.Part, p.Parts = 1, 1
	}
	_, err := tx.NewInsert().Model(p).On("CONFLICT (run_id, kind, pause, part) DO NOTHING").Exec(ctx)
	return err
}

// Notice adds a stop fallback only while this segment is still running.
func (s *IMStore) Notice(ctx context.Context, p *IMOutbound) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var r IMRun
		if err := lockRow(ctx, tx, &r, "id=?", p.RunID); err != nil {
			return err
		}
		if r.Status != "running" || r.Pause != p.Pause {
			return nil
		}
		return insertPost(ctx, tx, p)
	})
}

// Settle records an explicit outcome for the current segment.
func (s *IMStore) Settle(ctx context.Context, runID, status, result string, posts []IMOutbound) error {
	r, err := s.GetRun(ctx, runID)
	if err != nil {
		return err
	}
	return s.SettleSegment(ctx, r, status, result, posts)
}

// SettleSegment pins the caller's snapshot across retries. A committed pause
// can already have resumed under the same run ID when a retry arrives.
func (s *IMStore) SettleSegment(ctx context.Context, expected *IMRun, status, result string, posts []IMOutbound) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// As in Resume, lock the installation before the run. A revision
		// must fence even posts that were still waiting for a local write.
		version := expected.Version
		if len(posts) != 0 {
			var a IMAccount
			if err := shareRow(ctx, tx, &a, "id=?", expected.AccountID); err != nil {
				return err
			}
			version = a.Version
		}
		var r IMRun
		if err := lockRow(ctx, tx, &r, "id=?", expected.ID); err != nil {
			return err
		}
		if r.Status != expected.Status || r.Pause != expected.Pause || r.Version != expected.Version ||
			r.AccountID != expected.AccountID || r.SessionID != expected.SessionID || r.SessionGen != expected.SessionGen {
			return nil
		}
		endPause := r.Status == "paused" && (status == "cancelled" || status == "interrupted" || status == "expired")
		if r.Status != "running" && !endPause {
			return nil
		}
		if status == "paused" {
			// A stop or expiry claims the approval before writing the terminal
			// outcome. Hold the surviving approval through the pause commit.
			q := tx.NewSelect().Model((*PendingApproval)(nil)).Column("run_id").
				Where("run_id=? AND session_id=?", r.ID, r.SessionID)
			err := rowLock(q, "SHARE").Scan(ctx, new(string))
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
		}
		if err := cancelNotices(ctx, tx, r.ID); err != nil {
			return err
		}
		if endPause {
			if err := retireApprovals(ctx, tx, r.ID, status); err != nil {
				return err
			}
			state := RequestStopped
			if status == "expired" {
				state = RequestExpired
			}
			if err := finishRequest(ctx, tx, &r, state); err != nil {
				return err
			}
		}
		// A conflict, refusal or interruption may leave an approval without a write.
		if status != "paused" {
			if err := finishMemoryRequest(ctx, tx, &r, false); err != nil {
				return err
			}
		}
		now := time.Now().UTC()
		if status == "paused" {
			r.Pause++
		}
		if _, err := tx.NewUpdate().Model(&r).Set("status=?", status).Set("pause=?", r.Pause).Set("result=?", result).Set("updated_at=?", now).WherePK().Exec(ctx); err != nil {
			return err
		}
		if r.InboundID != "" {
			if _, err := tx.NewUpdate().Model((*IMInbound)(nil)).Set("status=?", status).Set("updated_at=?", now).Set("text=''").Set("files=NULL").Where("id=?", r.InboundID).Exec(ctx); err != nil {
				return err
			}
			if status != "paused" {
				if err := finishImage(ctx, tx, r.ID); err != nil {
					return err
				}
			}
		}
		if r.CoveredTS != "" && (r.InboundID != "" || r.Source == "followup") {
			saved, err := tx.NewSelect().Model((*entryRow)(nil)).Where("run_id=? AND session_id=? AND gen=?", r.ID, r.SessionID, r.SessionGen).Exists(ctx)
			if err != nil {
				return err
			}
			if saved {
				q := tx.NewUpdate().Model((*IMConversation)(nil)).Set("gap=?", r.Gap).Where("session_id=? AND session_gen=?", r.SessionID, r.SessionGen)
				if !r.Gap {
					q = q.Set("seen_ts=?", r.CoveredTS).Where("seen_ts < ?", r.CoveredTS)
				}
				if _, err := q.Exec(ctx); err != nil {
					return err
				}
			}
		}
		if r.Withheld || r.Version != version {
			posts = nil
		}
		if r.ScheduleRunID != "" && (r.Source == "schedule" || r.Source == "followup") {
			var err error
			posts, err = scheduleOutcome(ctx, tx, &r, version, status, result, posts)
			if err != nil {
				return err
			}
		}
		if r.Destination == "local" {
			return nil
		}
		for i := range posts {
			p := &posts[i]
			if p.Kind == "approval_dm" {
				if status != "paused" || r.Pause < 1 {
					return ErrIMAccess
				}
				p.Pause = r.Pause
				if err := insertPrivateReview(ctx, tx, &r, p); err != nil {
					return err
				}
				continue
			}
			p.AccountID, p.UserID, p.RunID, p.SessionID, p.InboundID = r.AccountID, r.Initiator, r.ID, r.SessionID, r.InboundID
			p.Generation = r.Generation
			p.ChannelID, p.ThreadTS, p.Pause = r.ChannelID, r.ThreadTS, r.Pause
			if p.Kind == "approval_status" {
				if status != "paused" {
					return ErrIMAccess
				}
				if err := pauseRequest(ctx, tx, &r, p); err != nil {
					return err
				}
				continue
			}
			if err := insertPost(ctx, tx, p); err != nil {
				return err
			}
			if p.File != nil {
				if err := saveFilePlan(ctx, tx, p, &r, status, result); err != nil {
					return err
				}
			}
			if err := insertApproval(ctx, tx, &r, p); err != nil {
				return err
			}
		}
		return nil
	})
}

// OpenRuns lists unfinished obligations, optionally for a single account.
func (s *IMStore) OpenRuns(ctx context.Context, account string) ([]IMRun, error) {
	var runs []IMRun
	q := selectIMRuns(s.db, &runs).Where("status IN ('running','paused')")
	if account != "" {
		q = q.Where("account_id=?", account)
	}
	err := q.OrderExpr("created_at ASC").Scan(ctx)
	return runs, err
}

// IMThreadActivity describes accepted public work outside a running segment.
type IMThreadActivity struct {
	ChannelID string
	ThreadTS  string
	Blocked   bool
}

// ThreadActivity excludes unverified events, private runs and silent checks.
func (s *IMStore) ThreadActivity(ctx context.Context, account string, version int) ([]IMThreadActivity, error) {
	var rows []IMThreadActivity
	err := s.db.NewRaw(`SELECT channel_id, thread_ts, FALSE AS blocked FROM im_inbound
		WHERE account_id=? AND version=? AND status='queued' AND session_id IS NOT NULL
		UNION
		SELECT p.channel_id, p.thread_ts, p.status IN ('unknown','failed') AS blocked
		FROM im_outbound p JOIN im_runs r ON r.id=p.run_id
		WHERE p.account_id=? AND r.version=? AND r.destination='thread' AND NOT r.withheld
		AND r.source<>'followup' AND NOT p.root AND p.kind NOT IN ('stop','approval','approval_dm','approval_status')
		AND p.status IN ('pending','sending','unknown','failed')`, account, version, account, version).Scan(ctx, &rows)
	return rows, err
}

// IMHistorySummary keeps the session banner independent of the visible turns.
type IMHistorySummary struct {
	Status      string `json:"status,omitempty"`
	Source      string `json:"source,omitempty"`
	Destination string `json:"destination,omitempty"`
	Proactive   bool   `json:"proactive,omitempty"`
	Unknown     bool   `json:"unknown,omitempty"`
	Failed      bool   `json:"failed,omitempty"`
}

// HistorySummary reports the latest run and outstanding delivery issues across all pages.
func (s *IMStore) HistorySummary(ctx context.Context, sess *Session) (*IMHistorySummary, error) {
	latest := s.db.NewSelect().Model((*IMRun)(nil)).Column("status", "source", "destination", "proactive").
		Where("session_id=? AND session_gen=?", sess.ID, sess.Gen).OrderExpr("created_at DESC, id DESC").Limit(1)
	attention := func(status string) *bun.SelectQuery {
		return s.db.NewSelect().Model((*IMOutbound)(nil)).ColumnExpr("1").
			Where("account_id=? AND session_id=? AND status=?", sess.IMAccountID, sess.ID, status)
	}
	var summary IMHistorySummary
	err := s.db.NewSelect().ColumnExpr("latest.*, EXISTS (?) AS unknown, EXISTS (?) AS failed", attention("unknown"), attention("failed")).
		TableExpr("(SELECT 1) AS banner").Join("LEFT JOIN (?) AS latest ON TRUE", latest).Scan(ctx, &summary)
	return &summary, err
}

// History returns the requested runs. Only nil selects the full session.
func (s *IMStore) History(ctx context.Context, sid string, runIDs ...string) ([]IMRun, error) {
	var rows []IMRun
	q := selectIMRuns(s.db, &rows).Where("session_id=?", sid)
	if runIDs != nil {
		q = q.Where("im_runs.id IN (?)", bun.List(runIDs))
	}
	err := q.OrderExpr("created_at DESC").Scan(ctx)
	return rows, err
}

// A thread timestamp can be reused by a new session after the old place was archived.
const archivedDelivery = `EXISTS (SELECT 1 FROM sessions s LEFT JOIN im_places l ON l.id=s.im_place_id
	WHERE s.id=im_outbound.session_id AND (s.im_kind='detached' OR (s.im_place_id IS NOT NULL AND l.channel_id IS NULL)))`

func blockingPosts(db bun.IDB) *bun.SelectQuery {
	return db.NewSelect().Model((*IMOutbound)(nil)).
		Where("status IN ('pending','sending','unknown','failed') AND kind NOT IN ('approval_dm','approval_status','denied','refusal')").
		Where("NOT " + archivedDelivery)
}

// Deliveries keeps actionable items ahead of recent history.
func (s *IMStore) Deliveries(ctx context.Context, account, sid string, runIDs ...string) ([]IMOutbound, error) {
	var rows []IMOutbound
	q := s.db.NewSelect().Model(&rows).Relation("File").Where("im_outbound.account_id=?", account).
		ColumnExpr("im_outbound.*").ColumnExpr(archivedDelivery + " AS archived").
		ColumnExpr(`(SELECT ia.status FROM im_approvals ia
			WHERE ia.account_id=im_outbound.account_id AND ia.outbound_id=COALESCE(
			(SELECT ad.original_id FROM im_approval_dms ad WHERE ad.outbound_id=im_outbound.id),im_outbound.id)) AS approval_status`)
	if sid != "" {
		q = q.Where("session_id=?", sid)
		if runIDs != nil {
			q = q.Where("im_outbound.run_id IN (?)", bun.List(runIDs))
		}
	} else {
		// The pair is unique. Notices sent before a place exists still belong in the list.
		q = q.ColumnExpr("p.name AS target_name, p.dm").
			Join("LEFT JOIN im_places AS p ON p.account_id = im_outbound.account_id AND p.channel_id = im_outbound.channel_id").
			Limit(500)
	}
	err := q.OrderExpr("CASE WHEN status IN ('unknown','failed') THEN 0 ELSE 1 END, created_at DESC").Scan(ctx)
	for i := range rows {
		if rows[i].Kind == "approval_dm" {
			rows[i].DM, rows[i].TargetName = true, rows[i].UserID
		}
	}
	return rows, err
}

// StaleSends includes disabled installations so their owners can resolve lost receipts.
func (s *IMStore) StaleSends(ctx context.Context, before time.Time) ([]IMOutbound, error) {
	var rows []IMOutbound
	err := s.db.NewSelect().Model(&rows).Relation("File").Where("status='sending' AND updated_at<?", before.UTC()).Scan(ctx)
	return rows, err
}

// ReceiptChecks rotates through unresolved posts independently of the history page.
func (s *IMStore) ReceiptChecks(ctx context.Context, account, after string) ([]IMOutbound, error) {
	var rows []IMOutbound
	q := s.db.NewSelect().Model(&rows).Relation("File").Where("account_id=? AND status='unknown'", account).
		Where("(root OR thread_ts<>'' OR kind='approval_dm') AND kind NOT IN ('denied','refusal')")
	if after != "" {
		q = q.OrderExpr("CASE WHEN id>? THEN 0 ELSE 1 END", after)
	}
	err := q.OrderExpr("id").Limit(5).Scan(ctx)
	return rows, err
}

// NextPosts returns at most one unsettled fragment per audience in send order.
func (s *IMStore) NextPosts(ctx context.Context, id string) ([]IMOutbound, error) {
	var rows []IMOutbound
	err := s.db.NewSelect().Model(&rows).Relation("File").Where("account_id=? AND status IN ('pending','sending','unknown','failed')", id).
		Where("NOT " + archivedDelivery).OrderExpr("CASE WHEN kind='approval_dm' THEN 1 ELSE 0 END, created_at, part, id").Scan(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	heads := rows[:0]
	for _, p := range rows {
		key := p.ChannelID + "/" + p.ThreadTS
		if p.Kind == "approval_dm" || p.Kind == "approval_status" || p.Kind == "denied" || p.Kind == "refusal" {
			// A lost notice cannot hold up another request or a scheduled root.
			key = p.ID
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		if p.Status == "pending" && (p.ThreadTS != "" || p.Root || p.Kind == "approval_dm") && !p.RetryAt.After(time.Now()) {
			heads = append(heads, p)
		}
	}
	return heads, nil
}

// Sending is the last durable step before crossing the network.
func (s *IMStore) Sending(ctx context.Context, p *IMOutbound, config int) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		a, err := lockInstallation(ctx, tx, p.AccountID, config)
		if err != nil {
			return err
		}
		// Serialize the transition to sending with a site pause, including
		// a scheduled DM's later task results.
		if p.RunID != "" {
			var run IMRun
			if err := shareRow(ctx, tx, &run, "id=?", p.RunID); err != nil {
				return err
			}
			if run.Withheld || run.AccountID != p.AccountID || run.SessionID != p.SessionID {
				return ErrIMConflict
			}
			p.FollowupID = ""
			if run.DirectRequest() && (run.Status == "completed" || run.Status == "failed") && run.Version == a.Version &&
				p.Kind == "reply" && p.Part == 1 && p.File == nil && len(p.Targets) == 0 {
				err := pendingRequests(tx, (*IMSchedule)(nil), &run).ColumnExpr("im_schedules.id").
					Where("fr.run_id=?", run.ID).Scan(ctx, &p.FollowupID)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
			}
			switch {
			case p.Kind == "approval_dm":
				if err := checkReviewSend(ctx, tx, a, &run, p); err != nil {
					return err
				}
			case run.Source == "schedule":
				parent, err := channelFollowupOrigin(ctx, tx, &run)
				if err != nil {
					return err
				}
				if parent != "" && (a.Version != run.Version || p.ScheduleRunID != run.ScheduleRunID || p.ChannelID != run.ChannelID || p.ThreadTS != run.ThreadTS || p.UserID != "" || p.Kind != "reply" || len(p.Targets) > 0) {
					return ErrIMAccess
				}
			case run.Source == "followup":
				if p.Root || p.ScheduleRunID != run.ScheduleRunID || p.ChannelID != run.ChannelID || p.ThreadTS != run.ThreadTS ||
					p.UserID != run.Initiator || p.Kind != "reply" || len(p.Targets) > 0 {
					return ErrIMAccess
				}
				if err := checkFollowupRun(ctx, tx, a, &run, "delivering"); err != nil {
					return err
				}
			}
		}
		if p.ScheduleRunID != "" && p.Root {
			allowed, err := tx.NewSelect().Model((*IMScheduleRun)(nil)).Where("id=? AND first_post_id=? AND run_id=? AND session_id=? AND account_id=? AND channel_id=? AND user_id=? AND thread_ts='' AND status='delivering'", p.ScheduleRunID, p.ID, p.RunID, p.SessionID, p.AccountID, p.ChannelID, p.UserID).Exists(ctx)
			if err != nil {
				return err
			}
			if !allowed {
				return ErrIMConflict
			}
		}
		if p.File != nil {
			p.Targets = nil
			if p.File.Stage != "fallback" {
				if _, err := fileStep(ctx, tx, a, p, "pending"); err != nil {
					return err
				}
			}
		} else if p.RunID != "" && len(p.Targets) > 0 {
			if has, err := hasFilePlan(ctx, tx, p.RunID); err != nil {
				return err
			} else if has {
				p.Targets = nil
			}
		}
		q := tx.NewUpdate().Model((*IMOutbound)(nil)).Set("targets=?", p.Targets).Set("status='sending'").Set("version=version+1").Set("attempts=attempts+1").Set("updated_at=?", time.Now().UTC()).Where("id=? AND status='pending' AND version=?", p.ID, p.Version).
			Where("NOT " + archivedDelivery)
		if p.File == nil || p.File.Stage == "fallback" {
			q = q.Where("NOT EXISTS (SELECT 1 FROM im_file_deliveries WHERE outbound_id=? AND stage<>'fallback')", p.ID)
		}
		if p.Kind == "approval_dm" {
			if p.RunID == "" || !strings.HasPrefix(p.ChannelID, "D") || p.Root || p.ThreadTS != "" || p.ScheduleRunID != "" {
				return ErrIMAccess
			}
			q = q.Set("channel_id=?", p.ChannelID).
				Where("kind='approval_dm' AND user_id=? AND run_id=? AND pause=? AND (channel_id='' OR channel_id=?)", p.UserID, p.RunID, p.Pause, p.ChannelID).
				Where("EXISTS (SELECT 1 FROM im_dm_approvers WHERE account_id=? AND user_id=?)", a.ID, p.UserID)
		}
		if p.Kind == "disclosure" {
			if p.Root {
				return ErrIMAccess
			}
			if err := prepareDMImageNotice(ctx, tx, p); err != nil {
				return err
			}
			q = q.Set("text=?", p.Text)
		}
		res, err := q.Exec(ctx)
		if err != nil {
			return err
		}
		if err := requireRows(res); err != nil {
			return err
		}
		// Persist the button before posting. Recovery can verify an unknown
		// receipt without having the sender's in-memory FollowupID.
		if p.FollowupID != "" {
			if _, err := tx.NewUpdate().Model((*imFollowupRequest)(nil)).Set("outbound_id=?", p.ID).
				Where("run_id=? AND schedule_id=?", p.RunID, p.FollowupID).Exec(ctx); err != nil {
				return err
			}
		}
		p.Version++
		p.Attempts++
		p.Status = "sending"
		return nil
	})
}

// Receipt records a transport result or a versioned operator resolution.
func (s *IMStore) Receipt(ctx context.Context, p *IMOutbound, status, ts, code string, delay time.Duration) error {
	return writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		// Take the installation lock before any file or post lock. An upload
		// with no share attempt can turn an unknown result into a retry.
		var account IMAccount
		if status == "pending" || status == "failed" || status == "unknown" && p.File != nil {
			if err := shareRow(ctx, tx, &account, "id=?", p.AccountID); err != nil {
				return err
			}
		}
		if p.File != nil && p.File.Stage != "fallback" {
			var err error
			status, err = fileReceipt(ctx, tx, p, status, ts)
			if err != nil {
				return err
			}
		} else if status == "posted" && ts == "" {
			return ErrIMConflict
		}
		if status == "pending" || status == "failed" {
			archived, err := tx.NewSelect().Model((*IMOutbound)(nil)).Where("id=?", p.ID).Where(archivedDelivery).Exists(ctx)
			if err != nil {
				return err
			}
			if status == "pending" && p.Status != "sending" && (archived || !account.Enabled || !account.Verified) {
				return ErrIMConflict
			}
			if archived {
				status, code = "cancelled", "audience archived"
			}
		}
		q := tx.NewUpdate().Model((*IMOutbound)(nil)).Set("status=?", status).Set("posted_ts=?", ts).Set("error=?", code).Set("updated_at=?", time.Now().UTC()).Set("retry_at=?", time.Now().UTC().Add(delay)).Set("version=version+1").Where("id=? AND status=? AND version=?", p.ID, p.Status, p.Version)
		if p.File == nil || p.File.Stage == "fallback" {
			q = q.Where("NOT EXISTS (SELECT 1 FROM im_file_deliveries WHERE outbound_id=? AND stage<>'fallback')", p.ID)
		}
		if status == "pending" && p.Status != "sending" {
			q = q.Set("attempts=0")
		}
		res, err := q.Exec(ctx)
		if err != nil {
			return err
		}
		if err := requireRows(res); err != nil {
			return errIMRevision
		}
		if status == "posted" && (p.Kind == "approval_dm" || p.Kind == "approval") {
			if err := trackCard(ctx, tx, p.ID); err != nil {
				return err
			}
			if p.Kind == "approval" && strings.HasPrefix(p.ChannelID, "D") {
				if err := queueRequesterDMEdit(ctx, tx, p); err != nil {
					return err
				}
			}
		}
		if p.Kind == "approval_dm" && p.Pause > 0 {
			if err := reviewReceipt(ctx, tx, p); err != nil {
				return err
			}
		}
		if p.Kind == "approval_status" && status == "posted" {
			// A decision may have committed while Slack was accepting the post.
			var current IMOutbound
			if err := tx.NewSelect().Model(&current).Where("id=?", p.ID).Scan(ctx); err != nil {
				return err
			}
			if current.Text != p.Text || p.Status == "unknown" {
				return queueRequestEdit(ctx, tx, p.ID)
			}
		}
		if p.ScheduleRunID != "" {
			if err := scheduleReceipt(ctx, tx, p, status, ts, code); err != nil {
				return err
			}
		}
		if status == "cancelled" && p.RunID != "" && p.Kind != "approval_dm" {
			_, err = tx.NewUpdate().Model((*IMOutbound)(nil)).Set("status='cancelled'").Set("version=version+1").Where("run_id=? AND kind=? AND pause=? AND part>? AND status IN ('failed','pending')", p.RunID, p.Kind, p.Pause, p.Part).Exec(ctx)
		}
		return err
	})
}

// ResolvePost leaves unknown sends alone until the owner makes a decision.
func (s *IMStore) ResolvePost(ctx context.Context, a *IMAccount, id string, version int, action, ts string) error {
	p, err := s.GetPost(ctx, id)
	if err != nil {
		return err
	}
	if p.AccountID != a.ID {
		return ErrNotFound
	}
	if p.Version != version {
		return errIMRevision
	}
	if p.Status != "unknown" && p.Status != "failed" {
		return ErrIMConflict
	}
	switch action {
	case "posted":
		if p.Status != "unknown" || ts == "" {
			return ErrIMConflict
		}
		return s.Receipt(ctx, p, "posted", ts, "confirmed", 0)
	case "retry":
		if p.File != nil && p.File.Stage != "fallback" && (p.Status == "unknown" || p.File.Stage == "sharing" || p.File.AccountVersion != a.Version) {
			return ErrIMConflict
		}
		if !a.Enabled || !a.Verified {
			return ErrIMAccess
		}
		return s.Receipt(ctx, p, "pending", "", "manual", 0)
	case "abandon":
		return s.Receipt(ctx, p, "cancelled", "", "abandoned", 0)
	}
	return ErrIMConflict
}

// Counts supplies the workbench badge without exposing another owner's records.
func (s *IMStore) Counts(ctx context.Context, id string) (queued, awaiting, uncertain int, err error) {
	queued, err = countRows(ctx, s.db.NewSelect().Model((*IMInbound)(nil)).Where("account_id=? AND status IN ('received','queued')", id))
	if err != nil {
		return
	}
	awaiting, err = countRows(ctx, s.db.NewSelect().Model((*IMRun)(nil)).Where("account_id=? AND status='paused'", id))
	if err != nil {
		return
	}
	uncertain, err = countRows(ctx, s.db.NewSelect().Model((*IMOutbound)(nil)).Where("account_id=? AND status IN ('unknown','failed')", id))
	return
}

// RecoverIM runs before any new socket opens.
func (s *IMStore) RecoverIM(ctx context.Context) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := invalidateFollowups(ctx, tx, ""); err != nil {
			return err
		}
		safe := tx.NewSelect().Model((*IMFileDelivery)(nil)).Column("outbound_id").Where("stage IN ('planned','uploading')")
		if _, err := tx.NewUpdate().Model((*IMOutbound)(nil)).Set("status='pending'").Set("version=version+1").Set("error='restart before sharing'").
			Where("status='sending' AND id IN (?)", safe).Exec(ctx); err != nil {
			return err
		}
		pending := tx.NewSelect().Model((*IMOutbound)(nil)).Column("id").Where("status='pending'")
		if _, err := tx.NewUpdate().Model((*IMFileDelivery)(nil)).Set("stage='planned'").Set("file_id=''").
			Where("stage='uploading' AND outbound_id IN (?)", pending).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.NewUpdate().Model((*IMScheduleRun)(nil)).Set("status='unknown'").Set("reason='restart during send'").Where("id IN (?)", tx.NewSelect().Model((*IMOutbound)(nil)).Column("schedule_run_id").Where("status='sending' AND schedule_run_id IS NOT NULL")).Exec(ctx); err != nil {
			return err
		}
		var interrupted []IMOutbound
		if _, err := tx.NewUpdate().Model((*IMOutbound)(nil)).Set("status='unknown'").Set("version=version+1").Set("error='restart during send'").
			Where("status='sending'").Returning("id, kind, run_id, pause").Exec(ctx, &interrupted); err != nil {
			return err
		}
		for i := range interrupted {
			p := &interrupted[i]
			if p.Kind == "approval_dm" && p.Pause > 0 {
				if err := reviewReceipt(ctx, tx, p); err != nil {
					return err
				}
			}
		}
		now := time.Now().UTC()
		if _, err := tx.NewUpdate().Model((*IMInbound)(nil)).Set("reason='expired'").Set("text=''").Set("files=NULL").
			Where("event_type='message' AND status IN ('received','queued') AND updated_at<? AND reason=''", now.Add(-time.Hour)).Exec(ctx); err != nil {
			return err
		}
		expired := tx.NewSelect().Model((*IMInbound)(nil)).Column("id").Where("reason='expired'")
		if _, err := tx.NewDelete().Model((*imImageInput)(nil)).Where("run_id IS NULL AND inbound_id IN (?)", expired).Exec(ctx); err != nil {
			return err
		}
		// An interrupted file upload can be safe to repeat but no longer authorized.
		if _, err := tx.NewUpdate().Model((*IMOutbound)(nil)).Set("status='cancelled'").Set("version=version+1").
			Set("updated_at=?", now).Set("error='audience archived'").
			Where("status IN ('pending','failed')").Where(archivedDelivery).Exec(ctx); err != nil {
			return err
		}
		return markWaiting(ctx, tx, now)
	})
}

// MarkWaiting distinguishes downtime from time spent behind another request,
// a pending approval or an unresolved opening post.
func (s *IMStore) MarkWaiting(ctx context.Context, now time.Time) error {
	return markWaiting(ctx, s.db, now)
}

func markWaiting(ctx context.Context, db bun.IDB, now time.Time) error {
	if err := expireAutomatic(ctx, db, "", now.UTC()); err != nil {
		return err
	}
	if _, err := db.NewDelete().Model((*imAutomaticPromotion)(nil)).Where("promoted_at<=?", now.UTC().Add(-time.Minute)).Exec(ctx); err != nil {
		return err
	}
	_, err := db.NewUpdate().Model((*IMInbound)(nil)).Set("updated_at=?", now.UTC()).
		Where("event_type='message' AND status IN ('received','queued') AND reason=''").Exec(ctx)
	return err
}

func checkIMIdle(ctx context.Context, tx bun.Tx, field, id string) error {
	if err := checkIMTaskIdle(ctx, tx, field, id); err != nil {
		return err
	}
	for _, test := range []struct {
		model  any
		states string
	}{
		{(*IMRun)(nil), "status IN ('running','paused')"},
		{(*IMOutbound)(nil), "status IN ('pending','sending','unknown','failed')"},
		{(*IMInbound)(nil), "status IN ('received','queued','running','paused')"},
	} {
		busy, err := tx.NewSelect().Model(test.model).Where("? = ?", bun.Ident(field), id).Where(test.states).Exists(ctx)
		if err != nil {
			return err
		}
		if busy {
			return ErrIMConflict
		}
	}
	return nil
}

func deleteIMSession(ctx context.Context, tx bun.Tx, id string) error {
	if _, err := tx.NewUpdate().Model((*IMScheduleRun)(nil)).Set("status='skipped'").Set("reason='original thread deleted'").Set("updated_at=?", time.Now().UTC()).
		Where("session_id=? AND fire_key='once' AND status='queued'", id).Exec(ctx); err != nil {
		return err
	}
	if _, err := tx.NewUpdate().Model((*IMScheduleRun)(nil)).Set("session_id=NULL").Set("session_gen=''").Where("session_id=?", id).Exec(ctx); err != nil {
		return err
	}
	if err := checkIMIdle(ctx, tx, "session_id", id); err != nil {
		return err
	}
	if err := deleteFilePlans(ctx, tx, "session_id", id); err != nil {
		return err
	}
	if err := deleteRunImages(ctx, tx, "session_id", id); err != nil {
		return err
	}
	if err := deleteRequestZones(ctx, tx, "session_id", id); err != nil {
		return err
	}
	if err := detachCardUpdates(ctx, tx, id); err != nil {
		return err
	}
	if err := deleteApprovalDMs(ctx, tx, "session_id", id); err != nil {
		return err
	}
	for _, model := range []any{(*IMMemoryProposal)(nil), (*IMApproval)(nil), (*IMOutbound)(nil), (*IMRun)(nil), (*IMConversation)(nil), (*imSessionTitle)(nil)} {
		if _, err := tx.NewDelete().Model(model).Where("session_id=?", id).Exec(ctx); err != nil {
			return err
		}
	}
	_, err := tx.NewUpdate().Model((*IMInbound)(nil)).Set("status='deleted'").Set("updated_at=?", time.Now().UTC()).Set("text=''").Set("files=NULL").Set("session_id=NULL").Set("run_id=NULL").Set("user_id=''").Where("session_id=?", id).Exec(ctx)
	return err
}

// DeleteAccount retains visible history as detached, read-only sessions.
func (s *IMStore) DeleteAccount(ctx context.Context, id, owner string, version int) error {
	return s.removeConnection(ctx, id, owner, version, false)
}

func (s *IMStore) removeConnection(ctx context.Context, id, actor string, version int, release bool) error {
	return writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		if release {
			if err := requireIMAdmin(ctx, tx, actor); err != nil {
				return err
			}
		}
		var a IMAccount
		if err := lockRow(ctx, tx, &a, "id=?", id); err != nil {
			return err
		}
		if release {
			var u User
			if err := shareRow(ctx, tx, &u, "id=?", a.OwnerID); err != nil {
				return err
			}
			if u.DisabledAt.IsZero() {
				return ErrIMConflict
			}
		} else if a.OwnerID != actor {
			return ErrNotFound
		}
		if a.Version != version {
			return errIMRevision
		}
		if a.Enabled {
			return ErrIMConflict
		}
		if err := checkIMIdle(ctx, tx, "account_id", id); err != nil {
			return err
		}
		var pending []string
		if err := tx.NewSelect().Model((*Session)(nil)).Column("id").Where("im_account_id=? AND hidden AND im_kind='schedule'", id).Scan(ctx, &pending); err != nil {
			return err
		}
		for _, sid := range pending {
			if err := deleteScheduledTree(ctx, tx, sid); err != nil {
				return err
			}
		}
		if err := deleteMemoriesOf(ctx, tx, MemoryScopeIMAgent, id); err != nil {
			return err
		}
		places := tx.NewSelect().Model((*IMPlace)(nil)).ColumnExpr("CAST(id AS TEXT)").Where("account_id=?", id)
		if _, err := tx.NewDelete().Model((*Memory)(nil)).Where("scope_kind='chat' AND scope_id IN (?)", places).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.NewDelete().Model((*IMConversation)(nil)).Where("session_id IN (?)", tx.NewSelect().Model((*Session)(nil)).Column("id").Where("im_account_id=?", id)).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.NewUpdate().Model((*Session)(nil)).Set("edit_version=edit_version+1").Set("im_kind='detached'").Set("im_account_id=NULL").Set("im_place_id=NULL").Where("im_account_id=?", id).Exec(ctx); err != nil {
			return err
		}
		schedules := tx.NewSelect().Model((*IMSchedule)(nil)).Column("id").Where("account_id=?", id)
		if err := deleteRequestZones(ctx, tx, "account_id", id); err != nil {
			return err
		}
		if _, err := tx.NewDelete().Model((*imFixedReminder)(nil)).Where("schedule_id IN (?)", schedules).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.NewDelete().Model((*imChannelFollowup)(nil)).Where("schedule_id IN (?)", schedules).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.NewDelete().Model((*imFollowupRequest)(nil)).Where("schedule_id IN (?)", schedules).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.NewDelete().Model((*imFollowup)(nil)).Where("schedule_id IN (?)", schedules).Exec(ctx); err != nil {
			return err
		}
		if err := deleteFilePlans(ctx, tx, "account_id", id); err != nil {
			return err
		}
		if err := deleteRunImages(ctx, tx, "account_id", id); err != nil {
			return err
		}
		if err := deleteApprovalDMs(ctx, tx, "account_id", id); err != nil {
			return err
		}
		for _, model := range []any{(*imConnectionSnapshot)(nil), (*imAutomaticPromotion)(nil), (*imDMApprover)(nil), (*imGuardrailContact)(nil), (*imUnifiedReviewer)(nil), (*imRequestOptions)(nil), (*IMCardUpdate)(nil), (*imImageBinding)(nil), (*imFileOption)(nil), (*IMScheduleRun)(nil), (*IMSchedule)(nil), (*IMMemoryProposal)(nil), (*IMApproval)(nil), (*IMInbound)(nil), (*IMOutbound)(nil), (*IMRun)(nil), (*imSessionTitle)(nil), (*IMPlace)(nil)} {
			if _, err := tx.NewDelete().Model(model).Where("account_id=?", id).Exec(ctx); err != nil {
				return err
			}
		}
		_, err := tx.NewDelete().Model(&a).WherePK().Exec(ctx)
		return err
	})
}

// MatchesStop pins a fallback stop to the actual posted message and segment.
func (s *IMStore) MatchesStop(ctx context.Context, r *IMRun, in *IMInbound) (bool, error) {
	return s.db.NewSelect().Model((*IMOutbound)(nil)).Where("run_id=? AND pause=? AND kind='stop' AND status='posted' AND posted_ts=? AND stop_token=?", r.ID, r.Pause, in.MessageTS, in.ActionValue).Exists(ctx)
}

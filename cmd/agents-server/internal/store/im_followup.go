package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/uptrace/bun"
)

// imFollowup extends a schedule without changing the layout of cron rules.
// Its immutable target is a particular thread generation, not just a channel.
type imFollowup struct {
	bun.BaseModel `bun:"table:im_followups,alias:im_followups"`

	ScheduleID     string `bun:"schedule_id,pk,type:uuid"`
	OwnerID        string `bun:"owner_id,type:uuid"`
	RequestID      string `bun:"request_id"`
	AccountVersion int
	PlaceID        string `bun:"place_id,type:uuid"`
	SessionID      string `bun:"session_id,type:uuid"`
	SessionGen     string
	ThreadTS       string `bun:"thread_ts"`
	RunAt          time.Time
	TimeZone       string
}

// Fixed reminders send the reviewed body without running a generative model.
// A schedule's execution mode cannot change after creation.
type imFixedReminder struct {
	bun.BaseModel `bun:"table:im_fixed_reminders"`
	ScheduleID    string `bun:"schedule_id,pk,type:uuid"`
}

func selectSchedules(db bun.IDB, model any) *bun.SelectQuery {
	return joinFollowups(db, model).
		ColumnExpr("im_schedules.*, f.run_at, f.time_zone, c.session_id, c.session_gen, f.thread_ts, f.request_id, cf.schedule_id IS NOT NULL AS post_to_channel, fm.schedule_id IS NOT NULL AS fixed_message")
}

func joinFollowups(db bun.IDB, model any) *bun.SelectQuery {
	return db.NewSelect().Model(model).
		Join("LEFT JOIN im_followups AS f ON f.schedule_id=im_schedules.id").
		Join("LEFT JOIN im_channel_followups AS cf ON cf.schedule_id=f.schedule_id").
		Join("LEFT JOIN im_fixed_reminders AS fm ON fm.schedule_id=f.schedule_id").
		Join("LEFT JOIN im_conversations AS c ON c.session_id=f.session_id AND c.session_gen=f.session_gen AND c.place_id=f.place_id AND c.thread_ts=f.thread_ts")
}

// MatchesFollowupRetry checks the immutable destination and mode. Once the
// owner revises a check, the key resolves to its current revision.
func (t *IMSchedule) MatchesFollowupRetry(other *IMSchedule) bool {
	if t.AccountID != other.AccountID || t.SessionID != other.SessionID || t.SessionGen != other.SessionGen ||
		t.PostToChannel != other.PostToChannel || t.FixedMessage != other.FixedMessage {
		return false
	}
	return t.Version > 1 || t.RunAt != nil && other.RunAt != nil && t.RunAt.Equal(*other.RunAt) &&
		t.TimeZone == other.TimeZone && t.Silent == other.Silent && t.Name == other.Name && t.Brief == other.Brief
}

// FollowupByRequest allows a create to be acknowledged after a lost response.
func (s *IMStore) FollowupByRequest(ctx context.Context, owner, requestID string) (*IMSchedule, error) {
	return followupByRequest(ctx, s.db, owner, requestID)
}

func followupByRequest(ctx context.Context, db bun.IDB, owner, requestID string) (*IMSchedule, error) {
	var t IMSchedule
	err := selectSchedules(db, &t).Where("f.owner_id=? AND f.request_id=?", owner, requestID).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &t, err
}

// FollowupTarget resolves an owner's visible Slack thread on the server.
// An account, channel, or member ID supplied by the caller is never sufficient.
func (s *IMStore) FollowupTarget(ctx context.Context, owner, sessionID string) (*IMSchedule, error) {
	if !IsID(sessionID) {
		return nil, ErrNotFound
	}
	var t IMSchedule
	err := s.db.NewSelect().Model((*Session)(nil)).
		ColumnExpr("s.owner_id, s.id AS session_id, s.gen AS session_gen, c.thread_ts, p.account_id, p.channel_id, p.dm, p.user_id, p.name AS target_name").
		Join("JOIN im_conversations AS c ON c.session_id=s.id AND c.session_gen=s.gen AND c.place_id=s.im_place_id").
		Join("JOIN im_places AS p ON p.id=c.place_id AND p.account_id=s.im_account_id").
		Where("s.id=? AND s.owner_id=? AND s.origin='im' AND s.im_kind='thread' AND NOT s.hidden", sessionID, owner).
		Scan(ctx, &t)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if !t.DM {
		t.UserID = ""
	}
	return &t, err
}

func saveFollowup(ctx context.Context, tx bun.Tx, t *IMSchedule, a *IMAccount, creating bool) error {
	if !t.Enabled || t.AllowRelay || t.Deadline != nil || t.TimeZone == "" || t.ThreadTS == "" || !IsID(t.SessionID) {
		return ErrIMAccess
	}
	f := imFollowup{
		ScheduleID: t.ID, OwnerID: t.OwnerID, RequestID: t.RequestID, AccountVersion: a.Version,
		SessionID: t.SessionID, SessionGen: t.SessionGen, ThreadTS: t.ThreadTS, RunAt: t.RunAt.UTC(), TimeZone: t.TimeZone,
	}
	run := IMScheduleRun{AccountID: a.ID, OwnerID: a.OwnerID, DM: t.DM, UserID: t.UserID, ChannelID: t.ChannelID}
	f.bind(&run)
	if err := checkFollowupTarget(ctx, tx, a, &run, &f.PlaceID); err != nil {
		return err
	}
	if creating {
		if f.RequestID == "" {
			return ErrIMAccess
		}
		_, err := tx.NewInsert().Model(&f).Exec(ctx)
		if err == nil && t.FixedMessage {
			_, err = tx.NewInsert().Model(&imFixedReminder{ScheduleID: t.ID}).Exec(ctx)
		}
		return err
	}
	var prev imFollowup
	channel, err := isChannelFollowup(ctx, tx, t.ID)
	if err != nil {
		return err
	}
	fixed, err := tx.NewSelect().Model((*imFixedReminder)(nil)).Where("schedule_id=?", t.ID).Exists(ctx)
	if err != nil {
		return err
	}
	if channel != t.PostToChannel || fixed != t.FixedMessage {
		return ErrIMConflict
	}
	if err := lockRow(ctx, tx, &prev, "schedule_id=?", t.ID); err != nil {
		return err
	}
	if prev.SessionID != f.SessionID || prev.SessionGen != f.SessionGen || prev.ThreadTS != f.ThreadTS ||
		prev.PlaceID != f.PlaceID || prev.AccountVersion != f.AccountVersion {
		return ErrIMConflict
	}
	t.RequestID = prev.RequestID
	_, err = tx.NewUpdate().Model(&f).Column("run_at", "time_zone").WherePK().Exec(ctx)
	return err
}

func (f *imFollowup) bind(run *IMScheduleRun) {
	deadline := f.RunAt.Add(15 * time.Minute)
	run.Version, run.SessionID, run.SessionGen, run.ThreadTS = f.AccountVersion, f.SessionID, f.SessionGen, f.ThreadTS
	run.Deadline = &deadline
}

func checkFollowupTarget(ctx context.Context, tx bun.Tx, a *IMAccount, t *IMScheduleRun, placeID *string) error {
	if t.AccountID != a.ID || t.Version != a.Version || t.OwnerID != a.OwnerID || t.AllowRelay || t.ThreadTS == "" || t.SessionID == "" || t.DM != (t.UserID != "") {
		return ErrIMAccess
	}
	var sess Session
	if err := shareRow(ctx, tx, &sess, "id=?", t.SessionID); err != nil {
		return err
	}
	if *placeID == "" {
		*placeID = sess.IMPlaceID
	}
	if !sess.IsIM() || sess.Hidden || sess.IMKind != "thread" || sess.Gen != t.SessionGen || sess.OwnerID != a.OwnerID ||
		sess.IMAccountID != a.ID || sess.IMPlaceID != *placeID || sess.AgentConfigID != a.AgentConfigID || sess.WorkspaceID != a.WorkspaceID {
		return ErrIMAccess
	}
	var conv IMConversation
	if err := shareRow(ctx, tx, &conv, "session_id=?", sess.ID); err != nil {
		return err
	}
	if conv.SessionGen != sess.Gen || conv.PlaceID != *placeID || conv.ThreadTS != t.ThreadTS {
		return ErrIMAccess
	}
	var p IMPlace
	if err := shareRow(ctx, tx, &p, "id=?", *placeID); err != nil {
		return err
	}
	if p.AccountID != a.ID || p.ChannelID != t.ChannelID || p.DM != t.DM || (p.DM && p.UserID != t.UserID) {
		return ErrIMAccess
	}
	return nil
}

// After launch the 15 minute start window no longer applies. The installation,
// execution, thread generation and proactive-message policy still do.
func checkFollowupRun(ctx context.Context, tx bun.Tx, a *IMAccount, r *IMRun, status string) error {
	if r.Version != a.Version || !r.Proactive || r.AllowRelay || r.Destination != "thread" || r.AgentConfigID != a.AgentConfigID {
		return ErrIMAccess
	}
	if paused, err := imProactivePaused(ctx, tx, "im_pause_proactive"); err != nil {
		return err
	} else if paused {
		return ErrIMAccess
	}
	var t IMScheduleRun
	if err := shareRow(ctx, tx, &t, "id=?", r.ScheduleRunID); err != nil {
		return err
	}
	if t.FireKey != "once" || t.Status != status || t.RunID != r.ID || t.SessionID != r.SessionID || t.SessionGen != r.SessionGen ||
		t.ChannelID != r.ChannelID || t.ThreadTS != r.ThreadTS || t.UserID != r.Initiator {
		return ErrIMAccess
	}
	return checkFollowupTarget(ctx, tx, a, &t, &r.PlaceID)
}

// Withdraw only a start that no run has claimed. A fresh queue ID at the
// next due time fences any connector still holding the previous snapshot.
// Keep the schedule, its request ID and the unique "once" fire key.
func withdrawFollowup(ctx context.Context, tx bun.Tx, t *IMSchedule, at time.Time) error {
	now := time.Now().UTC()
	if !t.Enabled || !at.After(now) {
		return ErrIMConflict
	}
	res, err := tx.NewDelete().Model((*IMScheduleRun)(nil)).
		Where("schedule_id=? AND schedule_version=? AND fire_key='once'", t.ID, t.Version).
		Where("status='queued' AND run_id IS NULL AND deadline>?", now).Exec(ctx)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrIMConflict
	}
	return nil
}

// A new connection revision invalidates future checks before their due time.
// The caller holds the account lock or is recovering older data at startup.
func invalidateFollowups(ctx context.Context, tx bun.Tx, accountID string) error {
	var rows []IMSchedule
	q := tx.NewSelect().Model(&rows).
		Join("JOIN im_followups AS f ON f.schedule_id=im_schedules.id").
		Join("JOIN im_accounts AS a ON a.id=im_schedules.account_id").
		Where("im_schedules.enabled AND im_schedules.last_tick_at IS NULL AND f.account_version<>a.version")
	if accountID != "" {
		q = q.Where("im_schedules.account_id=?", accountID)
	}
	if err := q.Scan(ctx); err != nil {
		return err
	}
	for i := range rows {
		if err := finishFollowup(ctx, tx, &rows[i], "skipped", "configuration changed"); err != nil {
			return err
		}
	}
	return nil
}

// ExpireQueuedFollowups settles missed starts even while Slack is offline.
// Return just the affected connections for owner notifications.
func (s *IMStore) ExpireQueuedFollowups(ctx context.Context, now time.Time) ([]IMScheduleRun, error) {
	var rows []IMScheduleRun
	err := s.db.NewUpdate().Model((*IMScheduleRun)(nil)).
		Set("status='skipped'").Set("reason='deadline expired'").Set("updated_at=?", now.UTC()).
		Where("fire_key='once' AND status='queued' AND deadline<=?", now.UTC()).
		Returning("owner_id, account_id").Scan(ctx, &rows)
	return rows, err
}

// A cancelled or invalidated follow-up keeps its creation idempotency key.
// Once a run owns the execution, stopping it goes through normal run control.
func finishFollowup(ctx context.Context, tx bun.Tx, t *IMSchedule, status, reason string) error {
	if !t.Enabled {
		return ErrIMConflict
	}
	now := time.Now().UTC()
	if t.LastTickAt.IsZero() {
		var f imFollowup
		if err := shareRow(ctx, tx, &f, "schedule_id=?", t.ID); err != nil {
			return err
		}
		run := IMScheduleRun{
			ID: NewID(), OwnerID: t.OwnerID, ScheduleID: t.ID, AccountID: t.AccountID, Name: t.Name,
			FireKey: "once", Status: status, Reason: reason, ChannelID: t.ChannelID, UserID: t.UserID,
			TargetName: t.TargetName, Brief: t.Brief, ScheduleVersion: t.Version, Silent: t.Silent, DM: t.DM,
			DueAt: f.RunAt, CreatedAt: now, UpdatedAt: now,
		}
		f.bind(&run)
		if _, err := tx.NewInsert().Model(&run).Exec(ctx); err != nil {
			return err
		}
	} else {
		res, err := tx.NewUpdate().Model((*IMScheduleRun)(nil)).Set("status=?", status).Set("reason=?", reason).
			Set("updated_at=?", now).Where("schedule_id=? AND fire_key='once' AND status='queued'", t.ID).Exec(ctx)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return ErrIMConflict
		}
	}
	_, err := tx.NewUpdate().Model(t).Set("enabled=FALSE").Set("version=version+1").Set("updated_at=?", now).Set("last_tick_at=?", now).WherePK().Exec(ctx)
	return err
}

// ClaimFollowup runs under the existing thread's hub reservation. A busy
// thread or a human request already in the inbox keeps this check queued.
func (s *IMStore) ClaimFollowup(ctx context.Context, t *IMScheduleRun, r *IMRun) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		a, err := lockInstallation(ctx, tx, r.AccountID, r.Version)
		if err != nil {
			return err
		}
		var def IMSchedule
		if err := shareRow(ctx, tx, &def, "id=?", t.ScheduleID); err != nil {
			return err
		}
		if def.Version != t.ScheduleVersion {
			return ErrIMConflict
		}
		if channel, err := isChannelFollowup(ctx, tx, def.ID); err != nil {
			return err
		} else if channel {
			return ErrIMAccess
		}
		var tick IMScheduleRun
		if err := tx.NewSelect().Model(&tick).Where("id=?", t.ID).Scan(ctx); err != nil {
			return err
		}
		now := time.Now().UTC()
		if tick.Status != "queued" || tick.FireKey != "once" || tick.ScheduleID != def.ID || def.AccountID != a.ID ||
			def.Schedule != "" || !def.Enabled || tick.ScheduleVersion != def.Version || tick.Deadline == nil || !now.Before(*tick.Deadline) {
			return ErrIMAccess
		}
		if r.Source != "followup" || r.Destination != "thread" || !r.Proactive || r.AllowRelay || r.Generation != "" || r.PlaceID == "" ||
			r.ScheduleRunID != tick.ID || r.InputID != tick.ID || r.AgentConfigID != a.AgentConfigID || r.Initiator != tick.UserID ||
			r.SessionID != tick.SessionID || r.SessionGen != tick.SessionGen || r.ChannelID != tick.ChannelID || r.ThreadTS != tick.ThreadTS {
			return ErrIMAccess
		}
		if reason, err := scheduleSkipReason(ctx, tx, a, &tick, "im_pause_proactive"); err != nil {
			return err
		} else if reason != "" {
			return ErrIMAccess
		}
		if err := checkFollowupTarget(ctx, tx, a, &tick, &r.PlaceID); err != nil {
			return err
		}
		for _, q := range []*bun.SelectQuery{
			tx.NewSelect().Model((*IMInbound)(nil)).Where("account_id=? AND channel_id=? AND thread_ts=? AND status IN ('received','queued')", a.ID, tick.ChannelID, tick.ThreadTS),
			tx.NewSelect().Model((*IMRun)(nil)).Where("session_id=? AND status IN ('running','paused')", tick.SessionID),
			blockingPosts(tx).Where("session_id=?", tick.SessionID),
		} {
			if busy, err := q.Exists(ctx); err != nil {
				return err
			} else if busy {
				return ErrIMConflict
			}
		}
		n, err := tx.NewSelect().Model((*IMRun)(nil)).Where("account_id=? AND destination<>'local' AND status='running'", a.ID).Count(ctx)
		if err != nil {
			return err
		}
		if n >= int64(a.Concurrency) {
			return ErrIMConflict
		}
		r.Status, r.CreatedAt, r.UpdatedAt = "running", now, now
		if _, err := tx.NewInsert().Model(r).Exec(ctx); err != nil {
			return err
		}
		tick.RunID, tick.Status, tick.UpdatedAt = r.ID, r.Status, now
		res, err := tx.NewUpdate().Model(&tick).Column("run_id", "status", "updated_at").WherePK().Where("status='queued'").Exec(ctx)
		if err != nil {
			return err
		}
		if err := requireRows(res); err != nil {
			return err
		}
		*t = tick
		return nil
	})
}

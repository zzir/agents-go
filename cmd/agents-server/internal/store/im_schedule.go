package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/uptrace/bun"
)

// MaxReminderChars keeps the full text visible in the Slack approval card.
const MaxReminderChars = 1800

// ValidReminder accepts only fixed bodies that can be reviewed in full.
func ValidReminder(text string, silent bool) bool {
	return !silent && strings.TrimSpace(text) != "" && utf8.RuneCountInString(text) <= MaxReminderChars
}

// IMSchedule is an owner's cron rule or a one-time request from an existing thread.
// LastTickAt advances only on automatic ticks, independently of delivery.
type IMSchedule struct {
	bun.BaseModel `bun:"table:im_schedules,alias:im_schedules"`

	ID         string     `bun:"id,pk,type:uuid" json:"id"`
	OwnerID    string     `bun:"owner_id,type:uuid,nullzero" json:"owner_id"`
	AccountID  string     `bun:"account_id,type:uuid,nullzero" json:"account_id"`
	Name       string     `json:"name"`
	Schedule   string     `json:"schedule"`
	Brief      string     `json:"brief"`
	ChannelID  string     `bun:"channel_id" json:"channel_id"`
	UserID     string     `bun:"user_id" json:"user_id"`
	TargetName string     `json:"target_name"`
	DM         bool       `bun:"dm" json:"dm"`
	Silent     bool       `json:"silent"`
	AllowRelay bool       `json:"allow_relay"`
	Enabled    bool       `json:"enabled"`
	Deadline   *time.Time `json:"deadline,omitempty"`
	Version    int        `json:"-"`
	Revision   string     `bun:"-" json:"revision"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	LastTickAt time.Time  `bun:"last_tick_at,nullzero" json:"last_tick_at"`

	// Only follow-ups have an absolute time and an originating thread.
	// PostToChannel marks a one-time post that starts a new thread in the same channel.
	PostToChannel bool `bun:"post_to_channel,scanonly" json:"post_to_channel,omitempty"`
	// FixedMessage sends the brief as a fixed reminder instead of an agent task. One-time only.
	FixedMessage bool       `bun:"fixed_message,scanonly" json:"fixed_message,omitempty"`
	RunAt        *time.Time `bun:"run_at,scanonly" json:"run_at,omitempty"`
	TimeZone     string     `bun:"time_zone,scanonly" json:"time_zone,omitempty"`
	SessionID    string     `bun:"session_id,scanonly" json:"session_id,omitempty"`
	SessionGen   string     `bun:"session_gen,scanonly" json:"session_gen,omitempty"`
	ThreadTS     string     `bun:"thread_ts,scanonly" json:"thread_ts,omitempty"`
	RequestID    string     `bun:"request_id,scanonly" json:"request_id,omitempty"`

	// Latest execution in history, including manual runs. List only.
	LastRunStatus string     `bun:"last_run_status,scanonly" json:"last_run_status,omitempty"`
	LastRunReason string     `bun:"last_run_reason,scanonly" json:"last_run_reason,omitempty"`
	LastRunAt     *time.Time `bun:"last_run_at,scanonly" json:"last_run_at,omitempty"`
}

// IMScheduleRun snapshots the target and policy at fire time. Only delivery
// receipts for this execution can make it posted. Version pins the account.
type IMScheduleRun struct {
	bun.BaseModel `bun:"table:im_schedule_runs,alias:im_schedule_runs"`

	PostToChannel   bool       `bun:"post_to_channel,scanonly" json:"-"`
	FixedMessage    bool       `bun:"fixed_message,scanonly" json:"-"`
	ID              string     `bun:"id,pk,type:uuid" json:"id"`
	OwnerID         string     `bun:"owner_id,type:uuid,nullzero" json:"owner_id"`
	AccountID       string     `bun:"account_id,type:uuid,nullzero" json:"account_id"`
	ScheduleID      string     `bun:"schedule_id,type:uuid,nullzero" json:"schedule_id"`
	Name            string     `json:"name"`
	FireKey         string     `json:"fire_key"`
	Status          string     `json:"status"`
	Reason          string     `json:"reason"`
	ChannelID       string     `bun:"channel_id" json:"channel_id"`
	UserID          string     `bun:"user_id" json:"user_id"`
	TargetName      string     `json:"target_name"`
	Brief           string     `json:"brief"`
	SessionID       string     `bun:"session_id,type:uuid,nullzero" json:"session_id"`
	SessionGen      string     `json:"session_gen"`
	RunID           string     `bun:"run_id,type:uuid,nullzero" json:"run_id"`
	FirstPostID     string     `bun:"first_post_id,type:uuid,nullzero" json:"first_post_id"`
	ThreadTS        string     `bun:"thread_ts" json:"thread_ts"`
	Version         int        `json:"version"`
	ScheduleVersion int        `json:"schedule_version"`
	Manual          bool       `json:"manual"`
	DM              bool       `bun:"dm" json:"dm"`
	Silent          bool       `json:"silent"`
	AllowRelay      bool       `json:"allow_relay"`
	Deadline        *time.Time `json:"deadline,omitempty"`
	DueAt           time.Time  `json:"due_at"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// AfterScanRow preserves the original response on idempotent replays even
// when PostgreSQL uses a different time zone. TimeZone is the user's choice.
func (t *IMSchedule) AfterScanRow(context.Context) error {
	t.Revision = Revision{t.ID, int64(t.Version)}.String()
	t.CreatedAt, t.UpdatedAt, t.LastTickAt = t.CreatedAt.UTC(), t.UpdatedAt.UTC(), t.LastTickAt.UTC()
	for _, at := range []*time.Time{t.Deadline, t.RunAt, t.LastRunAt} {
		if at != nil {
			*at = at.UTC()
		}
	}
	return nil
}

// AfterScanRow gives a replayed manual fire the same UTC timestamps.
func (r *IMScheduleRun) AfterScanRow(context.Context) error {
	r.CreatedAt, r.UpdatedAt, r.DueAt = r.CreatedAt.UTC(), r.UpdatedAt.UTC(), r.DueAt.UTC()
	if r.Deadline != nil {
		*r.Deadline = r.Deadline.UTC()
	}
	return nil
}

// GetSchedule loads one rule. The caller checks ownership.
func (s *IMStore) GetSchedule(ctx context.Context, id string) (*IMSchedule, error) {
	if !IsID(id) {
		return nil, ErrNotFound
	}
	var t IMSchedule
	err := selectSchedules(s.db, &t).Where("im_schedules.id=?", id).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &t, err
}

// GetScheduleRun loads one execution, including the destination as fired.
func (s *IMStore) GetScheduleRun(ctx context.Context, id string) (*IMScheduleRun, error) {
	if !IsID(id) {
		return nil, ErrNotFound
	}
	var run IMScheduleRun
	err := s.selectScheduleRuns(&run).Where("im_schedule_runs.id=?", id).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &run, err
}

func (s *IMStore) selectScheduleRuns(model any) *bun.SelectQuery {
	return s.db.NewSelect().Model(model).
		ColumnExpr("im_schedule_runs.*, cf.schedule_id IS NOT NULL AS post_to_channel, fm.schedule_id IS NOT NULL AS fixed_message").
		Join("LEFT JOIN im_channel_followups AS cf ON cf.schedule_id=im_schedule_runs.schedule_id").
		Join("LEFT JOIN im_fixed_reminders AS fm ON fm.schedule_id=im_schedule_runs.schedule_id")
}

// QueuedSchedules lists the oldest pending starts for one connection.
func (s *IMStore) QueuedSchedules(ctx context.Context, accountID string) ([]IMScheduleRun, error) {
	var rows []IMScheduleRun
	err := s.selectScheduleRuns(&rows).
		Where("account_id = ? AND status = 'queued'", accountID).OrderExpr("created_at, id").Limit(50).Scan(ctx)
	return rows, err
}

// SkipSchedule settles a queued start without changing one already claimed.
func (s *IMStore) SkipSchedule(ctx context.Context, id, reason string) error {
	_, err := s.db.NewUpdate().Model((*IMScheduleRun)(nil)).Set("status = 'skipped'").Set("reason = ?", reason).Set("updated_at = ?", time.Now().UTC()).Where("id = ? AND status = 'queued'", id).Exec(ctx)
	return err
}

// Schedules returns the caller's rules with the first row of each history.
// Use the schedule history index to find one ID per rule in the same query.
func (s *IMStore) Schedules(ctx context.Context, owner string) ([]IMSchedule, error) {
	var rows []IMSchedule
	err := selectSchedules(s.db, &rows).
		ColumnExpr("latest.status AS last_run_status, latest.reason AS last_run_reason, latest.created_at AS last_run_at").
		Join(`LEFT JOIN im_schedule_runs AS latest ON latest.id = (
			SELECT r.id FROM im_schedule_runs AS r
			WHERE r.schedule_id = im_schedules.id AND r.owner_id = im_schedules.owner_id AND r.account_id = im_schedules.account_id
			ORDER BY r.created_at DESC, r.id DESC LIMIT 1
		)`).
		Where("im_schedules.owner_id = ?", owner).
		OrderExpr("im_schedules.name, im_schedules.id").Scan(ctx)
	return rows, err
}

// ScheduledTicks loads just the columns needed by the shared cron clock.
func (s *IMStore) ScheduledTicks(ctx context.Context) ([]IMSchedule, error) {
	var rows []IMSchedule
	err := s.db.NewSelect().Model(&rows).
		ColumnExpr("im_schedules.id, im_schedules.owner_id, account_id, schedule, version, last_tick_at, updated_at, f.run_at").
		Join("LEFT JOIN im_followups AS f ON f.schedule_id=im_schedules.id").
		Where("enabled AND (schedule<>'' OR last_tick_at IS NULL)").Scan(ctx)
	return rows, err
}

// ScheduleRuns pages backwards within one owned schedule. The cursor stays
// stable when a new tick is inserted or an old delivery is confirmed.
func (s *IMStore) ScheduleRuns(ctx context.Context, owner, id, before string, limit int) ([]IMScheduleRun, error) {
	var rows []IMScheduleRun
	q := s.db.NewSelect().Model(&rows).Where("owner_id=? AND schedule_id=?", owner, id)
	if before != "" {
		var anchor IMScheduleRun
		err := s.db.NewSelect().Model(&anchor).Column("created_at").Where("owner_id=? AND schedule_id=? AND id=?", owner, id, before).Scan(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		q = q.Where("(created_at, id) < (?, ?)", anchor.CreatedAt, before)
	}
	err := q.OrderExpr("created_at DESC, id DESC").Limit(int64(limit)).Scan(ctx)
	return rows, err
}

// SaveSchedule pins the account version used to check the destination in
// Slack. An offline installation never prevents disabling an existing rule.
func (s *IMStore) SaveSchedule(ctx context.Context, t *IMSchedule, accountVersion, limit int) error {
	return s.saveSchedule(ctx, t, accountVersion, limit, nil)
}

func (s *IMStore) saveSchedule(ctx context.Context, t *IMSchedule, accountVersion, limit int, origin *IMRun) error {
	if t.FixedMessage && (t.RunAt == nil || !ValidReminder(t.Brief, t.Silent)) {
		return ErrIMAccess
	}
	if (t.RunAt != nil) == (t.Schedule != "") || t.PostToChannel && (t.RunAt == nil || t.DM || t.ID == "" && origin == nil) {
		return ErrIMAccess
	}
	return writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		var a IMAccount
		if err := lockRow(ctx, tx, &a, "id=?", t.AccountID); err != nil {
			return err
		}
		if a.OwnerID != t.OwnerID {
			return ErrNotFound
		}
		if a.Version != accountVersion {
			return errIMRevision
		}
		if !a.ValidAccess() {
			return ErrIMAccess
		}
		if origin != nil {
			if err := checkFollowupRequest(ctx, tx, &a, origin, t); err != nil {
				return err
			}
		}
		var prev IMSchedule
		creating := t.ID == ""
		if creating {
			// Serialize creates for this owner even across installations.
			var owner User
			if err := lockRow(ctx, tx, &owner, "id=?", a.OwnerID); err != nil {
				return err
			}
			if t.RunAt != nil {
				existing, err := followupByRequest(ctx, tx, t.OwnerID, t.RequestID)
				if err == nil {
					if !existing.MatchesFollowupRetry(t) {
						return ErrIMConflict
					}
					if origin != nil {
						match, err := pendingRequests(tx, (*IMSchedule)(nil), origin).
							Where("fr.run_id=? AND fr.schedule_id=?", origin.ID, existing.ID).Exists(ctx)
						if err != nil {
							return err
						}
						if !match {
							return ErrIMConflict
						}
					}
					*t = *existing
					return nil
				}
				if !errors.Is(err, ErrNotFound) {
					return err
				}
			}
			if origin != nil {
				if err := checkMemberFollowupLimit(ctx, tx, origin); err != nil {
					return err
				}
			}
			n, err := tx.NewSelect().Model((*IMSchedule)(nil)).Where("owner_id=?", t.OwnerID).
				Where("schedule<>'' OR last_tick_at IS NULL OR EXISTS (SELECT 1 FROM im_schedule_runs r WHERE r.schedule_id=im_schedules.id AND r.status IN ('queued','running','paused','delivering','unknown'))").Count(ctx)
			if err != nil {
				return err
			}
			if n >= int64(limit) {
				return fmt.Errorf("%w: schedule limit reached (%d per user)", ErrIMConflict, limit)
			}
		} else {
			if err := lockSchedule(ctx, tx, &prev, t); err != nil {
				return err
			}
			if (prev.Schedule == "") != (t.RunAt != nil) {
				return ErrIMConflict
			}
			if t.RunAt != nil && !prev.LastTickAt.IsZero() {
				if err := withdrawFollowup(ctx, tx, &prev, *t.RunAt); err != nil {
					return err
				}
				prev.LastTickAt = time.Time{}
			}
		}
		if creating || t.Enabled || prev.ChannelID != t.ChannelID || prev.UserID != t.UserID || prev.DM != t.DM {
			if !a.Enabled || !a.Verified || a.AgentConfigID == "" || t.ChannelID == "" || t.DM != (t.UserID != "") {
				return ErrIMAccess
			}
			if err := a.checkReferences(ctx, tx); err != nil {
				return err
			}
		}
		// Match Bun's timestamp precision so retries return the same values.
		t.Version, t.UpdatedAt = prev.Version+1, time.Now().UTC().Truncate(time.Microsecond)
		t.CreatedAt, t.LastTickAt = prev.CreatedAt, prev.LastTickAt
		if creating {
			t.ID, t.CreatedAt = NewID(), t.UpdatedAt
			if _, err := tx.NewInsert().Model(t).Exec(ctx); err != nil {
				return err
			}
		} else {
			if t.RunAt == nil {
				if err := retireQueuedTicks(ctx, tx, t.ID); err != nil {
					return err
				}
			}
			if _, err := tx.NewUpdate().Model(t).WherePK().Exec(ctx); err != nil {
				return err
			}
		}
		if t.RunAt != nil {
			if err := saveFollowup(ctx, tx, t, &a, creating); err != nil {
				return err
			}
			if origin != nil {
				if t.PostToChannel {
					if _, err := tx.NewInsert().Model(&imChannelFollowup{ScheduleID: t.ID}).Exec(ctx); err != nil {
						return err
					}
				}
				_, err := tx.NewInsert().Model(&imFollowupRequest{
					ScheduleID: t.ID, RunID: origin.ID, Requester: origin.Initiator,
				}).Exec(ctx)
				return err
			}
		}
		return nil
	})
}

func lockSchedule(ctx context.Context, tx bun.Tx, current, expected *IMSchedule) error {
	if err := lockRow(ctx, tx, current, "id=?", expected.ID); err != nil {
		return err
	}
	if current.OwnerID != expected.OwnerID || current.AccountID != expected.AccountID {
		return ErrNotFound
	}
	if current.Version != expected.Version {
		return errIMRevision
	}
	return nil
}

func retireQueuedTicks(ctx context.Context, tx bun.Tx, id string) error {
	_, err := tx.NewUpdate().Model((*IMScheduleRun)(nil)).Set("status='skipped'").Set("reason='schedule changed'").Set("updated_at=?", time.Now().UTC()).Where("schedule_id=? AND status='queued'", id).Exec(ctx)
	return err
}

// DeleteSchedule removes a rule and cancels queued ticks. A decision in
// progress must stay accessible until resolved. Keep completed executions.
func (s *IMStore) DeleteSchedule(ctx context.Context, t *IMSchedule) error {
	return writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		var a IMAccount
		if err := lockRow(ctx, tx, &a, "id=?", t.AccountID); err != nil {
			return err
		}
		if a.OwnerID != t.OwnerID {
			return ErrNotFound
		}
		var current IMSchedule
		if err := lockSchedule(ctx, tx, &current, t); err != nil {
			return err
		}
		if current.Schedule == "" {
			return finishFollowup(ctx, tx, &current, "cancelled", "cancelled by owner")
		}
		uncertain := tx.NewSelect().Model((*IMOutbound)(nil)).Column("schedule_run_id").Where("account_id=? AND status IN ('pending','sending','unknown','failed')", a.ID)
		busy, err := tx.NewSelect().Model((*IMScheduleRun)(nil)).Where("schedule_id=?", t.ID).
			Where("(status IN ('running','paused','delivering','unknown') OR id IN (?))", uncertain).Exists(ctx)
		if err != nil {
			return err
		}
		if busy {
			return fmt.Errorf("%w: finish pending runs and resolve outstanding deliveries before deletion", ErrIMConflict)
		}
		if err := retireQueuedTicks(ctx, tx, t.ID); err != nil {
			return err
		}
		_, err = tx.NewDelete().Model(&current).WherePK().Exec(ctx)
		return err
	})
}

// EnqueueSchedule records a fire and the eligibility decision under the same
// lock as account changes and cancellation. A replay returns the original
// snapshot. Only automatic ticks advance the catch-up baseline.
func (s *IMStore) EnqueueSchedule(ctx context.Context, expected *IMSchedule, due time.Time, requestID, pauseKey string) (*IMScheduleRun, bool, error) {
	key := "cron:" + strconv.FormatInt(due.Unix(), 10)
	if requestID != "" {
		key = "manual:" + strings.ToLower(requestID)
	}
	var run IMScheduleRun
	created := false
	err := writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		var a IMAccount
		if err := shareRow(ctx, tx, &a, "id=?", expected.AccountID); err != nil {
			return err
		}
		if a.OwnerID != expected.OwnerID {
			return ErrNotFound
		}
		var t IMSchedule
		state := lockSchedule(ctx, tx, &t, expected)
		if state != nil && !errors.Is(state, ErrIMConflict) {
			return state
		}
		var f imFollowup
		if t.Schedule == "" {
			if requestID != "" {
				return ErrIMConflict
			}
			if err := shareRow(ctx, tx, &f, "schedule_id=?", t.ID); err != nil {
				return err
			}
			if !f.RunAt.Equal(due) || due.After(time.Now()) {
				return ErrIMConflict
			}
			key = "once"
		}
		err := tx.NewSelect().Model(&run).Where("schedule_id=? AND fire_key=?", t.ID, key).Scan(ctx)
		// A committed manual request can still be acknowledged after an
		// edit. It must refer to the revision the caller originally saw.
		if err == nil && requestID != "" && run.ScheduleVersion != expected.Version {
			return errIMRevision
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if state != nil {
			return state
		}
		if !t.Enabled {
			return ErrIMConflict
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		if requestID == "" {
			if !due.After(t.LastTickAt) || (key != "once" && !due.After(t.UpdatedAt)) {
				return ErrIMConflict
			}
			if _, err := tx.NewUpdate().Model(&t).Set("last_tick_at=?", now).WherePK().Exec(ctx); err != nil {
				return err
			}
		}
		run = IMScheduleRun{
			ID: NewID(), OwnerID: t.OwnerID, ScheduleID: t.ID, AccountID: t.AccountID,
			Name: t.Name, FireKey: key, Status: "queued", ChannelID: t.ChannelID, UserID: t.UserID,
			TargetName: t.TargetName, Brief: t.Brief, Version: a.Version, ScheduleVersion: t.Version,
			Manual: requestID != "", DM: t.DM, Silent: t.Silent, AllowRelay: t.AllowRelay, Deadline: t.Deadline,
			DueAt: due.UTC().Truncate(time.Microsecond), CreatedAt: now, UpdatedAt: now,
		}
		if key == "once" {
			f.bind(&run)
		}
		reason, err := scheduleSkipReason(ctx, tx, &a, &run, pauseKey)
		if err != nil {
			return err
		}
		if reason != "" {
			run.Status, run.Reason = "skipped", reason
		} else if key == "once" {
			if err := checkFollowupTarget(ctx, tx, &a, &run, &f.PlaceID); err != nil {
				if !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrIMAccess) {
					return err
				}
				run.Status, run.Reason = "skipped", "original thread unavailable"
			}
		}
		_, err = tx.NewInsert().Model(&run).Exec(ctx)
		created = err == nil
		return err
	})
	return &run, created && err == nil, err
}

func scheduleSkipReason(ctx context.Context, tx bun.Tx, a *IMAccount, run *IMScheduleRun, pauseKey string) (string, error) {
	if run.Deadline != nil && !run.CreatedAt.Before(*run.Deadline) {
		return "deadline expired", nil
	}
	paused, err := imProactivePaused(ctx, tx, pauseKey)
	if err != nil {
		return "", err
	}
	if paused {
		return "proactive messages paused", nil
	}
	if !a.Enabled || !a.Verified || a.AgentConfigID == "" {
		return "account unavailable", nil
	}
	if err := a.checkReferences(ctx, tx); err != nil {
		if errors.Is(err, ErrIMAccess) || errors.Is(err, ErrNotFound) {
			return "account access revoked", nil
		}
		return "", err
	}
	return "", nil
}

// Read the site switch in the transaction admitting the start. An absent
// setting uses its default. An invalid value keeps proactive sends paused.
func imProactivePaused(ctx context.Context, tx bun.Tx, pauseKey string) (bool, error) {
	var pause Setting
	err := shareRow(ctx, tx, &pause, "key=?", pauseKey)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	paused, parseErr := strconv.ParseBool(strings.TrimSpace(pause.Value))
	return paused || parseErr != nil, nil
}

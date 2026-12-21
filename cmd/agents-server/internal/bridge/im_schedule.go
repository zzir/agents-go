package bridge

import (
	"context"
	"errors"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// IM shares the trigger clock. Its durable queue and delivery receipts
// stay independent of ordinary triggers.
type imSchedules struct {
	entries map[string]heldEntry
	changed func(ownerID, accountID string)
	wake    func(accountID string)
}

// EnableIMSchedules wires owner notifications and the connector drain before Start.
func (s *TriggerScheduler) EnableIMSchedules(changed func(string, string), wake func(string)) {
	s.im = &imSchedules{entries: map[string]heldEntry{}, changed: changed, wake: wake}
}

func (s *TriggerScheduler) reconcileIM(ctx context.Context) ([]store.IMSchedule, error) {
	if s.im == nil {
		return nil, nil
	}
	s.mu.Lock()
	all, err := s.runner.Deps.IM.ScheduledTicks(ctx)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	keep := map[string]bool{}
	for i := range all {
		if all[i].RunAt != nil {
			continue
		}
		keep[all[i].ID] = true
		s.holdIM(ctx, all[i].ID, all[i].Schedule)
	}
	for id := range s.im.entries {
		if !keep[id] {
			s.holdIM(ctx, id, "")
		}
	}
	s.mu.Unlock()
	// Startup and the minute reconciliation share this path. Never hold
	// the cron lock across a delivery, audit callback or connector wake.
	now := time.Now()
	expired, err := s.runner.Deps.IM.ExpireQueuedFollowups(ctx, now)
	if err != nil {
		return nil, err
	}
	notified := make(map[string]bool)
	for _, row := range expired {
		if !notified[row.AccountID] {
			s.im.changed(row.OwnerID, row.AccountID)
			notified[row.AccountID] = true
		}
	}
	for i := range all {
		if at := all[i].RunAt; at != nil && !at.After(now) {
			s.tickIM(&all[i], *at)
		}
	}
	return all, nil
}

func (s *TriggerScheduler) catchUpIM(all []store.IMSchedule, now time.Time) {
	for i := range all {
		t := &all[i]
		if t.RunAt != nil {
			continue
		}
		baseline := t.UpdatedAt
		if t.LastTickAt.After(baseline) {
			baseline = t.LastTickAt
		}
		due, missed := missedTick(&store.Trigger{Schedule: t.Schedule, UpdatedAt: baseline}, s.minEvery, now)
		if missed {
			s.tickIM(t, due)
		}
	}
}

// SyncIM reconciles a committed rule with the clock, including deletion.
// Re-read under the lock in case a second edit landed first.
func (s *TriggerScheduler) SyncIM(ctx context.Context, t *store.IMSchedule) {
	ctx = context.WithoutCancel(ctx)
	s.mu.Lock()
	row, err := s.runner.Deps.IM.GetSchedule(ctx, t.ID)
	switch {
	case errors.Is(err, store.ErrNotFound), err == nil && (!row.Enabled || row.RunAt != nil):
		s.holdIM(ctx, t.ID, "")
	case err != nil:
		logging.Ctx(ctx).Warn("syncing IM schedule", "error", err, "schedule_id", t.ID)
	default:
		s.holdIM(ctx, row.ID, row.Schedule)
	}
	s.mu.Unlock()
	s.im.changed(t.OwnerID, t.AccountID)
}

// holdIM runs under the clock lock. Unrelated edits never restart @every.
func (s *TriggerScheduler) holdIM(ctx context.Context, id, expr string) {
	if held, ok := s.im.entries[id]; ok {
		if held.schedule == expr {
			return
		}
		s.cron.Remove(held.id)
		delete(s.im.entries, id)
	}
	if expr == "" {
		return
	}
	sched, err := scheduleFor(expr, s.minEvery)
	if err != nil {
		logging.Ctx(ctx).Warn("invalid IM schedule", "error", err, "schedule_id", id)
		return
	}
	var entry cron.EntryID
	entry = s.cron.Schedule(sched, cron.FuncJob(func() {
		// Prev is the scheduled instant, even if this goroutine started late.
		s.mu.Lock()
		prev := s.cron.Entry(entry).Prev
		s.mu.Unlock()
		if prev.IsZero() {
			return
		}
		root := s.runner.hub.rootCtx
		t, err := s.runner.Deps.IM.GetSchedule(root, id)
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				logging.Ctx(root).Warn("reading IM schedule", "error", err, "schedule_id", id)
			}
			return
		}
		if t.Enabled && t.Schedule == expr {
			s.tickIM(t, prev)
		}
	}))
	s.im.entries[id] = heldEntry{id: entry, schedule: expr}
}

func (s *TriggerScheduler) tickIM(t *store.IMSchedule, due time.Time) {
	ctx := s.runner.hub.rootCtx
	if _, err := s.enqueueIM(ctx, t, due, ""); err != nil && !errors.Is(err, store.ErrIMConflict) && !errors.Is(err, store.ErrNotFound) {
		logging.Ctx(ctx).Warn("IM schedule did not fire", "error", err, "schedule_id", t.ID, "due", due)
	}
}

// FireIM enqueues a manual fire without moving the automatic baseline.
func (s *TriggerScheduler) FireIM(ctx context.Context, t *store.IMSchedule, requestID string) (*store.IMScheduleRun, error) {
	if t.RunAt != nil || !store.IsID(requestID) {
		return nil, store.ErrIMConflict
	}
	return s.enqueueIM(ctx, t, time.Now(), requestID)
}

func (s *TriggerScheduler) enqueueIM(ctx context.Context, t *store.IMSchedule, due time.Time, requestID string) (*store.IMScheduleRun, error) {
	r, created, err := s.runner.Deps.IM.EnqueueSchedule(ctx, t, due, requestID, settings.KeyIMPauseProactive)
	if err == nil && created {
		if !r.Manual {
			s.runner.auditAs(ctx, r.OwnerID, "trigger.im.fire", r.ScheduleID, "execution="+r.ID+" status="+r.Status)
		}
		s.im.changed(r.OwnerID, r.AccountID)
		if r.Status == "queued" {
			s.im.wake(r.AccountID)
		}
	}
	return r, err
}

// NextIMFire returns the live clock's next occurrence for an enabled rule,
// including the remaining time on an @every interval.
func (s *TriggerScheduler) NextIMFire(t *store.IMSchedule) *time.Time {
	if !t.Enabled {
		return nil
	}
	if t.RunAt != nil {
		if !t.LastTickAt.IsZero() {
			return nil
		}
		return t.RunAt
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if held, ok := s.im.entries[t.ID]; ok && held.schedule == t.Schedule {
		next := s.cron.Entry(held.id).Next
		if !next.IsZero() {
			return &next
		}
	}
	return NextCronFire(t.Schedule, time.Now())
}

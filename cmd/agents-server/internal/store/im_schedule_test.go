package store

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestIMScheduleEnqueueReplayAndVersionFences(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	rule := &IMSchedule{OwnerID: a.OwnerID, AccountID: a.ID, Name: "Review", Schedule: "@hourly", ChannelID: "C1", Brief: "Check", Enabled: true}
	if err := st.IM.SaveSchedule(ctx, rule, a.Version, 1); err != nil {
		t.Fatal(err)
	}
	if rule.Version != 1 || rule.CreatedAt.IsZero() || !rule.LastTickAt.IsZero() {
		t.Fatalf("bad initial rule %+v", rule)
	}
	other := *rule
	other.ID = ""
	if err := st.IM.SaveSchedule(ctx, &other, a.Version, 1); !errors.Is(err, ErrIMConflict) {
		t.Fatal("owner cap", err)
	}
	other.OwnerID = NewID()
	if err := st.IM.SaveSchedule(ctx, &other, a.Version, 50); !errors.Is(err, ErrNotFound) {
		t.Fatal("owner", err)
	}
	if _, _, err := st.IM.EnqueueSchedule(ctx, &other, time.Now(), NewID(), "im_pause_proactive"); !errors.Is(err, ErrNotFound) {
		t.Fatal("foreign enqueue", err)
	}
	old := *rule
	due := time.Now().UTC()
	var created atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			run, fresh, err := st.IM.EnqueueSchedule(ctx, &old, due, "", "im_pause_proactive")
			if err != nil || run.Status != "queued" || run.Manual || run.ScheduleVersion != old.Version || run.Version != a.Version || run.ChannelID != old.ChannelID || run.Brief != old.Brief {
				t.Errorf("bad tick %+v, %v", run, err)
			}
			if fresh {
				created.Add(1)
			}
		})
	}
	wg.Wait()
	queued, err := st.IM.QueuedSchedules(ctx, a.ID)
	if err != nil || created.Load() != 1 || len(queued) != 1 {
		t.Fatalf("tick count %d, queue %v: %v", created.Load(), queued, err)
	}
	baseline, err := st.IM.GetSchedule(ctx, rule.ID)
	if err != nil || baseline.LastTickAt.IsZero() {
		t.Fatal("missing tick baseline", err)
	}
	request := NewID()
	// Exercise sub-microsecond precision even on a coarser system clock.
	manualDue := due.Truncate(time.Microsecond).Add(time.Nanosecond)
	manual, fresh, err := st.IM.EnqueueSchedule(ctx, rule, manualDue, request, "im_pause_proactive")
	if err != nil || !fresh || !manual.Manual || manual.ID == queued[0].ID {
		t.Fatal("manual fire merged with automatic", err)
	}
	after, err := st.IM.GetSchedule(ctx, rule.ID)
	if err != nil || !after.LastTickAt.Equal(baseline.LastTickAt) || !after.UpdatedAt.Equal(baseline.UpdatedAt) {
		t.Fatal("manual fire moved baseline", err)
	}
	rule.ChannelID = "C2"
	if err := st.IM.SaveSchedule(ctx, rule, a.Version, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.IM.SaveSchedule(ctx, &old, a.Version, 1); !errors.Is(err, ErrIMConflict) {
		t.Fatal("stale update", err)
	}
	if err := st.IM.DeleteSchedule(ctx, &old); !errors.Is(err, ErrIMConflict) {
		t.Fatal("stale delete", err)
	}
	if _, _, err := st.IM.EnqueueSchedule(ctx, &old, time.Now(), NewID(), "im_pause_proactive"); !errors.Is(err, ErrIMConflict) {
		t.Fatal("new request on old revision", err)
	}
	replay, fresh, err := st.IM.EnqueueSchedule(ctx, &old, time.Now(), request, "im_pause_proactive")
	if err != nil || fresh || replay.ID != manual.ID || replay.ChannelID != old.ChannelID || replay.Status != "skipped" {
		t.Fatal("lost previous execution", err, replay)
	}
	if !replay.DueAt.Equal(manual.DueAt) || !replay.CreatedAt.Equal(manual.CreatedAt) {
		t.Fatal("manual fire timestamps changed on replay", manual, replay)
	}
	if _, _, err := st.IM.EnqueueSchedule(ctx, rule, time.Now(), request, "im_pause_proactive"); !errors.Is(err, ErrIMConflict) {
		t.Fatal("request replayed with changed revision", err)
	}
	if err := st.IM.Disable(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.IM.SaveSchedule(ctx, rule, a.Version, 1); !errors.Is(err, ErrIMConflict) {
		t.Fatal("saved after account changed", err)
	}
	run, _, err := st.IM.EnqueueSchedule(ctx, rule, time.Now(), NewID(), "im_pause_proactive")
	if err != nil || run.Status != "skipped" || run.Reason == "" {
		t.Fatal("disabled account", run, err)
	}
	rule.Enabled = false
	if err := st.IM.SaveSchedule(ctx, rule, a.Version+1, 1); err != nil {
		t.Fatal("could not disable offline", err)
	}
	if _, _, err := st.IM.EnqueueSchedule(ctx, rule, time.Now(), NewID(), "im_pause_proactive"); !errors.Is(err, ErrIMConflict) {
		t.Fatal("fire on disabled schedule", err)
	}
}

func TestIMScheduleDecisionsAndDeletion(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	deadline := time.Now().UTC().Add(-time.Hour)
	rule := &IMSchedule{OwnerID: a.OwnerID, AccountID: a.ID, Name: "Review", Schedule: "@hourly", ChannelID: "C1", Brief: "Check", Enabled: true, Deadline: &deadline}
	save := func() {
		t.Helper()
		if err := st.IM.SaveSchedule(ctx, rule, a.Version, 50); err != nil {
			t.Fatal(err)
		}
	}
	fire := func(status string) *IMScheduleRun {
		t.Helper()
		r, ok, err := st.IM.EnqueueSchedule(ctx, rule, time.Now(), NewID(), "im_pause_proactive")
		if err != nil || !ok || r.Status != status {
			t.Fatal("manual", err, r)
		}
		return r
	}
	save()
	if r := fire("skipped"); r.Reason != "deadline expired" || r.Deadline == nil {
		t.Fatal("expired", r)
	}
	rule.Deadline = nil
	save()
	if err := st.Settings.Set(ctx, "im_pause_proactive", "true"); err != nil {
		t.Fatal(err)
	}
	if r := fire("skipped"); r.Reason != "proactive messages paused" {
		t.Fatal("paused", r)
	}
	if err := st.Settings.Set(ctx, "im_pause_proactive", "false"); err != nil {
		t.Fatal(err)
	}
	active := fire("queued")
	if _, err := st.IM.BeginSchedule(ctx, active); err != nil {
		t.Fatal(err)
	}
	if err := st.IM.SkipSchedule(ctx, active.ID, "stale claim"); err != nil {
		t.Fatal(err)
	}
	if got, err := st.IM.GetScheduleRun(ctx, active.ID); err != nil || got.Status != "running" {
		t.Fatal("active downgraded", got, err)
	}
	if err := st.IM.DeleteSchedule(ctx, rule); !errors.Is(err, ErrIMConflict) {
		t.Fatal("deleted active", err)
	}
	if err := st.IM.Settle(ctx, active.RunID, "completed", "report", []IMOutbound{{Kind: "reply", Text: "report", Part: 1, Parts: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := st.IM.DeleteSchedule(ctx, rule); !errors.Is(err, ErrIMConflict) {
		t.Fatal("deleted pending delivery", err)
	}
	if err := st.IM.Disable(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.IM.DeleteSchedule(ctx, rule); !errors.Is(err, ErrIMConflict) {
		t.Fatal("deleted unresolved delivery", err)
	}
}

func TestIMScheduleListLatestRun(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	rule := &IMSchedule{OwnerID: a.OwnerID, AccountID: a.ID, Name: "Daily", Schedule: "@daily", ChannelID: "C1", Brief: "Check"}
	if err := st.IM.SaveSchedule(ctx, rule, a.Version, 2); err != nil {
		t.Fatal(err)
	}
	empty := *rule
	empty.ID, empty.Name = "", "Weekly"
	if err := st.IM.SaveSchedule(ctx, &empty, a.Version, 2); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	run := func(status string, created time.Time) IMScheduleRun {
		return IMScheduleRun{
			ID: NewID(), ScheduleID: rule.ID, OwnerID: a.OwnerID, AccountID: a.ID, FireKey: NewID(),
			Status: status, CreatedAt: created, UpdatedAt: created, DueAt: created,
		}
	}
	// A late update to an older run must not displace the latest fire.
	runs := []IMScheduleRun{run("failed", now.Add(-time.Hour)), run("posted", now), run("skipped", now),
		run("running", now.Add(time.Minute)), run("queued", now.Add(time.Minute))}
	runs[0].UpdatedAt = now.Add(time.Hour)
	runs[3].OwnerID, runs[4].AccountID = NewID(), NewID()
	if _, err := st.IM.db.NewInsert().Model(&runs).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	want := runs[1]
	if runs[2].ID > want.ID {
		want = runs[2]
	}
	rows, err := st.IM.Schedules(ctx, a.OwnerID)
	if err != nil || len(rows) != 2 || rows[0].ID != rule.ID || rows[0].LastRunStatus != want.Status || rows[0].LastRunAt == nil || !rows[0].LastRunAt.Equal(now) {
		t.Fatal("incorrect latest run", rows, err)
	}
	if rows[1].ID != empty.ID || rows[1].LastRunStatus != "" || rows[1].LastRunAt != nil {
		t.Fatal("unexpected run", rows[1])
	}
}

func TestIMScheduleHistoryCursor(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	id := NewID()
	sameTime := time.Now().UTC()
	rows := make([]IMScheduleRun, 5)
	for i := range rows {
		rows[i] = IMScheduleRun{ID: NewID(), ScheduleID: id, OwnerID: a.OwnerID, AccountID: a.ID, FireKey: NewID(), CreatedAt: sameTime, UpdatedAt: sameTime, DueAt: sameTime}
	}
	rows[4].ScheduleID = NewID()
	if _, err := st.IM.db.NewInsert().Model(&rows).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := st.IM.ScheduleRuns(ctx, a.OwnerID, id, rows[4].ID, 2); !errors.Is(err, ErrNotFound) {
		t.Fatal("foreign cursor", err)
	}
	if _, err := st.IM.ScheduleRuns(ctx, NewID(), id, rows[1].ID, 2); !errors.Is(err, ErrNotFound) {
		t.Fatal("foreign owner", err)
	}
	page1, err := st.IM.ScheduleRuns(ctx, a.OwnerID, id, "", 2)
	if err != nil || len(page1) != 2 {
		t.Fatal("page one", page1, err)
	}
	page2, err := st.IM.ScheduleRuns(ctx, a.OwnerID, id, page1[1].ID, 2)
	if err != nil || len(page2) != 2 || page2[0].ID >= page1[1].ID {
		t.Fatal("page two", page2, err)
	}
	if end, err := st.IM.ScheduleRuns(ctx, a.OwnerID, id, page2[1].ID, 2); err != nil || len(end) > 0 {
		t.Fatal("unexpected extra page", end, err)
	}
}

func TestPGIMReplayTimestamps(t *testing.T) {
	ctx := t.Context()
	db := pgTestDB(t)
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "SET TIME ZONE 'Asia/Singapore'"); err != nil {
		t.Fatal(err)
	}
	var d IMDefinition
	var rule IMSchedule
	var run IMScheduleRun
	for _, model := range []any{&d, &rule, &run} {
		if err := db.NewRaw("SELECT TIMESTAMPTZ '2026-01-01 12:00:00+08' AS created_at").Scan(ctx, model); err != nil {
			t.Fatal(err)
		}
	}
	for _, stamp := range []time.Time{d.CreatedAt, rule.CreatedAt, run.CreatedAt} {
		if got := stamp.Format(time.RFC3339); got != "2026-01-01T04:00:00Z" {
			t.Errorf("response timestamp changed on replay: %s", got)
		}
	}
}

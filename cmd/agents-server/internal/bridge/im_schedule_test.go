package bridge

import (
	"context"
	"testing"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func imClockFixture(t *testing.T, expr string, enabled bool) (*TriggerScheduler, *store.IMSchedule) {
	t.Helper()
	ctx := t.Context()
	r, _, _, cfgs := newTaskTestRunner(t)
	agent := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "Agent", Memory: store.MemoryGroup{Tools: true}}
	if err := cfgs.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	a := &store.IMAccount{OwnerID: store.LocalUserID, Name: "Bot", Enabled: true, AgentConfigID: agent.ID, BotToken: "bot", AppToken: "app"}
	if err := r.Deps.IM.SaveAccount(ctx, a, "mask"); err != nil {
		t.Fatal(err)
	}
	a.TeamID, a.AppID, a.BotID, a.BotUserID = "T1", "A1", "B1", "U1"
	if err := r.Deps.IM.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	def := &store.IMSchedule{OwnerID: a.OwnerID, AccountID: a.ID, ChannelID: "C01", Enabled: enabled, Name: "report", Brief: "brief", Schedule: expr}
	if err := r.Deps.IM.SaveSchedule(ctx, def, a.Version, 50); err != nil {
		t.Fatal(err)
	}
	clock := NewTriggerScheduler(r, r.Deps.Triggers)
	t.Cleanup(func() { clock.Stop(); <-clock.cron.Stop().Done() })
	return clock, def
}

func TestIMScheduleCatchUpOnceAndKeepClock(t *testing.T) {
	ctx := t.Context()
	s, def := imClockFixture(t, "@every 10m", true)
	var audits []protocol.AuditRecord
	var wakes, changes int
	s.runner.Deps.RecordAudit = func(_ context.Context, row protocol.AuditRecord) { audits = append(audits, row) }
	s.EnableIMSchedules(func(owner, account string) {
		if owner != def.OwnerID || account != def.AccountID {
			t.Error("misdirected notification")
		}
		changes++
	}, func(account string) {
		if account != def.AccountID {
			t.Error("misdirected wake")
		}
		wakes++
	})
	db := s.runner.Deps.IM
	baseline := time.Now().Add(-8 * time.Hour).Truncate(time.Second)
	if _, err := s.runner.db.NewUpdate().Model(def).Set("updated_at=?", baseline).WherePK().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	// Running now must not hide ticks missed before the manual request.
	request := store.NewID()
	for range 2 {
		if _, err := s.FireIM(ctx, def, request); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	entry := s.im.entries[def.ID]
	next := s.NextIMFire(def)
	if next == nil || len(s.entries) != 0 || len(s.im.entries) != 1 {
		t.Fatal("IM rule on wrong clock")
	}
	for range 2 {
		ticks, err := s.reconcileIM(ctx)
		if err != nil {
			t.Fatal(err)
		}
		s.catchUpIM(ticks, time.Now())
		s.reconcile(ctx)
	}
	if got := s.NextIMFire(def); got == nil || !got.Equal(*next) || entry != s.im.entries[def.ID] {
		t.Fatal("restarted interval")
	}
	rows, err := db.ScheduleRuns(ctx, def.OwnerID, def.ID, "", 50)
	if err != nil || len(rows) != 2 || rows[0].Manual || !rows[0].DueAt.Equal(baseline.Add(10*time.Minute)) || !rows[1].Manual {
		t.Fatal("expected one catch-up", rows, err)
	}
	if changes != 2 || wakes != 2 || len(audits) != 1 || audits[0].Actor.ID != def.OwnerID || audits[0].Resource != def.ID {
		t.Fatal("unexpected notifications", changes, wakes, audits)
	}
	def.Enabled = false
	if err := db.SaveSchedule(ctx, def, 1, 50); err != nil {
		t.Fatal(err)
	}
	s.SyncIM(ctx, def)
	if s.NextIMFire(def) != nil || len(s.im.entries) != 0 {
		t.Fatal("disabled rule still scheduled")
	}
	def.Enabled = true
	if err := db.SaveSchedule(ctx, def, 1, 50); err != nil {
		t.Fatal(err)
	}
	s.reconcile(ctx)
	if len(s.im.entries) != 1 {
		t.Fatal("lost Sync did not recover")
	}
	if err := db.DeleteSchedule(ctx, def); err != nil {
		t.Fatal(err)
	}
	s.reconcile(ctx)
	if len(s.im.entries) != 0 {
		t.Fatal("deleted rule still scheduled")
	}
}

func TestIMScheduleAutomaticTickWhenPaused(t *testing.T) {
	ctx := t.Context()
	s, def := imClockFixture(t, "@every 1s", true)
	s.minEvery = time.Second
	if err := s.runner.Deps.Settings.Set(ctx, settings.KeyIMPauseProactive, "true"); err != nil {
		t.Fatal(err)
	}
	changed := make(chan struct{}, 1)
	s.EnableIMSchedules(func(string, string) {
		select {
		case changed <- struct{}{}:
		default:
		}
	}, func(string) { t.Error("woke a paused account") })
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("missed automatic tick")
	}
	s.Stop()
	<-s.cron.Stop().Done()
	rows, err := s.runner.Deps.IM.ScheduleRuns(ctx, def.OwnerID, def.ID, "", 50)
	if err != nil || len(rows) == 0 || rows[0].Status != "skipped" || rows[0].Manual || rows[0].DueAt.Nanosecond() != 0 {
		t.Fatal("paused automatic tick", rows, err)
	}
	current, err := s.runner.Deps.IM.GetSchedule(ctx, def.ID)
	if err != nil || current.LastTickAt.Before(rows[0].DueAt) {
		t.Fatal("pause left a catch-up debt", current, err)
	}
}

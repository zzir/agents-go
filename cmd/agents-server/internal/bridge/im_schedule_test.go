package bridge

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func saveIMFollowup(t *testing.T, r *Runner, origin *store.IMRun, at time.Time) *store.IMSchedule {
	t.Helper()
	ctx := t.Context()
	def, err := r.Deps.IM.FollowupTarget(ctx, store.LocalUserID, origin.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	def.Name, def.Brief, def.RequestID = "Recheck", "check again", store.NewID()
	def.Enabled, def.RunAt, def.TimeZone = true, &at, "UTC"
	if err := r.Deps.IM.SaveSchedule(ctx, def, origin.Version, 50); err != nil {
		t.Fatal(err)
	}
	return def
}

func TestIMFollowupDeadline(t *testing.T) {
	ctx := t.Context()
	r, _, _, cfgs := newTaskTestRunner(t)
	agent := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "Agent", Memory: store.MemoryGroup{Tools: true}}
	if err := cfgs.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	_, origin := setupIMThread(t, r, agent.ID, "")
	future := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	restored := saveIMFollowup(t, r, origin, future)
	s := NewTriggerScheduler(r, r.Deps.Triggers)
	defer s.Stop()
	woke := make(chan time.Time, 3)
	s.EnableIMSchedules(func(string, string) {}, func(string) { woke <- time.Now() })
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	timer := func(id string) *imTimer {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.im.timers[id]
	}
	held := timer(restored.ID)
	if held == nil || !held.at.Equal(future) {
		t.Fatal("missing timer after startup")
	}
	s.reconcile(ctx)
	if timer(restored.ID) != held {
		t.Fatal("reconciliation restarted a live timer")
	}
	if err := r.Deps.IM.DeleteSchedule(ctx, restored); err != nil {
		t.Fatal(err)
	}
	s.SyncIM(ctx, restored)
	if timer(restored.ID) != nil {
		t.Fatal("cancel left a timer")
	}
	def := saveIMFollowup(t, r, origin, future)
	s.SyncIM(ctx, def)
	previous := timer(def.ID)
	if previous == nil {
		t.Fatal("create did not register the timer")
	}
	at := time.Now().UTC().Truncate(time.Second).Add(2 * time.Second)
	def.RunAt = &at
	if err := r.Deps.IM.SaveSchedule(ctx, def, origin.Version, 50); err != nil {
		t.Fatal(err)
	}
	s.SyncIM(ctx, def)
	if timer(def.ID) == previous {
		t.Fatal("reschedule kept the stale timer")
	}
	select {
	case fired := <-woke:
		if fired.Before(at) {
			t.Fatal("early fire", fired, at)
		}
	case <-time.After(time.Until(at) + 4*time.Second):
		t.Fatal("deadline did not wake the connector without a scan")
	}
	s.reconcile(ctx)
	rows, err := r.Deps.IM.ScheduleRuns(ctx, def.OwnerID, def.ID, "", 5)
	if err != nil || len(rows) != 1 || !rows[0].DueAt.Equal(at) || rows[0].CreatedAt.Before(at) || len(woke) != 0 || timer(def.ID) != nil {
		t.Fatal("wrong fire or duplicate wake", rows, err)
	}
	other := saveIMFollowup(t, r, origin, future)
	s.SyncIM(ctx, other)
	s.Stop()
	s.SyncIM(ctx, other)
	if timer(other.ID) != nil {
		t.Fatal("timer survived shutdown")
	}
}

func TestIMFollowupClock(t *testing.T) {
	ctx := t.Context()
	r, _, _, cfgs := newTaskTestRunner(t)
	agent := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "Agent", Memory: store.MemoryGroup{Tools: true}}
	if err := cfgs.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	_, origin := setupIMThread(t, r, agent.ID, "")
	now := time.Now().UTC().Truncate(time.Minute)
	due := saveIMFollowup(t, r, origin, now.Add(-10*time.Minute))
	expired := saveIMFollowup(t, r, origin, now.Add(-16*time.Minute))
	later := saveIMFollowup(t, r, origin, now.Add(time.Hour))
	s := NewTriggerScheduler(r, r.Deps.Triggers)
	defer s.Stop()
	wakes, changes := 0, 0
	s.EnableIMSchedules(func(owner, account string) {
		if owner != due.OwnerID || account != due.AccountID {
			t.Error("wrong follow-up notification")
		}
		changes++
	}, func(string) { wakes++ })
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	// A missed sync must be recovered by the next minute scan.
	newlyDue := saveIMFollowup(t, r, origin, now)
	for range 2 {
		s.reconcile(ctx)
	}
	if len(s.im.entries) != 0 || wakes != 2 {
		t.Fatal("wrong clock or repeated wake", s.im.entries, wakes)
	}
	for def, want := range map[*store.IMSchedule]string{due: "queued", expired: "skipped", newlyDue: "queued"} {
		rows, err := r.Deps.IM.ScheduleRuns(ctx, def.OwnerID, def.ID, "", 10)
		if err != nil || len(rows) != 1 || rows[0].Status != want || !rows[0].DueAt.Equal(*def.RunAt) || rows[0].SessionID != origin.SessionID {
			t.Fatal("wrong follow-up execution", rows, err)
		}
		consumed, err := r.Deps.IM.GetSchedule(ctx, def.ID)
		if err != nil || s.NextIMFires([]store.IMSchedule{*consumed})[0] != nil {
			t.Fatal("consumed follow-up still scheduled", consumed, err)
		}
	}
	if next := s.NextIMFires([]store.IMSchedule{*later})[0]; next == nil || !next.Equal(*later.RunAt) {
		t.Fatal("missing next follow-up", next)
	}
	if _, err := s.FireIM(ctx, later, store.NewID()); !errors.Is(err, store.ErrIMConflict) {
		t.Fatal("manual follow-up fire", err)
	}
	// No connector drains either queue item. The next clock pass still
	// closes both start windows and refreshes the affected owner once.
	if _, err := r.db.NewUpdate().Model((*store.IMScheduleRun)(nil)).Set("deadline=?", now).Where("status='queued'").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	before := changes
	for range 2 {
		s.reconcile(ctx)
	}
	if changes != before+1 || wakes != 2 {
		t.Fatal("unexpected notifications after expiration", changes, wakes)
	}
	for _, def := range []*store.IMSchedule{due, newlyDue} {
		rows, err := r.Deps.IM.ScheduleRuns(ctx, def.OwnerID, def.ID, "", 10)
		if err != nil || len(rows) != 1 || rows[0].Status != "skipped" || rows[0].Reason != "deadline expired" {
			t.Fatal("follow-up remained queued while offline", rows, err)
		}
	}
}

func TestIMFollowupApprovalAfterRestart(t *testing.T) {
	ctx := t.Context()
	model := execSeriesModel(t, "echo first", "echo second")
	defer model.Close()
	r, ordinary, ac := trustFixture(t, model.URL)
	ac.Memory.Tools = true
	ac.Approval = store.ApprovalGroup{}
	if _, err := r.db.NewUpdate().Model(ac).Column("memory", "approval").WherePK().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	sess, origin := setupIMThread(t, r, ac.ID, ordinary.WorkspaceID)
	db := r.Deps.IM
	if err := db.Claim(ctx, origin); err != nil {
		t.Fatal(err)
	}
	if err := db.Settle(ctx, origin.ID, "completed", "done", nil); err != nil {
		t.Fatal(err)
	}
	def := saveIMFollowup(t, r, origin, time.Now().UTC().Truncate(time.Minute))
	fire, _, err := db.EnqueueSchedule(ctx, def, *def.RunAt, "", settings.KeyIMPauseProactive)
	if err != nil {
		t.Fatal(err)
	}
	row := &store.IMRun{ID: store.NewID(), SessionID: sess.ID, SessionGen: sess.Gen, AccountID: def.AccountID, PlaceID: origin.PlaceID,
		AgentConfigID: ac.ID, Source: "followup", Destination: "thread", Proactive: true, InputID: fire.ID, ScheduleRunID: fire.ID,
		Initiator: def.UserID, ChannelID: def.ChannelID, ThreadTS: def.ThreadTS, Version: fire.Version, Input: def.Brief}
	if _, err := r.StartIMRun(row.ID, sess.ID, ac.ID, sess.WorkspaceID, row.Input, func() error { return db.ClaimFollowup(ctx, fire, row) }); err != nil {
		t.Fatal(err)
	}
	call := pausedCommand(t, r, sess.ID, row.ID)
	r.hub.waitDone(row.ID, time.Now().Add(5*time.Second))
	fresh, err := NewRunner(context.Background(), r.db, r.Deps)
	if err != nil {
		t.Fatal(err)
	}
	service := &imStub{outcome: r.IM.RecordOutcome}
	fresh.IM = service
	im, err := fresh.execution(ctx, sess, row.ID, ac.ID, sess.WorkspaceID)
	if err != nil || !strings.Contains(im.instructions(), "one-time follow-up") {
		t.Fatal("missing follow-up context", err)
	}
	altered := *im.run
	altered.AllowRelay = true
	if err := fresh.checkFollowup(ctx, im, &altered); !errors.Is(err, store.ErrIMAccess) {
		t.Fatal("accepted additional permissions", err)
	}
	pending, err := fresh.Deps.PendingApprovals.Get(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	service.check = func(context.Context, *store.IMRun) error { return nil }
	if err := fresh.ResolveSlackCall(ctx, pending, &call, &store.IMInbound{}, true); !errors.Is(err, store.ErrIMAccess) {
		t.Fatal("accepted Slack approval", err)
	}
	service.check = func(context.Context, *store.IMRun) error { return store.ErrIMAccess }
	if _, _, err := fresh.resolveTestCall(ctx, row.ID, call.ToolCallID, true, ApprovalOnce, "", nil); !errors.Is(err, store.ErrIMAccess) {
		t.Fatal("ignored revoked access", err)
	}
	service.check = func(context.Context, *store.IMRun) error { return nil }
	if out := decide(t, fresh, row.ID, call, ApprovalOnce); !out.Interrupted {
		t.Fatalf("next command should pause: %+v", out)
	}
	fresh.hub.waitDone(row.ID, time.Now().Add(5*time.Second))
	var stopped []string
	service.stop = func(id string) { stopped = append(stopped, id) }
	fresh.StopRunAfterTurn(row.ID)
	if len(stopped) != 1 || stopped[0] != row.ID {
		t.Fatalf("graceful fallback stopped relays %v, want only %s once", stopped, row.ID)
	}
	end, err := db.GetScheduleRun(ctx, fire.ID)
	if err != nil || end.Status != "cancelled" || end.RunID != row.ID || end.ThreadTS != origin.ThreadTS {
		t.Fatal("unexpected final state", end, err)
	}
}

func imClockFixture(t *testing.T, expr string, enabled bool) (*TriggerScheduler, *store.IMSchedule) {
	t.Helper()
	ctx := t.Context()
	r, _, _, cfgs := newTaskTestRunner(t)
	agent := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "Agent", Memory: store.MemoryGroup{Tools: true}}
	if err := cfgs.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	a := &store.IMAccount{OwnerID: store.LocalUserID, Name: "Bot", Enabled: true, AgentConfigID: agent.ID, BotToken: "bot", AppToken: "app"}
	if err := testdb.CreateIMAccount(ctx, r.Deps.IM, a, "mask"); err != nil {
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
	next := s.NextIMFires([]store.IMSchedule{*def})[0]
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
	if got := s.NextIMFires([]store.IMSchedule{*def})[0]; got == nil || !got.Equal(*next) || entry != s.im.entries[def.ID] {
		t.Fatal("restarted interval")
	}
	rows, err := db.ScheduleRuns(ctx, def.OwnerID, def.ID, "", 50)
	if err != nil || len(rows) != 2 || rows[0].Manual || !rows[0].DueAt.Equal(baseline.Add(10*time.Minute)) || !rows[1].Manual {
		t.Fatal("expected one catch-up", rows, err)
	}
	if changes != 2 || wakes != 2 || len(audits) != 1 || audits[0].Actor.ID != def.OwnerID || audits[0].Resource != def.ID {
		t.Fatal("unexpected notifications", changes, wakes, audits)
	}
	a, err := db.GetAccount(ctx, def.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	def.Enabled = false
	if err := db.SaveSchedule(ctx, def, a.Version, 50); err != nil {
		t.Fatal(err)
	}
	s.SyncIM(ctx, def)
	if s.NextIMFires([]store.IMSchedule{*def})[0] != nil || len(s.im.entries) != 0 {
		t.Fatal("disabled rule still scheduled")
	}
	def.Enabled = true
	if err := db.SaveSchedule(ctx, def, a.Version, 50); err != nil {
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

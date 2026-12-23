package bridge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/agents/tasks"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// holdSession occupies the session with a run that is not the trigger's, and
// returns what ends it.
func holdSession(t *testing.T, runner *Runner, sessionID, agentID string) func() {
	t.Helper()
	runID := store.NewID()
	seg, _, err := runner.hub.register(runID, sessionID, "", agentID, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	return func() { seg.finalize(); runner.hub.finish(runID, false) }
}

// agentTrigger creates an enabled trigger of the given kind that sends its
// brief to the session as a turn of the fixture's first agent.
func agentTrigger(t *testing.T, sched *TriggerScheduler, sess *store.Session, wf *store.Workflow, kind string) *store.Trigger {
	t.Helper()
	trg := &store.Trigger{Target: store.TriggerTargetAgent, AgentConfigID: wf.Steps[0].AgentConfigID, SessionID: sess.ID, Kind: kind, Brief: "triage this", Enabled: true}
	if kind == store.TriggerKindCron {
		trg.Schedule = "@daily"
	}
	if err := sched.store.Create(context.Background(), trg); err != nil {
		t.Fatal(err)
	}
	return trg
}

// owedBy returns the deliveries the trigger still has waiting.
func owedBy(t *testing.T, runner *Runner, trg *store.Trigger) []store.Wakeup {
	t.Helper()
	owed, err := runner.Deps.Wakeups.PendingFor(context.Background(), store.WakeKindTrigger, trg.ID)
	if err != nil {
		t.Fatal(err)
	}
	return owed
}

// firedBriefs returns what each turn a trigger started on the session was
// told, in order: one per trigger-fired note.
func firedBriefs(t *testing.T, runner *Runner, sessionID string) []string {
	t.Helper()
	ctx := context.Background()
	ref, err := store.RefFor(ctx, runner.db, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := store.NewEntryStoreFor(runner.db, ref).Entries(ctx, session.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	var briefs []string
	for _, e := range entries {
		if e.Display != nil && e.Display.Kind == store.DisplayTriggerFired {
			brief, _ := e.Display.Extra["brief"].(string)
			briefs = append(briefs, brief)
		}
	}
	return briefs
}

// awaitTurns waits until the trigger has started n turns on the session and
// the last of them has ended.
func awaitTurns(t *testing.T, runner *Runner, sessionID string, n int) []string {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		// The note is written by a run that already holds the session, so n
		// notes and no live run means the nth turn is over.
		briefs := firedBriefs(t, runner, sessionID)
		if _, live := runner.hub.ActiveRunForSession(sessionID); len(briefs) >= n && !live {
			return briefs
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d turns started, want %d finished", len(briefs), n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestWaitsNamesTheRefusalsThatPass(t *testing.T) {
	for _, err := range []error{
		ErrSessionBusy{RunID: "r"}, ErrSessionAwaitingApproval, ErrShuttingDown{},
		fmt.Errorf("spawning: %w", tasks.ErrTaskLimit),
	} {
		if !waits(err) {
			t.Errorf("waits(%v) = false, want a delivery to wait this out", err)
		}
	}
	for _, err := range []error{nil, ErrTriggerTarget, ErrWorkflowUnavailable, ErrSessionDeleting{SessionID: "s"}, store.ErrNotFound} {
		if waits(err) {
			t.Errorf("waits(%v) = true, want it to end the delivery", err)
		}
	}
}

// A delivery to a busy session is owed, not refused: it waits without a mark
// against the trigger, and when the session frees ONE turn carries the whole
// backlog — the brief once, each payload in its own block.
func TestDeliveryWaitsForABusySessionAndIsBatched(t *testing.T) {
	ctx := context.Background()
	srv := oneShotModel(t)
	defer srv.Close()
	runner, sess, wf, sched := triggerFixture(t, srv.URL)
	trg := agentTrigger(t, sched, sess, wf, store.TriggerKindWebhook)
	release := holdSession(t, runner, sess.ID, trg.AgentConfigID)

	for i, key := range []string{"sig-1", "sig-2"} {
		fired, err := sched.Deliver(ctx, trg.ID, fmt.Sprintf(`{"n":%d}`, i+1), key)
		if fired != nil || err != nil {
			t.Fatalf("Deliver on a busy session = %+v, %v; want it to wait", fired, err)
		}
	}
	// Waiting is still a delivery accepted: the same one again is a replay.
	if _, err := sched.Deliver(ctx, trg.ID, `{"n":1}`, "sig-1"); !errors.Is(err, ErrDeliveryReplayed) {
		t.Fatalf("a waiting delivery sent again = %v, want ErrDeliveryReplayed", err)
	}
	if owed := owedBy(t, runner, trg); len(owed) != 2 {
		t.Fatalf("%d deliveries waiting, want 2", len(owed))
	}
	rec, err := sched.store.Get(ctx, trg.ID)
	if err != nil || rec.LastError != "" || rec.LastStartedID != "" {
		t.Fatalf("record while waiting = %+v (%v), want nothing: waiting is not a failure", rec, err)
	}
	// A drain while the session is still held starts nothing and loses nothing.
	runner.drainWakeups(ctx, sess.ID)
	if owed := owedBy(t, runner, trg); len(owed) != 2 {
		t.Fatalf("%d deliveries waiting after a drain on a busy session, want 2", len(owed))
	}

	release()
	runner.drainWakeups(ctx, sess.ID)
	briefs := awaitTurns(t, runner, sess.ID, 1)
	if len(briefs) != 1 {
		t.Fatalf("%d turns, want one for the whole backlog", len(briefs))
	}
	got := briefs[0]
	if strings.Count(got, "triage this") != 1 || strings.Count(got, "<external source=\"webhook\"") != 2 ||
		strings.Index(got, `{"n":1}`) > strings.Index(got, `{"n":2}`) {
		t.Fatalf("turn = %q, want the brief once and both payloads framed, oldest first", got)
	}
	if owed := owedBy(t, runner, trg); len(owed) != 0 {
		t.Fatalf("%d deliveries still waiting after the turn", len(owed))
	}
	rec, err = sched.store.Get(ctx, trg.ID)
	if err != nil || rec.LastStartedID == "" || rec.LastError != "" {
		t.Fatalf("record after the turn = %+v (%v), want the run it started", rec, err)
	}
}

// One start carries no more than one delivery may: a backlog past that takes
// a turn each, the next started by the end of the one before.
func TestBacklogPastOneDeliverysSizeTakesAnotherTurn(t *testing.T) {
	ctx := context.Background()
	srv := oneShotModel(t)
	defer srv.Close()
	runner, sess, wf, sched := triggerFixture(t, srv.URL)
	trg := agentTrigger(t, sched, sess, wf, store.TriggerKindWebhook)
	release := holdSession(t, runner, sess.ID, trg.AgentConfigID)
	big := strings.Repeat("x", FirePayloadLimit*2/3)
	for _, key := range []string{"a", "b"} {
		if fired, err := sched.Deliver(ctx, trg.ID, key+big, key); fired != nil || err != nil {
			t.Fatalf("Deliver = %+v, %v; want it to wait", fired, err)
		}
	}
	release()
	runner.drainWakeups(ctx, sess.ID)
	briefs := awaitTurns(t, runner, sess.ID, 2)
	if len(briefs) != 2 || !strings.Contains(briefs[0], "a"+big) || strings.Contains(briefs[0], "b"+big) || !strings.Contains(briefs[1], "b"+big) {
		t.Fatalf("%d turns, want the two payloads in a turn each, oldest first", len(briefs))
	}
}

// A paused approval is waited out too (invariant 19), and the restart drain
// pays what was owed when the process went down.
func TestDeliveryWaitsOutAPausedApproval(t *testing.T) {
	ctx := context.Background()
	srv := oneShotModel(t)
	defer srv.Close()
	runner, sess, wf, sched := triggerFixture(t, srv.URL)
	pausedID := store.NewID()
	pausedRun(t, runner, sess.ID, pausedID)
	trg := agentTrigger(t, sched, sess, wf, store.TriggerKindCron)

	if fired, err := sched.Deliver(ctx, trg.ID, "", "tick-1"); fired != nil || err != nil {
		t.Fatalf("Deliver on a paused session = %+v, %v; want it to wait", fired, err)
	}
	// A tick already owed stands for the next one.
	if fired, err := sched.Deliver(ctx, trg.ID, "", "tick-2"); fired != nil || err != nil {
		t.Fatalf("a second tick = %+v, %v; want it folded into the one waiting", fired, err)
	}
	if owed := owedBy(t, runner, trg); len(owed) != 1 || owed[0].Attempt != "tick-1" {
		t.Fatalf("waiting = %+v, want the first tick alone", owed)
	}
	if rows, err := runner.Deps.PendingApprovals.ListBySession(ctx, sess.ID); err != nil || len(rows) != 1 {
		t.Fatalf("pending approvals = %d (%v), want the pause left standing", len(rows), err)
	}
	if briefs := firedBriefs(t, runner, sess.ID); len(briefs) != 0 {
		t.Fatalf("%d turns started under a pause, want none", len(briefs))
	}

	if err := runner.Deps.PendingApprovals.Delete(ctx, pausedID); err != nil {
		t.Fatal(err)
	}
	runner.DrainPendingWakeups(ctx)
	if briefs := awaitTurns(t, runner, sess.ID, 1); len(briefs) != 1 || briefs[0] != "triage this" {
		t.Fatalf("turns = %q, want the one tick's, the brief alone", briefs)
	}
}

// An approval nobody answers does not hold a delivery for good: when it
// expires, the reaper starts what waited behind it.
func TestExpiredApprovalStartsWhatWaited(t *testing.T) {
	ctx := t.Context()
	srv := oneShotModel(t)
	defer srv.Close()
	runner, sess, wf, sched := triggerFixture(t, srv.URL)
	if err := store.NewSettingStore(runner.db).Set(ctx, settings.KeyApprovalTTLMinutes, "1"); err != nil {
		t.Fatal(err)
	}
	pausedID := store.NewID()
	pausedRun(t, runner, sess.ID, pausedID)
	trg := agentTrigger(t, sched, sess, wf, store.TriggerKindCron)
	if fired, err := sched.Deliver(ctx, trg.ID, "", "tick-1"); fired != nil || err != nil {
		t.Fatalf("Deliver on a paused session = %+v, %v; want it to wait", fired, err)
	}
	if _, err := runner.db.NewUpdate().Model((*store.PendingApproval)(nil)).
		Set("created_at = ?", time.Now().Add(-2*time.Hour)).Where("run_id = ?", pausedID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	go runner.RunApprovalReaper(ctx)
	if briefs := awaitTurns(t, runner, sess.ID, 1); len(briefs) != 1 {
		t.Fatalf("%d turns after the approval expired, want the one that waited", len(briefs))
	}
}

// ageTrigger moves the trigger's last change (and fire) into the past, as a
// process that was down that long finds it.
func ageTrigger(t *testing.T, runner *Runner, trg *store.Trigger, age time.Duration) {
	t.Helper()
	if _, err := runner.db.NewUpdate().Model((*store.Trigger)(nil)).
		Set("updated_at = ?", time.Now().UTC().Add(-age)).Where("id = ?", trg.ID).Exec(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// The tick made up is the first one due since the trigger last fired or
// changed — one, however many came due after it — and only once it is past.
func TestMissedTick(t *testing.T) {
	day := func(d, h, m int) time.Time { return time.Date(2026, 11, d, h, m, 0, 0, time.UTC) }
	trg := &store.Trigger{Schedule: "CRON_TZ=UTC 0 9 * * *", UpdatedAt: day(1, 10, 0)}
	if due, missed := missedTick(trg, time.Minute, day(2, 8, 59)); missed {
		t.Fatalf("before the next tick: missed %v, want nothing", due)
	}
	for _, now := range []time.Time{day(2, 9, 0), day(2, 9, 30), day(9, 12, 0)} {
		if due, missed := missedTick(trg, time.Minute, now); !missed || !due.Equal(day(2, 9, 0)) {
			t.Fatalf("at %v: due %v missed %v, want the 2nd's 09:00, the first one missed", now, due, missed)
		}
	}
	trg.Schedule = "every morning"
	if _, missed := missedTick(trg, time.Minute, day(9, 12, 0)); missed {
		t.Fatal("a schedule the clock does not run missed a tick")
	}

	// A schedule naming no zone ticks in the server's, though the row's time
	// is stored in UTC: 16:10 is ten past four where the clock is, not in UTC.
	zone := time.FixedZone("UTC+8", 8*3600)
	local := &store.Trigger{Schedule: "10 16 * * *", UpdatedAt: day(16, 8, 8)}
	if due, missed := missedTick(local, time.Minute, day(16, 8, 9).In(zone)); missed {
		t.Fatalf("a minute before 16:10 local: missed %v, want nothing", due)
	}
	want := time.Date(2026, 11, 16, 16, 10, 0, 0, zone)
	if due, missed := missedTick(local, time.Minute, day(16, 8, 11).In(zone)); !missed || !due.Equal(want) {
		t.Fatalf("a minute after 16:10 local: due %v missed %v, want %v", due, missed, want)
	}
}

// A start makes up the tick a cron trigger missed while the process was down,
// once: the make-up is a fire like any other, so the next start finds none.
// What was switched off, never due or is not on a clock gets nothing.
func TestStartMakesUpAMissedTickOnce(t *testing.T) {
	ctx := context.Background()
	srv := oneShotModel(t)
	defer srv.Close()
	runner, sess, wf, sched := triggerFixture(t, srv.URL)
	missed := agentTrigger(t, sched, sess, wf, store.TriggerKindCron)
	fresh := agentTrigger(t, sched, sess, wf, store.TriggerKindCron)
	off := agentTrigger(t, sched, sess, wf, store.TriggerKindCron)
	hook := agentTrigger(t, sched, sess, wf, store.TriggerKindWebhook)
	off.Enabled = false
	if err := sched.store.UpdateSettings(ctx, off.ID, off); err != nil {
		t.Fatal(err)
	}
	for _, trg := range []*store.Trigger{missed, off, hook} {
		ageTrigger(t, runner, trg, 72*time.Hour)
	}

	if err := sched.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer sched.Stop()
	if briefs := awaitTurns(t, runner, sess.ID, 1); len(briefs) != 1 {
		t.Fatalf("%d turns at start, want the one tick made up for three days down", len(briefs))
	}
	rec, err := sched.store.Get(ctx, missed.ID)
	if err != nil || rec.LastStartedID == "" {
		t.Fatalf("record = %+v (%v), want the make-up recorded as the trigger's fire", rec, err)
	}
	for _, trg := range []*store.Trigger{fresh, off, hook} {
		if rec, err := sched.store.Get(ctx, trg.ID); err != nil || !rec.LastFiredAt.IsZero() {
			t.Fatalf("trigger %s fired at %v (%v), want it left alone", trg.ID, rec.LastFiredAt, err)
		}
	}

	all, err := sched.store.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sched.catchUp(all, time.Now())
	if briefs := firedBriefs(t, runner, sess.ID); len(briefs) != 1 || len(owedBy(t, runner, missed)) != 0 {
		t.Fatalf("%d turns after a second start, want the make-up made once", len(briefs))
	}
}

// A make-up that has to wait is still one: a second start folds into it.
func TestMissedTickWaitsLikeAnyOther(t *testing.T) {
	ctx := context.Background()
	srv := oneShotModel(t)
	defer srv.Close()
	runner, sess, wf, sched := triggerFixture(t, srv.URL)
	trg := agentTrigger(t, sched, sess, wf, store.TriggerKindCron)
	ageTrigger(t, runner, trg, 72*time.Hour)
	release := holdSession(t, runner, sess.ID, trg.AgentConfigID)
	all, err := sched.store.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		sched.catchUp(all, time.Now())
	}
	if owed := owedBy(t, runner, trg); len(owed) != 1 {
		t.Fatalf("%d ticks waiting after two starts, want one", len(owed))
	}
	release()
	runner.drainWakeups(ctx, sess.ID)
	if briefs := awaitTurns(t, runner, sess.ID, 1); len(briefs) != 1 {
		t.Fatalf("%d turns, want the one made up", len(briefs))
	}
}

// A trigger may have only so many deliveries waiting.
func TestDeliveryBacklogIsCapped(t *testing.T) {
	ctx := context.Background()
	srv := oneShotModel(t)
	defer srv.Close()
	runner, sess, wf, sched := triggerFixture(t, srv.URL)
	trg := agentTrigger(t, sched, sess, wf, store.TriggerKindWebhook)
	defer holdSession(t, runner, sess.ID, trg.AgentConfigID)()
	for i := range maxTriggerBacklog {
		if _, err := sched.Deliver(ctx, trg.ID, "p", fmt.Sprint("sig-", i)); err != nil {
			t.Fatalf("delivery %d: %v", i, err)
		}
	}
	if _, err := sched.Deliver(ctx, trg.ID, "p", "one-more"); !errors.Is(err, ErrTriggerBacklog) {
		t.Fatalf("a delivery past the cap = %v, want ErrTriggerBacklog", err)
	}
}

func TestDelayedWebhookUsesBriefAtAdmission(t *testing.T) {
	ctx := t.Context()
	srv := oneShotModel(t)
	defer srv.Close()
	r, sess, wf, clock := triggerFixture(t, srv.URL)
	trg := agentTrigger(t, clock, sess, wf, store.TriggerKindWebhook)

	// The handler reads the trigger before the body. A brief edit and a
	// second request can both land before the first request is verified.
	before := *trg
	trg.Brief = "new instructions"
	if err := clock.store.UpdateSettings(ctx, trg.ID, trg); err != nil {
		t.Fatal(err)
	}
	release := holdSession(t, r, sess.ID, trg.AgentConfigID)
	fired, err := clock.Deliver(ctx, trg.ID, "after edit", "sig1")
	release()
	if err != nil || fired != nil {
		t.Fatalf("queue after edit: %+v, %v", fired, err)
	}
	if _, err := clock.DeliverTo(ctx, &before, "slow body", "sig2"); err != nil {
		t.Fatal(err)
	}
	briefs := awaitTurns(t, r, sess.ID, 1)
	want := briefWith(trg, trg.Kind, "after edit", "slow body")
	if len(briefs) != 1 || briefs[0] != want {
		t.Fatalf("got %q, want one turn with %q", briefs, want)
	}
}

func TestQueuedWebhookCannotFollowAnEdit(t *testing.T) {
	for _, change := range []string{"session", "agent", "workflow", "off then on"} {
		t.Run(change, func(t *testing.T) {
			ctx := t.Context()
			r, a, wf, clock := triggerFixture(t, "https://127.0.0.1:0")
			b := &store.Session{ID: store.NewID(), OwnerID: a.OwnerID, Name: "other"}
			if err := r.Deps.Sessions.Create(ctx, b); err != nil {
				t.Fatal(err)
			}
			trg := agentTrigger(t, clock, a, wf, store.TriggerKindWebhook)
			release := holdSession(t, r, a.ID, trg.AgentConfigID)
			if fired, err := clock.Deliver(ctx, trg.ID, "for A", "sig"); err != nil || fired != nil {
				t.Fatalf("queue delivery: %v, %v", fired, err)
			}
			// A drain may have read the pending row before the edit commits.
			before := owedBy(t, r, trg)
			if len(before) != 1 {
				t.Fatalf("got %d waiting, want 1", len(before))
			}
			save := func() {
				t.Helper()
				if err := clock.store.UpdateSettings(ctx, trg.ID, trg); err != nil {
					t.Fatal(err)
				}
				clock.Sync(ctx, trg.ID)
			}
			switch change {
			case "session":
				trg.SessionID = b.ID
			case "agent":
				trg.AgentConfigID = wf.Steps[1].AgentConfigID
			case "workflow":
				trg.Target, trg.WorkflowID, trg.AgentConfigID = store.TriggerTargetWorkflow, wf.ID, ""
			case "off then on":
				trg.Enabled = false
				save()
				trg.Enabled = true
			}
			save()
			release()
			clock.payOwed(ctx, trg.ID, before)
			r.DrainPendingWakeups(ctx)
			got, err := clock.store.Get(ctx, trg.ID)
			if err != nil || got.LastStartedID != "" || len(owedBy(t, r, trg)) != 0 {
				t.Fatal("old delivery started or stayed pending", err)
			}
			if change == "session" {
				if err := r.Deps.Sessions.Delete(ctx, a.ID); err != nil {
					t.Fatal(err)
				}
				var receipt store.Wakeup
				if err := r.db.NewSelect().Model(&receipt).Where("id = ?", before[0].ID).Scan(ctx); err != nil {
					t.Fatal(err)
				}
				if receipt.State != store.WakeCancelled || receipt.Payload != "" || receipt.Inherit != "" {
					t.Fatal("retargeting must retain only an inert replay receipt")
				}
			}
			if _, err := clock.Deliver(ctx, trg.ID, "for A", "sig"); !errors.Is(err, ErrDeliveryReplayed) {
				t.Fatalf("replay after edit: %v", err)
			}
		})
	}
}

// Neither the next delivery nor a restart may carry a pre-upgrade payload
// for which the original agent or workflow cannot be established.
func TestWebhookSkipsUnboundBacklog(t *testing.T) {
	ctx := t.Context()
	r, sess, wf, clock := triggerFixture(t, "https://127.0.0.1:0")
	trg := agentTrigger(t, clock, sess, wf, store.TriggerKindWebhook)
	defer holdSession(t, r, sess.ID, trg.AgentConfigID)()
	legacy := &store.Wakeup{SessionID: sess.ID, Kind: store.WakeKindTrigger, SourceID: trg.ID, Payload: "old", Attempt: "old"}
	if _, err := r.db.NewInsert().Model(legacy).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	_, batch, id, err := clock.store.QueueDelivery(ctx, trg, "new", "new", maxTriggerBacklog)
	if err != nil || len(batch) != 1 || batch[0].ID != id {
		t.Fatal("an unbound payload joined a fresh delivery", err)
	}
	r.DrainPendingWakeups(ctx)
	if rows := owedBy(t, r, trg); len(rows) != 1 || rows[0].ID != id {
		t.Fatalf("pending after drain: %+v", rows)
	}
	if _, err := clock.Deliver(ctx, trg.ID, "old", "old"); !errors.Is(err, ErrDeliveryReplayed) {
		t.Fatalf("replay after upgrade: %v", err)
	}
}

// What waits for a trigger that is then switched off or deleted never starts.
func TestWaitingDeliveriesOfATriggerThatNoLongerFiresAreCancelled(t *testing.T) {
	ctx := context.Background()
	srv := oneShotModel(t)
	defer srv.Close()
	runner, sess, wf, sched := triggerFixture(t, srv.URL)
	off := agentTrigger(t, sched, sess, wf, store.TriggerKindWebhook)
	gone := agentTrigger(t, sched, sess, wf, store.TriggerKindWebhook)
	release := holdSession(t, runner, sess.ID, off.AgentConfigID)
	for _, trg := range []*store.Trigger{off, gone} {
		if fired, err := sched.Deliver(ctx, trg.ID, "p", "sig"); fired != nil || err != nil {
			t.Fatalf("Deliver = %+v, %v; want it to wait", fired, err)
		}
	}
	off.Enabled = false
	if err := sched.store.UpdateSettings(ctx, off.ID, off); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.db.NewDelete().Model((*store.Trigger)(nil)).Where("id = ?", gone.ID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	release()
	runner.drainWakeups(ctx, sess.ID)

	var rows []store.Wakeup
	if err := runner.db.NewSelect().Model(&rows).Where("session_id = ?", sess.ID).Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].State != store.WakeCancelled || rows[1].State != store.WakeCancelled {
		t.Fatalf("debts = %+v, want both cancelled", rows)
	}
	if briefs := firedBriefs(t, runner, sess.ID); len(briefs) != 0 {
		t.Fatalf("%d turns started, want none", len(briefs))
	}
}

// A delivery that cannot start for a reason that will not pass is not kept:
// the sender is told, and the same delivery may be sent again once it is fixed.
func TestDeliveryThatCannotStartIsForgotten(t *testing.T) {
	ctx := context.Background()
	srv := oneShotModel(t)
	defer srv.Close()
	runner, sess, wf, sched := triggerFixture(t, srv.URL)
	trg := agentTrigger(t, sched, sess, wf, store.TriggerKindWebhook)
	// Written around the store, whose cascade would take the trigger with it.
	if _, err := runner.db.NewUpdate().Model((*store.Trigger)(nil)).
		Set("agent_config_id = ?", store.NewID()).Where("id = ?", trg.ID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := sched.Deliver(ctx, trg.ID, "p", "sig"); !errors.Is(err, ErrTriggerTarget) {
			t.Fatalf("Deliver to a trigger whose agent is gone = %v, want ErrTriggerTarget both times, never a replay", err)
		}
	}
	rec, err := sched.store.Get(ctx, trg.ID)
	if err != nil || rec.LastError == "" {
		t.Fatalf("record = %+v (%v), want the failure shown on the trigger", rec, err)
	}
	var rows []store.Wakeup
	if err := runner.db.NewSelect().Model(&rows).Where("source_id = ?", trg.ID).Scan(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("debts = %+v (%v), want none kept", rows, err)
	}
}

// A workflow starts beside a run, so only the task cap makes its delivery
// wait — and a task ending is the boundary that starts it.
func TestWorkflowDeliveryWaitsAtTheTaskCap(t *testing.T) {
	ctx := context.Background()
	srv := oneShotModel(t)
	defer srv.Close()
	runner, sess, wf, sched := triggerFixture(t, srv.URL)
	trg := &store.Trigger{WorkflowID: wf.ID, SessionID: sess.ID, Kind: store.TriggerKindWebhook, Brief: "nightly review", Enabled: true}
	if err := sched.store.Create(ctx, trg); err != nil {
		t.Fatal(err)
	}
	defer holdSession(t, runner, sess.ID, wf.Steps[0].AgentConfigID)()
	var fillers []string
	for range runner.Deps.SettingReader.Int(ctx, settings.KeyMaxTasksPerSession) {
		id := store.NewID()
		fillers = append(fillers, id)
		if err := runner.Deps.Tasks.Create(ctx, &store.Task{
			ID: id, RunID: store.NewID(), ParentSessionID: sess.ID, ChildSessionID: store.NewID(), Label: "other", Status: "working",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if fired, err := sched.Deliver(ctx, trg.ID, `{"pr":7}`, "sig"); fired != nil || err != nil {
		t.Fatalf("Deliver at the task cap = %+v, %v; want it to wait", fired, err)
	}
	if owed := owedBy(t, runner, trg); len(owed) != 1 {
		t.Fatalf("%d deliveries waiting, want 1", len(owed))
	}

	if _, err := runner.db.NewDelete().Model((*store.Task)(nil)).Where("id IN (?)", bun.List(fillers)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	// The session is still busy: a workflow's start does not need it.
	runner.drainWakeups(ctx, sess.ID)
	if owed := owedBy(t, runner, trg); len(owed) != 0 {
		t.Fatalf("%d deliveries waiting under the cap, want it started", len(owed))
	}
	rows, err := runner.Deps.Tasks.ListByParent(ctx, sess.ID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("tasks = %d (%v), want the one execution", len(rows), err)
	}
	st, err := store.DecodeWorkflowState(rows[0].State)
	if err != nil || !strings.HasPrefix(st.Input, "nightly review\n\n<external source=\"webhook\"") || !strings.Contains(st.Input, `{"pr":7}`) {
		t.Fatalf("execution brief = %+v (%v), want the trigger's with the payload framed", st, err)
	}
	awaitWorkflow(t, runner, rows[0].ID, 15*time.Second)
}

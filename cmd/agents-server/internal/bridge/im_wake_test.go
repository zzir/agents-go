package bridge

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestIMWakeAfterFailedDelivery(t *testing.T) {
	for _, mode := range []string{"first", "fragment", "followup", "abandon", "revoked", "no delivery", "partial batch"} {
		t.Run(mode, func(t *testing.T) { testIMWakeAfterFailedDelivery(t, mode) })
	}
}

func testIMWakeAfterFailedDelivery(t *testing.T, mode string) {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	model, srv := newRecordingModel(t, func(int, []byte) []any { return sayOutput("update") })
	r, _, _, agents := newTaskTestRunner(t)
	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "worker", Memory: store.MemoryGroup{Tools: true},
		Model: "gpt-test", ProviderID: testProvider(t, r.db, "endpoint", "k", srv.URL)}
	must(agents.Create(ctx, ac))
	_, origin := setupIMThread(t, r, ac.ID, "")
	db := r.Deps.IM
	must(db.Claim(ctx, origin))
	must(db.Settle(ctx, origin.ID, "completed", "done", nil))
	a, err := db.GetAccount(ctx, origin.AccountID)
	must(err)
	due := time.Now().UTC().Truncate(time.Minute)
	var root *store.IMRun
	thread := "123.000001"
	if mode == "followup" {
		def := saveIMFollowup(t, r, origin, due)
		tick, _, err := db.EnqueueSchedule(ctx, def, due, "", settings.KeyIMPauseProactive)
		must(err)
		thread = def.ThreadTS
		root = &store.IMRun{ID: store.NewID(), SessionID: def.SessionID, SessionGen: def.SessionGen, AccountID: a.ID, PlaceID: origin.PlaceID,
			AgentConfigID: ac.ID, Source: "followup", Destination: "thread", Proactive: true, InputID: tick.ID, ScheduleRunID: tick.ID,
			Initiator: def.UserID, ChannelID: def.ChannelID, ThreadTS: thread, Version: tick.Version, Input: def.Brief}
		must(db.ClaimFollowup(ctx, tick, root))
	} else {
		def := &store.IMSchedule{OwnerID: a.OwnerID, AccountID: a.ID, Name: "daily", Schedule: "@daily", Enabled: true, ChannelID: "C123", Brief: "news"}
		must(db.SaveSchedule(ctx, def, a.Version, 50))
		tick, _, err := db.EnqueueSchedule(ctx, def, due, store.NewID(), settings.KeyIMPauseProactive)
		must(err)
		root, err = db.BeginSchedule(ctx, tick)
		must(err)
	}
	parts := []store.IMOutbound{{Kind: "reply", Part: 1, Parts: 1, Text: "report"}}
	switch mode {
	case "fragment":
		parts[0].Parts = 2
		parts = append(parts, store.IMOutbound{Kind: "reply", Part: 2, Parts: 2, Text: "details"})
	case "no delivery":
		parts = nil
	}
	must(db.Settle(ctx, root.ID, "completed", "report", parts))
	w := &store.Wakeup{SessionID: root.SessionID, Kind: store.WakeKindTask, SourceID: store.NewID(), Attempt: store.NewID(),
		ParentRunID: root.ID, Payload: "task result", Inherit: string(store.EncodeInherit(store.Inherit{AgentConfigID: ac.ID, IMParentRunID: root.ID}))}
	_, err = r.Deps.Wakeups.Owe(ctx, w)
	must(err)
	drain := func(want string) {
		t.Helper()
		r.DrainIMWakeups(ctx, a.ID)
		var state string
		must(r.db.NewSelect().Model(w).Column("state").WherePK().Scan(ctx, &state))
		if state != want {
			t.Fatalf("wake state %q, want %q", state, want)
		}
	}
	if mode == "no delivery" {
		drain(store.WakeCancelled)
		return
	}
	send := func(status, ts string) *store.IMOutbound {
		t.Helper()
		out, err := db.NextPosts(ctx, a.ID)
		must(err)
		if len(out) != 1 {
			t.Fatalf("expected one pending fragment, got %d", len(out))
		}
		p := &out[0]
		must(db.Sending(ctx, p, a.Version))
		must(db.Receipt(ctx, p, status, ts, "", 0))
		return p
	}
	if mode == "fragment" {
		send("posted", thread)
	}
	p := send("failed", "")
	must(db.RecoverIM(ctx))
	drain(store.WakePending)
	if mode == "abandon" {
		must(db.ResolvePost(ctx, a, p.ID, p.Version+1, "abandon", ""))
		drain(store.WakeCancelled)
		return
	}
	must(db.ResolvePost(ctx, a, p.ID, p.Version+1, "retry", ""))
	drain(store.WakePending)
	stamp := "124.000002"
	if p.Root {
		stamp = thread
	}
	send("posted", stamp)
	service := r.IM.(*imStub)
	service.check = func(context.Context, *store.IMRun) error { return errors.New("temporarily disconnected") }
	drain(store.WakePending)
	if mode == "revoked" {
		service.check = func(context.Context, *store.IMRun) error { return store.ErrIMAccess }
		drain(store.WakeCancelled)
		must(r.Deps.Sessions.Delete(ctx, root.SessionID))
		return
	}
	service.check = func(context.Context, *store.IMRun) error { return nil }
	if mode == "partial batch" {
		// A second result retires after the pending read, before the claim.
		stale := *w
		stale.ID, stale.SourceID, stale.Attempt, stale.Payload = store.NewID(), store.NewID(), store.NewID(), "obsolete"
		ok, err := r.Deps.Wakeups.Owe(ctx, &stale)
		if err != nil || !ok {
			t.Fatal("missing second wake", err)
		}
		must(r.Deps.Wakeups.CancelFor(ctx, stale.Kind, stale.SourceID, stale.Attempt))
		r.wake(ctx, root.SessionID, []store.Wakeup{*w, stale})
	} else {
		drain(store.WakeDelivered)
	}
	history, err := db.History(ctx, root.SessionID)
	must(err)
	wake := history[0]
	if wake.Source != "wake" || wake.ParentID != root.ID || wake.Destination != "thread" || wake.ThreadTS != thread || !wake.Proactive || wake.Input != w.Payload {
		t.Fatalf("wake lost original destination: %+v", wake)
	}
	if status := awaitRunSettled(t, r, wake.ID); status != RunCompleted {
		t.Fatal(status)
	}
	r.hub.waitDone(wake.ID, time.Now().Add(time.Second))
	drain(store.WakeDelivered)
	if model.bodyOfCall(1) == "" || model.bodyOfCall(2) != "" {
		t.Fatal("expected exactly one model call")
	}
}

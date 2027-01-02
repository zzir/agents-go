package store

import (
	"errors"
	"testing"
	"time"

	"github.com/uptrace/bun"
)

func TestIMScheduleReceiptBeforeMapping(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	db := st.IM
	def := &IMSchedule{OwnerID: a.OwnerID, AccountID: a.ID, Name: "Standup", Schedule: "0 9 * * *", Brief: "news", Enabled: true, ChannelID: "C", TargetName: "#news", AllowRelay: true, Silent: true}
	if err := db.SaveSchedule(ctx, def, a.Version, 50); err != nil {
		t.Fatal(err)
	}
	begin := func() (*IMScheduleRun, *IMRun) {
		t.Helper()
		tick, ok, err := db.EnqueueSchedule(ctx, def, time.Now(), NewID(), "im_pause_proactive")
		if err != nil || !ok || tick.Status != "queued" {
			t.Fatal(tick, err)
		}
		r, err := db.BeginSchedule(ctx, tick)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.BeginSchedule(ctx, tick); !errors.Is(err, ErrIMAccess) {
			t.Fatal("repeated start", err)
		}
		sess, err := st.Sessions.Get(ctx, r.SessionID)
		if err != nil || !sess.Hidden || sess.IMKind != "schedule" || sess.Name != def.Name {
			t.Fatal(sess, err)
		}
		return tick, r
	}
	tick, r := begin()
	if err := db.Settle(ctx, r.ID, "completed", "NOTHING_TO_REPORT", []IMOutbound{{Kind: "reply", Text: "NOTHING_TO_REPORT", Part: 1, Parts: 1}}); err != nil {
		t.Fatal(err)
	}
	silent, err := db.GetScheduleRun(ctx, tick.ID)
	if err != nil || silent.Status != "silent" {
		t.Fatal(silent, err)
	}
	if rows, err := db.NextPosts(ctx, a.ID); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	tick, r = begin()
	if err := db.Settle(ctx, r.ID, "completed", "daily update", []IMOutbound{{Kind: "reply", Text: "daily", Part: 1, Parts: 2}, {Kind: "reply", Text: "update", Part: 2, Parts: 2}}); err != nil {
		t.Fatal(err)
	}
	next := func() *IMOutbound {
		t.Helper()
		rows, err := db.NextPosts(ctx, a.ID)
		if err != nil || len(rows) != 1 {
			t.Fatal(rows, err)
		}
		p := &rows[0]
		if err := db.Sending(ctx, p, a.Version); err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := next()
	if !first.Root || first.ThreadTS != "" || first.Part != 1 {
		t.Fatal(first)
	}
	const root = "123.000001"
	if pending, err := db.PendingRoot(ctx, a.ID, "C", root); err != nil || !pending {
		t.Fatal("early reply not held", err)
	}
	if err := db.RecoverIM(ctx); err != nil {
		t.Fatal(err)
	}
	tick, err = db.GetScheduleRun(ctx, tick.ID)
	if err != nil || tick.Status != "unknown" {
		t.Fatal(tick, err)
	}
	if err := db.SweepSchedules(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Sessions.Get(ctx, silent.SessionID); !errors.Is(err, ErrNotFound) {
		t.Fatal("silent session retained", err)
	}
	if _, err := st.Sessions.Get(ctx, r.SessionID); err != nil {
		t.Fatal("lost uncertain session", err)
	}
	if err := db.ResolvePost(ctx, a, first.ID, first.Version+1, "posted", root); err != nil {
		t.Fatal(err)
	}
	sess, err := st.Sessions.Get(ctx, r.SessionID)
	if err != nil || sess.Hidden || sess.IMKind != "thread" {
		t.Fatal(sess, err)
	}
	conv, err := db.Conversation(ctx, r.SessionID)
	if err != nil || conv.ThreadTS != root {
		t.Fatal(conv, err)
	}
	second := next()
	if second.Root || second.ThreadTS != root || second.Part != 2 {
		t.Fatal(second)
	}
	if err := db.Receipt(ctx, second, "posted", "123.000002", "", 0); err != nil {
		t.Fatal(err)
	}
	final, err := db.GetScheduleRun(ctx, tick.ID)
	if err != nil || final.Status != "posted" || final.SessionID != sess.ID {
		t.Fatal(final, err)
	}
	if g, err := db.Relay(ctx, a, "C", root); err != nil || g.Hops != 0 {
		t.Fatal(g, err)
	}
}

func TestIMSessionOrdersAreLocalAndScoped(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	cfg, err := st.AgentConfigs.Get(ctx, a.AgentConfigID)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Session.SessionTools = true
	if err := st.AgentConfigs.Update(ctx, cfg.ID, cfg, func(*AgentConfig) error { return nil }); err != nil {
		t.Fatal(err)
	}
	for _, im := range []bool{false, true} {
		parent := &Session{ID: NewID(), Name: "parent", OwnerID: a.OwnerID, AgentConfigID: cfg.ID}
		if im {
			parent.Origin = "im"
			parent.IMKind = "thread"
			parent.IMAccountID = a.ID
			parent.IMPlaceID = NewID()
		}
		if err := st.Sessions.Create(ctx, parent); err != nil {
			t.Fatal(err)
		}
		o := SessionOrder{ParentID: parent.ID, ParentGen: parent.Gen, OwnerID: a.OwnerID, AgentID: cfg.ID, RootID: NewID(), Text: "local work", Version: a.Version}
		if im {
			root := &IMRun{ID: o.RootID, SessionID: parent.ID, SessionGen: parent.Gen, AccountID: a.ID, AgentConfigID: cfg.ID,
				PlaceID: parent.IMPlaceID, Version: a.Version, Initiator: "U12", Source: "slack", Status: "running", Destination: "thread"}
			if _, err := st.IM.db.NewInsert().Model(root).Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.Sessions.QueueOrder(ctx, &o, "child"); err != nil {
			t.Fatal(err)
		}
		child, err := st.Sessions.Get(ctx, o.SessionID)
		if err != nil || !parent.CanDirect(child) || child.Hidden || child.IMPlaceID != parent.IMPlaceID {
			t.Fatal(child, err)
		}
		sibling := *child
		sibling.Hidden = true
		if parent.CanReadSession(&sibling) {
			t.Fatal("read hidden session")
		}
		sibling = *child
		if im {
			sibling.IMPlaceID = NewID()
		} else {
			sibling.Origin = "im"
		}
		if parent.CanReadSession(&sibling) || child.CanDirect(parent) {
			t.Fatal("escaped session scope")
		}
		recurse := o
		recurse.SessionID = ""
		recurse.ParentID, recurse.ParentGen = child.ID, child.Gen
		if err := st.Sessions.QueueOrder(ctx, &recurse, "nested"); err == nil {
			t.Fatal("recursive start")
		}
		follow := o
		follow.Text = "then send"
		if err := st.Sessions.QueueOrder(ctx, &follow, ""); err != nil {
			t.Fatal(err)
		}
		for _, expected := range []SessionOrder{o, follow} {
			for _, sessionID := range []string{"", expected.SessionID} {
				rows, err := st.Sessions.Orders(ctx, sessionID)
				if err != nil || len(rows) != 1 || rows[0].ID != expected.ID {
					t.Fatal(rows, err)
				}
			}
			runID := NewID()
			if im && st.Sessions.TakeOrder(ctx, &expected, o.RootID) == nil {
				t.Fatal("run ID collision consumed the order")
			}
			if err := st.Sessions.TakeOrder(ctx, &expected, runID); err != nil {
				t.Fatal(err)
			}
			if err := st.Sessions.TakeOrder(ctx, &expected, NewID()); err == nil {
				t.Fatal("order replay")
			}
			if im {
				r, err := st.IM.GetRun(ctx, runID)
				if err != nil || r.Destination != "local" || r.Source != "session" || r.Initiator != "U12" || r.ParentID != o.RootID {
					t.Fatal(r, err)
				}
				if err := st.IM.Settle(ctx, r.ID, "completed", "local", nil); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

func TestIMPauseFencesUnsentWork(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	db := st.IM
	def := &IMSchedule{OwnerID: a.OwnerID, AccountID: a.ID, ChannelID: "C1", Brief: "check", Schedule: "@hourly", Enabled: true}
	if err := db.SaveSchedule(ctx, def, a.Version, 50); err != nil {
		t.Fatal(err)
	}
	var running *IMRun
	var queued *IMScheduleRun
	for i := range 2 {
		tick, _, err := db.EnqueueSchedule(ctx, def, time.Now(), NewID(), "im_pause_proactive")
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			running, err = db.BeginSchedule(ctx, tick)
			if err != nil {
				t.Fatal(err)
			}
		} else {
			queued = tick
		}
	}
	settings := NewSettingStore(db.db.(*bun.DB))
	for _, value := range []string{"true", "false"} {
		if err := settings.Set(ctx, "im_pause_proactive", value); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Settle(ctx, running.ID, "completed", "should stay local", []IMOutbound{{Kind: "reply", Part: 1, Parts: 1, Text: "should stay local"}}); err != nil {
		t.Fatal(err)
	}
	if rows, err := db.NextPosts(ctx, a.ID); err != nil || len(rows) != 0 {
		t.Fatal("scheduled reply escaped after resume", rows, err)
	}
	for key, status := range map[string]string{running.ScheduleRunID: "abandoned", queued.ID: "skipped"} {
		if tick, err := db.GetScheduleRun(ctx, key); err != nil || tick.Status != status {
			t.Fatal(tick, err)
		}
	}
}

func TestIMAgentDeletionFencesOldWork(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	if err := st.IM.Receive(ctx, &IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", TS: "12.345", ThreadTS: "12.345", ChannelID: "C1", UserID: "U1", Text: "sensitive"}); err != nil {
		t.Fatal(err)
	}
	if err := st.AgentConfigs.DeleteOwnedBy(ctx, a.AgentConfigID, a.OwnerID); err != nil {
		t.Fatal(err)
	}
	current, err := st.IM.GetAccount(ctx, a.ID)
	if err != nil || current.Enabled || current.AgentConfigID != "" || current.Version <= a.Version {
		t.Fatal("installation still active", err)
	}
	if rows, err := st.IM.Queue(ctx, a.ID); err != nil || len(rows) != 0 {
		t.Fatal("stale queued work", err)
	}
}

func TestSessionOrdersDoNotReviveAfterGrantRestored(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	cfg, err := st.AgentConfigs.Get(ctx, a.AgentConfigID)
	if err != nil {
		t.Fatal(err)
	}
	setTools := func(on bool) {
		t.Helper()
		cfg.Session.SessionTools = on
		if err := st.AgentConfigs.Update(ctx, cfg.ID, cfg, nil); err != nil {
			t.Fatal(err)
		}
	}
	setTools(true)
	parent := &Session{ID: NewID(), OwnerID: a.OwnerID, AgentConfigID: cfg.ID}
	if err := st.Sessions.Create(ctx, parent); err != nil {
		t.Fatal(err)
	}
	o := SessionOrder{ParentID: parent.ID, ParentGen: parent.Gen, OwnerID: a.OwnerID, AgentID: cfg.ID, RootID: NewID(), Text: "old instruction"}
	for _, change := range []string{"parent", "child", "disable"} {
		if err := st.Sessions.QueueOrder(ctx, &o, "work"); err != nil {
			t.Fatal(err)
		}
		if change == "disable" {
			setTools(false)
			setTools(true)
		} else {
			id := parent.ID
			if change == "child" {
				id = o.SessionID
			}
			for _, owner := range []string{NewID(), a.OwnerID} {
				if err := st.Sessions.SetOwner(ctx, id, owner); err != nil {
					t.Fatal(err)
				}
			}
		}
		if rows, err := st.Sessions.Orders(ctx, ""); err != nil || len(rows) != 0 {
			t.Fatal(change, rows, err)
		}
		if err := st.Sessions.TakeOrder(ctx, &o, NewID()); err == nil {
			t.Fatal(change, "a stale in-memory order survived revocation")
		}
	}
}

func TestIMSessionOrderDuringAccountEdit(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	cfg, err := st.AgentConfigs.Get(ctx, a.AgentConfigID)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Session.SessionTools = true
	if err := st.AgentConfigs.Update(ctx, cfg.ID, cfg, nil); err != nil {
		t.Fatal(err)
	}
	parent := &Session{ID: NewID(), OwnerID: a.OwnerID, AgentConfigID: cfg.ID, Origin: "im", IMKind: "thread", IMAccountID: a.ID, IMPlaceID: NewID()}
	if err := st.Sessions.Create(ctx, parent); err != nil {
		t.Fatal(err)
	}
	o := SessionOrder{ParentID: parent.ID, ParentGen: parent.Gen, OwnerID: a.OwnerID, AgentID: cfg.ID, RootID: NewID(), Text: "local work", Version: a.Version}
	queued := make(chan error, 1)
	go func() { queued <- st.Sessions.QueueOrder(ctx, &o, "work") }()
	edit := st.IM.SaveAccount(ctx, a, "********")
	if err := <-queued; err != nil && !errors.Is(err, ErrIMAccess) {
		t.Fatal(err)
	}
	if edit != nil {
		t.Fatal(edit)
	}
	if rows, err := st.Sessions.Orders(ctx, ""); err != nil || len(rows) != 0 {
		t.Fatal("pending orders after installation edit", rows, err)
	}
}

func TestIMRecoveryCountsDowntimeOnly(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	db := st.IM
	now := time.Now().UTC()
	old := now.Add(-24 * time.Hour)
	for _, status := range []string{"received", "queued", "paused"} {
		row := &IMInbound{ID: NewID(), AccountID: a.ID, Version: a.Version, EventType: "message", ChannelID: "C", ThreadTS: status, TS: status, Status: status, Text: "message", CreatedAt: old, UpdatedAt: old}
		if _, err := db.db.NewInsert().Model(row).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, elapsed := range []time.Duration{time.Minute, 2 * time.Hour} {
		if err := db.MarkWaiting(ctx, now.Add(-elapsed)); err != nil {
			t.Fatal(err)
		}
		if err := db.RecoverIM(ctx); err != nil {
			t.Fatal(err)
		}
		var rows []IMInbound
		if err := db.db.NewSelect().Model(&rows).Where("account_id=?", a.ID).Scan(ctx); err != nil || len(rows) != 3 {
			t.Fatal(err, rows)
		}
		for _, row := range rows {
			expired := elapsed > time.Hour && row.Status != "paused"
			if (row.Reason == "expired") != expired || (row.Text == "") != expired {
				t.Fatal("incorrect expiry", elapsed, row.Status, row.Reason)
			}
		}
	}
}

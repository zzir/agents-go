package store

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestIMAutomaticQueue(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	db := st.IM
	receive := func(kind, ts, root string) *IMInbound {
		t.Helper()
		in := &IMInbound{AccountID: a.ID, Version: a.Version, EventType: kind, ChannelID: "C", TS: ts, ThreadTS: root, UserID: "U1", Text: "input"}
		if err := db.Receive(ctx, in); err != nil {
			t.Fatal(err)
		}
		return in
	}
	first := receive("candidate", "1.001", "1.001")
	second := receive("candidate", "1.002", "1.001")
	if ok, err := db.Superseded(ctx, first); err != nil || !ok {
		t.Fatal("burst not combined", err)
	}
	if err := db.Reject(ctx, *first, "superseded", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Attach(ctx, second, &IMPlace{AccountID: a.ID, ChannelID: "C"}, "", ""); !errors.Is(err, ErrIMAccess) {
		t.Fatal("candidate attached before a decision", err)
	}
	receive("message", "1.003", "1.001")
	if ok, err := db.Superseded(ctx, second); err != nil || ok {
		t.Fatal("unverified mention displaced a candidate", err)
	}
	heads, err := db.Queue(ctx, a.ID)
	if err != nil || len(heads) != 1 || heads[0].EventType != "message" {
		t.Fatal("direct mention must bypass an older candidate", heads, err)
	}
	for i := range 7 {
		if i == 6 {
			// The six messages waited two minutes before promotion. Recovery
			// must preserve their recent charges regardless of receipt age.
			past := time.Now().Add(-2 * time.Minute)
			if _, err := db.db.NewUpdate().Model((*IMInbound)(nil)).Set("created_at=?", past).Where("event_type='automatic'").Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if err := db.RecoverIM(ctx); err != nil {
				t.Fatal(err)
			}
		}
		stamp := fmt.Sprintf("%d.001", i+2)
		in := receive("candidate", stamp, stamp)
		if err := db.PromoteCandidate(ctx, in); err != nil {
			t.Fatal(err)
		}
		if pending, err := db.CandidatePending(ctx, in); err != nil || pending {
			t.Fatal("stale decision on promoted message", err)
		}
		if err := db.Reject(ctx, *in, "stale", nil); !errors.Is(err, ErrNotFound) {
			t.Fatal("stale rejection changed promoted message", err)
		}
		var row IMInbound
		if err := db.db.NewSelect().Model(&row).Where("id=?", in.ID).Scan(ctx); err != nil {
			t.Fatal(err)
		}
		if i < 6 && row.EventType != "automatic" || i == 6 && (row.Status != "rejected" || row.Text != "") {
			t.Fatal("automatic reply budget", i, row.Status)
		}
	}
	before, err := db.Queue(ctx, a.ID)
	if err != nil || len(before) != 7 {
		t.Fatal("restart lost pending decisions", len(before), err)
	}
	// The heartbeat must release the old budget even while the
	// earlier automatic turns are still waiting.
	if _, err := db.db.NewUpdate().Model((*imAutomaticPromotion)(nil)).
		Set("promoted_at=?", time.Now().Add(-90*time.Second)).Where("account_id=?", a.ID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkWaiting(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if n, err := db.db.NewSelect().Model((*imAutomaticPromotion)(nil)).Count(ctx); err != nil || n != 0 {
		t.Fatal("expired promotions retained", n, err)
	}
	current := receive("candidate", "10.001", "10.001")
	if err := db.PromoteCandidate(ctx, current); err != nil {
		t.Fatal(err)
	}
	var after IMInbound
	if err := db.db.NewSelect().Model(&after).Where("id=?", current.ID).Scan(ctx); err != nil || after.EventType != "automatic" {
		t.Fatal("old promotions still consumed the new budget", after.Reason, err)
	}
	if err := st.Settings.Set(ctx, "im_pause_proactive", "true"); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Queue(ctx, a.ID)
	if err != nil || len(rows) != 1 || rows[0].EventType != "message" {
		t.Fatal("pause must keep direct mentions only", len(rows), err)
	}
}

func TestIMDelayedSlackEvents(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	db := st.IM
	receive := func(kind, ts string) *IMInbound {
		t.Helper()
		in := &IMInbound{AccountID: a.ID, Version: a.Version, ChannelID: "C", ThreadTS: "9.000", TS: ts, EventType: kind, UserID: "U1", Text: "input"}
		if err := db.Receive(ctx, in); err != nil {
			t.Fatal(err)
		}
		return in
	}
	latest := receive("candidate", "10.001")
	older := receive("candidate", "9.999999")
	if stale, err := db.Superseded(ctx, latest); err != nil || stale {
		t.Fatal("late callback displaced newer question", err)
	}
	if stale, err := db.Superseded(ctx, older); err != nil || !stale {
		t.Fatal("older callback would repeat the answer", err)
	}
	// The delayed mention outranks only questions posted before it.
	mention := receive("message", "10.000")
	p := &IMPlace{AccountID: a.ID, ChannelID: "C"}
	if _, err := db.Attach(ctx, mention, p, "title", ""); err != nil {
		t.Fatal(err)
	}
	if err := db.Reject(ctx, *mention, "test complete", nil); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Queue(ctx, a.ID)
	if err != nil || len(rows) != 1 || rows[0].ID != latest.ID {
		t.Fatal("mention discarded a later question", rows, err)
	}
}

func TestIMThreadMuteBySlackTime(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	db := st.IM
	now := time.Now().UTC()
	for i, event := range []struct {
		kind, ts string
		muted    bool
	}{
		{"candidate", "10.200", true},
		{"message", "9.999999", true},
		{"message", "10.300", false},
		{"stop", "stop:10.250", false},
		{"action", "action:C:10.3:U1:stop:10.400", true},
		{"message", "10.399999", true},
		{"message", "10.400001", false},
	} {
		at := now.Add(time.Duration(i) * time.Second)
		in := &IMInbound{ID: NewID(), AccountID: a.ID, Version: a.Version, ChannelID: "C", ThreadTS: "9.000", UserID: "U1",
			EventType: event.kind, TS: event.ts, Status: "completed", CreatedAt: at, UpdatedAt: at}
		if event.kind != "message" {
			in.Status, in.Reason = "rejected", "thread muted"
		}
		if _, err := db.db.NewInsert().Model(in).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if muted, err := db.ThreadMuted(ctx, in); err != nil || muted != event.muted {
			t.Fatalf("after %s mute=%v, want %v: %v", event.ts, muted, event.muted, err)
		}
	}
}

func TestIMAutomaticExpiry(t *testing.T) {
	for _, phase := range []string{"heartbeat", "restart", "admission"} {
		t.Run(phase, func(t *testing.T) {
			ctx := t.Context()
			st, a := testIMAccount(t)
			db := st.IM
			receive := func(kind, ts, thread string) *IMInbound {
				t.Helper()
				in := &IMInbound{AccountID: a.ID, Version: a.Version, EventType: kind, ChannelID: "C", ThreadTS: thread, TS: ts, UserID: "U1", Text: "question", Files: StringList{"example.txt"}}
				if err := db.Receive(ctx, in); err != nil {
					t.Fatal(err)
				}
				return in
			}
			first := receive("message", "1.000", "1.000")
			place := &IMPlace{AccountID: a.ID, ChannelID: "C"}
			conv, err := db.Attach(ctx, first, place, "numbers", "")
			if err != nil {
				t.Fatal(err)
			}
			run := &IMRun{ID: NewID(), SessionID: conv.SessionID, SessionGen: conv.SessionGen, PlaceID: place.ID, AccountID: a.ID, AgentConfigID: a.AgentConfigID,
				InboundID: first.ID, ChannelID: first.ChannelID, ThreadTS: first.ThreadTS, Initiator: first.UserID, Source: "slack", Destination: "thread", Version: a.Version, Generation: first.Generation}
			if err := db.Claim(ctx, run); err != nil {
				t.Fatal(err)
			}
			direct := receive("message", "1.001", "1.000")
			if _, err := db.Attach(ctx, direct, place, "numbers", ""); err != nil {
				t.Fatal(err)
			}
			for i := range 32 {
				in := receive("candidate", fmt.Sprintf("1.%03d", i+2), "1.000")
				if i == 0 {
					if err := db.PromoteCandidate(ctx, in); err != nil {
						t.Fatal(err)
					}
				}
			}
			past := time.Now().Add(-6 * time.Minute)
			if _, err := db.db.NewUpdate().Model((*IMInbound)(nil)).Set("created_at=?", past).Where("event_type IN ('candidate','automatic')").Exec(ctx); err != nil {
				t.Fatal(err)
			}
			var fresh *IMInbound
			switch phase {
			case "heartbeat":
				err = db.MarkWaiting(ctx, time.Now())
			case "restart":
				err = db.RecoverIM(ctx)
			case "admission":
				fresh = receive("candidate", "2.001", "2.001")
			}
			if err != nil {
				t.Fatal(err)
			}
			n, err := db.db.NewSelect().Model((*IMInbound)(nil)).
				Where("thread_ts='1.000' AND status='rejected' AND reason='expired' AND text='' AND files IS NULL").Count(ctx)
			if err != nil || n != 32 {
				t.Fatal("did not clear expired bodies behind a busy thread", n, err)
			}
			if fresh == nil {
				fresh = receive("candidate", "2.001", "2.001")
			}
			rows, err := db.Queue(ctx, a.ID)
			if err != nil || len(rows) != 2 || rows[0].ID != direct.ID || rows[1].ID != fresh.ID {
				t.Fatal("expired turn blocked a different thread", rows, err)
			}
		})
	}
}

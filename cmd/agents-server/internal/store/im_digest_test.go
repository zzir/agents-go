package store

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func newPersonalDigest(t *testing.T) (*IMStore, *IMAccount, *IMSchedule) {
	t.Helper()
	ctx := t.Context()
	st, team := testIMAccount(t)
	a := &IMAccount{OwnerID: team.OwnerID, AgentConfigID: team.AgentConfigID, Name: "personal", Access: "personal", Members: StringList{"U1"}, BotToken: "bot", AppToken: "app", Enabled: true}
	if err := st.IM.SaveAccount(ctx, a, "********"); err != nil {
		t.Fatal(err)
	}
	a.TeamID, a.AppID, a.BotID, a.BotUserID = "T", "AP", "BP", "UP"
	if err := st.IM.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	def := &IMSchedule{OwnerID: a.OwnerID, AccountID: a.ID, Name: "Catch up", Schedule: "@hourly", Brief: "Pending replies", DM: true, UserID: "U1", ChannelID: "D1", Digest: true, Silent: true, Enabled: true}
	if err := st.IM.SaveSchedule(ctx, def, a.Version, 50); err != nil {
		t.Fatal(err)
	}
	return st.IM, a, def
}

func digestStart(t *testing.T, db *IMStore, def *IMSchedule) *IMRun {
	t.Helper()
	ctx := t.Context()
	tick, ok, err := db.EnqueueSchedule(ctx, def, time.Now(), NewID(), "im_pause_proactive")
	if err != nil || !ok || tick.Status != "queued" {
		t.Fatal(tick, err)
	}
	r, err := db.BeginSchedule(ctx, tick)
	if err != nil {
		t.Fatal(err)
	}
	run, err := db.GetRun(ctx, r.ID)
	if err != nil || !run.Digest || !strings.Contains(run.Input, "DIGEST_COMPLETE") || !strings.Contains(run.Input, def.Brief) {
		t.Fatal(run, err)
	}
	return run
}

func TestPersonalDigestProgress(t *testing.T) {
	ctx := t.Context()
	db, a, def := newPersonalDigest(t)
	cursor := func() *time.Time {
		row, err := db.GetSchedule(ctx, def.ID)
		if err != nil || !row.Digest {
			t.Fatal(row, err)
		}
		return row.CoveredUntil
	}
	r := digestStart(t, db, def)
	if err := db.RecordDigestRead(ctx, r.ScheduleRunID, true, false); err != nil {
		t.Fatal(err)
	}
	if err := db.Settle(ctx, r.ID, "completed", "DIGEST_COMPLETE\nnews", []IMOutbound{{Kind: "reply", Text: "a", Part: 1, Parts: 2}, {Kind: "reply", Text: "b", Part: 2, Parts: 2}}); err != nil {
		t.Fatal(err)
	}
	if err := db.RecoverIM(ctx); err != nil {
		t.Fatal(err)
	}
	tick, _, err := db.EnqueueSchedule(ctx, def, time.Now(), NewID(), "im_pause_proactive")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.BeginSchedule(ctx, tick); !errors.Is(err, ErrIMDigestBusy) {
		t.Fatal("overlapping digest", err)
	}
	if err := db.SkipSchedule(ctx, tick.ID, "busy"); err != nil {
		t.Fatal(err)
	}
	for i, ts := range []string{"100.000001", "100.000002"} {
		if cursor() != nil {
			t.Fatal("advanced before last receipt")
		}
		rows, err := db.NextPosts(ctx, a.ID)
		if err != nil || len(rows) != 1 || rows[0].Part != i+1 {
			t.Fatal(rows, err)
		}
		if err := db.Sending(ctx, &rows[0], a.Version); err != nil {
			t.Fatal(err)
		}
		if err := db.Receipt(ctx, &rows[0], "posted", ts, "", 0); err != nil {
			t.Fatal(err)
		}
	}
	at := cursor()
	if at == nil || !at.Equal(r.CreatedAt.Truncate(time.Second)) {
		t.Fatal("missing coverage after final receipt", at)
	}
	next := digestStart(t, db, def)
	if !strings.Contains(next.Input, at.UTC().Format(time.RFC3339)) {
		t.Fatal(next.Input)
	}
	if err := db.Settle(ctx, next.ID, "failed", "error", nil); err != nil {
		t.Fatal(err)
	}
	if got := cursor(); got == nil || !got.Equal(*at) {
		t.Fatal("failed digest advanced", got)
	}
}

func TestPersonalDigestEmptyAndIncomplete(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		searched, failed, silent bool
		result                   string
	}{
		{"successful empty", true, false, true, "NOTHING_TO_REPORT"},
		{"marked empty", true, false, true, "DIGEST_COMPLETE\nNOTHING_TO_REPORT"},
		{"no search", false, false, false, "NOTHING_TO_REPORT"},
		{"tool failure", true, true, false, "NOTHING_TO_REPORT"},
		{"partial results", true, false, false, "I couldn't read every page."},
		{"unsupported answer", false, false, false, "DIGEST_COMPLETE\ninvented"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			db, a, def := newPersonalDigest(t)
			r := digestStart(t, db, def)
			if tc.searched {
				if err := db.RecordDigestRead(ctx, r.ScheduleRunID, true, false); err != nil {
					t.Fatal(err)
				}
			}
			if tc.failed {
				if err := db.RecordDigestRead(ctx, r.ScheduleRunID, false, true); err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Settle(ctx, r.ID, "completed", tc.result, []IMOutbound{{Kind: "reply", Text: tc.result, Part: 1, Parts: 1}}); err != nil {
				t.Fatal(err)
			}
			got, err := db.GetSchedule(ctx, def.ID)
			if err != nil || (got.CoveredUntil != nil) != tc.silent {
				t.Fatal(got, err)
			}
			rows, err := db.NextPosts(ctx, a.ID)
			if err != nil || (len(rows) == 0) != tc.silent || !tc.silent && !strings.Contains(rows[0].Text, "incomplete") {
				t.Fatal(rows, err)
			}
			if tc.name == "no search" {
				if err := db.Sending(ctx, &rows[0], a.Version); err != nil {
					t.Fatal(err)
				}
				if err := db.Receipt(ctx, &rows[0], "posted", "100.000001", "", 0); err != nil {
					t.Fatal(err)
				}
				tick, err := db.GetScheduleRun(ctx, r.ScheduleRunID)
				if err != nil || tick.Status != "posted" || !strings.Contains(tick.Reason, "Incomplete Slack digest") {
					t.Fatal("delivery history lost the warning", tick, err)
				}
				if row, err := db.GetSchedule(ctx, def.ID); err != nil || row.CoveredUntil != nil {
					t.Fatal("warning advanced the digest", row, err)
				}
			}
		})
	}
}

func TestDigestDestinationAndPolicy(t *testing.T) {
	ctx := t.Context()
	db, a, def := newPersonalDigest(t)
	for _, modify := range []func(*IMSchedule){
		func(t *IMSchedule) { t.DM = false; t.ChannelID = "C1"; t.UserID = "" },
		func(t *IMSchedule) { t.UserID = "U2" },
		func(t *IMSchedule) { t.AllowRelay = true },
	} {
		bad := *def
		modify(&bad)
		if err := db.SaveSchedule(ctx, &bad, a.Version, 50); !errors.Is(err, ErrIMAccess) {
			t.Fatal(bad, err)
		}
	}
	st, team := testIMAccount(t)
	if err := st.IM.SaveSchedule(ctx, &IMSchedule{OwnerID: team.OwnerID, AccountID: team.ID, Schedule: "@hourly", DM: true, UserID: "U1", ChannelID: "D1", Digest: true}, team.Version, 50); !errors.Is(err, ErrIMAccess) {
		t.Fatal(err)
	}
	def.Digest = false
	if err := db.SaveSchedule(ctx, def, a.Version, 50); err != nil {
		t.Fatal(err)
	}
	row, err := db.GetSchedule(ctx, def.ID)
	if err != nil || row.Digest {
		t.Fatal(row, err)
	}
}

func TestDigestFailedDeliveryHoldsWindow(t *testing.T) {
	ctx := t.Context()
	db, a, def := newPersonalDigest(t)
	r := digestStart(t, db, def)
	if err := db.RecordDigestRead(ctx, r.ScheduleRunID, true, false); err != nil {
		t.Fatal(err)
	}
	if err := db.Settle(ctx, r.ID, "completed", "DIGEST_COMPLETE\nnews", []IMOutbound{{Kind: "reply", Text: "news", Part: 1, Parts: 1}}); err != nil {
		t.Fatal(err)
	}
	post := func(status, ts string) string {
		t.Helper()
		rows, err := db.NextPosts(ctx, a.ID)
		if err != nil || len(rows) != 1 {
			t.Fatal(rows, err)
		}
		p := &rows[0]
		if err := db.Sending(ctx, p, a.Version); err != nil {
			t.Fatal(err)
		}
		if err := db.Receipt(ctx, p, status, ts, "", 0); err != nil {
			t.Fatal(err)
		}
		return p.ID
	}
	id := post("failed", "")
	tick, _, err := db.EnqueueSchedule(ctx, def, time.Now(), NewID(), "im_pause_proactive")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.BeginSchedule(ctx, tick); !errors.Is(err, ErrIMDigestBusy) {
		t.Fatal("replaced a retryable digest", err)
	}
	p, err := db.GetPost(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ResolvePost(ctx, a, p.ID, p.Version, "retry", ""); err != nil {
		t.Fatal(err)
	}
	post("posted", "100.000001")
	def.Brief = "Pending decisions"
	if err := db.SaveSchedule(ctx, def, a.Version, 50); err != nil || def.CoveredUntil == nil || !def.CoveredUntil.Equal(r.CreatedAt.Truncate(time.Second)) {
		t.Fatal("missing cutoff after retry and edit", def.CoveredUntil, err)
	}
}

func TestDigestGapCannotBeSilent(t *testing.T) {
	ctx := t.Context()
	db, a, def := newPersonalDigest(t)
	start := time.Now().UTC().Add(-10 * 24 * time.Hour).Truncate(time.Second)
	if _, err := db.db.NewUpdate().Model((*imDigest)(nil)).Set("covered_until=?", start).Where("schedule_id=?", def.ID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	r := digestStart(t, db, def)
	if strings.Contains(r.Input, "NOTHING_TO_REPORT") {
		t.Fatal(r.Input)
	}
	if err := db.RecordDigestRead(ctx, r.ScheduleRunID, true, false); err != nil {
		t.Fatal(err)
	}
	if err := db.Settle(ctx, r.ID, "completed", "NOTHING_TO_REPORT", []IMOutbound{{Kind: "reply", Text: "NOTHING_TO_REPORT", Part: 1, Parts: 1}}); err != nil {
		t.Fatal(err)
	}
	rows, err := db.NextPosts(ctx, a.ID)
	if err != nil || len(rows) != 1 || !strings.Contains(rows[0].Text, start.Format(time.RFC3339)) || strings.Contains(rows[0].Text, "NOTHING_TO_REPORT") {
		t.Fatal(rows, err)
	}
}

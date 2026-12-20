package store

import (
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func followupFixture(t *testing.T, dm bool) (*Stores, *IMAccount, *IMSchedule, *IMPlace) {
	t.Helper()
	st, a := testIMAccount(t)
	ctx := t.Context()
	p := &IMPlace{AccountID: a.ID, ChannelID: "C1", Name: "#build", DM: dm}
	if dm {
		p.ChannelID, p.UserID, p.Name = "D1", "U1", "Member"
	}
	in := &IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", TS: "123.001", ThreadTS: "123.001", ChannelID: p.ChannelID, DM: dm, UserID: "U1"}
	if err := st.IM.Receive(ctx, in); err != nil {
		t.Fatal(err)
	}
	conv, err := st.IM.Attach(ctx, in, p, "thread", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.IM.Reject(ctx, *in, "settled", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := st.IM.FollowupTarget(ctx, NewID(), conv.SessionID); !errors.Is(err, ErrNotFound) {
		t.Fatal("foreign thread visible", err)
	}
	def, err := st.IM.FollowupTarget(ctx, a.OwnerID, conv.SessionID)
	if err != nil || def.AccountID != a.ID || def.ThreadTS != in.ThreadTS || def.UserID != p.UserID || def.DM != dm {
		t.Fatal("missing target", err, def)
	}
	at := time.Now().UTC().Truncate(time.Minute).Add(-10 * time.Minute)
	def.RequestID, def.RunAt, def.TimeZone = NewID(), &at, "Asia/Shanghai"
	def.Enabled, def.Name, def.Brief = true, "Check build", "Did the build fail?"
	return st, a, def, p
}

func followupRun(a *IMAccount, tick *IMScheduleRun, p *IMPlace) *IMRun {
	return &IMRun{
		ID: NewID(), AccountID: a.ID, AgentConfigID: a.AgentConfigID, Version: a.Version,
		PlaceID: p.ID, ChannelID: p.ChannelID, ThreadTS: tick.ThreadTS, Initiator: tick.UserID,
		SessionID: tick.SessionID, SessionGen: tick.SessionGen, ScheduleRunID: tick.ID, InputID: tick.ID,
		Source: "followup", Destination: "thread", Proactive: true, Original: tick.Brief, Input: tick.Brief,
	}
}

func TestIMFollowupOnce(t *testing.T) {
	ctx := t.Context()
	st, a, req, p := followupFixture(t, false)
	db := st.IM
	for _, mutate := range []func(*IMSchedule){
		func(d *IMSchedule) { d.ThreadTS = "456.789" },
		func(d *IMSchedule) { d.SessionGen = "stale" },
		func(d *IMSchedule) { d.ChannelID = "C2" },
		func(d *IMSchedule) { d.AllowRelay = true },
		func(d *IMSchedule) { d.Schedule = "@hourly" },
	} {
		bad := *req
		mutate(&bad)
		if err := db.SaveSchedule(ctx, &bad, a.Version, 1); !errors.Is(err, ErrIMAccess) {
			t.Fatal("accepted invalid target", err)
		}
	}
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			twin := *req
			if err := db.SaveSchedule(ctx, &twin, a.Version, 1); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	rows, err := db.Schedules(ctx, a.OwnerID)
	if err != nil || len(rows) != 1 {
		t.Fatal("duplicate creates", rows, err)
	}
	def, err := db.FollowupByRequest(ctx, a.OwnerID, req.RequestID)
	if err != nil || def.ID != rows[0].ID || def.TimeZone != req.TimeZone || def.RunAt == nil || !def.RunAt.Equal(*req.RunAt) {
		t.Fatal("request", def, err)
	}
	if _, err := db.FollowupByRequest(ctx, NewID(), req.RequestID); !errors.Is(err, ErrNotFound) {
		t.Fatal("foreign request visible", err)
	}
	old := *def
	at := def.RunAt.Add(time.Minute)
	def.RunAt = &at
	if err := db.SaveSchedule(ctx, def, a.Version, 1); err != nil {
		t.Fatal("reschedule", err)
	}
	if _, _, err := db.EnqueueSchedule(ctx, &old, *old.RunAt, "", "im_pause_proactive"); !errors.Is(err, ErrIMConflict) {
		t.Fatal("stale tick", err)
	}
	if _, _, err := db.EnqueueSchedule(ctx, def, at, NewID(), "im_pause_proactive"); !errors.Is(err, ErrIMConflict) {
		t.Fatal("run now", err)
	}
	clock, err := db.ScheduledTicks(ctx)
	if err != nil || len(clock) != 1 || clock[0].RunAt == nil || !clock[0].RunAt.Equal(at) {
		t.Fatal("clock", clock, err)
	}
	var fired atomic.Int32
	for range 5 {
		wg.Go(func() {
			tick, fresh, err := db.EnqueueSchedule(ctx, &clock[0], at, "", "im_pause_proactive")
			if err != nil || tick.FireKey != "once" || tick.Status != "queued" || tick.SessionID != req.SessionID ||
				tick.ThreadTS != req.ThreadTS || tick.Deadline == nil || !tick.Deadline.Equal(at.Add(15*time.Minute)) {
				t.Error("tick", tick, err)
			}
			if fresh {
				fired.Add(1)
			}
		})
	}
	wg.Wait()
	clock, err = db.ScheduledTicks(ctx)
	if err != nil || len(clock) != 0 || fired.Load() != 1 {
		t.Fatal("consumed", clock, fired.Load(), err)
	}
	if err := db.SaveSchedule(ctx, def, a.Version, 1); !errors.Is(err, ErrIMConflict) {
		t.Fatal("rescheduled a consumed tick", err)
	}
	if err := db.RecoverIM(ctx); err != nil {
		t.Fatal(err)
	}
	queue, err := db.QueuedSchedules(ctx, a.ID)
	if err != nil || len(queue) != 1 {
		t.Fatal(queue, err)
	}
	tick := &queue[0]
	if _, err := db.BeginSchedule(ctx, tick); !errors.Is(err, ErrIMAccess) {
		t.Fatal("follow-up allowed to create a new thread", err)
	}
	r := followupRun(a, tick, p)
	in := &IMInbound{Version: a.Version, AccountID: a.ID, ChannelID: p.ChannelID, ThreadTS: tick.ThreadTS, TS: "123.002", UserID: "U1", EventType: "message"}
	if err := db.Receive(ctx, in); err != nil {
		t.Fatal(err)
	}
	if err := db.ClaimFollowup(ctx, tick, r); !errors.Is(err, ErrIMConflict) {
		t.Fatal("overtook human", err)
	}
	if err := db.Reject(ctx, *in, "settled", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.ClaimFollowup(ctx, tick, r); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteSchedule(ctx, def); !errors.Is(err, ErrIMConflict) {
		t.Fatal("cancel after start", err)
	}
	if err := db.ClaimFollowup(ctx, tick, followupRun(a, tick, p)); !errors.Is(err, ErrIMAccess) {
		t.Fatal("second claim", err)
	}
	if err := db.Settle(ctx, r.ID, "completed", "ok", []IMOutbound{{Kind: "reply", Text: "o", Part: 1, Parts: 2}, {Kind: "reply", Text: "k", Part: 2, Parts: 2}}); err != nil {
		t.Fatal(err)
	}
	for i, status := range []string{"delivering", "posted"} {
		posts, err := db.NextPosts(ctx, a.ID)
		if err != nil || len(posts) != 1 || posts[0].Root || posts[0].ThreadTS != req.ThreadTS || posts[0].Part != i+1 {
			t.Fatal("wrong destination", posts, err)
		}
		post := &posts[0]
		if err := db.Sending(ctx, post, a.Version); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err := db.RecoverIM(ctx); err != nil {
				t.Fatal(err)
			}
			if result, err := db.GetScheduleRun(ctx, tick.ID); err != nil || result.Status != "unknown" {
				t.Fatal(result, err)
			}
			if err := db.ResolvePost(ctx, a, post.ID, post.Version+1, "posted", "123.003"); err != nil {
				t.Fatal(err)
			}
		} else if err := db.Receipt(ctx, post, "posted", "123.004", "", 0); err != nil {
			t.Fatal(err)
		}
		if result, err := db.GetScheduleRun(ctx, tick.ID); err != nil || result.Status != status {
			t.Fatal(result, err)
		}
	}
	req.RequestID = NewID()
	if err := db.SaveSchedule(ctx, req, a.Version, 1); err != nil {
		t.Fatal("quota not released", err)
	}
}

func TestIMFollowupBoundaries(t *testing.T) {
	for _, mode := range []string{"cancel", "cancel-queued", "expired", "configuration", "deleted", "paused", "approval"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			st, a, def, p := followupFixture(t, true)
			db := st.IM
			if mode == "expired" {
				at := def.RunAt.Add(-6 * time.Minute)
				def.RunAt = &at
			}
			def.Silent = true
			if err := db.SaveSchedule(ctx, def, a.Version, 1); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "cancel":
				if err := db.DeleteSchedule(ctx, def); err != nil {
					t.Fatal(err)
				}
			case "configuration":
				if err := db.Disable(ctx, a.ID); err != nil {
					t.Fatal(err)
				}
			case "deleted":
				if err := st.Sessions.Delete(ctx, def.SessionID); err != nil {
					t.Fatal(err)
				}
				if row, err := db.GetSchedule(ctx, def.ID); err != nil || row.SessionID != "" {
					t.Fatal("linked deleted thread", row, err)
				}
			case "paused":
				if err := st.Settings.Set(ctx, "im_pause_proactive", "true"); err != nil {
					t.Fatal(err)
				}
			}
			tick, _, err := db.EnqueueSchedule(ctx, def, *def.RunAt, "", "im_pause_proactive")
			if err != nil {
				t.Fatal(err)
			}
			want := "skipped"
			switch mode {
			case "cancel", "cancel-queued":
				want = "cancelled"
				if mode == "cancel-queued" {
					if err := db.DeleteSchedule(ctx, def); err != nil {
						t.Fatal(err)
					}
				}
			case "approval":
				want = "silent"
				r := followupRun(a, tick, p)
				if err := db.ClaimFollowup(ctx, tick, r); err != nil {
					t.Fatal(err)
				}
				call := PendingToolCall{ToolCallID: "one", ApprovalID: NewID()}
				raw, _ := json.Marshal([]PendingToolCall{call})
				if err := st.PendingApprovals.Save(ctx, &PendingApproval{RunID: r.ID, SessionID: r.SessionID, State: "{}", ToolCalls: raw}); err != nil {
					t.Fatal(err)
				}
				pending, err := st.PendingApprovals.Get(ctx, r.ID)
				if err != nil {
					t.Fatal(err)
				}
				if err := db.Settle(ctx, r.ID, "paused", "", []IMOutbound{{Kind: "approval", Text: "private"}}); err != nil {
					t.Fatal(err)
				}
				paused, err := db.GetRun(ctx, r.ID)
				if err != nil {
					t.Fatal(err)
				}
				decision := IMDecision{Pending: pending, Call: call, Approve: true}
				if err := db.Resume(ctx, paused, decision); err != nil {
					t.Fatal(err)
				}
				if err := db.Settle(ctx, r.ID, "completed", "NOTHING_TO_REPORT", []IMOutbound{{Kind: "reply", Text: "private"}}); err != nil {
					t.Fatal(err)
				}
			}
			history, err := db.ScheduleRuns(ctx, a.OwnerID, def.ID, "", 5)
			if err != nil || len(history) != 1 || history[0].Status != want {
				t.Fatal("unexpected history", history, err)
			}
			if posts, err := db.NextPosts(ctx, a.ID); err != nil || len(posts) != 0 {
				t.Fatal("unexpected public post", posts, err)
			}
		})
	}
}

func TestIMFollowupRescheduleQueued(t *testing.T) {
	ctx := t.Context()
	st, a, def, p := followupFixture(t, true)
	db := st.IM
	request := *def
	if err := db.SaveSchedule(ctx, def, a.Version, 1); err != nil {
		t.Fatal(err)
	}
	old, _, err := db.EnqueueSchedule(ctx, def, *def.RunAt, "", "im_pause_proactive")
	if err != nil {
		t.Fatal(err)
	}
	later := time.Now().UTC().Truncate(time.Minute).Add(time.Hour)
	next := *def
	next.RunAt, next.Brief = &later, "Updated brief"
	bad := next
	bad.ThreadTS = "another"
	if err := db.SaveSchedule(ctx, &bad, a.Version, 1); !errors.Is(err, ErrIMAccess) {
		t.Fatal("retargeted follow-up", err)
	}
	if err := db.SaveSchedule(ctx, &next, a.Version, 1); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveSchedule(ctx, &request, a.Version, 1); err != nil || request.ID != def.ID ||
		request.Version != def.Version+1 || !request.LastTickAt.IsZero() || !request.RunAt.Equal(later) {
		t.Fatal("lost request replay", request, err)
	}
	clock, err := db.ScheduledTicks(ctx)
	if err != nil || len(clock) != 1 || clock[0].ID != next.ID || !clock[0].RunAt.Equal(later) {
		t.Fatal("missed reschedule", clock, err)
	}
	if err := db.DeleteSchedule(ctx, def); !errors.Is(err, ErrIMConflict) {
		t.Fatal("cancelled with stale revision", err)
	}
	if _, _, err := db.EnqueueSchedule(ctx, def, *def.RunAt, "", "im_pause_proactive"); !errors.Is(err, ErrIMConflict) {
		t.Fatal("replayed old tick", err)
	}
	// Move the new due time into the current minute without waiting an hour.
	due := later.Add(-time.Hour)
	if _, err := db.db.NewUpdate().Model((*imFollowup)(nil)).Set("run_at=?", due).Where("schedule_id=?", def.ID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	tick, fresh, err := db.EnqueueSchedule(ctx, &next, due, "", "im_pause_proactive")
	if err != nil || !fresh || tick.ID == old.ID || tick.FireKey != "once" || tick.Brief != next.Brief {
		t.Fatal("incorrect replacement", tick, err)
	}
	if err := db.ClaimFollowup(ctx, old, followupRun(a, old, p)); !errors.Is(err, ErrIMConflict) {
		t.Fatal("claimed withdrawn queue item", err)
	}
	if err := db.SkipSchedule(ctx, old.ID, "target unavailable"); err != nil {
		t.Fatal(err)
	}
	if err := db.ClaimFollowup(ctx, tick, followupRun(a, tick, p)); err != nil {
		t.Fatal("failed to claim new revision", err)
	}
	if err := db.SaveSchedule(ctx, &next, a.Version, 1); !errors.Is(err, ErrIMConflict) {
		t.Fatal("rescheduled after claim", err)
	}
	if rows, err := db.ScheduleRuns(ctx, a.OwnerID, def.ID, "", 10); err != nil || len(rows) != 1 || rows[0].Status != "running" {
		t.Fatal(rows, err)
	}
}

func TestIMFollowupClaimOrReschedule(t *testing.T) {
	ctx := t.Context()
	st, a, def, p := followupFixture(t, false)
	db := st.IM
	if err := db.SaveSchedule(ctx, def, a.Version, 1); err != nil {
		t.Fatal(err)
	}
	tick, _, err := db.EnqueueSchedule(ctx, def, *def.RunAt, "", "im_pause_proactive")
	if err != nil {
		t.Fatal(err)
	}
	later := time.Now().UTC().Truncate(time.Minute).Add(time.Hour)
	def.RunAt = &later
	var claim, edit error
	var wg sync.WaitGroup
	wg.Go(func() { claim = db.ClaimFollowup(ctx, tick, followupRun(a, tick, p)) })
	wg.Go(func() { edit = db.SaveSchedule(ctx, def, a.Version, 1) })
	wg.Wait()
	if (claim == nil) == (edit == nil) || !errors.Is(errors.Join(claim, edit), ErrIMConflict) {
		t.Fatal("expected one winner", claim, edit)
	}
	rows, err := db.Schedules(ctx, a.OwnerID)
	if err != nil || len(rows) != 1 || (claim == nil && rows[0].LastRunStatus != "running") ||
		(edit == nil && (rows[0].LastRunStatus != "" || !rows[0].RunAt.Equal(later))) {
		t.Fatal("inconsistent outcome", rows, err)
	}
}

func TestIMFollowupConnectionRevision(t *testing.T) {
	for _, mode := range []string{"edit", "disable", "upgrade"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			st, a, def, _ := followupFixture(t, false)
			db := st.IM
			at := time.Now().UTC().Truncate(time.Minute).Add(time.Hour)
			def.RunAt = &at
			if err := db.SaveSchedule(ctx, def, a.Version, 1); err != nil {
				t.Fatal(err)
			}
			var err error
			switch mode {
			case "edit":
				a.Name = "Updated bot"
				err = db.SaveAccount(ctx, a, "mask")
			case "disable":
				err = db.Disable(ctx, a.ID)
			case "upgrade":
				// Older versions only invalidated a check once it came due.
				if _, err := db.db.NewUpdate().Model((*imFollowup)(nil)).Set("account_version=0").Where("schedule_id=?", def.ID).Exec(ctx); err != nil {
					t.Fatal(err)
				}
				err = db.RecoverIM(ctx)
			}
			if err != nil {
				t.Fatal(err)
			}
			if clock, err := db.ScheduledTicks(ctx); err != nil || len(clock) != 0 {
				t.Fatal("stale follow-up stayed on clock", clock, err)
			}
			rows, err := db.Schedules(ctx, a.OwnerID)
			if err != nil || len(rows) != 1 || rows[0].Enabled || rows[0].LastRunStatus != "skipped" ||
				rows[0].LastRunReason != "configuration changed" || rows[0].SessionID != def.SessionID {
				t.Fatal("missing reason or thread", rows, err)
			}
			if err := db.RecoverIM(ctx); err != nil {
				t.Fatal(err)
			}
			runs, err := db.ScheduleRuns(ctx, a.OwnerID, def.ID, "", 10)
			if err != nil || len(runs) != 1 || runs[0].RunID != "" || !runs[0].DueAt.Equal(at) {
				t.Fatal("wrong history", runs, err)
			}
		})
	}
}

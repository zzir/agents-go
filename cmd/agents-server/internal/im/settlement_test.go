package im

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge/bridgetest"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

type failRunRead struct{ remaining int }

func (f *failRunRead) BeforeQuery(ctx context.Context, event *bun.QueryEvent) context.Context {
	if event.Operation() == "SELECT" && f.remaining > 0 {
		f.remaining--
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		return ctx
	}
	return ctx
}

func (*failRunRead) AfterQuery(context.Context, *bun.QueryEvent) {}

func TestIMSettlementUnreadableRun(t *testing.T) {
	ctx := t.Context()
	hook := &failRunRead{}
	s, a := testDeliveryService(t, testdb.New(t).WithQueryHook(hook))
	run := beginDM(t, s, a)
	live := beginDM(t, s, a)
	if err := s.runner.Deps.PendingApprovals.Save(ctx, &store.PendingApproval{RunID: run.ID, SessionID: run.SessionID, State: "{}", ToolCalls: []byte("[]")}); err != nil {
		t.Fatal(err)
	}
	hook.remaining = 2
	s.RecordOutcome(&bridge.RunOutcome{RunID: run.ID, SessionID: run.SessionID, ChatReply: "unverified"})
	if work := s.unsettled[run.ID]; work == nil || work.status != "" || work.result != "" || len(work.posts) != 0 {
		t.Fatal("retained an unverified outcome")
	}
	s.recoverSettlements(ctx)
	if r, err := s.db.GetRun(ctx, run.ID); err != nil || r.Status != "paused" || r.Pause != 1 || r.Result != "Waiting for approval." {
		t.Fatal(r, err)
	}
	if other, err := s.db.GetRun(ctx, live.ID); err != nil || other.Status != "running" {
		t.Fatal("affected unrelated work", other, err)
	}
	if rows, err := s.db.NextPosts(ctx, a.ID); err != nil || len(rows) != 0 {
		t.Fatal("published an unchecked answer", rows, err)
	}
}

func TestIMSettlementRetiredInstallation(t *testing.T) {
	ctx := t.Context()
	hook := &failReceiptWrite{}
	s, a := testDeliveryService(t, testdb.New(t).WithQueryHook(hook))
	run := beginDM(t, s, a)
	hook.remaining = 2
	s.RecordOutcome(&bridge.RunOutcome{RunID: run.ID, SessionID: run.SessionID, ChatReply: "report"})
	if err := s.db.Disable(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	s.recoverSettlements(ctx)
	if rows, err := s.db.NextPosts(ctx, a.ID); err != nil || len(rows) != 0 {
		t.Fatal("new post for disabled installation", rows, err)
	}
	if r, err := s.db.GetRun(ctx, run.ID); err != nil || r.Status != "completed" || r.Result != "report" {
		t.Fatal(r, err)
	}
	if tick, err := s.db.GetScheduleRun(ctx, run.ScheduleRunID); err != nil || tick.Status != "failed" || tick.Reason != "configuration changed" {
		t.Fatal(tick, err)
	}
}

func TestIMSettlementWriteFailure(t *testing.T) {
	for _, failures := range []int{1, 3} {
		t.Run(fmt.Sprint(failures), func(t *testing.T) {
			ctx := t.Context()
			hook := &failReceiptWrite{}
			s, a := testDeliveryService(t, testdb.New(t).WithQueryHook(hook))
			run := beginDM(t, s, a)
			hook.remaining = failures
			out := &bridge.RunOutcome{RunID: run.ID, SessionID: run.SessionID, ChatReply: "report ready"}
			s.RecordOutcome(out)
			if failures > 1 {
				if hook.remaining != 1 || len(s.unsettled) != 1 {
					t.Fatal("expected two bounded attempts and one pending outcome")
				}
				cancelled, cancel := context.WithCancel(ctx)
				cancel()
				s.recoverSettlements(cancelled)
				s.recoverSettlements(ctx)
				if hook.remaining != 0 || len(s.unsettled) != 1 {
					t.Fatal("failed recovery lost the outcome or exceeded its budget")
				}
				if rows, err := s.db.NextPosts(ctx, a.ID); err != nil || len(rows) != 0 {
					t.Fatal("unexpected post before commit", rows, err)
				}
				s.recoverSettlements(ctx)
			}
			current, err := s.db.GetRun(ctx, run.ID)
			if err != nil || current.Status != "completed" || current.Result != out.ChatReply || len(s.unsettled) != 0 {
				t.Fatal(current, err)
			}
			tick, err := s.db.GetScheduleRun(ctx, run.ScheduleRunID)
			if err != nil || tick.Status != "delivering" {
				t.Fatal(tick, err)
			}
			post := nextDM(t, s, a)
			if !post.Root || post.ID != tick.FirstPostID || post.Text != out.ChatReply {
				t.Fatal(post)
			}
			// A lost commit acknowledgement must not create a second delivery.
			s.deferSettlement(ctx, s.planOutcome(ctx, run, out))
			s.recoverSettlements(ctx)
			if rows, err := s.db.Deliveries(ctx, a.ID, run.SessionID); err != nil || len(rows) != 1 || rows[0].ID != post.ID {
				t.Fatal(rows, err)
			}
		})
	}
}

func TestIMSettlementDoesNotPauseResumedSegment(t *testing.T) {
	ctx := t.Context()
	s, a := testDeliveryService(t, testdb.New(t))
	run := beginDM(t, s, a)
	call := store.PendingToolCall{ToolCallID: "write", ApprovalID: store.NewID()}
	calls, err := json.Marshal([]store.PendingToolCall{call})
	if err != nil {
		t.Fatal(err)
	}
	approvals := s.runner.Deps.PendingApprovals
	if err := approvals.Save(ctx, &store.PendingApproval{RunID: run.ID, SessionID: run.SessionID, State: "{}", ToolCalls: calls}); err != nil {
		t.Fatal(err)
	}
	pending, err := approvals.Get(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := &bridge.RunOutcome{RunID: run.ID, SessionID: run.SessionID, Interrupted: true}
	s.RecordOutcome(out)
	paused, err := s.db.GetRun(ctx, run.ID)
	if err != nil || paused.Status != "paused" {
		t.Fatal(paused, err)
	}
	s.deferSettlement(ctx, s.planOutcome(ctx, run, out))
	if err := s.db.Resume(ctx, paused, store.IMDecision{Pending: pending, Call: call, Approve: true}); err != nil {
		t.Fatal(err)
	}
	s.recoverSettlements(ctx)
	if running, err := s.db.GetRun(ctx, run.ID); err != nil || running.Status != "running" || running.Pause != 1 || len(s.unsettled) != 0 {
		t.Fatal("old outcome changed the new segment", running, err)
	}
}

func TestIMSettlementRestartWithoutResult(t *testing.T) {
	ctx := t.Context()
	hook := &failReceiptWrite{}
	db := testdb.New(t).WithQueryHook(hook)
	s, a := testDeliveryService(t, db)
	run := beginDM(t, s, a)
	hook.remaining = 2
	s.RecordOutcome(&bridge.RunOutcome{RunID: run.ID, SessionID: run.SessionID, ChatReply: "never persisted"})
	fresh := Attach(bridgetest.NewRunner(t, db), "")
	fresh.client = func(bot, app string) *slack.Client { return slack.NewTestClient(bot, app, "http://127.0.0.1:0") }
	if err := fresh.Start(ctx); err != nil {
		t.Fatal(err)
	}
	fresh.Close()
	if r, err := fresh.db.GetRun(ctx, run.ID); err != nil || r.Status != "interrupted" || r.Result != "" {
		t.Fatal(r, err)
	}
	if tick, err := fresh.db.GetScheduleRun(ctx, run.ScheduleRunID); err != nil || tick.Status != "failed" || tick.Reason != "interrupted" {
		t.Fatal(tick, err)
	}
	if rows, err := fresh.db.NextPosts(ctx, a.ID); err != nil || len(rows) != 0 {
		t.Fatal("restart published an uncommitted answer", rows, err)
	}
}

func TestIMSettlementCannotRestoreClaimedPause(t *testing.T) {
	for _, status := range []string{"cancelled", "expired"} {
		t.Run(status, func(t *testing.T) {
			ctx := t.Context()
			hook := &failReceiptWrite{}
			s, a := testDeliveryService(t, testdb.New(t).WithQueryHook(hook))
			run := beginDM(t, s, a)
			approvals := s.runner.Deps.PendingApprovals
			if err := approvals.Save(ctx, &store.PendingApproval{RunID: run.ID, SessionID: run.SessionID, State: "{}", ToolCalls: []byte("[]")}); err != nil {
				t.Fatal(err)
			}
			hook.remaining = 2
			s.RecordOutcome(&bridge.RunOutcome{RunID: run.ID, SessionID: run.SessionID, Interrupted: true})
			if work := s.unsettled[run.ID]; work == nil || work.status != "paused" {
				t.Fatal("expected a deferred pause")
			}
			pending, err := approvals.Get(ctx, run.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := approvals.Claim(ctx, pending); err != nil {
				t.Fatal(err)
			}
			// Let recovery run between the terminal event's read and write.
			current, err := s.db.GetRun(ctx, run.ID)
			if err != nil {
				t.Fatal(err)
			}
			end := s.planOutcome(ctx, current, &bridge.RunOutcome{RunID: run.ID, SessionID: run.SessionID, Cancelled: true, CancelReason: status})
			s.recoverSettlements(ctx)
			if err := s.settle(ctx, end); err != nil {
				t.Fatal(err)
			}
			if got, err := s.db.GetRun(ctx, run.ID); err != nil || got.Status != status || got.Pause != 0 || len(s.unsettled) != 0 {
				t.Fatalf("claimed pause returned after %s: %+v, %v", status, got, err)
			}
			if tick, err := s.db.GetScheduleRun(ctx, run.ScheduleRunID); err != nil || tick.Status != "failed" || tick.Reason != status {
				t.Fatalf("schedule outcome = %+v, %v", tick, err)
			}
		})
	}
}

func TestIMDirectReplyDiagnostics(t *testing.T) {
	ctx := t.Context()
	shutdown, cancel := context.WithCancel(ctx)
	cancel()
	run := &store.IMRun{ID: store.NewID(), Source: "slack", Destination: "thread"}
	for _, tc := range []struct {
		ctx    context.Context
		out    bridge.RunOutcome
		status string
		kind   string
		text   string
	}{
		{ctx, bridge.RunOutcome{ErrMessage: "internal provider error"}, "failed", "error", "I couldn’t finish. Check what changed before trying again."},
		{shutdown, bridge.RunOutcome{Cancelled: true}, "interrupted", "error", "I was interrupted. Check what changed before trying again."},
		{ctx, bridge.RunOutcome{FinalText: "private output"}, "failed", "error", "I couldn’t prepare a reply. Please try again."},
	} {
		s := &Service{ctx: tc.ctx}
		tc.out.RunID = run.ID
		work := s.planOutcome(ctx, run, &tc.out)
		if work.run.ID != run.ID || work.status != tc.status || len(work.posts) != 1 {
			t.Fatalf("lost the run or its delivery for %s", tc.status)
		}
		if post := work.posts[0]; post.Kind != tc.kind || post.Text != tc.text {
			t.Errorf("%s Slack reply = %s %q", tc.status, post.Kind, post.Text)
		}
	}
}

func TestIMAutomaticWakeDelivery(t *testing.T) {
	ctx := t.Context()
	db := testdb.New(t)
	s, a := testDeliveryService(t, db)
	parent := store.IMRun{
		ID: store.NewID(), SessionID: store.NewID(), SessionGen: store.NewID(),
		AccountID: a.ID, AgentConfigID: a.AgentConfigID, PlaceID: store.NewID(), Version: a.Version,
		Source: "slack", Proactive: true, Destination: "thread", ChannelID: "C", ThreadTS: "1.000",
		Initiator: "U1", Status: "completed",
	}
	if _, err := db.NewInsert().Model(&parent).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	wake := parent
	wake.ID, wake.ParentID, wake.Source, wake.Status = store.NewID(), parent.ID, "wake", "running"
	for _, out := range []bridge.RunOutcome{
		{}, {ErrMessage: "provider failed"}, {Interrupted: true}, {Cancelled: true},
	} {
		out.RunID, out.SessionID = wake.ID, wake.SessionID
		work := s.planOutcome(ctx, &wake, &out)
		if len(work.posts) != 0 {
			t.Errorf("automatic wake exposed %s diagnostics to the channel", work.status)
		}
	}
	restart := func(want int) {
		t.Helper()
		work, err := s.recoveryOutcome(ctx, &wake)
		if err != nil || work.status != "interrupted" || len(work.posts) != want {
			t.Fatalf("recovered %s with %d posts, want %d: %v", work.status, len(work.posts), want, err)
		}
		if want == 1 && work.posts[0].Text != interruptedReply {
			t.Errorf("unexpected recovery message %q", work.posts[0].Text)
		}
	}
	restart(0)
	success := s.planOutcome(ctx, &wake, &bridge.RunOutcome{RunID: wake.ID, SessionID: wake.SessionID, ChatReply: "42"})
	if len(success.posts) != 1 || success.posts[0].Kind != "reply" || success.posts[0].Text != "42" {
		t.Fatal("a completed answer should reach the original thread")
	}
	wake.ParentID = store.NewID()
	restart(0)
	wake.Proactive = false
	restart(1)
	wake.Proactive, wake.ParentID = true, parent.ID
	if _, err := db.NewUpdate().Model(&parent).Set("source='schedule'").WherePK().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	restart(1)
}

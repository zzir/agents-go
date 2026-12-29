package im

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge/bridgetest"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestIMPauseEndsScheduledApproval(t *testing.T) {
	for _, phase := range []string{"waiting", "settling", "restart"} {
		t.Run(phase, func(t *testing.T) {
			testPauseApproval(t, phase)
		})
	}
}

type pauseOnInterrupt struct {
	*Service
	pause func()
}

func (s pauseOnInterrupt) RecordOutcome(out *bridge.RunOutcome) {
	if out.Interrupted {
		s.pause()
	}
	s.Service.RecordOutcome(out)
}

func testPauseApproval(t *testing.T, phase string) {
	t.Helper()
	ctx := t.Context()
	db := testdb.New(t)
	s, a := testDeliveryService(t, db)
	runner := s.runner
	st := runner.Deps.Stores
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		fakeOutput(w, []any{map[string]string{
			"type": "function_call", "status": "completed", "id": "fc_write", "call_id": "write",
			"name": "memory_write", "arguments": `{"path":"agent/report","text":"draft"}`,
		}})
	}))
	defer model.Close()
	provider := &store.Provider{Name: "mock", OwnerID: store.LocalUserID, Scope: store.ScopeGlobal, APIKey: "test", BaseURL: model.URL}
	if err := st.Providers.Create(ctx, provider); err != nil {
		t.Fatal(err)
	}
	agent, err := st.AgentConfigs.Get(ctx, a.AgentConfigID)
	if err != nil {
		t.Fatal(err)
	}
	agent.Model, agent.ProviderID, agent.Memory.AgentWrite = "gpt-test", provider.ID, true
	if err := st.AgentConfigs.Update(ctx, agent.ID, agent, nil); err != nil {
		t.Fatal(err)
	}
	run := beginDM(t, s, a)
	if phase == "settling" {
		// The interruption is saved just as the site pauses its active run.
		runner.IM = pauseOnInterrupt{Service: s, pause: func() {
			if err := store.NewSettingStore(db).Set(ctx, settings.KeyIMPauseProactive, "true"); err != nil {
				t.Error(err)
			}
		}}
	}
	if _, err := runner.StartIMRun(run.ID, run.SessionID, agent.ID, "", run.Input, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	awaitIM(t, func() bool {
		current, err := st.IM.GetRun(ctx, run.ID)
		return err == nil && current.Status == "paused"
	})
	pending, call, err := st.PendingApprovals.FindCall(ctx, run.ID, "write")
	if err != nil {
		t.Fatal(err)
	}
	paused, err := st.IM.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	switch phase {
	case "waiting":
		user := pendingDM(t, s, a)
		if err := st.Settings.Modify(ctx, settings.KeyIMPauseProactive, func(string, bool) (string, error) { return "true", nil }); err != nil {
			t.Fatal(err)
		}
		if got, err := st.IM.GetRun(ctx, user.ID); err != nil || got.Withheld || got.Status != "paused" {
			t.Fatal("member's DM was stopped", got, err)
		}
		if _, err := st.PendingApprovals.Get(ctx, user.ID); err != nil {
			t.Fatal("member's approval lost", err)
		}
	case "restart":
		// Simulate a crash after the setting committed, before the stop hook ran.
		if err := store.NewSettingStore(db).Set(ctx, settings.KeyIMPauseProactive, " TRUE "); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Settings.Set(ctx, settings.KeyIMPauseProactive, "false"); err != nil {
		t.Fatal(err)
	}
	if err := st.IM.Resume(ctx, paused, store.IMDecision{Pending: pending, Call: *call, Approve: true}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("stale decision after pause: %v", err)
	}
	if _, _, err := runner.ResolveOwnedCall(ctx, pending, call, false, bridge.ApprovalOnce, "", nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rejecting a retired approval: %v", err)
	}
	switch phase {
	case "settling":
		if err := s.statuses(ctx, &connection{}, a); err != nil {
			t.Fatal(err)
		}
	case "restart":
		remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/auth.test" {
				t.Errorf("unexpected Slack request %s", r.URL.Path)
			}
			_, _ = io.WriteString(w, `{"ok":false,"error":"invalid_auth"}`)
		}))
		defer remote.Close()
		fresh := Attach(bridgetest.NewRunner(t, db), "")
		fresh.client = func(bot, app string) *slack.Client { return slack.NewTestClient(bot, app, remote.URL) }
		if err := fresh.Start(ctx); err != nil {
			t.Fatal(err)
		}
		fresh.Close()
	}
	if phase != "restart" {
		if info, ok := runner.Hub().Info(run.ID); !ok || info.Status != bridge.RunCancelled {
			t.Fatalf("hub run still active: %+v", info)
		}
	}
	if _, err := st.PendingApprovals.Get(ctx, run.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("pending approval survived", err)
	}
	if got, err := st.IM.GetRun(ctx, run.ID); err != nil || !got.Withheld || got.Status != "cancelled" {
		t.Fatal(got, err)
	}
	if got, err := st.IM.GetScheduleRun(ctx, run.ScheduleRunID); err != nil || got.Status != "abandoned" || got.Reason != "proactive messages paused" {
		t.Fatal(got, err)
	}
	if rows, err := st.IM.Deliveries(ctx, a.ID, run.SessionID); err != nil || len(rows) != 0 || calls.Load() != 1 {
		t.Fatal("unexpected delivery or model continuation", rows, calls.Load(), err)
	}
	if _, err := st.Memories.GetByKey(ctx, store.MemoryScope{Kind: "agent", ID: agent.ID}, "report"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("memory proposal applied", err)
	}
}

func pendingDM(t *testing.T, s *Service, a *store.IMAccount) *store.IMRun {
	t.Helper()
	ctx := t.Context()
	st := s.runner.Deps.Stores
	in := receiveDM(t, s, a, "10.0", "10.0")
	place := &store.IMPlace{AccountID: a.ID, ChannelID: in.ChannelID, DM: true, UserID: in.UserID}
	thread, err := st.IM.Attach(ctx, in, place, "DM", "")
	if err != nil {
		t.Fatal(err)
	}
	run := &store.IMRun{ID: store.NewID(), SessionID: thread.SessionID, SessionGen: thread.SessionGen, AccountID: a.ID, PlaceID: place.ID,
		AgentConfigID: a.AgentConfigID, InboundID: in.ID, Source: "slack", Destination: "thread", Initiator: in.UserID, ChannelID: in.ChannelID, ThreadTS: in.ThreadTS, Version: a.Version}
	if err := st.IM.Claim(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := st.PendingApprovals.Save(ctx, &store.PendingApproval{RunID: run.ID, SessionID: run.SessionID, AgentConfigID: a.AgentConfigID, ToolCalls: []byte(`[{"tool_call_id":"write"}]`)}); err != nil {
		t.Fatal(err)
	}
	if err := st.IM.Settle(ctx, run.ID, "paused", "", nil); err != nil {
		t.Fatal(err)
	}
	return run
}

func TestIMPauseEndsScheduledTaskApproval(t *testing.T) {
	ctx := t.Context()
	s, a := testDeliveryService(t, testdb.New(t))
	st := s.runner.Deps.Stores
	a.TaskAgents = store.StringList{a.AgentConfigID}
	if err := st.IM.SaveAccount(ctx, a, "********"); err != nil {
		t.Fatal(err)
	}
	if err := st.IM.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	run := beginDM(t, s, a)
	child := &store.Session{ID: store.NewID(), Name: "child", OwnerID: a.OwnerID, AgentConfigID: a.AgentConfigID,
		Hidden: true, Origin: "im", IMKind: "task", IMAccountID: a.ID, IMPlaceID: run.PlaceID}
	if err := st.Sessions.Create(ctx, child); err != nil {
		t.Fatal(err)
	}
	task := &store.Task{ID: store.NewID(), RunID: store.NewID(), ParentSessionID: run.SessionID, ChildSessionID: child.ID,
		AgentConfigID: a.AgentConfigID, ParentAgentConfigID: a.AgentConfigID, ParentRunID: run.ID, IMParentRunID: run.ID, Status: protocol.TaskWorking}
	if err := st.Tasks.Create(ctx, task); err != nil {
		t.Fatal(err)
	}
	pending := &store.PendingApproval{RunID: task.RunID, SessionID: child.ID, AgentConfigID: a.AgentConfigID}
	if won, err := st.Tasks.Pause(ctx, task.ID, task.RunID, nil, pending); err != nil || !won {
		t.Fatal(won, err)
	}
	// The child can still need a decision after its parent finished.
	s.RecordOutcome(&bridge.RunOutcome{RunID: run.ID, ChatReply: "NOTHING_TO_REPORT"})
	if err := st.Settings.Set(ctx, settings.KeyIMPauseProactive, "true"); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Tasks.Get(ctx, task.ID); err != nil || got.Status != protocol.TaskCancelled {
		t.Fatal(got, err)
	}
	if _, err := st.PendingApprovals.Get(ctx, task.RunID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("child approval survived", err)
	}
}

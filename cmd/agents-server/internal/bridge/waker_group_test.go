package bridge

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zzir/agents-go/agents/tasks"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func wk(id, inherit, payload, parentRun string) store.Wakeup {
	return store.Wakeup{ID: id, Inherit: inherit, Payload: payload, ParentRunID: parentRun}
}

func TestTaskWakeRechecksPendingBatch(t *testing.T) {
	for _, mode := range []string{"delivered", "retried", "partly retried"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			r, sessions, rows, configs := newTaskTestRunner(t)
			ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "agent", Model: "gpt-test"}
			if err := configs.Create(ctx, ac); err != nil {
				t.Fatal(err)
			}
			parent := &store.Session{ID: store.NewID(), OwnerID: ac.OwnerID, AgentConfigID: ac.ID, Name: "parent"}
			if err := sessions.Create(ctx, parent); err != nil {
				t.Fatal(err)
			}
			fail := func(label string) *store.Task {
				t.Helper()
				child := &store.Session{ID: store.NewID(), OwnerID: ac.OwnerID, Name: label, Hidden: true}
				if err := sessions.Create(ctx, child); err != nil {
					t.Fatal(err)
				}
				task := &store.Task{ID: store.NewID(), RunID: store.NewID(), ParentSessionID: parent.ID, ChildSessionID: child.ID,
					ParentAgentConfigID: ac.ID, ParentRunID: store.NewID(), Label: label, Status: "working", Attempt: 1}
				if err := rows.Create(ctx, task); err != nil {
					t.Fatal(err)
				}
				if won, err := store.NewTaskAdapter(rows).Finalize(ctx, task.ID, task.RunID, tasks.StatusFailed, label, "", nil); !won || err != nil {
					t.Fatalf("finalize: won=%v, err=%v", won, err)
				}
				return task
			}
			if mode == "partly retried" {
				fail("still owed")
			}
			first := fail("first outcome")
			snapshot, err := r.Deps.Wakeups.Pending(ctx, parent.ID)
			if err != nil || len(snapshot) == 0 {
				t.Fatal("missing pending results", err)
			}
			// Another drain or retry wins between the pending read and reservation.
			attached := make(chan string, 4)
			r.OnRunAttach = func(id string) { attached <- id }
			drain := func() {
				r.wake(ctx, parent.ID, snapshot)
				select {
				case id := <-attached:
					r.hub.waitDone(id, time.Now().Add(5*time.Second))
				default:
				}
			}
			if mode == "delivered" {
				drain()
			} else if won, err := rows.RetryClaim(ctx, first.ID, store.NewID(), 3); !won || err != nil {
				t.Fatalf("retry: won=%v, err=%v", won, err)
			}
			drain()
			entries, err := store.NewEntryStoreFor(r.db, parent.Ref()).GetEntries(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var prompts []string
			for _, e := range entries {
				if strings.HasPrefix(e.Content, tasks.NotificationPrefix) {
					prompts = append(prompts, e.Content)
				}
			}
			var want []string
			for _, w := range snapshot {
				if mode == "delivered" || w.SourceID != first.ID {
					want = append(want, w.Payload)
				}
			}
			if !slices.Equal(prompts, want) {
				t.Fatalf("prompts = %q, want %q", prompts, want)
			}
		})
	}
}

// A task's results and a trigger's deliveries are paid apart, the deliveries
// grouped by trigger in the order each is first owed.
func TestSplitOwed(t *testing.T) {
	fire := func(id, trigger string) store.Wakeup {
		return store.Wakeup{ID: id, Kind: store.WakeKindTrigger, SourceID: trigger}
	}
	task := store.Wakeup{ID: "2", Kind: store.WakeKindTask, SourceID: "task"}
	results, deliveries := splitOwed([]store.Wakeup{fire("1", "B"), task, fire("3", "A"), fire("4", "B")})
	if len(results) != 1 || results[0].ID != "2" {
		t.Fatalf("results = %+v, want the task's alone", results)
	}
	if len(deliveries) != 2 || len(deliveries[0]) != 2 || deliveries[0][0].ID != "1" || deliveries[0][1].ID != "4" ||
		len(deliveries[1]) != 1 || deliveries[1][0].ID != "3" {
		t.Fatalf("deliveries = %+v, want B's two, then A's one", deliveries)
	}
}

// A drain delivers only the oldest inherit group; different-inherit debts wait
// for their own turn, so no turn ever runs some debts under the wrong agent.
func TestOldestInheritGroup(t *testing.T) {
	agentA := string(store.EncodeInherit(store.Inherit{AgentConfigID: "A"}))
	agentB := string(store.EncodeInherit(store.Inherit{AgentConfigID: "B"}))

	pending := []store.Wakeup{
		wk("1", agentA, "a1", "runA"),
		wk("2", agentB, "b1", "runB"),
		wk("3", agentA, "a2", "runA2"),
	}
	batch, inherit, parentRun := oldestInheritGroup(pending)
	if inherit.AgentConfigID != "A" || parentRun != "runA" {
		t.Fatalf("anchor = %q/%q, want the oldest (A/runA)", inherit.AgentConfigID, parentRun)
	}
	if len(batch) != 2 || batch[0].ID != "1" || batch[1].ID != "3" {
		t.Fatalf("batch = %+v, want both agent-A debts and nothing from B", batch)
	}
}

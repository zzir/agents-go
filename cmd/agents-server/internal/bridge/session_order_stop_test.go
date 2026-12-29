package bridge

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

type orderReads []int64

func (*orderReads) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context {
	return ctx
}

func (reads *orderReads) AfterQuery(_ context.Context, e *bun.QueryEvent) {
	if e.Result != nil && strings.Contains(e.Query, "session_orders") {
		n, _ := e.Result.RowsAffected()
		*reads = append(*reads, n)
	}
}

func TestSessionOrderDrainScope(t *testing.T) {
	ctx := t.Context()
	r, _, _, _ := newTaskTestRunner(t)
	var reads orderReads
	r.Deps.Sessions = store.NewSessionStore(r.db.WithQueryHook(&reads))
	var orders []store.SessionOrder
	for i := range 32 {
		id := store.NewID()
		r.hub.markSessionDeleting(id) // Keep the orders queued through all three drains.
		orders = append(orders, store.SessionOrder{
			ID: store.NewID(), SessionID: id, ParentID: store.NewID(), OwnerID: store.LocalUserID,
			RootID: store.NewID(), AgentID: store.NewID(), CreatedAt: time.Now().UTC(), Text: "pending",
		})
		if i < 3 {
			debt := store.Wakeup{SessionID: id, Kind: store.WakeKindTrigger, SourceID: store.NewID(), Attempt: "scheduled"}
			if _, err := r.db.NewInsert().Model(&debt).Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := r.db.NewInsert().Model(&orders).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	r.drainWakeups(ctx, store.NewID())
	r.drainWakeups(ctx, orders[0].SessionID)
	r.DrainPendingWakeups(ctx)
	if !slices.Equal(reads, orderReads{0, 1, 32}) {
		t.Fatalf("session order rows read = %v, want 0 for unrelated, 1 for target, 32 once on startup", reads)
	}
}

func TestSessionOrderAfterPausedRun(t *testing.T) {
	for _, action := range []string{"stop", "supersede"} {
		t.Run(action, func(t *testing.T) {
			ctx := t.Context()
			model, srv := newRecordingModel(t, func(call int, _ []byte) []any {
				if call == 1 {
					return callOutput("paused", "exec_command", `{"cmd":"echo paused"}`)
				}
				return sayOutput("complete")
			})
			r, parent, agent := trustFixture(t, srv.URL)
			agent.Session.SessionTools = true
			if _, err := r.db.NewUpdate().Model(agent).Column("session").WherePK().Exec(ctx); err != nil {
				t.Fatal(err)
			}
			started := make(chan string, 4)
			r.OnRunAttach = func(id string) { started <- id }
			next := func() string {
				t.Helper()
				select {
				case id := <-started:
					return id
				case <-time.After(5 * time.Second):
					t.Fatal("queued instruction did not start")
					return ""
				}
			}
			sessions := r.Deps.Sessions
			order := store.SessionOrder{ParentID: parent.ID, ParentGen: parent.Gen, OwnerID: parent.OwnerID, AgentID: agent.ID, RootID: store.NewID(), Text: "first order"}
			if err := sessions.QueueOrder(ctx, &order, "child"); err != nil {
				t.Fatal(err)
			}
			r.drainWakeups(ctx, parent.ID)
			if len(started) != 0 {
				t.Fatal("releasing a different session started the child's instruction")
			}
			r.DrainPendingWakeups(ctx)
			first := next()
			pausedCommand(t, r, order.SessionID, first)
			r.hub.waitDone(first, time.Now().Add(5*time.Second))
			order.Text = "queued instruction"
			if err := sessions.QueueOrder(ctx, &order, ""); err != nil {
				t.Fatal(err)
			}
			r.drainWakeups(ctx, order.SessionID)
			if len(started) != 0 {
				t.Fatal("started while paused")
			}
			call := 2
			if action == "stop" {
				r.CancelRun(first)
			} else {
				id, err := r.StartRun(order.SessionID, agent.ID, parent.WorkspaceID, TextInput("manual replacement"), nil)
				if err != nil {
					t.Fatal(err)
				}
				if got := next(); got != id {
					t.Fatal("queue overtook replacement")
				}
				call++
			}
			id := next()
			r.hub.waitDone(id, time.Now().Add(5*time.Second))
			if got := awaitRunSettled(t, r, id); got != RunCompleted || !strings.Contains(model.bodyOfCall(call), order.Text) {
				t.Fatalf("missing instruction in run %s, status %s", id, got)
			}
			if remaining, err := sessions.Orders(ctx, ""); err != nil || len(remaining) != 0 || len(started) != 0 {
				t.Fatal("queue did not settle exactly once", remaining, err)
			}
		})
	}
}

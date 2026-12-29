package bridge

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/zzir/agents-go/agents/tasks"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// The waker turns what a session is owed into a start on it — finished
// background work into a turn, a trigger's waiting delivery into what it
// fires: a store.Wakeup row, drained at the end of any run on the session and
// at startup — invariant 32. This file is the one place it lives.

// cancelWakeup drops what a task still owes for one attempt (its run id): the
// result reached the session another way, or the work was cancelled.
func (r *Runner) cancelWakeup(ctx context.Context, taskID, attempt string) {
	if err := r.Deps.Wakeups.CancelFor(ctx, store.WakeKindTask, taskID, attempt); err != nil {
		logging.Ctx(ctx).Warn("cancelling a wake-up debt", "error", err, "task_id", taskID)
	}
}

// drainWakeups pays the session what it is owed, if it can take it now: its
// tasks' results as one turn, then each trigger's waiting deliveries. A
// refusal leaves the debts pending for the next boundary.
func (r *Runner) drainWakeups(ctx context.Context, sessionID string) {
	if sessionID == "" {
		return
	}
	r.drainSessionOrders(ctx, sessionID)
	r.drainWakeupDebts(ctx, sessionID)
}

func (r *Runner) drainWakeupDebts(ctx context.Context, sessionID string) {
	owed, err := r.Deps.Wakeups.Pending(ctx, sessionID)
	if err != nil {
		logging.Ctx(ctx).Warn("listing wake-up debts", "error", err, "session_id", sessionID)
		return
	}
	results, deliveries := splitOwed(owed)
	if len(results) > 0 && r.canWake(ctx, sessionID) {
		r.wake(ctx, sessionID, results)
	}
	// After the results: finished work lands before new work starts.
	if r.triggers != nil {
		for _, group := range deliveries {
			r.triggers.payOwed(ctx, group[0].SourceID, group)
		}
	}
}

// splitOwed separates tasks' results from triggers' deliveries, those grouped
// by trigger in the order each is first owed.
func splitOwed(owed []store.Wakeup) (results []store.Wakeup, deliveries [][]store.Wakeup) {
	at := map[string]int{}
	for i := range owed {
		if owed[i].Kind != store.WakeKindTrigger {
			results = append(results, owed[i])
			continue
		}
		g, seen := at[owed[i].SourceID]
		if !seen {
			g = len(deliveries)
			at[owed[i].SourceID] = g
			deliveries = append(deliveries, nil)
		}
		deliveries[g] = append(deliveries[g], owed[i])
	}
	return results, deliveries
}

// wake starts the one turn that delivers the oldest group of pending results
// on a session that can be woken.
func (r *Runner) wake(ctx context.Context, sessionID string, pending []store.Wakeup) {
	log := logging.Ctx(ctx)
	// A debt with no agent config is undeliverable for good (Inherit is
	// frozen): cancelled — invariant 32.
	deliverable := make([]store.Wakeup, 0, len(pending))
	for i := range pending {
		if store.DecodeInherit([]byte(pending[i].Inherit)).AgentConfigID == "" {
			log.Warn("wake-up carries no agent config; cancelled as undeliverable", "wakeup_id", pending[i].ID, "session_id", sessionID)
			if _, err := r.Deps.Wakeups.Settle(ctx, pending[i].ID, pending[i].Attempt, store.WakeCancelled); err != nil {
				log.Warn("cancelling an undeliverable wake-up", "error", err, "wakeup_id", pending[i].ID)
			}
			continue
		}
		deliverable = append(deliverable, pending[i])
	}
	for len(deliverable) > 0 {
		batch, inherit, parentRunID := oldestInheritGroup(deliverable)
		payloads := make([]string, 0, len(batch))
		for i := range batch {
			payloads = append(payloads, batch[i].Payload)
		}
		text := strings.Join(payloads, "\n\n")
		err := r.startWakeRun(ctx, sessionID, inherit, batch, text, parentRunID)
		if stale, ok := errors.AsType[store.StaleWakeup](err); ok {
			// The entire claim rolled back. Regroup the remaining results.
			deliverable = slices.DeleteFunc(deliverable, func(w store.Wakeup) bool { return w.ID == stale.ID })
			continue
		}
		if inherit.IMParentRunID != "" && wakeRevoked(err) {
			for _, w := range batch {
				r.cancelWakeup(ctx, w.SourceID, w.Attempt)
			}
		} else if err != nil {
			log.Debug("wake-up run did not start", "error", err, "session_id", sessionID)
		}
		return
	}
}

func (r *Runner) startWakeRun(ctx context.Context, sessionID string, in store.Inherit, batch []store.Wakeup, text, parentRunID string) error {
	runID := store.NewID()
	var row *store.IMRun
	if in.IMParentRunID != "" {
		var err error
		row, err = r.prepareIMWake(ctx, sessionID, in, batch[0].ID, text)
		if err != nil || row == nil {
			return err
		}
		row.ID, parentRunID = runID, row.ParentID
	}
	input := RunInput{Text: text, im: row != nil, WithholdTrust: row != nil || r.wakeWithheld(ctx, batch)}
	_, err := r.startRunReserved(runID, sessionID, in.AgentConfigID, in.WorkspaceID, input, parentRunID, nil, func() error {
		if paused, err := r.pausedOnApproval(ctx, sessionID); err != nil {
			return err
		} else if paused {
			return ErrSessionAwaitingApproval
		}
		if row != nil {
			return r.Deps.IM.ClaimWake(ctx, row, batch)
		}
		return r.Deps.Wakeups.ClaimTaskBatch(ctx, sessionID, batch)
	})
	if err != nil || row != nil {
		return err
	}
	if err := r.Deps.Wakeups.DeliverTaskBatch(context.WithoutCancel(ctx), batch); err != nil {
		logging.Ctx(ctx).Warn("marking task wake-ups delivered", "error", err, "session_id", sessionID)
	}
	return nil
}

// oldestInheritGroup selects the debts one turn may deliver: the oldest plus
// every later one with the SAME inherit. pending is non-empty and deliverable.
func oldestInheritGroup(pending []store.Wakeup) (batch []store.Wakeup, inherit store.Inherit, parentRunID string) {
	anchor := pending[0]
	for i := range pending {
		if pending[i].Inherit == anchor.Inherit {
			batch = append(batch, pending[i])
		}
	}
	return batch, store.DecodeInherit([]byte(anchor.Inherit)), anchor.ParentRunID
}

// canWake refuses a session mid-delete, with a live run, or paused on a human
// decision; a failed query is a refusal too.
func (r *Runner) canWake(ctx context.Context, sessionID string) bool {
	if r.hub.SessionDeleting(sessionID) {
		return false
	}
	if _, busy := r.hub.ActiveRunForSession(sessionID); busy {
		return false
	}
	paused, err := r.pausedOnApproval(ctx, sessionID)
	if err != nil {
		logging.Ctx(ctx).Warn("checking pending approvals before a wake-up; skipping", "error", err, "session_id", sessionID)
		return false
	}
	return !paused
}

// DrainPendingWakeups pays every session owed something: the second half of
// the restart reconciliation, after FailOrphanedTasks wrote every debt. It
// starts runs, so it runs after the handlers are wired — invariant 32.
func (r *Runner) DrainPendingWakeups(ctx context.Context) {
	r.drainSessionOrders(ctx, "")
	sessions, err := r.Deps.Wakeups.PendingSessions(ctx)
	if err != nil {
		logging.Ctx(ctx).Warn("listing sessions owed a wake-up", "error", err)
		return
	}
	for _, id := range sessions {
		if id != "" {
			r.drainWakeupDebts(ctx, id)
		}
	}
}

// taskFinished is the manager's OnFinished: the debt is already written with
// the terminal state (invariant 32), so this only tries to PAY it now.
func (r *Runner) taskFinished(ctx context.Context, t *tasks.Task) {
	if t == nil || t.ParentSessionID == "" {
		return
	}
	r.drainWakeups(ctx, t.ParentSessionID)
}

// taskResultDelivered is OnResultDelivered: the model pulled the result in-turn,
// so the debt is moot.
func (r *Runner) taskResultDelivered(ctx context.Context, t *tasks.Task) {
	if t != nil {
		r.cancelWakeup(ctx, t.ID, t.RunID)
	}
}

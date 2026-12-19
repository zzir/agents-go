package bridge

import (
	"context"
	"errors"
	"time"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/tasks"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// The three answers only this server can give the task manager; the state
// machine, the wake-up debt and the compare-and-set live in agents/tasks.

// resolveTask is the manager's AgentResolver: "" is the parent's own config, a
// config id or name is that config; an unknown name fails, listing what exists.
func (r *Runner) resolveTask(ctx context.Context, parentSessionID, name string) (tasks.Spec, error) {
	parent, err := r.Deps.Sessions.Get(ctx, parentSessionID)
	if err != nil {
		return tasks.Spec{}, err
	}
	if parent.IsIM() {
		return r.resolveIMTask(ctx, parent, name)
	}
	cfg, err := r.resolveSpawnAgent(ctx, parentSessionID, name)
	if err != nil {
		return tasks.Spec{}, err
	}
	// Snapshot the SPAWNING run's setup: the wake-up must use the agent the
	// parent was talking to (invariant 32).
	var parentAgentConfigID, parentWorkspaceID string
	if rid, ok := r.hub.ActiveRunForSession(parentSessionID); ok {
		if info, ok := r.hub.Info(rid); ok {
			parentAgentConfigID, parentWorkspaceID = info.AgentConfigID, info.WorkspaceID
		}
	}
	if parentAgentConfigID == "" {
		if sess, err := r.Deps.Sessions.Get(ctx, parentSessionID); err == nil {
			parentAgentConfigID = sess.AgentConfigID
			if parentWorkspaceID == "" {
				parentWorkspaceID = sess.WorkspaceID
			}
		}
	}
	// A parent that never ran and is bound to nothing is woken as the task's own agent.
	if parentAgentConfigID == "" {
		parentAgentConfigID = cfg.ID
	}
	return tasks.Spec{
		DisplayName: cfg.Name,
		Inherit: store.EncodeInherit(store.Inherit{
			AgentConfigID: parentAgentConfigID,
			WorkspaceID:   parentWorkspaceID,
			TaskAgentID:   cfg.ID,
		}),
	}, nil
}

// launchTask is the manager's Launcher: it starts a run through the hub.
func (r *Runner) launchTask(ctx context.Context, req tasks.LaunchRequest) error {
	in := store.DecodeInherit(req.Inherit)
	if in.IMParentRunID != "" {
		child, err := r.Deps.Sessions.Get(ctx, req.SessionID)
		if err != nil {
			return err
		}
		id := in.TaskAgentID
		if req.Kind == store.TaskKindWorkflow {
			st, err := store.DecodeWorkflowState(req.State)
			if err != nil || st.Current() == nil {
				return ErrWorkflowUnavailable
			}
			id = st.Current().AgentConfigID
		}
		if _, err := r.imTaskExecution(ctx, child, req.RunID, id, in.WorkspaceID); err != nil {
			return err
		}
	}
	// A workflow's run is a STEP: agent and first turn come from the execution's state.
	if req.Kind == store.TaskKindWorkflow {
		return r.launchWorkflowStep(ctx, req)
	}
	// A command's run is the command itself, on no agent — invariant 96.
	if req.Kind == store.TaskKindCommand {
		return r.launchCommand(ctx, req)
	}
	// The task's own run shares the parent's workspace, and thereby its command-
	// trust scope; the child's first run CAS-binds its hidden session with it.
	_, err := r.startRunReserved(req.RunID, req.SessionID, in.TaskAgentID, in.WorkspaceID, taskRunInput(req.Input, in), "", nil, nil, nil)
	return err
}

func taskRunInput(text string, in store.Inherit) RunInput {
	im := in.IMParentRunID != ""
	return RunInput{Text: text, im: im, WithholdTrust: im}
}

// taskStopSettleTimeout bounds a stop's wait for a finished task run's segment
// to drain.
const taskStopSettleTimeout = approvalSettleTimeout

// stopTaskRun is the manager's Stopper. A task paused on an approval has no
// run to cancel: the approval is discarded and every client told.
func (r *Runner) stopTaskRun(ctx context.Context, runID string, graceful bool) (tasks.StopOutcome, error) {
	// A command has no turn to finish: graceful or not, it is killed.
	if r.commands.cancel(runID) {
		return tasks.StopCancelled, nil
	}
	info, live := r.hub.Info(runID)
	if live && info.Status == RunRunning {
		if graceful && r.hub.StopAfterTurn(runID) {
			return tasks.StopAfterTurn, nil
		}
		r.hub.Cancel(runID)
		return tasks.StopCancelled, nil
	}
	// Not running: paused on an approval, already over, or never started.
	if err := r.Deps.PendingApprovals.Delete(ctx, runID); err != nil && !errors.Is(err, store.ErrNotFound) {
		logging.Ctx(ctx).Warn("discarding pending approval on stop", "error", err, "run_id", runID)
	}
	if !live {
		// No hub record (never registered, or collected): the SDK records the
		// ending itself.
		return tasks.StopUnknownRun, nil
	}
	if isTerminalRunStatus(info.Status) {
		// Ended on its own before the stop: a closed gate means postRun wrote the row.
		deadline := time.Now().Add(taskStopSettleTimeout)
		if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
			// This wait fits inside a caller's own bound (a session teardown).
			deadline = d
		}
		r.hub.waitDone(runID, deadline)
		return tasks.StopAlreadyFinished, nil
	}
	r.publishTaskCancelled(runID)
	return tasks.StopCancelled, nil
}

// onTaskUpdate is the manager's OnTaskUpdate: tell every client (task.updated)
// and append the change to the spawn call's card — invariant 21.
func (r *Runner) onTaskUpdate(ctx context.Context, t *tasks.Task) {
	r.publishTaskUpdated(ctx, t)
	if t.ToolCallID == "" {
		return
	}
	// Never a non-terminal status over a task the store says is terminal
	// (invariant 23).
	if !t.Status.Terminal() {
		if cur, err := r.Deps.Tasks.Get(ctx, t.ID); err == nil && tasks.Status(cur.Status).Terminal() {
			return
		}
	}
	// Title/Summary are display's own fields; id and status ride in Extra.
	// An empty Summary merges as absent, so a later update cannot blank one.
	display := agents.ItemDisplay{
		Title:   t.Label,
		Summary: t.Summary,
		Extra: map[string]any{
			"task_id":      t.ID,
			"task_status":  string(t.Status),
			"task_attempt": t.AttemptNo(),
		},
	}
	if t.Summary != "" {
		// Tag whose attempt the summary is (Extra merges per key), so the
		// timeline can drop a voided earlier attempt's summary.
		display.Extra["task_summary_attempt"] = t.AttemptNo()
	}
	entries, rerr := r.Deps.Sessions.OpenEntries(ctx, t.ParentSessionID)
	if rerr != nil {
		logging.Ctx(ctx).Warn("recording task display update", "error", rerr, "task_id", t.ID)
		return
	}
	if err := entries.AppendCallDisplayUpdate(ctx, t.ToolCallID, display); err != nil {
		logging.Ctx(ctx).Warn("recording task display update", "error", err, "task_id", t.ID)
	}
}

// AnnounceTask tells the clients what a task now is, for a change made on the
// store outside the manager (the approval reaper's expiry); a task ended while
// its run sat paused in the hub ends that run too.
func (r *Runner) AnnounceTask(ctx context.Context, taskID string) {
	t, err := r.taskRows.Get(ctx, taskID)
	if err != nil {
		return
	}
	r.onTaskUpdate(ctx, t)
	if t.Status.Terminal() {
		if info, ok := r.hub.Info(t.RunID); ok && info.Status == RunInterrupted {
			r.publishTaskCancelled(t.RunID)
		}
	}
}

// publishTaskUpdated rides the task's CURRENT run stream when the hub holds it
// and is broadcast to every connection that stream misses — invariant 37.
func (r *Runner) publishTaskUpdated(ctx context.Context, t *tasks.Task) {
	if t == nil || t.RunID == "" || t.ParentSessionID == "" {
		return
	}
	upd := protocol.TaskUpdated{
		TaskID:          t.ID,
		ParentSessionID: t.ParentSessionID,
		ParentRunID:     t.ParentRunID,
		ToolCallID:      t.ToolCallID,
		ChildSessionID:  t.ChildSessionID,
		Kind:            t.Kind,
		Label:           t.Label,
		Status:          string(t.Status),
		Attempt:         t.AttemptNo(),
		MaxAttempts:     r.MaxTaskAttempts(t.Kind),
		Summary:         t.Summary,
		State:           t.State,
		UpdatedAt:       t.UpdatedAt,
	}
	// The dismissal is the row's, not the SDK task's: read it off the row.
	if row, err := r.Deps.Tasks.Get(ctx, t.ID); err == nil {
		upd.Dismissed = row.Dismissed
	}
	// A paused task names its decision.
	if t.Status == tasks.StatusInputRequired {
		if p, err := r.Deps.PendingApprovals.Get(ctx, t.RunID); err == nil {
			if calls := p.ParsedToolCalls(); len(calls) > 0 {
				upd.PendingCallID, upd.PendingToolName = calls[0].ToolCallID, calls[0].ToolName
				upd.PendingRunID, upd.PendingApprovalID = p.RunID, calls[0].ApprovalID
			}
		}
	}
	env, err := protocol.NewEnvelope(protocol.EventTaskUpdated, upd)
	if err != nil {
		return
	}
	except := ""
	if r.hub.publish(t.RunID, env) {
		except = t.RunID
	}
	if r.OnBroadcast != nil {
		r.OnBroadcast(ctx, env, except, t.ParentSessionID)
	}
	r.PublishSessionStatus(ctx, t.ParentSessionID)
}

// taskInfoFrom converts the SDK's task view to this server's API shape;
// MaxAttempts comes from the Runner so every response says if a retry remains.
func (r *Runner) taskInfoFrom(i *tasks.Info) *TaskInfo {
	if i == nil {
		return nil
	}
	return &TaskInfo{
		TaskID:      i.TaskID,
		Label:       i.Label,
		Kind:        i.Kind,
		Agent:       i.Agent,
		Status:      string(i.Status),
		Attempt:     i.Attempt,
		MaxAttempts: r.MaxTaskAttempts(i.Kind),
		Summary:     i.Summary,
		Result:      i.Result,
	}
}

// taskStatusFromRun maps a hub run status onto the SDK's task status.
func taskStatusFromRun(s RunStatus) tasks.Status {
	return tasks.Status(TaskStatusFor(s))
}

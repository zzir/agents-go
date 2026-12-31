import { STEP_APPROVAL_TOOL, TASK_KIND_COMMAND, TASK_KIND_WORKFLOW, type TaskStatus, type WorkflowState } from '@/lib/protocol';
import { isLive } from '@/lib/streamReducer';
import { taskRetryable, type TaskState } from '@/lib/taskEvents';
import { fmtDuration } from './time';

// BackgroundItem is one piece of background work as the panel shows it: a
// spawned task, a workflow execution or a background command, all tasks to
// the server; `kind` survives only for what the strip renders differently.
export interface BackgroundItem {
  kind: 'task' | 'workflow' | 'command';
  id: string;
  label: string;
  status: TaskStatus;
  childSessionId?: string;
  createdAt?: number;
  updatedAt?: number;
  // The one-line "what is it doing right now": the running tool for a task, the
  // current step for a workflow.
  activity?: string;
  error?: string;
  // The reported result, a command's verdict or a cancellation reason.
  summary?: string;
  // How far a countable sequence has got, 0..1; absent for a task.
  progress?: number;
  stepPosition?: string;
  attempt?: number;
  maxAttempts?: number;
  // The approval to open in the task detail, and the agent that
  // asked (the paused run's, else the task's own).
  pendingCallId?: string;
  pendingDecision?: TaskState['pendingDecision'];
  pendingToolName?: string;
  requestedBy?: string;
  retryable: boolean;
  // Hidden from the chat strip, still listed in the panel; a retry clears it.
  dismissed?: boolean;
  // Workflow only: the definition snapshot and the launch log the detail lens lists.
  state?: WorkflowState;
}

// Incomplete step metadata still opens Steps, but cannot authorize a decision.
export function workflowStepGate(item: BackgroundItem) {
  if (item.kind !== 'workflow' || item.status !== 'input_required' || item.pendingToolName !== STEP_APPROVAL_TOOL) return;
  const { pendingCallId: callId, pendingDecision: decision } = item;
  return {
    input: item.state?.pending_input,
    approval: item.activity && callId && decision ? { callId, decision } : null,
  };
}

// The chat strip, Inspector shortcut and Tasks list share this visibility rule.
export function reportedWorkflowFailure(item: Pick<TaskState, 'kind' | 'status' | 'dismissed'>) {
  return item.kind === TASK_KIND_WORKFLOW && item.status === 'failed' && !item.dismissed;
}

// stepProgress reads where a workflow stands: the current step's ordinal and
// name, the completed fraction, and — once launches outnumber steps (a backward
// edge) — the run count, so a loop shows. A person's retry does not count.
export function stepProgress(state?: WorkflowState): Pick<BackgroundItem, 'activity' | 'progress' | 'stepPosition'> {
  const steps = state?.steps || [];
  const idx = state ? steps.findIndex(s => s.id === state.step_id) : -1;
  if (idx < 0 || steps.length === 0) return {};
  const step = steps[idx];
  const runs = (state?.step_runs || []).filter(r => !r.retry).length;
  const stepPosition = `${idx + 1}/${steps.length}`;
  return {
    stepPosition,
    activity: `step ${stepPosition}${step?.name ? ' · ' + step.name : ''}${runs > steps.length ? ` (run ${runs})` : ''}`,
    progress: idx / steps.length,
  };
}

export function taskItem(t: TaskState): BackgroundItem {
  const workflow = t.kind === TASK_KIND_WORKFLOW;
  const command = t.kind === TASK_KIND_COMMAND;
  const live = isLive(t.status);
  return {
    kind: workflow ? 'workflow' : command ? 'command' : 'task',
    id: t.taskId,
    label: t.label || t.taskId.slice(0, 8),
    status: t.status,
    childSessionId: t.childSessionId,
    createdAt: t.createdAt,
    updatedAt: t.updatedAt,
    ...(workflow
      ? (live ? stepProgress(t.state) : {})
      : { activity: t.status === 'working' ? t.lastTool : undefined }),
    error: t.status === 'failed' ? t.summary : undefined,
    summary: command || t.status === 'completed' || t.status === 'cancelled' ? t.summary : undefined,
    attempt: t.attempt,
    maxAttempts: t.maxAttempts,
    pendingCallId: t.pendingCallId,
    pendingDecision: t.pendingDecision,
    pendingToolName: t.pendingToolName,
    requestedBy: t.pendingAgentId || t.agentConfigId,
    retryable: taskRetryable(t),
    dismissed: t.dismissed,
    state: workflow ? t.state : undefined,
  };
}

// itemDuration: live work ticks against now; finished work is fixed at its
// finish time (updatedAt).
export function itemDuration(it: BackgroundItem, now: number): string {
  if (!it.createdAt) return '';
  const live = isLive(it.status);
  const end = live ? now : (it.updatedAt || 0);
  return end > it.createdAt ? fmtDuration(end - it.createdAt) : '';
}

// backgroundItems is the panel's whole input: the session's tasks as one list.
export function backgroundItems(tasks: Record<string, TaskState> | undefined): BackgroundItem[] {
  return Object.values(tasks || {}).map(taskItem);
}

// StepRow is one launched step of a workflow: the log entry joined with what
// its run's trace says it cost.
export interface StepRow {
  index: number;
  stepId: string;
  name: string;
  runId: string;
  // How the run ended, or 'running' for the current one; a gate's pass/fail is
  // the verdict, its run completed.
  outcome: string;
  verdict?: 'pass' | 'fail';
  // A run a person's retry launched — the same step again, by hand.
  retry?: boolean;
  tokens?: { input: number; output: number };
  durationMs?: number;
}

// TraceSpanLike is the slice of a trace event stepRows reads (structurally the
// Inspector's TraceEventData).
export interface TraceSpanLike {
  type?: string;
  data?: Record<string, unknown> | null;
  started_at?: string;
  ended_at?: string;
}

// stepRows joins a workflow's launch log with the child session's trace runs:
// generation spans carry the tokens, earliest start and latest end bound the
// time; both absent for a run whose spans are not loaded.
export function stepRows(state: WorkflowState | undefined, status: TaskStatus, traceRuns?: Record<string, TraceSpanLike[]>): StepRow[] {
  const steps = state?.steps || [];
  const runs = state?.step_runs || [];
  return runs.map((sr, i) => {
    const idx = steps.findIndex(s => s.id === sr.step_id);
    const spans = traceRuns?.[sr.run_id] || [];
    let inp = 0, out = 0, t0 = Infinity, t1 = -Infinity;
    for (const ev of spans) {
      if (ev.type === 'generation' && ev.data) {
        inp += Number(ev.data.input_tokens) || 0;
        out += Number(ev.data.output_tokens) || 0;
      }
      if (ev.started_at) {
        const a = new Date(ev.started_at).getTime();
        const b = ev.ended_at ? new Date(ev.ended_at).getTime() : a;
        if (a < t0) t0 = a;
        if (b > t1) t1 = b;
      }
    }
    const last = i === runs.length - 1;
    // The log's own stamps stand in for a run whose spans are not loaded.
    const logged = sr.started_at && sr.ended_at ? new Date(sr.ended_at).getTime() - new Date(sr.started_at).getTime() : NaN;
    // A launch has no outcome until it ends. Only the last run can inherit the task status.
    const loggedOutcome = sr.outcome || (last ? (status === 'working' ? 'running' : status) : '');
    const verdict = loggedOutcome === 'pass' || loggedOutcome === 'fail' ? loggedOutcome : undefined;
    return {
      index: idx >= 0 ? idx + 1 : i + 1,
      stepId: sr.step_id,
      name: (idx >= 0 && steps[idx].name) || sr.step_id,
      runId: sr.run_id,
      outcome: verdict ? 'completed' : loggedOutcome,
      verdict,
      retry: sr.retry || undefined,
      tokens: inp > 0 || out > 0 ? { input: inp, output: out } : undefined,
      durationMs: isFinite(t0) ? Math.max(t1 - t0, 0) : (isFinite(logged) ? Math.max(logged, 0) : undefined),
    };
  });
}

// requestedBy says who asked for the decision a paused task waits on: the task
// by label, the agent by name.
export function requestedBy(it: Pick<BackgroundItem, 'label' | 'requestedBy'>, agentNames?: Record<string, string>): string {
  const agent = it.requestedBy ? (agentNames?.[it.requestedBy] || it.requestedBy.slice(0, 8)) : '';
  return 'Requested by ' + it.label + (agent ? ' · ' + agent : '');
}

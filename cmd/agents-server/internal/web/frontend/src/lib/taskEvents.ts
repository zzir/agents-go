import { TASK_KIND_WORKFLOW, type ApprovalIdentity, type PendingCall, type RunStartedEvent, type TaskRow, type TaskStatus, type WorkflowState } from '@/lib/protocol';
import {
  ensureLiveTurn, appendMessageItem, appendReasoningItem, finalizeTurn,
  appendErrorPart, appendCancelledPart, appendToolCall, applyToolResult, syncTaskCard, appendToolProgress, appendHandoffPart,
  TERMINAL_TASK_STATUSES, isLive,
} from '@/lib/streamReducer';
import { toast } from '@/lib/toast';
import { upsertSpan } from '@/lib/traceGroups';
import { isTaskAttempt, type TimelineEntry } from '@/lib/timeline';
import type { SessionState, UpdateSSFn } from '@/lib/useSessionState';
import type { TraceEventData as TraceEvent } from '@/features/chat/TracePanel';

// The task side of the run-event stream: a background run's events go to its
// PARENT session's task list and, while the Inspector watches that task, to the
// task view — never a chat timeline. useAgentSocket asks the router first.

// TaskState tracks one background task of a session: live status from run
// events, seeded from the durable task rows on session load.
export interface TaskState {
  taskId: string;
  runId?: string;
  label: string;
  // undefined/'' a sub-agent task, 'workflow' an execution whose `state` carries
  // the steps. A workflow's status is the TASK's (task.updated), not its step runs'.
  kind?: string;
  state?: WorkflowState;
  status: TaskStatus;
  // Which run of the task this is: 1 for the original, more after a retry.
  attempt?: number;
  // The ceiling `attempt` is measured against, sent by the server so
  // taskRetryable can derive the offer here.
  maxAttempts?: number;
  childSessionId?: string;
  toolCallId?: string;
  // Millisecond timestamps for the duration label: createdAt from the row (or
  // spawn time), updatedAt refreshed per task event — a terminal task's finish time.
  createdAt?: number;
  updatedAt?: number;
  lastTool?: string;
  summary?: string;
  // The child run's pending approval, surfaced on the parent's task chip, and
  // the agent whose run asked (the task's, or the paused step's).
  pendingCallId?: string;
  pendingDecision?: ApprovalIdentity;
  pendingToolName?: string;
  pendingAgentId?: string;
  // The agent the task runs as.
  agentConfigId?: string;
  // Hidden from the chat strip (the panel still lists it); a retry clears it.
  dismissed?: boolean;
}

// TaskViewState is the Inspector's live view of ONE task: the child session's
// transcript (snapshot + live tail, assembled with the chat's streamReducer
// functions) and its trace events; populated only while watched.
export interface TaskViewState {
  taskId: string;
  childSessionId: string;
  messages: TimelineEntry[];
  streaming: string;
  reasoning: string;
  // Trace events grouped by run, one group per ATTEMPT (a retry starts a new
  // run), oldest first — the chat's trace drawer's shape.
  traceRuns: Record<string, TraceEvent[]>;
  loaded: boolean;
  transcriptError?: string;
  tracesError?: string;
}

// taskStateFromRow is a durable task row as the socket state holds it — the
// seed before any live event has spoken.
export function taskStateFromRow(row: TaskRow): TaskState {
  return {
    taskId: row.task_id, runId: row.run_id, label: row.label || '', kind: row.kind, state: row.state, toolCallId: row.tool_call_id,
    agentConfigId: row.agent_config_id,
    childSessionId: row.child_session_id,
    status: (row.status || 'working') as TaskStatus, attempt: row.attempt,
    maxAttempts: row.max_attempts, summary: row.summary, dismissed: row.dismissed,
    createdAt: row.created_at ? Date.parse(row.created_at) : undefined,
    updatedAt: row.updated_at ? Date.parse(row.updated_at) : undefined,
  };
}

// taskRetryable answers "would a retry be accepted" from tracked state: failed,
// with attempts left against the server's ceiling. Capacity is transient, so
// that refusal arrives as a 409.
export function taskRetryable(t: TaskState): boolean {
  if (t.status !== 'failed' || !t.maxAttempts || !isTaskAttempt(t.attempt) || t.attempt >= t.maxAttempts) return false;
  // An execution its budget or the step ceiling stopped is refused a retry
  // before a run; the state says so.
  return !(t.kind === TASK_KIND_WORKFLOW && t.state?.stopped);
}

// Ignore earlier attempts and attempts that have already finished on screen.
function staleTaskRow(cur: TaskState, status: TaskStatus, attempt: number): boolean {
  if (cur.attempt === undefined) return false;
  if (attempt !== cur.attempt) return attempt < cur.attempt;
  return TERMINAL_TASK_STATUSES.has(cur.status) && !TERMINAL_TASK_STATUSES.has(status);
}

export function syncTaskMessages(messages: TimelineEntry[], task: TaskState) {
  const { taskId: id, toolCallId, label, status, summary, attempt } = task;
  if (!toolCallId) return messages;
  return syncTaskCard(messages, toolCallId, { id, label, status, summary, attempt }) ?? messages;
}

// Snapshots, broadcasts and action replies share the same attempt boundary.
// A live update during a list read already supplied the latest step and approval.
export function mergeTaskRows(s: SessionState, rows: TaskRow[], changed?: ReadonlySet<string>): SessionState {
  let tasks = s.tasks;
  let messages = s.messages;
  for (const row of rows) {
    if (!row.task_id || !isTaskAttempt(row.attempt)) continue;
    const cur = tasks[row.task_id];
    const stored = taskStateFromRow(row);
    if (cur && staleTaskRow(cur, stored.status, row.attempt)) continue;
    const sameAttempt = cur?.attempt === row.attempt;
    const live = isLive(stored.status) && sameAttempt && changed?.has(row.task_id);
    const status = live ? cur.status : stored.status;
    const runId = live ? cur.runId : row.pending_run_id || stored.runId;
    const call = status === 'input_required' && row.pending_call_id;
    const updated = stored.updatedAt || Date.now();
    const keepDecision = status === 'input_required' && sameAttempt && (!runId || cur.pendingDecision?.run_id === runId);
    const next: TaskState = {
      ...cur, taskId: row.task_id, runId,
      label: stored.label || cur?.label || '',
      toolCallId: cur?.toolCallId || stored.toolCallId,
      agentConfigId: cur?.agentConfigId || stored.agentConfigId,
      kind: cur?.kind || stored.kind,
      state: live ? cur.state ?? stored.state : stored.state ?? cur?.state,
      dismissed: !isLive(status) && !!(stored.dismissed || (sameAttempt && cur.dismissed)),
      lastTool: sameAttempt ? cur.lastTool : undefined,
      childSessionId: cur?.childSessionId || stored.childSessionId,
      status, attempt: row.attempt,
      pendingCallId: call || (keepDecision ? cur.pendingCallId : undefined),
      pendingDecision: call ? childDecision(runId, row.pending_approval_id) : keepDecision ? cur.pendingDecision : undefined,
      pendingToolName: call ? row.pending_tool_name : keepDecision ? cur.pendingToolName : undefined,
      pendingAgentId: keepDecision ? cur.pendingAgentId : undefined,
      maxAttempts: stored.maxAttempts ?? cur?.maxAttempts,
      summary: live ? cur.summary : stored.summary ?? (sameAttempt ? cur.summary : undefined),
      createdAt: stored.createdAt || cur?.createdAt || updated,
      updatedAt: live ? cur.updatedAt || updated : updated,
    };
    if (tasks === s.tasks) tasks = { ...tasks };
    tasks[row.task_id] = next;
    messages = syncTaskMessages(messages, next);
  }
  return tasks === s.tasks ? s : { ...s, tasks, messages };
}

export type TaskActionReply = Pick<TaskRow, 'attempt' | 'status' | 'summary' | 'max_attempts' | 'dismissed'>;

// REST can be the only confirmation after a restart. Within a known attempt
// it can confirm an ending, but cannot supersede a live approval or result.
export function mergeTaskReply(s: SessionState, taskId: string, reply: TaskActionReply): SessionState {
  const cur = s.tasks[taskId];
  const { attempt, status, summary, max_attempts } = reply;
  if (!isTaskAttempt(cur?.attempt) || !isTaskAttempt(attempt)) return s;
  if (reply.dismissed) {
    if (attempt !== cur.attempt || !TERMINAL_TASK_STATUSES.has(cur.status) || cur.dismissed) return s;
    return { ...s, tasks: { ...s.tasks, [taskId]: { ...cur, dismissed: true } } };
  }
  if (!status || (attempt === cur.attempt && (isLive(status) || TERMINAL_TASK_STATUSES.has(cur.status)))) return s;
  return mergeTaskRows(s, [{
    task_id: taskId, attempt, status, summary, max_attempts, dismissed: false,
  }]);
}

// A durable pending approval that belongs to a background task, as
// GET /sessions/:id/approvals lists it.
export interface TaskPendingApproval {
  task_id?: string;
  run_id?: string;
  agent_config_id?: string;
  tool_calls?: Array<{ tool_call_id: string; tool_name: string; approval_id?: string }>;
}

// A task approval belongs to one pause of the child run. Never fill in an
// absent token with a parent's or an earlier step's decision.
function childDecision(run_id?: string, approval_id?: string): ApprovalIdentity | undefined {
  return run_id && approval_id ? { run_id, approval_id } : undefined;
}

// withPendingTaskApprovals puts a paused task's decision on its chip, keeping
// Approve reachable after a reload when no live run.tool_call will arrive.
export function withPendingTaskApprovals(s: SessionState, pending: TaskPendingApproval[], changed?: ReadonlySet<string>): SessionState {
  if (!pending.length) return s;
  const tasks = { ...s.tasks };
  for (const p of pending) {
    const tc = (p.tool_calls || [])[0];
    if (!p.task_id || !tc || changed?.has(p.task_id)) continue;
    const cur = tasks[p.task_id] || { taskId: p.task_id, label: '', status: 'input_required' as const };
    if (TERMINAL_TASK_STATUSES.has(cur.status) || (cur.runId && cur.runId !== p.run_id)) continue;
    tasks[p.task_id] = {
      ...cur, status: 'input_required', pendingCallId: tc.tool_call_id, pendingToolName: tc.tool_name,
      pendingAgentId: p.agent_config_id || cur.pendingAgentId, pendingDecision: childDecision(p.run_id, tc.approval_id),
    };
  }
  return { ...s, tasks };
}

interface TaskRunMeta {
  attempt: number;
  parentSid: string;
  label: string;
  taskId: string;
  kind?: string;
}

export interface TaskRouterDeps {
  updateSS: UpdateSSFn;
  // The child transcript, re-read after a terminal event.
  refreshTranscript: (watch: TaskWatch) => void;
  // Coalesces delta writes to one per frame per key.
  scheduleFrame: (key: string, flush: () => void) => void;
  // The chat's run→session map: the fallback that recognizes a watched
  // child's run whose run.started predates this page.
  sessionOfRun: (runId: string) => string | undefined;
  isDeleted: (sid: string) => boolean;
}

export interface ToolProgress {
  run_id: string;
  call_id: string;
  delta: string;
  renderer?: string;
}

export interface TaskWatch {
  liveRunId?: string;
  transcript?: symbol;
  traces?: symbol;
  sid: string;
  taskId: string;
  childSessionId: string;
}

export interface TaskRouter {
  // Every method answers whether the run was a background run and the event
  // was taken; false means the chat path owns it.
  runStarted(p: RunStartedEvent): boolean;
  taskUpdated(p: TaskRow): void;
  step(p: { run_id: string; delta: string }): boolean;
  reasoning(p: { run_id: string; delta: string }): boolean;
  message(p: { run_id: string; text: string; item_id?: string }): boolean;
  reasoningItem(p: { run_id: string; text: string; item_id?: string }): boolean;
  output(p: { run_id: string; final_output?: string }): boolean;
  error(p: { run_id: string; message: string }): boolean;
  cancelled(p: { run_id: string }): boolean;
  toolCall(p: PendingCall & { run_id: string; needs_approval?: boolean }): boolean;
  toolProgress(p: ToolProgress): boolean;
  toolResult(p: { run_id: string; tool_call_id: string; output: string; title?: string; summary?: string; renderer?: string; is_error?: boolean }): boolean;
  interrupted(p: { run_id: string }): boolean;
  handoff(p: { run_id: string; to?: string }, handoff: { from: string; to: string; fromId?: string; toId?: string }): boolean;
  traceSpan(runId: string, ev: TraceEvent): boolean;
  watch(sid: string, taskId: string, childSessionId: string): TaskWatch;
  unwatch(sid: string): void;
  watching(runId?: string): TaskWatch | null;
  // A deleted conversation's runs and watch are dropped so the cascade's
  // late terminal events cannot rebuild it.
  forgetSession(sid: string): void;
}

// createTaskRouter holds the registries for the page's lifetime; `deps` is
// read per call, so the hook hands it the latest callbacks.
export function createTaskRouter(deps: () => TaskRouterDeps): TaskRouter {
  // Background task runs, keyed by child run id. Task identity (task_id) and
  // run (run_id) are separate: events route by run id, state is keyed by task.
  const runs: Record<string, TaskRunMeta> = {};
  // The task the Inspector is watching: its child-run events additionally
  // feed SessionState.taskView (accumulated only while open).
  let watch: TaskWatch | null = null;
  let buf = { text: '', reasoning: '' };

  // The watch is keyed by task id, events by run id: the registry maps one to the
  // other, and the child-session fallback covers a run never registered (its
  // run.started predates this page).
  const isWatchedRun = (runId: string) => {
    if (!watch) return false;
    return runs[runId]?.taskId === watch.taskId || deps().sessionOfRun(runId) === watch.childSessionId;
  };

  // A run whose events belong in a task list or the Inspector, never in a chat
  // timeline: every task run, a workflow step's included.
  const isBackgroundRun = (runId: string) => !!runs[runId] || isWatchedRun(runId);

  // updateTaskView applies fn to the inspected task's view iff runId is one of
  // its runs (isWatchedRun, since the view is keyed by task id).
  const updateTaskView = (runId: string, fn: (v: TaskViewState) => TaskViewState) => {
    const w = watch;
    if (!w || !isWatchedRun(runId)) return;
    w.liveRunId = runId;
    deps().updateSS(w.sid, s => (s.taskView && s.taskView.taskId === w.taskId ? { ...s, taskView: fn(s.taskView) } : s));
  };

  const updateTask = (runId: string, patch: Partial<TaskState>) => {
    const meta = runs[runId];
    if (!meta) return false;
    let applied = false;
    deps().updateSS(meta.parentSid, s => {
      const cur = s.tasks[meta.taskId];
      if (!cur || cur.attempt !== meta.attempt || !isLive(cur.status)) return s;
      // Steps share an attempt. A late result cannot settle the next step's approval.
      const current = cur.pendingDecision?.run_id ?? cur.runId;
      if (current && current !== runId) return s;
      // Only task.updated can settle the entire workflow.
      if ((meta.kind || cur.kind) === TASK_KIND_WORKFLOW && patch.status && TERMINAL_TASK_STATUSES.has(patch.status)) {
        const { status: _status, summary: _summary, ...runFacts } = patch;
        patch = runFacts;
      }
      applied = true;
      const task = { ...cur, updatedAt: Date.now(), ...patch };
      const messages = patch.status ? syncTaskMessages(s.messages, task) : s.messages;
      return { ...s, tasks: { ...s.tasks, [meta.taskId]: task }, messages };
    });
    return applied;
  };

  const endRun = (runId: string) => {
    if (watch && isWatchedRun(runId)) {
      watch.liveRunId = undefined;
      deps().refreshTranscript(watch);
    }
    delete runs[runId];
  };

  return {
    runStarted(p) {
      if (!p.parent_session_id) return false;
      const { task_id: taskId, attempt } = p;
      if (deps().isDeleted(p.parent_session_id) || !taskId || !isTaskAttempt(attempt)) return true;
      runs[p.run_id] = { parentSid: p.parent_session_id, label: p.label || '', taskId, attempt, kind: p.kind };
      deps().updateSS(p.parent_session_id, s => mergeTaskRows(s, [{
        task_id: taskId, attempt, status: 'working', run_id: p.run_id, child_session_id: p.session_id,
        label: p.label, kind: p.kind, max_attempts: p.max_attempts, tool_call_id: p.tool_call_id,
      }]));
      // A resume segment of the watched task re-announces itself; make sure
      // the view has a live turn to stream into.
      updateTaskView(p.run_id, view => ({ ...view, messages: ensureLiveTurn(view.messages, p.run_id) || view.messages }));
      return true;
    },

    taskUpdated(p) {
      if (p.parent_session_id) deps().updateSS(p.parent_session_id, s => mergeTaskRows(s, [p]));
    },

    step(p) {
      if (!isBackgroundRun(p.run_id)) return false;
      if (isWatchedRun(p.run_id)) {
        buf.text += p.delta;
        deps().scheduleFrame('taskview:step', () => {
          const text = buf.text;
          updateTaskView(p.run_id, v => ({ ...v, streaming: text }));
        });
      }
      return true;
    },

    reasoning(p) {
      if (!isBackgroundRun(p.run_id)) return false;
      if (isWatchedRun(p.run_id)) {
        buf.reasoning += p.delta;
        deps().scheduleFrame('taskview:reasoning', () => {
          const reasoning = buf.reasoning;
          updateTaskView(p.run_id, v => ({ ...v, reasoning }));
        });
      }
      return true;
    },

    message(p) {
      if (!isBackgroundRun(p.run_id)) return false;
      if (p.text && isWatchedRun(p.run_id)) {
        buf.text = '';
        updateTaskView(p.run_id, v => {
          const msgs = appendMessageItem(ensureLiveTurn(v.messages, p.run_id) || v.messages, p.text, !p.item_id);
          return msgs ? { ...v, messages: msgs, streaming: '' } : { ...v, streaming: '' };
        });
      }
      return true;
    },

    reasoningItem(p) {
      if (!isBackgroundRun(p.run_id)) return false;
      if (p.text && isWatchedRun(p.run_id)) {
        buf.reasoning = '';
        updateTaskView(p.run_id, v => {
          const msgs = appendReasoningItem(ensureLiveTurn(v.messages, p.run_id) || v.messages, p.text, !p.item_id);
          return msgs ? { ...v, messages: msgs, reasoning: '' } : { ...v, reasoning: '' };
        });
      }
      return true;
    },

    output(p) {
      if (!isBackgroundRun(p.run_id)) return false;
      updateTask(p.run_id, { status: 'completed', summary: (p.final_output || '').slice(0, 300), pendingCallId: undefined, pendingDecision: undefined });
      if (isWatchedRun(p.run_id)) {
        const remaining = buf;
        buf = { text: '', reasoning: '' };
        updateTaskView(p.run_id, v => {
          const msgs = finalizeTurn(v.messages, p.final_output || remaining.text, remaining.reasoning);
          return { ...v, messages: msgs || v.messages, streaming: '', reasoning: '' };
        });
      }
      endRun(p.run_id);
      return true;
    },

    error(p) {
      if (!isBackgroundRun(p.run_id)) return false;
      updateTask(p.run_id, { status: 'failed', summary: p.message?.slice(0, 300), pendingCallId: undefined, pendingDecision: undefined });
      if (isWatchedRun(p.run_id)) {
        const remaining = buf;
        buf = { text: '', reasoning: '' };
        updateTaskView(p.run_id, v => ({
          ...v,
          messages: appendErrorPart(ensureLiveTurn(v.messages, p.run_id) || v.messages, { type: 'error', content: p.message || 'run failed' }, remaining.reasoning, remaining.text),
          streaming: '', reasoning: '',
        }));
      }
      endRun(p.run_id);
      return true;
    },

    cancelled(p) {
      if (!isBackgroundRun(p.run_id)) return false;
      updateTask(p.run_id, { status: 'cancelled', pendingCallId: undefined, pendingDecision: undefined });
      if (isWatchedRun(p.run_id)) {
        const remaining = buf;
        buf = { text: '', reasoning: '' };
        updateTaskView(p.run_id, v => {
          const msgs = appendCancelledPart(v.messages, remaining.reasoning, remaining.text);
          return { ...v, messages: msgs || v.messages, streaming: '', reasoning: '' };
        });
      }
      endRun(p.run_id);
      return true;
    },

    toolCall(p) {
      if (!isBackgroundRun(p.run_id)) return false;
      updateTask(p.run_id, p.needs_approval
        ? { lastTool: p.tool_name, pendingCallId: p.tool_call_id, pendingToolName: p.tool_name, pendingDecision: childDecision(p.run_id, p.approval_id) }
        : { lastTool: p.tool_name });
      if (isWatchedRun(p.run_id)) {
        const flushed = buf.text;
        buf.text = '';
        updateTaskView(p.run_id, v => {
          const tc = {
            approvalRunId: p.run_id, ...(p.approval_id && { approval_id: p.approval_id }),
            tool_call_id: p.tool_call_id, tool_name: p.tool_name, arguments: p.arguments, command_review: p.command_review, once_only: p.once_only, requester_confirmation: p.requester_confirmation, management_preview: p.management_preview, memory_preview: p.memory_preview,
            needs_approval: p.needs_approval || undefined, status: null, output: null,
          };
          const msgs = appendToolCall(ensureLiveTurn(v.messages, p.run_id) || v.messages, tc, flushed);
          return msgs ? { ...v, messages: msgs, streaming: '' } : v;
        });
      }
      return true;
    },

    toolProgress(p) {
      if (!isBackgroundRun(p.run_id)) return false;
      if (isWatchedRun(p.run_id)) {
        updateTaskView(p.run_id, v => {
          const msgs = appendToolProgress(v.messages, p.call_id, p.delta, p.renderer);
          return msgs ? { ...v, messages: msgs } : v;
        });
      }
      return true;
    },

    toolResult(p) {
      if (!isBackgroundRun(p.run_id)) return false;
      updateTask(p.run_id, { pendingCallId: undefined, pendingDecision: undefined, pendingToolName: undefined });
      updateTaskView(p.run_id, v => {
        const msgs = applyToolResult(v.messages, p.tool_call_id, p.output, p);
        return msgs ? { ...v, messages: msgs } : v;
      });
      return true;
    },

    interrupted(p) {
      if (!isBackgroundRun(p.run_id)) return false;
      const applied = updateTask(p.run_id, { status: 'input_required' });
      // High-signal, once per pause: background approvals are easy to miss. A
      // workflow step has no entry here; its name is on the execution row.
      const meta = runs[p.run_id];
      if (!meta || applied) toast.info(meta ? 'Task "' + (meta.label || p.run_id.slice(0, 8)) + '" needs approval' : 'A workflow step needs approval');
      return true;
    },

    handoff(p, handoff) {
      if (!isBackgroundRun(p.run_id)) return false;
      if (p.to) {
        updateTaskView(p.run_id, v => {
          const msgs = appendHandoffPart(ensureLiveTurn(v.messages, p.run_id) || v.messages, handoff);
          return msgs ? { ...v, messages: msgs } : v;
        });
      }
      return true;
    },

    traceSpan(runId, ev) {
      if (!isBackgroundRun(runId)) return false;
      // Into the span's own run group: a retry's spans open a new one.
      updateTaskView(runId, v => ({ ...v, traceRuns: { ...v.traceRuns, [runId]: upsertSpan(v.traceRuns[runId] || [], ev) } }));
      return true;
    },

    watch(sid, taskId, childSessionId) {
      watch = { sid, taskId, childSessionId };
      buf = { text: '', reasoning: '' };
      return watch;
    },

    unwatch(sid) {
      watch = null;
      buf = { text: '', reasoning: '' };
      deps().updateSS(sid, s => (s.taskView ? { ...s, taskView: null } : s));
    },

    watching(runId) {
      return runId === undefined || isWatchedRun(runId) ? watch : null;
    },

    forgetSession(sid) {
      for (const [runId, meta] of Object.entries(runs)) {
        if (meta.parentSid === sid) delete runs[runId];
      }
      if (watch?.sid === sid) watch = null;
    },
  };
}

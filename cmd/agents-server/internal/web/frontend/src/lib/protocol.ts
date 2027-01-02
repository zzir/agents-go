// Frontend mirror of the WebSocket protocol constants in internal/protocol/messages.go.
// Every ws.on/ws.send and RunError.code branch references these, never a string
// literal, so a typo fails to compile — invariant 15. Keep in sync with the Go side.

import type { AttachmentMeta } from './attachments';

export const EV = {
  // client → server
  auth: 'auth',
  runCreate: 'run.create',
  runCancel: 'run.cancel',
  runSubscribe: 'run.subscribe',
  toolApprove: 'tool.approve',
  toolReject: 'tool.reject',

  // server → client
  authOk: 'auth.ok',
  imChanged: 'im.changed',
  runStarted: 'run.started',
  runAgentStart: 'run.agent_start',
  runStep: 'run.step',
  runReasoning: 'run.reasoning',
  runMessage: 'run.message',
  runReasoningItem: 'run.reasoning_item',
  runToolCall: 'run.tool_call',
  runToolResult: 'run.tool_result',
  // Live output of a tool still running; run.tool_result replaces it.
  runToolProgress: 'run.tool_progress',
  runHandoff: 'run.handoff',
  runOutput: 'run.output',
  runError: 'run.error',
  runInterrupted: 'run.interrupted',
  runCancelled: 'run.cancelled',
  runCompaction: 'run.compaction',
  // The run read an input queued on it, numbered within the run so a replay is
  // recognized.
  runInjected: 'run.injected',
  // Trouble a run survived (retries, a fallback model, a failed compaction);
  // never run.error.
  runDiagnostic: 'run.diagnostic',
  runGap: 'run.gap',
  sessionTitleUpdated: 'session.title_updated',
  // The session's workspace binding, published once by the run that won the bind.
  sessionWorkspaceBound: 'session.workspace_bound',
  // A session's server-derived status (GET /sessions carries the same);
  // broadcast, never replayed.
  sessionStatus: 'session.status',
  // A session's background task changed state; rides the task run's stream and
  // carries the row as the tasks list returns it, so the client merges rather
  // than refetches.
  taskUpdated: 'task.updated',
  traceSpan: 'trace.span',

  // terminal (on /ws/terminal; binary frames carry the byte stream)
  terminalOpen: 'terminal.open',
  terminalResize: 'terminal.resize',
  terminalReady: 'terminal.ready',
  terminalError: 'terminal.error',
  terminalExit: 'terminal.exit',
} as const;

// RunError.code values the client branches on: transport codes mirror protocol.Code*,
// SDK codes agents.ErrorCode; an unrecognized code renders as a generic error.
export const ERR = {
  // Transport — mirrors protocol.Code* in messages.go
  sessionBusy: 'session_busy',
  sessionNotFound: 'session_not_found',
  runNotFound: 'run_not_found',
  approvalFailed: 'approval_failed',
  configError: 'config_error',
  persistError: 'persist_error',
  streamError: 'stream_error',
  resumeError: 'resume_error',
  providerError: 'provider_error',
  contextOverflow: 'context_overflow',

  // SDK — mirrors agents.Code* in agents/errors.go
  guardrailTripwire: 'guardrail_tripwire',
  maxTurns: 'max_turns_exceeded',
  modelBehavior: 'model_behavior',
  modelRefusal: 'model_refusal',
  userError: 'user_error',
  toolTimeout: 'tool_timeout',
  toolPanic: 'tool_panic',
  toolLoop: 'tool_loop',
  sandboxExec: 'sandbox_exec',
  mcp: 'mcp',
  unknown: 'unknown',
} as const;

// Mirror of the SDK's tasks.NotificationPrefix: the user-input message the
// server injects when a background task finishes (invariant 21).
export const TASK_NOTIFICATION_PREFIX = '[task-notification] ';

export interface TaskNotificationItem {
  label: string;
  taskId: string;
  status: string;
  /** The truncated result, or '' when the task reported none. */
  summary: string;
  /** True when the full result is longer than the summary shown here. */
  truncated: boolean;
}

// Mirrors the SDK's tasks.ParseNotification — a wording change there is a change
// here. The label is Go-quoted (%q); the id is opaque, never assumed hex.
const TASK_LINE = /^Task "((?:[^"\\]|\\.)*)" \(([^)]+)\) (\w+)\.(?: Result: (.*))?$/;
const TRUNCATION = / \[truncated — call task_status\([^)]+\) for the full result\]$/;

// parseTaskNotification is THE way the UI recognizes a server-injected task
// notification.
export function parseTaskNotification(content: string | undefined | null): null | { text: string; label: string | null; taskId: string | null; items: TaskNotificationItem[] } {
  if (!content || !content.startsWith(TASK_NOTIFICATION_PREFIX)) return null;
  const text = content.slice(TASK_NOTIFICATION_PREFIX.length);
  // One line per finished task: a wake-up carries every task owing a notification.
  const items: TaskNotificationItem[] = [];
  for (const line of text.split('\n')) {
    const m = line.trim().match(TASK_LINE);
    if (!m) continue;
    let summary = m[4] ?? '';
    const truncated = TRUNCATION.test(summary);
    if (truncated) summary = summary.replace(TRUNCATION, '').trim();
    items.push({
      label: m[1].replace(/\\(.)/g, '$1'),
      taskId: m[2],
      status: m[3],
      summary,
      truncated,
    });
  }
  const first = items[0];
  return { text, label: first ? first.label : null, taskId: first ? first.taskId : null, items };
}

// Client input IDs must survive wrapping by the server and distinguish the
// same message sent by different tabs. randomUUID requires a secure context.
export function newInputId(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('');
}

export interface ChatRunRequest {
  session_id: string;
  input_id: string;
  input: string;
  agent_config_id?: string;
  workspace_id?: string;
  attachment_ids?: string[];
  intent?: 'local';
  abandon_run_id?: string;
}

export interface RunStartedEvent {
  run_id: string;
  session_id?: string;
  input?: string;
  attachments?: AttachmentMeta[];
  origin?: string;
  input_id?: string;
  source?: string;
  proactive?: boolean;
  destination?: string;
  channel_id?: string;
  initiator?: string;
  parent_session_id?: string;
  parent_run_id?: string;
  task_id?: string;
  kind?: string;
  tool_call_id?: string;
  label?: string;
  attempt?: number;
  max_attempts?: number;
}

// The queues POST /runs/:id/inject takes (mirror of protocol.InjectQueue*).
export type InjectQueue = 'steer' | 'next_turn' | 'follow_up';

// A session's derived status (mirror of protocol.Session*), highest priority first.
export type SessionStatus = 'requires_action' | 'awaiting_requester' | 'running' | 'failed' | 'idle';

/** The session.status payload. Only the broadcast includes a branch change. */
export interface SessionStatusEvent {
  session_id: string;
  status: SessionStatus;
  branch_leaf?: string;
  live_run_id?: string;
  pending_count: number;
  oldest_pending_at?: string;
}

// MCP-Tasks-aligned task statuses (mirror of the Go protocol.Task* consts).
export type TaskStatus = 'working' | 'input_required' | 'completed' | 'failed' | 'cancelled';

// TaskKindWorkflow is the task kind of a workflow execution (store.TaskKindWorkflow).
export const TASK_KIND_WORKFLOW = 'workflow';
// TaskKindCommand is the task kind of a shell command exec_command runs in the
// background (store.TaskKindCommand): no agent, one attempt.
export const TASK_KIND_COMMAND = 'command';
// The "tool" a workflow step waiting for a go-ahead pauses on
// (store.StepApprovalToolName): approving starts the step, rejecting cancels
// the execution.
export const STEP_APPROVAL_TOOL = 'start_step';

// The decisions Approve all leaves to a person one by one (mirror of the
// bridge's perCallApprovals).
export const MEMORY_MUTATIONS = new Set(['memory_write', 'memory_append', 'memory_edit', 'memory_move', 'memory_delete']);
export interface ManagementPreview {
  id: string; resource: string; action: string; target?: string; scope: string;
  credential?: string;
  before?: Record<string, unknown>; after?: Record<string, unknown>; effects?: string[];
}
export const PER_CALL_APPROVALS = new Set(['save_workflow', 'configure_workflow', 'configure_agent', 'configure_skill', 'configure_provider', 'configure_mcp', 'configure_im_definition', 'configure_im_connection', 'configure_guardrail', 'configure_memory', 'configure_sandbox', ...MEMORY_MUTATIONS]);

// The server's snapshot bound to a pending memory decision.
export type IMMemoryScope = 'agent' | 'chat';

export interface MemoryPreview {
  alternative?: { path?: string; version?: string };
  version?: string;
  path: string;
  destination?: string;
  paths?: string[];
  before?: string;
  after?: string;
  error?: string;
}

// Both tool.approve and tool.reject carry the version shown on the card.
export interface ApprovalIdentity { run_id: string; approval_id: string; management_credential?: string; memory_scope?: IMMemoryScope }

export interface PendingCall {
  approval_id?: string;
  tool_call_id: string;
  tool_name: string;
  arguments: string;
  management_preview?: ManagementPreview;
  memory_preview?: MemoryPreview;
  command_review?: string;
  once_only?: boolean;
  requester_confirmation?: boolean;
}

// WorkflowState is a workflow task's `state`: the definition snapshot and where
// the sequence stands (mirror of store.WorkflowState).
export interface WorkflowState {
  workflow_id?: string;
  steps: { id: string; name?: string; agent_config_id?: string; gate?: { pass?: string; fail?: string } | null; pause_before?: boolean }[];
  input?: string;
  step_id: string;
  // Every launched (step, run); outcome (completed | failed | pass | fail) and
  // ended_at are set once the sequence moved on from that run.
  step_runs?: { step_id: string; run_id: string; outcome?: string; started_at?: string; ended_at?: string; retry?: boolean }[];
  pending_input?: string;
  // The definition's budget, snapshotted; absent when it bounds nothing.
  budget?: { max_steps?: number; max_tokens?: number; max_minutes?: number };
  // The bound that ended the execution for good ('budget' | 'ceiling'); no
  // retry is offered.
  stopped?: string;
}

// TaskRow is a background task as GET /sessions/{id}/tasks returns it and as
// task.updated carries it (mirror of store.Task / protocol.TaskUpdated).
export interface TaskRow {
  task_id: string;
  run_id?: string; // REST identifies the current step or retry.
  parent_session_id?: string;
  parent_run_id?: string;
  tool_call_id?: string;
  child_session_id?: string;
  kind?: string;
  label?: string;
  // The agent the task runs as — who a decision it waits on is requested by.
  agent_config_id?: string;
  status?: string;
  attempt?: number;
  max_attempts?: number;
  summary?: string;
  state?: WorkflowState;
  dismissed?: boolean;
  // task.updated only: the decision an input_required task waits on, for a pause
  // with no run event to learn it from (a step waiting to start).
  pending_call_id?: string;
  pending_run_id?: string;
  pending_approval_id?: string;
  pending_tool_name?: string;
  created_at?: string;
  updated_at?: string;
}

// RunDiagnostic mirrors protocol.RunDiagnostic. `type` is an open vocabulary: an
// unrecognized one is shown generically, never dropped.
export interface RunDiagnostic {
  type: string;
  code?: string;
  message?: string;
  details?: Record<string, unknown>;
}

// DIAGNOSTIC_LABELS names the known kinds; anything absent falls back to the raw type.
export const DIAGNOSTIC_LABELS: Record<string, string> = {
  model_retry: 'retried',
  model_fallback: 'fallback model',
  stream_error: 'stream interrupted',
  tool_panic: 'tool crashed',
  tool_timeout: 'tool timed out',
  compaction_failed: 'compaction failed',
  response_truncated: 'response truncated',
  context_overflow: 'context overflowed',
  tool_loop: 'tool loop stopped',
};

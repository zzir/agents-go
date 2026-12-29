// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest';
import { createTaskRouter, mergeTaskReply, mergeTaskRows, withPendingTaskApprovals, type TaskRouterDeps } from '@/lib/taskEvents';
import { toast } from '@/lib/toast';
import { defaultSS, type SessionState } from '@/lib/useSessionState';
import { findToolCall, type TimelineEntry } from '@/lib/timeline';

const P = 'parent'; const T = 'task-1'; const TC = 'tc1';

// A parent conversation whose turn holds the spawn card for T, in `cardState`.
function parentWith(cardState: { status?: string; attempt: number; summary?: string } | null): SessionState {
  const messages: TimelineEntry[] = [
    { role: 'user', content: 'go', messageId: 'u1' },
    { role: 'turn', messageId: 't1', runId: 'run-p', parts: [{ type: 'tools', toolCalls: [{
      tool_call_id: TC, tool_name: 'spawn_task', arguments: '{}', output: 'spawned', status: 'completed',
      ...(cardState ? { task: { id: T, label: 'L', ...cardState } } : {}),
    }] }] },
  ];
  return { ...defaultSS(), loaded: true, messages };
}

function harness(initial: Record<string, SessionState>) {
  const store = { ...initial };
  const deps: TaskRouterDeps = {
    updateSS: (sid, fn) => { const cur = store[sid] || defaultSS(); const next = fn(cur); if (next !== cur) store[sid] = next; },
    refreshTranscript: vi.fn(),
    scheduleFrame: (_k, flush) => flush(),
    sessionOfRun: () => undefined,
    isDeleted: () => false,
  };
  return { store, router: createTaskRouter(() => deps) };
}

const card = (s: SessionState) => findToolCall(s.messages, TC)?.task;

describe('task router', () => {
  it('a retry re-arms the spawn card, its outcome folds in, and a replayed start of an older attempt cannot', () => {
    const { store, router } = harness({ [P]: parentWith({ status: 'failed', attempt: 1, summary: 'boom' }) });
    expect(router.runStarted({ run_id: 'r2', session_id: 'child', parent_session_id: P, task_id: T, tool_call_id: TC, label: 'L', attempt: 2, max_attempts: 3 })).toBe(true);
    expect(store[P].tasks[T]).toMatchObject({ status: 'working', attempt: 2, maxAttempts: 3, dismissed: false });
    expect(card(store[P])).toEqual({ id: T, label: 'L', attempt: 2 }); // re-armed: no outcome

    expect(router.output({ run_id: 'r2', final_output: 'all done' })).toBe(true);
    expect(store[P].tasks[T]).toMatchObject({ status: 'completed', summary: 'all done' });
    expect(card(store[P])).toMatchObject({ status: 'completed', attempt: 2, summary: 'all done' });

    // Replaying an old run cannot rewind the task or its card.
    router.runStarted({ run_id: 'r1', session_id: 'child', parent_session_id: P, task_id: T, tool_call_id: TC, label: 'L', attempt: 1 });
    router.output({ run_id: 'r1', final_output: 'old result' });
    expect(store[P].tasks[T]).toMatchObject({ status: 'completed', attempt: 2, summary: 'all done' });
    expect(card(store[P])).toMatchObject({ status: 'completed', attempt: 2, summary: 'all done' });
  });

  it('keeps a late outcome tied to its run when a retry has already started', () => {
    const { store, router } = harness({ [P]: parentWith(null) });
    const task = { session_id: 'child', parent_session_id: P, task_id: T, tool_call_id: TC, label: 'L' };
    router.runStarted({ ...task, run_id: 'r1', attempt: 1 });
    router.taskUpdated({ ...task, attempt: 1, status: 'failed', summary: 'boom' });
    router.taskUpdated({ ...task, attempt: 2, status: 'working' });
    router.output({ run_id: 'r1', final_output: 'stale' });
    expect(store[P].tasks[T]).toMatchObject({ status: 'working', attempt: 2, summary: undefined });
    expect(card(store[P])).toEqual({ id: T, label: 'L', attempt: 2 });
  });

  it('ignores a late child interruption after a stop confirmed the same attempt', () => {
    const { store, router } = harness({ [P]: parentWith(null) });
    router.runStarted({ run_id: 'child', session_id: 'sid', parent_session_id: P, task_id: T, tool_call_id: TC, attempt: 1 });
    store[P] = mergeTaskReply(store[P], T, { attempt: 1, status: 'cancelled' });
    const info = vi.spyOn(toast, 'info');
    try {
      router.interrupted({ run_id: 'child' });
      expect(info).not.toHaveBeenCalled();
    } finally {
      info.mockRestore();
    }
    expect(store[P].tasks[T].status).toBe('cancelled');
    expect(card(store[P])?.status).toBe('cancelled');
  });

  it('does not infer a task identity or attempt from an incomplete run start', () => {
    const { store, router } = harness({ [P]: parentWith(null) });
    const run = { run_id: 'r1', session_id: 'child', parent_session_id: P, tool_call_id: TC };
    router.runStarted({ ...run, attempt: 1 });
    router.runStarted({ ...run, task_id: T });
    router.taskUpdated({ task_id: T, parent_session_id: P, status: 'failed', summary: 'boom', tool_call_id: TC });
    expect(store[P].tasks).toEqual({});
    expect(card(store[P])).toBeUndefined();
  });

  it('keeps a task decision tied to the child run and pause across reload, live events and new steps', () => {
    const state = withPendingTaskApprovals(parentWith(null), [{
      task_id: T, run_id: 'child-run', tool_calls: [{ tool_name: 'start_step', tool_call_id: TC, approval_id: 'step-1' }],
    }]);
    expect(state.tasks[T].pendingDecision).toEqual({ run_id: 'child-run', approval_id: 'step-1' });
    const { store, router } = harness({ [P]: state });
    router.taskUpdated({ parent_session_id: P, task_id: T, attempt: 1, status: 'input_required', pending_call_id: TC,
      pending_run_id: 'child-run', pending_approval_id: 'step-2', pending_tool_name: 'start_step' });
    expect(store[P].tasks[T].pendingDecision).toEqual({ run_id: 'child-run', approval_id: 'step-2' });
    router.taskUpdated({ parent_session_id: P, task_id: T, attempt: 1, status: 'input_required', pending_call_id: TC });
    expect(store[P].tasks[T].pendingDecision).toBeUndefined();

    router.watch(P, T, 'child');
    store[P].taskView = { taskId: T, childSessionId: 'child', messages: [], traceRuns: {}, loaded: true, streaming: '', reasoning: '' };
    router.runStarted({ run_id: 'tool-run', session_id: 'child', parent_session_id: P, task_id: T, attempt: 1 });
    const call = { tool_call_id: TC, tool_name: 'memory_write', arguments: '{}', run_id: 'tool-run' };
    router.toolCall(call);
    router.toolCall({ ...call, needs_approval: true, approval_id: 'pause-3', memory_preview: { path: 'chat/prefs', version: 'new' } });
    expect(store[P].tasks[T].pendingDecision).toEqual({ run_id: 'tool-run', approval_id: 'pause-3' });
    expect(findToolCall(store[P].taskView!.messages, TC)).toMatchObject({
      approvalRunId: 'tool-run', approval_id: 'pause-3', memory_preview: { path: 'chat/prefs', version: 'new' },
    });
    expect(findToolCall(store[P].messages, TC)?.tool_name).toBe('spawn_task');
    router.toolResult({ run_id: 'tool-run', tool_call_id: TC, output: 'ok' });
    expect(store[P].tasks[T].pendingDecision).toBeUndefined();
  });

  it('keeps the next workflow approval when an earlier step finishes in the same attempt', () => {
    const { store, router } = harness({ [P]: parentWith(null) });
    const task = { task_id: T, parent_session_id: P, kind: 'workflow', attempt: 1 };
    router.runStarted({ ...task, run_id: 'first', session_id: 'child' });
    router.taskUpdated({ ...task, status: 'input_required', pending_run_id: 'next',
      pending_call_id: TC, pending_approval_id: 'pause', pending_tool_name: 'start_step' });
    const paused = store[P].tasks[T];
    expect(paused.pendingDecision).toEqual({ run_id: 'next', approval_id: 'pause' });
    router.toolResult({ run_id: 'first', tool_call_id: 'old', output: 'ok' });
    router.output({ run_id: 'first', final_output: 'done' });
    expect(store[P].tasks[T]).toBe(paused);
  });

  it.each([{ attempt: 2 }, { attempt: 1, pending_run_id: 'next' }])('drops the previous decision on a retry or step change %o', change => {
    const { store, router } = harness({ [P]: parentWith(null) });
    const paused = { task_id: T, parent_session_id: P, status: 'input_required', attempt: 1, pending_run_id: 'step' };
    router.taskUpdated({ ...paused, pending_call_id: TC, pending_approval_id: 'old', pending_tool_name: 'run' });
    expect(store[P].tasks[T].pendingDecision?.approval_id).toBe('old');
    router.taskUpdated({ ...paused, ...change });
    expect(store[P].tasks[T]).toMatchObject({ pendingDecision: undefined, pendingCallId: undefined, pendingToolName: undefined });
  });

  it('keeps a dismissal across older snapshots and broadcasts until retry', () => {
    const { store, router } = harness({ [P]: parentWith(null) });
    const row = { task_id: T, parent_session_id: P, status: 'failed', attempt: 1, dismissed: false };
    router.taskUpdated(row);
    store[P] = mergeTaskReply(store[P], T, { attempt: 1, dismissed: true });
    store[P] = mergeTaskRows(store[P], [row]);
    expect(store[P].tasks[T].dismissed).toBe(true);
    router.taskUpdated(row);
    expect(store[P].tasks[T].dismissed).toBe(true);
    router.taskUpdated({ ...row, attempt: 2, status: 'working' });
    expect(store[P].tasks[T].dismissed).toBe(false);
  });

  it('a run of an unknown parent is not a background run', () => {
    const { router } = harness({});
    expect(router.runStarted({ run_id: 'r', session_id: 's' })).toBe(false);
    expect(router.step({ run_id: 'r', delta: 'x' })).toBe(false);
  });

  it('task.updated never moves a task backwards', () => {
    const { store, router } = harness({ [P]: parentWith({ status: 'completed', attempt: 2 }) });
    store[P] = { ...store[P], tasks: { [T]: { taskId: T, label: 'L', status: 'completed', attempt: 2, toolCallId: TC } } };
    router.taskUpdated({ task_id: T, parent_session_id: P, status: 'working', attempt: 1 });
    router.taskUpdated({ task_id: T, parent_session_id: P, status: 'working', attempt: 2 });
    expect(store[P].tasks[T]).toMatchObject({ status: 'completed', attempt: 2 });
    router.taskUpdated({ task_id: T, parent_session_id: P, status: 'working', attempt: 3, label: 'L2' });
    expect(store[P].tasks[T]).toMatchObject({ status: 'working', attempt: 3, label: 'L2', dismissed: false });
    expect(card(store[P])).toMatchObject({ attempt: 3 });
    expect(card(store[P])?.status).toBeUndefined();
  });
});

describe('task snapshots', () => {
  it('applies confirmed actions to the task and its card without waiting for a broadcast', () => {
    const failed = mergeTaskRows(parentWith(null), [
      { task_id: T, tool_call_id: TC, attempt: 1, status: 'failed', summary: 'first' },
    ]);
    const hidden = mergeTaskReply(failed, T, { attempt: 1, dismissed: true });
    expect(hidden.tasks[T]).toMatchObject({ dismissed: true, summary: 'first' });
    const retry = mergeTaskReply(hidden, T, { status: 'working', attempt: 2, max_attempts: 3 });
    expect(retry.tasks[T]).toMatchObject({ status: 'working', attempt: 2, maxAttempts: 3, dismissed: false, summary: undefined });
    expect(card(retry)?.attempt).toBe(2);
    expect(card(retry)?.summary).toBeUndefined();

    const paused = withPendingTaskApprovals(retry, [{
      task_id: T, run_id: 'r2', tool_calls: [{ tool_call_id: 'c', tool_name: 'lookup', approval_id: 'pause' }],
    }]);
    expect(mergeTaskReply(paused, T, { status: 'cancelled' })).toBe(paused);
    const stopped = mergeTaskReply(paused, T, { status: 'cancelled', attempt: 2, summary: 'stopped' });
    expect(stopped.tasks[T]).toMatchObject({ status: 'cancelled', pendingCallId: undefined, pendingDecision: undefined });
    expect(card(stopped)).toMatchObject({ status: 'cancelled', attempt: 2, summary: 'stopped' });
  });

  it('keeps an approval that arrived before the task list identified its attempt', () => {
    const paused = withPendingTaskApprovals(parentWith(null), [{
      task_id: T, run_id: 'r2', tool_calls: [{ tool_call_id: 'c', tool_name: 'lookup', approval_id: 'pause' }],
    }]);
    expect(mergeTaskReply(paused, T, { status: 'working', attempt: 2 })).toBe(paused);
  });

  it('ignores rows without an attempt on load and reconnect', () => {
    const stale = [{ task_id: T, status: 'failed', summary: 'boom', tool_call_id: TC }];
    for (const changed of [undefined, new Set([T])]) {
      const state = mergeTaskRows(parentWith(null), stale, changed);
      expect(state.tasks).toEqual({});
      expect(card(state)).toBeUndefined();
    }
  });

  it('keeps summaries within one attempt across reconnects and late initial loads', () => {
    const failed = { task_id: T, status: 'failed', attempt: 1, summary: 'boom', tool_call_id: TC };
    const first = mergeTaskRows(parentWith(null), [failed]);
    const live = mergeTaskRows(first, [{ task_id: T, status: 'working', attempt: 2 }]);
    expect(live.tasks[T].summary).toBeUndefined();
    expect(card(live)?.summary).toBeUndefined();
    expect(mergeTaskRows(live, [failed], new Set([T])).tasks[T].summary).toBeUndefined();
  });

  it('never transfers a decision to another attempt or retains it on a finished task', () => {
    const paused = withPendingTaskApprovals(mergeTaskRows(parentWith(null), [
      { task_id: T, attempt: 1, status: 'working' },
    ]), [{ task_id: T, run_id: 'run', tool_calls: [{ tool_call_id: TC, tool_name: 'run', approval_id: 'pause' }] }]);
    for (const row of [{ attempt: 1, status: 'completed' }, { attempt: 2, status: 'input_required' }]) {
      const next = mergeTaskRows(paused, [{ task_id: T, ...row }], new Set([T]));
      expect(next.tasks[T]).toMatchObject({ ...row, pendingDecision: undefined, pendingCallId: undefined });
    }
  });

  it('folds a newer durable row into the chip and the card, and drops a stale one', () => {
    let s = parentWith({ attempt: 1 });
    s = { ...s, tasks: { [T]: { taskId: T, label: 'L', status: 'working', attempt: 1, toolCallId: TC } } };
    s = mergeTaskRows(s, [{ task_id: T, status: 'completed', attempt: 1, summary: 'ok', tool_call_id: TC, updated_at: '2026-09-11T00:00:00Z' }]);
    expect(s.tasks[T]).toMatchObject({ status: 'completed', summary: 'ok' });
    expect(card(s)).toMatchObject({ status: 'completed', summary: 'ok', attempt: 1 });

    const again = mergeTaskRows(s, [{ task_id: T, status: 'working', attempt: 1 }]);
    expect(again.tasks[T].status).toBe('completed');
    expect(card(again)).toMatchObject({ status: 'completed' });
  });
});

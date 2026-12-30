// @vitest-environment jsdom
import { describe, it, expect, beforeAll, afterAll, vi } from 'vitest';
import { act, useMemo, useState, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';

// Primer ships CSS the node loader cannot import.
vi.mock('@primer/react', () => ({
  Button: ({ children, ...p }: { children?: ReactNode } & Record<string, unknown>) => <button {...(p as object)}>{children}</button>,
  IconButton: ({ 'aria-label': label, disabled, onClick }: { 'aria-label': string; disabled?: boolean; onClick: () => void }) =>
    <button aria-label={label} disabled={disabled} onClick={onClick} />,
  Tooltip: ({ children, text }: { children?: ReactNode; text: string }) => <span data-preview={text}>{children}</span>,
  Label: ({ children }: { children?: ReactNode }) => <span>{children}</span>,
}));
import { ChatSessionProvider, useDerivedChatTasks, type ChatActions, type ChatSessionState } from '@/features/chat/ChatSessionContext';
import { WorkflowStrip } from '@/features/chat/WorkflowStrip';
import type { TaskState } from '@/lib/taskEvents';

const g = globalThis as Record<string, unknown>;
let savedActEnv: unknown;
beforeAll(() => { savedActEnv = g.IS_REACT_ACT_ENVIRONMENT; g.IS_REACT_ACT_ENVIRONMENT = true; });
afterAll(() => { if (savedActEnv === undefined) delete g.IS_REACT_ACT_ENVIRONMENT; else g.IS_REACT_ACT_ENVIRONMENT = savedActEnv; });

const noop = () => {};
const resolve = async () => {};
const ACTIONS: ChatActions = { openTrace: noop, inspectTask: noop, retryTask: resolve, stopTask: resolve, dismissTask: resolve };

let setTasks: (t: Record<string, TaskState>) => void = noop;
function Harness({ im, actions = ACTIONS, show = noop }: { show?: () => void; im?: boolean; actions?: ChatActions }) {
  const [tasks, _setTasks] = useState<Record<string, TaskState>>({});
  setTasks = _setTasks;
  const session = useMemo<ChatSessionState>(
    () => ({ sessionId: 's1', running: false, compacting: false, agentAvatars: {}, im }), [im]);
  const chatTasks = useDerivedChatTasks(tasks);
  return (
    <ChatSessionProvider session={session} actions={actions} tasks={chatTasks}>
      <WorkflowStrip onShowFailures={show} />
    </ChatSessionProvider>
  );
}

describe('WorkflowStrip', () => {
  it.each(['Approve', 'Reject'])('binds %s to the paused child step', action => {
    const container = document.createElement('div');
    const root = createRoot(container);
    const approve = vi.fn(), reject = vi.fn();
    const pendingDecision = { run_id: 'child', approval_id: 'pause' };
    act(() => { root.render(<Harness actions={{ ...ACTIONS, approve, reject }} />); });
    act(() => { setTasks({ w: { taskId: 'w', label: 'build', kind: 'workflow', status: 'input_required',
      state: { step_id: 'check', steps: [{ id: 'check', name: 'Verify' }] },
      pendingCallId: 'c', pendingToolName: 'start_step', pendingDecision } }); });
    act(() => [...container.querySelectorAll('button')].find(button => button.textContent === action)!.click());
    if (action === 'Approve') expect(approve).toHaveBeenCalledWith('c', 'once', pendingDecision);
    else expect(reject).toHaveBeenCalledWith('c', undefined, pendingDecision);
    act(() => root.unmount());
  });

  it.each([
    [true, 'start_step', '', true],
    [false, 'memory_write', '', true],
    [false, 'start_step', 'Review this before continuing', true],
    [false, 'start_step', '', false],
  ] as const)('opens details before deciding (IM: %s, tool: %s, input: %s, writable: %s)', (im, tool, input, writable) => {
    const container = document.createElement('div');
    const root = createRoot(container);
    const inspectTask = vi.fn();
    const actions = writable ? { ...ACTIONS, approve: noop, reject: noop } : ACTIONS;
    act(() => { root.render(<Harness im={im} actions={{ ...actions, inspectTask }} />); });
    act(() => { setTasks({ w: { taskId: 'w', label: 'build', kind: 'workflow', status: 'input_required',
      state: { step_id: 'verify', steps: [{ id: 'verify', name: 'Verify' }], pending_input: input },
      pendingCallId: 'c', pendingToolName: tool, pendingDecision: { run_id: 'child', approval_id: 'pause' } } }); });
    expect(container.textContent).not.toContain('Approve');
    const review = container.querySelector<HTMLButtonElement>('.wf-bar-actions button')!;
    expect(review.textContent).toBe('Review');
    act(() => review.click());
    expect(inspectTask).toHaveBeenCalledWith('w');
    expect(inspectTask).toHaveBeenCalledOnce();
    act(() => root.unmount());
  });

  it('previews a single error without leaking its diagnostic into the strip', () => {
    const container = document.createElement('div');
    const root = createRoot(container);
    const inspectTask = vi.fn();
    act(() => root.render(<Harness actions={{ ...ACTIONS, inspectTask }} />));
    const failed = { taskId: 'w', label: 'build', kind: 'workflow', status: 'failed' } as const;
    act(() => setTasks({ w: failed }));
    expect(container.querySelector('.wf-bar-step')).toBeNull();
    act(() => setTasks({ w: { ...failed, summary: 'Build failed\nDetails' } }));
    expect(container.querySelector('[data-preview]')?.getAttribute('data-preview')).toBe('Build failed…');
    expect(container.textContent).not.toContain('Build failed');
    act(() => container.querySelector<HTMLButtonElement>('.wf-bar-open')!.click());
    expect(inspectTask).toHaveBeenCalledExactlyOnceWith('w');
    act(() => root.unmount());
  });

  it('groups only visible workflow failures, preserving progress and decisions', () => {
    const container = document.createElement('div');
    const root = createRoot(container);
    const show = vi.fn();
    act(() => root.render(<Harness show={show} />));
    const failed = { label: 'build', kind: 'workflow', status: 'failed' } as const;
    act(() => setTasks({
      a: { ...failed, taskId: 'a' }, b: { ...failed, taskId: 'b' },
      c: { ...failed, taskId: 'c', dismissed: true },
      d: { ...failed, taskId: 'd', kind: 'task' },
      e: { ...failed, taskId: 'e', status: 'input_required', pendingCallId: 'call', pendingToolName: 'publish' },
      f: { ...failed, taskId: 'f', status: 'working', state: { steps: [{ id: 's' }], step_id: 's' } },
    }));
    expect(container.querySelectorAll('.wf-bar')).toHaveLength(3);
    expect(container.textContent).toContain('2 workflows failed');
    expect(container.textContent).toContain('publish');
    expect(container.textContent).toContain('step 1/1');
    expect(container.querySelector('[aria-label="Dismiss workflow notification"]')).toBeNull();
    act(() => container.querySelector<HTMLButtonElement>('.wf-bar:last-child button')!.click());
    expect(show).toHaveBeenCalledOnce();
    act(() => root.unmount());
  });

  it('keeps stop and dismiss independent from opening a workflow and retrying it', async () => {
    const container = document.createElement('div');
    const root = createRoot(container);
    const inspectTask = vi.fn(), stopTask = vi.fn(), retryTask = vi.fn(), dismissTask = vi.fn();
    act(() => root.render(<Harness actions={{ ...ACTIONS, inspectTask, stopTask, retryTask, dismissTask }} />));
    act(() => setTasks({
      a: { taskId: 'a', label: 'build', kind: 'workflow', status: 'working' },
      b: { taskId: 'b', label: 'test', kind: 'workflow', status: 'failed', attempt: 1, maxAttempts: 2 },
    }));
    const click = (selector: string) => act(async () => container.querySelector<HTMLButtonElement>(selector)!.click());
    await click('.wf-bar-actions button[aria-label="Stop workflow"]');
    await click('.wf-bar-actions button[aria-label="Dismiss workflow notification"]');
    expect(stopTask).toHaveBeenCalledExactlyOnceWith('a');
    expect(dismissTask).toHaveBeenCalledExactlyOnceWith('b');
    expect(inspectTask).not.toHaveBeenCalled();
    expect(retryTask).not.toHaveBeenCalled();
    const retry = container.querySelector<HTMLButtonElement>('.wf-bar:last-child .wf-bar-actions button')!;
    expect(retry.textContent).toBe('Retry from here');
    await act(async () => retry.click());
    expect(retryTask).toHaveBeenCalledExactlyOnceWith('b');
    await click('.wf-bar-open');
    expect(inspectTask).toHaveBeenCalledExactlyOnceWith('a');
    act(() => root.unmount());
  });

  // The strip renders empty until a sequence starts, and every hook must run
  // in both states: a hook that only ran once a bar appeared changed the hook
  // order between the two renders — React #310 the moment /workflow started one.
  it('goes from empty to a live bar and back without changing its hooks', () => {
    const container = document.createElement('div');
    document.body.appendChild(container);
    const root = createRoot(container);
    act(() => { root.render(<Harness />); });
    expect(container.querySelector('.wf-bar')).toBeNull();

    act(() => { setTasks({ w: { taskId: 'w', label: 'build', kind: 'workflow', status: 'working', toolCallId: '' } }); });
    expect(container.querySelector('.wf-bar')).not.toBeNull();
    expect(container.textContent).toContain('build');
    expect(container.querySelector('.wf-bar-name')?.getAttribute('title')).toBe('build');

    act(() => { setTasks({ w: { taskId: 'w', label: 'build', kind: 'workflow', status: 'completed', toolCallId: '' } }); });
    expect(container.querySelector('.wf-bar')).toBeNull();
    act(() => { root.unmount(); });
  });
});

// @vitest-environment jsdom
import { describe, it, expect, beforeAll, afterAll, vi } from 'vitest';
import { act, type ButtonHTMLAttributes, type ReactNode, type RefObject } from 'react';
import { createRoot } from 'react-dom/client';

// Isolate the task controls from Primer, the markdown worker and the waterfall.
const { memoryKey, confirm, run } = vi.hoisted(() => ({ memoryKey: vi.fn(), confirm: vi.fn(), run: vi.fn() }));
vi.mock('@primer/react', () => ({
  ActionList: {
    Item: ({ children, onSelect }: { children: ReactNode; onSelect: () => void }) => <button role="menuitem" onClick={onSelect}>{children}</button>,
  },
  Button: ({ children, onClick, className, 'aria-expanded': expanded, 'aria-controls': controls }: ButtonHTMLAttributes<HTMLButtonElement>) =>
    <button type="button" onClick={onClick} className={className} aria-expanded={expanded} aria-controls={controls}>{children}</button>,
  Tooltip: ({ children, text }: { children: ReactNode; text: string }) => <span data-tooltip={text}>{children}</span>,
  IconButton: ({ 'aria-label': label, onClick }: { 'aria-label'?: string; onClick?: () => void }) => <button type="button" aria-label={label} onClick={onClick} />,
  Label: ({ children }: { children?: ReactNode }) => <span>{children}</span>,
  CounterLabel: ({ children }: { children?: ReactNode }) => <span>{children}</span>,
  Flash: ({ children }: { children?: ReactNode }) => <div role="alert">{children}</div>,
  useConfirm: () => confirm,
}));
vi.mock('@/components/ListTable', () => ({
  RowMenu: ({ label, children, anchorRef }: { label: string; children: ReactNode; anchorRef: RefObject<HTMLButtonElement> }) => (
    <><button ref={anchorRef} aria-label={label} /><div role="menu">{children}</div></>
  ),
}));
vi.mock('@/layout/SidePanel', () => ({ SidePanel: ({ children }: { children?: ReactNode }) => <div>{children}</div> }));
vi.mock('@/components/Loading', () => ({ Loading: () => <div>loading</div> }));
vi.mock('@/components/AgentAvatar', () => ({ AgentAvatar: () => null }));
vi.mock('@/features/chat/ToolCallCard', () => ({ ToolCallCard: () => null }));
vi.mock('@/features/chat/StreamingMarkdown', () => ({ StreamingMarkdown: ({ text }: { text: string }) => <div>{text}</div> }));
vi.mock('@/features/chat/TracePanel', () => ({ TraceDetail: () => <div>Waterfall</div> }));
vi.mock('@/features/chat/RejectButton', () => ({ RejectButton: () => null }));
vi.mock('@/lib/markdown', () => ({ useHighlightedCode: () => '', useAsyncMarkdown: (text: string) => text }));
vi.mock('@/lib/toast', () => ({ toast: { success: () => {}, error: () => {} } }));
vi.mock('@/lib/api', () => ({ api: { sessions: { memoryKey }, workflows: { run, get: async () => ({ revision: 'v1' }) } } }));
import { ChatSessionProvider, deriveChatTasks, type ChatActions, type ChatSessionState } from '@/features/chat/ChatSessionContext';
import { BackgroundDetailPanel, BackgroundListPanel, BackgroundMissingPanel } from '@/features/chat/BackgroundPanel';
import type { BackgroundItem } from '@/lib/background';
import type { TaskViewState } from '@/lib/taskEvents';

const g = globalThis as Record<string, unknown>;
let savedActEnv: unknown;
beforeAll(() => { Element.prototype.scrollIntoView = vi.fn(); savedActEnv = g.IS_REACT_ACT_ENVIRONMENT; g.IS_REACT_ACT_ENVIRONMENT = true; });
afterAll(() => { if (savedActEnv === undefined) delete g.IS_REACT_ACT_ENVIRONMENT; else g.IS_REACT_ACT_ENVIRONMENT = savedActEnv; });

const SESSION: ChatSessionState = { sessionId: 'parent', running: false, compacting: false, agentAvatars: {} };
const noop = () => {};
const resolve = async () => {};
const actions: ChatActions = { openTrace: noop, inspectTask: noop, retryTask: resolve, stopTask: resolve, dismissTask: resolve };
const item: BackgroundItem = { kind: 'task', id: 't1', label: 'fix it', status: 'working', childSessionId: 'child1', retryable: false };
const view: TaskViewState = { taskId: 't1', childSessionId: 'child1', messages: [], streaming: '', reasoning: '', traceRuns: {}, loaded: true };

async function renderPanel(panel: ReactNode, callbacks = actions, items: BackgroundItem[] = [], session = SESSION) {
  const host = document.createElement('div');
  document.body.appendChild(host);
  const root = createRoot(host);
  await act(async () => {
    root.render(
      <ChatSessionProvider session={session} actions={callbacks} tasks={{ ...deriveChatTasks({}), items }}>
        {panel}
      </ChatSessionProvider>,
    );
  });
  await act(async () => {});
  return { host, unmount: () => { act(() => root.unmount()); host.remove(); } };
}

function mount(it: BackgroundItem = item, callbacks: ChatActions = actions) {
  return renderPanel(<BackgroundDetailPanel item={it} view={view} onBack={noop} onClose={noop} />, callbacks, [it]);
}

describe('BackgroundListPanel', () => {
  it('groups active and failed work first and keeps row actions separate from opening details', async () => {
    const inspectTask = vi.fn(), retryTask = vi.fn(), stopTask = vi.fn();
    const m = await renderPanel(<BackgroundListPanel loading={false} onClose={noop} />, { ...actions, inspectTask, retryTask, stopTask }, [
      { ...item, id: 'done', kind: 'command', status: 'completed' },
      { ...item, id: 'cancelled', status: 'cancelled' },
      { ...item, id: 'failed', status: 'failed', error: 'bad input', retryable: true, attempt: 2, maxAttempts: 3 },
      item,
      { ...item, id: 'new', kind: 'workflow', status: 'input_required', createdAt: 42, requestedBy: 'reviewer' },
    ]);
    expect(Array.from(m.host.querySelectorAll('h3'), h => h.textContent)).toEqual(['Active 2', 'Failed 1', 'Completed 1', 'Cancelled 1']);
    const rows = m.host.querySelectorAll<HTMLButtonElement>('.lens-list > .lens-row button[data-lens-item]');
    expect(Array.from(rows, row => row.dataset.lensItem)).toEqual(['new', 't1', 'failed', 'done', 'cancelled']);
    expect(Array.from(rows, row => row.querySelector('.task-row-head > :first-child')?.getAttribute('aria-label')))
      .toEqual(['input required', 'working', 'failed', 'completed', 'cancelled']);
    expect(rows[0].querySelector('.task-row-label [aria-label="Workflow"]')).not.toBeNull();
    expect(rows[3].querySelector('.task-row-label [aria-label="Command"]')).not.toBeNull();
    expect(rows[0].textContent).toContain('Approval requested by reviewer');
    expect(rows[2].querySelector('.task-attempt')?.getAttribute('title')).toBe('Attempt 2 of 3');
    expect(rows[2].querySelector('button')).toBeNull();
    act(() => rows[1].closest('.lens-row')!.querySelector<HTMLButtonElement>('button[aria-label="Stop task"]')!.click());
    expect(stopTask).toHaveBeenCalledWith('t1');
    act(() => rows[2].closest('.lens-row')!.querySelector<HTMLButtonElement>('button[aria-label="Retry task"]')!.click());
    expect(retryTask).toHaveBeenCalledWith('failed');
    expect(inspectTask).not.toHaveBeenCalled();
    act(() => rows[2].click());
    expect(inspectTask).toHaveBeenCalledWith('failed');
    m.unmount();
  });

  it('previews a reported result without opening the inspector and folds completed tasks', async () => {
    const inspectTask = vi.fn();
    const m = await renderPanel(<BackgroundListPanel loading={false} onClose={noop} />, { ...actions, inspectTask }, [
      { ...item, status: 'completed', summary: 'Checks passed' },
    ]);
    expect(m.host.querySelector('.task-counts')?.textContent).toContain('1 completed');
    expect(m.host.textContent).not.toContain('Checks passed');
    act(() => m.host.querySelector<HTMLButtonElement>('.task-row-result button')!.click());
    const result = m.host.querySelector('.task-row-result .ToolCallCard-output')!;
    expect(result.querySelector('[role="img"][aria-label="Task result"]')).not.toBeNull();
    expect(result.textContent).toContain('Checks passed');
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal('navigator', { clipboard: { writeText } });
    try {
      await act(async () => result.querySelector<HTMLButtonElement>('button[aria-label="Copy task result"]')!.click());
      expect(writeText).toHaveBeenCalledExactlyOnceWith('Checks passed');
    } finally {
      vi.unstubAllGlobals();
    }
    expect(inspectTask).not.toHaveBeenCalled();
    act(() => [...m.host.querySelectorAll('button')].find(b => b.textContent === 'Inspect task')!.click());
    expect(inspectTask).toHaveBeenCalledExactlyOnceWith(item.id);
    act(() => m.host.querySelector<HTMLButtonElement>('.task-group-title button')!.click());
    expect(m.host.querySelector('.lens-list')?.hasAttribute('hidden')).toBe(true);
    m.unmount();
  });

  it('previews a failure on the row and opens its details without retrying', async () => {
    const inspectTask = vi.fn(), retryTask = vi.fn();
    const error = 'Request failed\nProvider returned <invalid>\n' + 'x'.repeat(240);
    const m = await renderPanel(<BackgroundListPanel loading={false} onClose={noop} />, { ...actions, inspectTask, retryTask }, [
      { ...item, id: 'one', kind: 'workflow', status: 'failed', error, retryable: true },
      { ...item, id: 'two', kind: 'workflow', status: 'failed', dismissed: true },
    ]);
    const rows = m.host.querySelectorAll<HTMLButtonElement>('[data-workflow-failure]');
    expect(rows).toHaveLength(1);
    expect(rows[0].parentElement?.dataset.tooltip).toBe('Request failed…');
    expect(rows[0].textContent).toContain('Request failed…');
    expect(m.host.textContent).not.toContain('Error details');
    expect(m.host.textContent).not.toContain('Provider returned');
    act(() => rows[0].click());
    expect(inspectTask).toHaveBeenCalledExactlyOnceWith('one');
    expect(retryTask).not.toHaveBeenCalled();
    m.unmount();
  });

  it('keeps the attempt and retry when a failed task has no reported reason', async () => {
    const retryTask = vi.fn();
    const m = await renderPanel(<BackgroundListPanel loading={false} onClose={noop} />, { ...actions, retryTask }, [
      { ...item, status: 'failed', retryable: true, attempt: 1, maxAttempts: 3 },
    ]);
    expect(m.host.querySelector('.task-error-toggle')).toBeNull();
    expect(m.host.textContent).toContain('Attempt 1 of 3');
    act(() => m.host.querySelector<HTMLButtonElement>('button[aria-label="Retry task"]')!.click());
    expect(retryTask).toHaveBeenCalledWith(item.id);
    m.unmount();
  });

  it('waits for the first read before showing the empty state', async () => {
    const initial = await renderPanel(<BackgroundListPanel loading onClose={noop} />);
    expect(initial.host.textContent).toBe('loading');
    initial.unmount();
    const empty = await renderPanel(<BackgroundListPanel loading={false} onClose={noop} />);
    expect(empty.host.textContent).toContain('No background work');
    empty.unmount();
  });

  it('offers a read retry on list and detail errors while keeping stale rows', async () => {
    const retryTasks = vi.fn();
    memoryKey.mockResolvedValue({ content: '' });
    const panels = [
      <BackgroundListPanel key="list" loading={false} onClose={noop} />,
      <BackgroundMissingPanel key="missing" taskId="missing" loading={false} onBack={noop} onClose={noop} />,
      <BackgroundDetailPanel key="detail" item={item} view={view} onBack={noop} onClose={noop} />,
    ];
    for (const panel of panels) {
      const m = await renderPanel(panel, { ...actions, retryTasks }, [item], { ...SESSION, tasksError: 'offline' });
      expect(m.host.querySelector('[role="alert"]')?.textContent).toContain('offline');
      if (panel.key === 'list') expect(m.host.textContent).toContain(item.label);
      expect(m.host.textContent).not.toContain('not in this session');
      act(() => m.host.querySelector<HTMLButtonElement>('[role="alert"] button')!.click());
      m.unmount();
    }
    expect(retryTasks).toHaveBeenCalledTimes(3);
  });
});

it('opens the child review instead of approving a tool from its summary', async () => {
  const inspectTask = vi.fn();
  const pending = { ...item, status: 'input_required' as const, pendingCallId: 'c', pendingToolName: 'exec_command',
    pendingDecision: { run_id: 'child', approval_id: 'pause' } };
  const callbacks = { ...actions, approve: vi.fn(), reject: noop, inspectTask };
  const list = await renderPanel(<BackgroundListPanel loading={false} onClose={noop} />, callbacks, [pending]);
  expect(list.host.textContent).not.toContain('Approve');
  act(() => [...list.host.querySelectorAll('button')].find(b => b.textContent === 'Review')!.click());
  expect(inspectTask).toHaveBeenCalledWith(item.id);
  list.unmount();

  memoryKey.mockResolvedValue({ content: '' });
  const detail = await mount(pending, callbacks);
  expect(detail.host.textContent).not.toContain('Approve');
  expect(detail.host.textContent).toContain('pending call');
  expect(callbacks.approve).not.toHaveBeenCalled();
  detail.unmount();
});

it('approves a paused workflow step with the child identity', async () => {
  const approve = vi.fn();
  const pendingDecision = { run_id: 'child', approval_id: 'pause' };
  memoryKey.mockResolvedValue({ content: '' });
  const m = await mount({ ...item, kind: 'workflow', activity: 'step 1/2 · Verify', status: 'input_required', pendingToolName: 'start_step', pendingCallId: 'call', pendingDecision },
    { ...actions, approve, reject: noop });
  expect(m.host.querySelector('.lens-extra-actions')?.textContent).toContain('Approve');
  expect(m.host.querySelector('.lens-head')?.textContent).not.toContain('Approve');
  act(() => [...m.host.querySelectorAll('button')].find(b => b.textContent === 'Approve')!.click());
  expect(approve).toHaveBeenCalledWith('call', 'once', pendingDecision);
  m.unmount();
});

describe('BackgroundDetailPanel checklist', () => {
  // The task's own session holds the list; the lens shows it above the transcript.
  it('shows the child session checklist.md', async () => {
    memoryKey.mockResolvedValue({ content: '- [x] read it\n- [~] fix it (in progress)\n' });
    const m = await mount();
    expect(memoryKey).toHaveBeenCalledWith('child1', 'checklist.md');
    const block = m.host.querySelector('.task-view-checklist');
    expect(block?.textContent).toContain('Checklist');
    expect(block?.textContent).toContain('[~] fix it (in progress)');
    m.unmount();
  });

  it('shows nothing when the task keeps none', async () => {
    memoryKey.mockRejectedValue(new Error('404'));
    const m = await mount();
    expect(m.host.querySelector('.task-view-checklist')).toBeNull();
    expect(m.host.textContent).toContain('No transcript yet.');
    m.unmount();
  });
});

describe('BackgroundDetailPanel command', () => {
  // A command has no transcript and no trace: the lens is the line it ran and
  // its verdict, with no tabs to an empty view.
  it('shows the verdict instead of the tabs', async () => {
    memoryKey.mockRejectedValue(new Error('404'));
    const m = await mount({ kind: 'command', id: 't2', label: 'make test', status: 'failed', retryable: false, summary: 'exit 2 · 4.0s · stdout 1 KB · stderr 0 B' });
    expect(m.host.querySelector('.task-view-command')?.textContent).toBe('make test');
    expect(m.host.querySelector('.task-view-result')?.textContent).toContain('exit 2');
    expect(m.host.querySelector('.lens-tabs')).toBeNull();
    m.unmount();
  });
});

describe('Task detail views', () => {
  const workflow: BackgroundItem = {
    ...item, kind: 'workflow', status: 'failed', error: 'Failed at step 2\nInvalid settings',
    state: {
      workflow_id: 'build', input: 'publish docs',
      step_id: 's2', steps: [{ id: 's1', name: 'Check' }, { id: 's2', name: 'Release' }],
      step_runs: [
        { step_id: 's1', run_id: 'r1', outcome: 'pass' },
        { step_id: 's2', run_id: 'r2', outcome: 'failed', retry: true, started_at: '2026-11-01T00:00:00Z', ended_at: '2026-11-01T00:00:03Z' },
      ],
    },
  };

  it('keeps retry visible and requires a confirmed menu action to start a new workflow', async () => {
    const retryTask = vi.fn();
    const failed = { ...workflow, retryable: true };
    const m = await mount(failed, { ...actions, retryTask });
    const controls = m.host.querySelector('.lens-extra-actions')!;
    const retry = controls.querySelector<HTMLButtonElement>(':scope > button')!;
    expect(retry.textContent).toBe('Retry');
    act(() => retry.click());
    expect(retryTask).toHaveBeenCalledWith(failed.id);
    expect(confirm).not.toHaveBeenCalled();
    const [dismiss, again] = controls.querySelectorAll<HTMLButtonElement>('[role="menu"] [role="menuitem"]');
    expect(dismiss.textContent).toBe('Dismiss workflow notification');
    expect(again.textContent).toBe('Run again');
    confirm.mockResolvedValueOnce(false).mockResolvedValueOnce(true);
    await act(async () => again.click());
    expect(confirm).toHaveBeenCalledWith(expect.objectContaining({ title: 'Run again?', confirmButtonContent: 'Run again' }));
    expect(run).not.toHaveBeenCalled();
    expect(document.activeElement).toBe(controls.querySelector('button[aria-label="More workflow actions"]'));
    await act(async () => again.click());
    expect(run).toHaveBeenCalledExactlyOnceWith('build', { session_id: 'parent', input: 'publish docs' }, { revision: 'v1' });
    expect(retryTask).toHaveBeenCalledOnce();
    m.unmount();
  });

  it('offers stop for active workflows and keeps run again out of IM sessions', async () => {
    const stopTask = vi.fn();
    const m = await mount({ ...workflow, status: 'working' }, { ...actions, stopTask });
    expect(m.host.querySelector('[role="menu"]')).toBeNull();
    act(() => m.host.querySelector<HTMLButtonElement>('.lens-head button[aria-label="Stop task"]')!.click());
    expect(stopTask).toHaveBeenCalledWith(workflow.id);
    m.unmount();
    const dismissTask = vi.fn();
    const im = await renderPanel(<BackgroundDetailPanel item={workflow} view={view} onBack={noop} onClose={noop} />,
      { ...actions, dismissTask }, [workflow], { ...SESSION, im: true });
    expect(im.host.textContent).not.toContain('Run again');
    const dismiss = im.host.querySelector<HTMLButtonElement>('[role="menuitem"]')!;
    expect(dismiss.textContent).toBe('Dismiss workflow notification');
    act(() => dismiss.click());
    expect(dismissTask).toHaveBeenCalledExactlyOnceWith(workflow.id);
    im.unmount();
  });

  it('keeps verdict, retry and measured usage with each step, and exposes the full failure', async () => {
    memoryKey.mockResolvedValue({ content: '' });
    const data = { input_tokens: 42, output_tokens: 7 };
    const snapshot = { ...view, traceRuns: { r2: [{ name: 'model', type: 'generation', data }] } };
    const m = await renderPanel(<BackgroundDetailPanel item={workflow} view={snapshot} onBack={noop} onClose={noop} />);
    const rows = m.host.querySelectorAll('tbody tr');
    expect(rows[0].querySelector('.wf-steps-verdict')?.textContent).toBe('pass');
    expect(rows[0].querySelector('td:last-child')?.textContent).toBe('');
    expect(rows[1].querySelector('.wf-steps-retry')).not.toBeNull();
    expect(rows[1].textContent).toContain('3.0s');
    expect(rows[1].textContent).toContain('↑42');
    expect(rows[1].textContent).toContain('↓7');
    expect(m.host.querySelector('.task-identity')?.textContent).toContain(workflow.label);
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal('navigator', { clipboard: { writeText } });
    try {
      await act(async () => m.host.querySelector<HTMLButtonElement>('button[aria-label="Copy error"]')!.click());
      expect(writeText).toHaveBeenCalledExactlyOnceWith(workflow.error);
    } finally {
      vi.unstubAllGlobals();
    }
    expect(m.host.querySelector('.task-reason')?.textContent).toBe(workflow.error);
    m.unmount();
  });

  it('shows a rejected step’s reason before any launch and moves the tab stop with the arrow keys', async () => {
    memoryKey.mockResolvedValue({ content: '' });
    const m = await mount({ ...item, kind: 'workflow', status: 'cancelled', summary: 'step rejected: use staging' });
    expect(m.host.textContent).toContain('step rejected: use staging');
    expect(m.host.querySelector('.trace-empty')).toBeNull();
    const tabs = m.host.querySelectorAll<HTMLButtonElement>('[role="tab"]');
    const move = (from: number, key: string, to: number) => {
      act(() => { tabs[from].dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true })); });
      expect(document.activeElement).toBe(tabs[to]);
      expect(tabs[to].getAttribute('aria-selected')).toBe('true');
      expect(tabs[from].tabIndex).toBe(-1);
      expect(m.host.querySelector('[role="tabpanel"]')?.getAttribute('aria-labelledby')).toBe(tabs[to].id);
    };
    move(0, 'ArrowLeft', 2);
    move(2, 'Home', 0);
    move(0, 'ArrowRight', 1);
    move(1, 'End', 2);
    m.unmount();
  });

  it('distinguishes a missing child session from a pending snapshot', async () => {
    const detached = { ...item, childSessionId: undefined, status: 'failed' as const, error: 'Startup failed' };
    const m = await renderPanel(<BackgroundDetailPanel item={detached} view={null} onBack={noop} onClose={noop} />);
    expect(m.host.textContent).toContain('Startup failed');
    expect(m.host.textContent).toContain('no child session');
    expect(m.host.textContent).not.toContain('loading');
    m.unmount();
  });

  it('keeps steps usable on a failed child read and retries reads separately from the task', async () => {
    memoryKey.mockResolvedValue({ content: '' });
    const retryTask = vi.fn(), retryView = vi.fn();
    const snapshot = { ...view, transcriptError: 'history unavailable', tracesError: 'tracing unavailable' };
    const m = await renderPanel(<BackgroundDetailPanel item={{ ...workflow, retryable: true }} view={snapshot}
      onRetryView={retryView} onBack={noop} onClose={noop} />, { ...actions, retryTask });
    const tabs = m.host.querySelectorAll<HTMLButtonElement>('[role="tab"]');
    expect(m.host.textContent).toContain('tracing unavailable');
    expect(m.host.querySelectorAll('tbody tr')).toHaveLength(2);
    act(() => tabs[1].click());
    expect(m.host.textContent).toContain('history unavailable');
    expect(m.host.textContent).not.toContain('No transcript');
    act(() => tabs[2].click());
    expect(m.host.textContent).toContain('tracing unavailable');
    expect(m.host.textContent).not.toContain('Waterfall');
    act(() => m.host.querySelector<HTMLButtonElement>('[role="alert"] button')!.click());
    expect(retryView).toHaveBeenCalledOnce();
    expect(retryTask).not.toHaveBeenCalled();
    m.unmount();
  });
});

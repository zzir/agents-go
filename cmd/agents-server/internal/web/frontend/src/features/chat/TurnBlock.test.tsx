// @vitest-environment jsdom
import { describe, it, expect, beforeAll, afterAll, vi } from 'vitest';
import { act, useState, type ButtonHTMLAttributes, type ReactNode, type RefObject } from 'react';
import { createRoot } from 'react-dom/client';

// Isolate the turn controls from the markdown worker and replay editor.
vi.mock('@primer/react', () => ({
  ActionList: {
    Item: ({ children, onSelect, disabled }: { children: ReactNode; onSelect: () => void; disabled?: boolean }) =>
      <button role="menuitem" disabled={disabled} onClick={onSelect}>{children}</button>,
    LeadingVisual: () => null,
    Description: ({ children }: { children: ReactNode }) => <span>{children}</span>,
  },
  Tooltip: ({ children, text }: { children: ReactNode; text: string }) => <span data-tooltip={text}>{children}</span>,
  Button: ({ children, className, onClick, disabled }: ButtonHTMLAttributes<HTMLButtonElement>) => <button type="button" disabled={disabled} className={className} onClick={onClick}>{children}</button>,
  IconButton: ({ 'aria-label': label, onClick, disabled }: ButtonHTMLAttributes<HTMLButtonElement>) => <button type="button" aria-label={label} onClick={onClick} disabled={disabled} />,
}));
// Like Primer, unmount all menu items after selection.
vi.mock('@/components/ListTable', () => ({
  RowMenu({ label, children, anchorRef }: { label: string; children: ReactNode; anchorRef: RefObject<HTMLButtonElement | null> }) {
    const [open, setOpen] = useState(false);
    return <>
      <button ref={anchorRef} aria-label={label} onClick={() => setOpen(!open)} />
      {open && <div role="menu" onClick={() => setOpen(false)}>{children}</div>}
    </>;
  },
}));
vi.mock('@/features/chat/ReplayDialog', () => ({
  ReplayDialog: ({ data, onClose, returnFocusRef }: { data: { model: string }; onClose: () => void; returnFocusRef: RefObject<HTMLButtonElement | null> }) =>
    <button role="dialog" data-owner={returnFocusRef.current?.ariaLabel} onClick={onClose}>{data.model}</button>,
}));
vi.mock('@/lib/toast', () => ({ toast: { error: vi.fn() } }));
vi.mock('@/lib/hooks', () => ({ useCopy: () => ({ copied: false, copy: () => {} }) }));
vi.mock('@/lib/markdown', () => ({ useAsyncMarkdown: () => '' }));
vi.mock('@/features/chat/StreamingMarkdown', () => ({ StreamingMarkdown: () => null }));
vi.mock('@/features/chat/TextContent', () => ({ TextContent: () => null }));
vi.mock('@/features/chat/ProcessTimeline', () => ({ ProcessTimeline: () => null, WorkingStatus: () => null }));
import { ERROR_TITLES, ErrorCard, TurnBlock, endpointTrouble, errorTitle } from '@/features/chat/TurnBlock';
import { ChatSessionProvider, deriveChatTasks, type ChatSessionState, type ChatActions } from '@/features/chat/ChatSessionContext';
import type { ToolCall } from '@/lib/timeline';

const g = globalThis as Record<string, unknown>;
let savedActEnv: unknown;
beforeAll(() => { savedActEnv = g.IS_REACT_ACT_ENVIRONMENT; g.IS_REACT_ACT_ENVIRONMENT = true; });
afterAll(() => { if (savedActEnv === undefined) delete g.IS_REACT_ACT_ENVIRONMENT; else g.IS_REACT_ACT_ENVIRONMENT = savedActEnv; });

function mount(node: ReactNode) {
  const host = document.createElement('div');
  document.body.appendChild(host);
  const root = createRoot(host);
  act(() => root.render(node));
  return { host, rerender: (next: ReactNode) => act(() => root.render(next)), unmount: () => { act(() => root.unmount()); host.remove(); } };
}

describe('endpointTrouble', () => {
  // The runner's own pre-flight wording (bridge/runner.go, provider_resolve.go).
  it('recognizes the failures a Providers edit fixes', () => {
    expect(endpointTrouble('no API key configured for this agent')).toBe(true);
    expect(endpointTrouble('agent "x": provider 5d1e-…: not found')).toBe(true);
    expect(endpointTrouble('agent "x": provider 5d1e is out of the agent\'s scope — repoint the agent')).toBe(true);
    expect(endpointTrouble('agent "x" names provider 5d1e but no provider store is wired')).toBe(true);
  });

  it('leaves every other error alone', () => {
    expect(endpointTrouble('this agent does not accept images — enable Vision in its Behavior settings')).toBe(false);
    expect(endpointTrouble('the provider returned 500')).toBe(false);
    expect(endpointTrouble('max turns exceeded')).toBe(false);
  });
});

describe('ErrorCard', () => {
  it('offers Open Providers on an endpoint failure, and opens them', () => {
    const open = vi.fn();
    const { host, unmount } = mount(<ErrorCard message="no API key configured for this agent" onOpenProviders={open} />);
    // The disclosure is collapsed by default; open it to reach the body.
    act(() => (host.querySelector('.disclosure-header') as HTMLElement).click());
    const button = host.querySelector('.error-card-actions button') as HTMLButtonElement | null;
    expect(button?.textContent).toBe('Open Providers');
    act(() => button!.click());
    expect(open).toHaveBeenCalledTimes(1);
    unmount();
  });

  it('offers nothing on an error Providers cannot fix, or when Settings cannot be opened', () => {
    const a = mount(<ErrorCard message="max turns exceeded" onOpenProviders={() => {}} />);
    act(() => (a.host.querySelector('.disclosure-header') as HTMLElement).click());
    expect(a.host.querySelector('.error-card-actions')).toBeNull();
    a.unmount();
    const b = mount(<ErrorCard message="no API key configured for this agent" />);
    act(() => (b.host.querySelector('.disclosure-header') as HTMLElement).click());
    expect(b.host.querySelector('.error-card-actions')).toBeNull();
    b.unmount();
  });
});

describe('ErrorCard titles', () => {
  // The first line says what failed, per code; an unknown code is generic.
  it('names each code in words and falls back for an unknown one', () => {
    for (const [code, title] of Object.entries(ERROR_TITLES)) {
      const { host, unmount } = mount(<ErrorCard message="raw" code={code} />);
      expect(host.querySelector('.error-card-summary strong')?.textContent).toBe(title);
      expect(host.querySelector('.disclosure-label')?.textContent).toBe('Error details');
      expect(host.querySelector('pre')).toBeNull();
      unmount();
    }
    expect(errorTitle('something_new')).toBe('The run failed');
    expect(errorTitle(undefined)).toBe('The run failed');
  });

  it('offers Compact only for a context overflow and View trace when a run is known', () => {
    const buttons = (host: HTMLElement) => {
      act(() => (host.querySelector('.disclosure-header') as HTMLElement).click());
      return [...host.querySelectorAll('.error-card-actions button')].map(b => b.textContent);
    };
    const over = mount(<ErrorCard message="too long" code="context_overflow" onCompact={() => {}} onOpenTrace={() => {}} />);
    expect(buttons(over.host)).toEqual(['Compact', 'View trace']);
    over.unmount();
    const other = mount(<ErrorCard message="boom" code="provider_error" onCompact={() => {}} />);
    expect(buttons(other.host)).toEqual([]);
    expect(other.host.querySelector('.error-card-summary button')).toBeNull();
    other.unmount();
  });
});

describe('TurnBlock controls', () => {
  const actions: ChatActions = { fork: () => {}, regenerate: () => {}, switchBranch: () => {}, openTrace: () => {}, inspectTask: () => {}, retryTask: async () => {}, stopTask: async () => {}, dismissTask: async () => {} };
  const view = (session: ChatSessionState, callbacks = actions, props: Partial<Parameters<typeof TurnBlock>[0]> = {}) => (
    <ChatSessionProvider session={session} actions={callbacks} tasks={deriveChatTasks({})}>
      <TurnBlock parts={[{ type: 'text', content: 'done' }]} streaming={null} reasoning={null} isLive={false} runId="run1"
        prompt={{ entryId: 'e1', content: 'go' }} messageId="m1" branches={{ parentId: 'e1', tips: ['a', 'b'], active: 0 }} {...props} />
    </ChatSessionProvider>
  );
  const turn = (...args: Parameters<typeof view>) => mount(view(...args));
  const labels = (host: HTMLElement) => Array.from(host.querySelectorAll('button[aria-label]')).map(b => b.getAttribute('aria-label'));

  it('identifies an expired approval after the cancelled turn is restored', () => {
    const tool = { tool_name: 'schedule_followup', tool_call_id: 'x', arguments: '{}', output: null, status: 'not_run', not_run: 'expired' };
    const { host, unmount } = turn({ sessionId: 's1', running: false, compacting: false, agentAvatars: {} }, actions,
      { parts: [{ type: 'tools', toolCalls: [tool] }, { type: 'cancelled', content: '' }] });
    expect(host.querySelector('.cancelled-card')?.textContent).toBe('Approval expired');
    unmount();
  });

  // A session bound to a workspace: fork, regenerate and the attempt switch
  // say the workspace's files are shared (decisions §5.28).
  it('says the workspace files are shared on a bound session', () => {
    const { host, unmount } = turn({ sessionId: 's1', running: false, compacting: false, agentAvatars: {}, workspaceBound: true });
    const got = labels(host);
    toggleMenu(host);
    expect(host.querySelector('[role="menu"]')?.textContent).toContain("The new session shares this workspace's files.");
    expect(got).toContain("Regenerate — the workspace's files keep what the first attempt changed");
    expect(got).toContain("Next attempt — attempts share the workspace's files");
    unmount();
  });

  const session = { sessionId: 's1', running: false, compacting: false, agentAvatars: {} };
  const control = (host: HTMLElement, label: string) =>
    Array.from(host.querySelectorAll('button')).find(b => b.textContent === label || b.ariaLabel === label);
  const more = 'More response actions';
  const toggleMenu = (host: HTMLElement) => act(() => control(host, more)!.click());
  const menuItems = (host: HTMLElement) => Array.from(host.querySelectorAll('[role="menuitem"]'), item => item.textContent);
  const generation = { name: 'model', type: 'generation', data: { model: 'alpha', input: [] } };

  it('opens an earlier run by id without offering Replay before its spans load', () => {
    const openTrace = vi.fn();
    const { host, unmount } = turn(session, { ...actions, openTrace, fork: undefined });
    toggleMenu(host);
    expect(menuItems(host)).toEqual(['Trace']);
    act(() => control(host, 'Trace')!.click());
    expect(openTrace).toHaveBeenCalledWith('run1');
    unmount();
  });

  it('keeps common actions inline and the selected replay open after the menu closes', () => {
    const fork = vi.fn(), openTrace = vi.fn(), switchBranch = vi.fn(), regenerate = vi.fn();
    const { host, unmount } = turn(session, { ...actions, fork, openTrace, switchBranch, regenerate },
      { spans: [generation, { ...generation, data: { ...generation.data, model: 'beta' } }, { name: 'tool', type: 'function' }] });
    expect(host.querySelector('.turn-actions.mobile-actions')).not.toBeNull();
    expect(labels(host)).toEqual(['Previous attempt', 'Next attempt', 'Copy', 'Regenerate', more]);
    expect(host.querySelectorAll('.turn-actions button')).toHaveLength(5);
    toggleMenu(host);
    expect(menuItems(host)).toEqual(['Trace', 'Replay', 'Fork']);
    act(() => control(host, 'Trace')!.click());
    expect(openTrace).toHaveBeenCalledWith('run1');
    toggleMenu(host);
    act(() => control(host, 'Replay')!.click());
    expect(host.querySelector('[role="menu"]')).toBeNull();
    const dialog = host.querySelector<HTMLElement>('[role="dialog"]')!;
    expect(dialog.textContent).toBe('beta');
    expect(dialog.dataset.owner).toBe(more);
    expect(regenerate).not.toHaveBeenCalled();
    expect(fork).not.toHaveBeenCalled();
    act(() => dialog.click());
    toggleMenu(host);
    act(() => {
      control(host, 'Fork')!.click();
      control(host, 'Next attempt')!.click();
      control(host, 'Regenerate')!.click();
    });
    expect(host.querySelector('[role="dialog"]')).toBeNull();
    expect(fork).toHaveBeenCalledWith('m1');
    expect(switchBranch).toHaveBeenCalledWith('b');
    expect(regenerate).toHaveBeenCalledWith('e1', 'go');
    unmount();
  });

  it('only loads the selected model payload on demand and permits a retry on failure', async () => {
    const loadSpan = vi.fn().mockRejectedValue(new Error('offline'));
    const { host, unmount } = turn(session, { ...actions, loadSpan }, {
      spans: [generation, { name: 'model', type: 'generation', payloadOmitted: true, span_id: 'latest' }],
    });
    expect(loadSpan).not.toHaveBeenCalled();
    for (const count of [1, 2]) {
      toggleMenu(host);
      await act(async () => { control(host, 'Replay')!.click(); });
      expect(loadSpan).toHaveBeenCalledTimes(count);
      expect(loadSpan).toHaveBeenCalledWith('s1', 'run1', 'latest');
      expect(host.querySelector('[role="dialog"]')).toBeNull();
    }
    unmount();
  });

  it('omits unusable model calls without falling back to an earlier one', () => {
    const expired = { ...generation, data: { model: 'expired' } };
    for (const last of [expired, { ...expired, payloadOmitted: true, span_id: 'unavailable' }]) {
      const { host, unmount } = turn(session, actions, { spans: [generation, last] });
      toggleMenu(host);
      expect(menuItems(host)).toEqual(['Trace', 'Fork']);
      unmount();
    }
  });

  it('offers only Replay for a recorded failure in a read-only session', () => {
    const { host, unmount, rerender } = turn(session, { ...actions, fork: undefined, regenerate: undefined }, {
      parts: [{ type: 'error', content: 'timeout' }], spans: [generation],
    });
    toggleMenu(host);
    expect(menuItems(host)).toEqual(['Replay']);
    rerender(view(session, { ...actions, fork: undefined, regenerate: undefined }, {
      parts: [{ type: 'error', content: 'timeout' }], spans: [{ ...generation, data: undefined }],
    }));
    expect(control(host, more)).toBeUndefined();
    unmount();
  });

  it('renders no empty menu while streaming or without any available action', () => {
    for (const props of [{ isLive: true, spans: [generation] }, { spans: [] }, { runId: undefined, spans: [generation] }]) {
      const { host, unmount } = turn(session, { ...actions, fork: undefined }, props);
      expect(control(host, more)).toBeUndefined();
      unmount();
    }
  });

  it('only opens the last replay selected across turns when responses arrive out of order', async () => {
    const callbacks = { ...actions, loadSpan: vi.fn().mockResolvedValue(undefined) };
    const turns = (loaded: string[]) => (
      <ChatSessionProvider session={session} actions={callbacks} tasks={deriveChatTasks({})}>
        {['a', 'b'].map(id => <TurnBlock key={id} runId={id} prompt={null} isLive={false} streaming={null} reasoning={null}
          parts={[{ type: 'text', content: 'done' }]} spans={[{ ...generation, span_id: id,
            payloadOmitted: !loaded.includes(id), data: loaded.includes(id) ? { model: id, input: [] } : undefined }]} />)}
      </ChatSessionProvider>
    );
    const { host, rerender, unmount } = mount(turns([]));
    for (const row of host.querySelectorAll<HTMLElement>('.turn-actions')) {
      toggleMenu(row);
      await act(async () => control(row, 'Replay')!.click());
    }
    rerender(turns(['b']));
    expect(host.querySelector('[role="dialog"]')?.textContent).toBe('b');
    rerender(turns(['a', 'b']));
    expect(Array.from(host.querySelectorAll('[role="dialog"]'), d => d.textContent)).toEqual(['b']);
    unmount();
  });

  it('opens a fetched payload only for the selected run and span', async () => {
    const callbacks = { ...actions, loadSpan: vi.fn().mockResolvedValue(undefined) };
    const full = { ...generation, span_id: 'selected' };
    const { host, unmount, rerender } = turn(session, callbacks, {
      spans: [{ ...full, data: undefined, payloadOmitted: true }],
    });
    toggleMenu(host);
    await act(async () => { control(host, 'Replay')!.click(); });
    expect(host.querySelector('[role="dialog"]')).toBeNull();
    toggleMenu(host);
    expect(control(host, 'Replay')!.disabled).toBe(true);
    toggleMenu(host);
    rerender(view(session, callbacks, { spans: [full] }));
    expect(host.querySelector('[role="dialog"]')?.textContent).toBe('alpha');
    rerender(view(session, callbacks, { runId: 'run2', spans: [full] }));
    expect(host.querySelector('[role="dialog"]')).toBeNull();
    toggleMenu(host);
    act(() => control(host, 'Replay')!.click());
    expect(host.querySelector('[role="dialog"]')?.textContent).toBe('alpha');
    rerender(view(session, callbacks, { runId: 'run2', spans: [full, { ...full, span_id: 'next' }] }));
    expect(host.querySelector('[role="dialog"]')).toBeNull();
    expect(callbacks.loadSpan).toHaveBeenCalledOnce();
    unmount();
  });

  it('offers one Retry without expanding details and preserves the turn trace', () => {
    const regenerate = vi.fn(), openTrace = vi.fn();
    const { host, unmount } = turn({ sessionId: 's1', running: false, compacting: false, agentAvatars: {}, workspaceBound: true },
      { ...actions, regenerate, openTrace }, { parts: [{ type: 'error', content: 'timeout', code: 'provider_error' }] });
    expect(labels(host).some(label => label?.startsWith('Regenerate'))).toBe(false);
    toggleMenu(host);
    expect(control(host, 'Trace')).toBeUndefined();
    toggleMenu(host);
    expect(host.querySelector('pre')).toBeNull();
    const retry = host.querySelector<HTMLButtonElement>('.error-card-summary button')!;
    expect(retry.textContent).toBe('Retry');
    expect(retry.parentElement?.dataset.tooltip).toContain("the workspace's files");
    act(() => retry.click());
    expect(regenerate).toHaveBeenCalledWith('e1', 'go');
    act(() => host.querySelector<HTMLButtonElement>('.disclosure-header')!.click());
    expect(host.querySelector('pre')?.textContent).toBe('timeout');
    const trace = host.querySelector<HTMLButtonElement>('.error-card-actions button')!;
    expect(trace.textContent).toBe('View trace');
    act(() => trace.click());
    expect(openTrace).toHaveBeenCalledWith('run1');
    unmount();
  });

  it('keeps guardrail blocks separate and suppresses Retry on a busy session', () => {
    const session = { sessionId: 's1', running: false, compacting: false, agentAvatars: {} };
    const blocked = turn(session, actions, { parts: [{ type: 'error', guardrail: 'Policy', stage: 'input', content: 'blocked' }] });
    expect(blocked.host.querySelector('.disclosure-label')?.textContent).toContain('Blocked by guardrail');
    expect(labels(blocked.host)).toContain('Regenerate');
    expect(blocked.host.textContent).not.toContain('Retry');
    blocked.unmount();
    const busy = turn({ ...session, running: true }, actions, { parts: [{ type: 'error', content: 'timeout' }] });
    expect(busy.host.textContent).not.toContain('Retry');
    expect(labels(busy.host)).not.toContain('Regenerate');
    busy.unmount();
  });

  // A turn waiting on a decision offers no branch: forking, regenerating or
  // switching attempts there would abandon the pause.
  it('hides fork, regenerate and the attempt switch while a call awaits a decision', () => {
    const { host, unmount } = mount(
      <ChatSessionProvider session={{ sessionId: 's1', running: false, compacting: false, agentAvatars: {} }} actions={actions} tasks={{ items: [], lookups: { retryableByCallId: {}, liveTaskStatusByCallId: {}, liveTaskLabelByCallId: {}, taskLabelById: {} } }}>
        <TurnBlock parts={[{ type: 'tools', toolCalls: [{ tool_call_id: 'c1', tool_name: 'exec_command', arguments: '{}', output: null, status: null, needs_approval: true }] }]}
          streaming={null} reasoning={null} isLive={false} prompt={{ entryId: 'e1', content: 'go' }} messageId="m1" branches={{ parentId: 'e1', tips: ['a', 'b'], active: 0 }} />
      </ChatSessionProvider>,
    );
    const got = labels(host);
    expect(got).not.toContain(more);
    expect(got.some(l => l?.startsWith('Regenerate') || l?.includes('attempt'))).toBe(false);
    expect(host.querySelector('[role="menu"]')).toBeNull();
    unmount();
  });

  const calls = (names: string[]): ToolCall[] => names.map((n, i) => ({
    tool_call_id: 'c' + i, tool_name: n, arguments: '{}', output: null, status: null,
    needs_approval: true, approvalRunId: 'r1', approval_id: 'v1',
  }));
  const pause = (toolCalls: ToolCall[], approveAll = vi.fn(), im = false) => mount(
    <ChatSessionProvider session={{ sessionId: 's1', im, running: false, compacting: false, agentAvatars: {} }} actions={{ ...actions, approveAll }} tasks={{ items: [], lookups: { retryableByCallId: {}, liveTaskStatusByCallId: {}, liveTaskLabelByCallId: {}, taskLabelById: {} } }}>
      <TurnBlock parts={[{ type: 'tools', toolCalls }]} streaming={null} reasoning={null} isLive={false} prompt={null} />
    </ChatSessionProvider>,
  );

  it('binds Approve all to the displayed session, pause and eligible calls', () => {
    const approveAll = vi.fn();
    const a = pause(calls(['exec_command', 'apply_patch', 'save_workflow', 'memory_write', 'memory_append', 'memory_edit', 'memory_move', 'memory_delete']), approveAll);
    const button = a.host.querySelector('.turn-approve-all button') as HTMLButtonElement | null;
    expect(button?.textContent).toBe('Approve all (2)');
    act(() => button!.click());
    expect(approveAll).toHaveBeenCalledWith('s1', { run_id: 'r1', approval_id: 'v1', tool_call_ids: ['c0', 'c1'] });
    a.unmount();
    const b = pause(calls(['exec_command', 'save_workflow']));
    expect(b.host.querySelector('.turn-approve-all')).toBeNull();
    b.unmount();
  });

  it('withholds Approve all for IM, legacy, incomplete, mixed and duplicate calls', () => {
    const pending = calls(['exec_command', 'read_file', 'apply_patch']);
    const im = pause(pending, vi.fn(), true);
    expect(im.host.querySelector('.turn-approve-all')).toBeNull();
    im.unmount();
    const legacy = pause(pending.map(call => ({ ...call, approval_id: undefined })));
    expect(legacy.host.querySelector('.turn-approve-all')).toBeNull();
    legacy.unmount();
    for (const change of [
      { approvalRunId: undefined }, { approval_id: undefined }, { tool_call_id: '' },
      { approvalRunId: 'r2' }, { approval_id: 'v2' }, { tool_call_id: 'c0' },
    ]) {
      const view = pause([pending[0], pending[1], { ...pending[2], ...change }]);
      expect(view.host.querySelector('.turn-approve-all')).toBeNull();
      view.unmount();
    }
  });

  // The footer's duration is a button once the run's speed is known: a click
  // asks the view to flip (one flag for every turn); without a speed it stays a label.
  it('flips the duration to the output speed on request, a plain label without one', () => {
    const onToggleSpeed = vi.fn();
    const render = (props: { speed?: string; showSpeed?: boolean }) => mount(
      <ChatSessionProvider session={{ sessionId: 's1', running: false, compacting: false, agentAvatars: {} }} actions={actions} tasks={{ items: [], lookups: { retryableByCallId: {}, liveTaskStatusByCallId: {}, liveTaskLabelByCallId: {}, taskLabelById: {} } }}>
        <TurnBlock parts={[{ type: 'text', content: 'done' }]} streaming={null} reasoning={null} isLive={false} prompt={null}
          duration="12.3s" onToggleSpeed={onToggleSpeed} {...props} />
      </ChatSessionProvider>,
    );
    const a = render({ speed: '233 tok/s' });
    const button = a.host.querySelector('.turn-duration') as HTMLButtonElement;
    expect(button.tagName).toBe('BUTTON');
    expect(button.textContent).toBe('12.3s');
    expect(button.parentElement?.dataset.tooltip).toBe('Speed: 233 tok/s');
    act(() => button.click());
    expect(onToggleSpeed).toHaveBeenCalledTimes(1);
    a.unmount();
    const b = render({ speed: '233 tok/s', showSpeed: true });
    const flipped = b.host.querySelector('.turn-duration') as HTMLButtonElement;
    expect(flipped.textContent).toBe('233 tok/s');
    expect(flipped.parentElement?.dataset.tooltip).toBe('Duration: 12.3s');
    b.unmount();
    const c = render({ showSpeed: true });
    const label = c.host.querySelector('.turn-duration') as HTMLElement;
    expect(label.tagName).toBe('SPAN');
    expect(label.textContent).toBe('12.3s');
    c.unmount();
  });

  it('labels a private fork in an IM session', () => {
    const { host, unmount } = turn({ ...session, im: true });
    const got = labels(host);
    toggleMenu(host);
    expect(menuItems(host)).toEqual(['Trace', 'Fork privately']);
    expect(got).toContain('Regenerate');
    expect(got.some(l => l?.includes('workspace'))).toBe(false);
    unmount();
  });
});

// @vitest-environment jsdom
import { describe, it, expect, beforeAll, afterAll, vi } from 'vitest';
import { act, useState, type ButtonHTMLAttributes, type ReactNode, type RefObject } from 'react';
import { createRoot } from 'react-dom/client';

// Isolate the turn controls from the markdown worker and replay editor.
vi.mock('@primer/react', () => ({
  Spinner: () => null,
  Label: ({ children }: { children: ReactNode }) => <span>{children}</span>,
  ActionList: {
    Item: ({ children, onSelect, ...props }: ButtonHTMLAttributes<HTMLButtonElement>) =>
      <button role="menuitem" onClick={onSelect} {...props}>{children}</button>,
    LeadingVisual: () => null,
    Description: ({ children }: { children: ReactNode }) => <span className="description">{children}</span>,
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
const copy = vi.hoisted(() => vi.fn());
vi.mock('@/lib/hooks', () => ({ useCopy: () => ({ copied: false, copy }) }));
vi.mock('@/lib/markdown', () => ({ useHighlightedCode: () => '', useAsyncMarkdown: () => '' }));
vi.mock('@/features/chat/StreamingMarkdown', () => ({ StreamingMarkdown: () => null }));
vi.mock('@/features/chat/TextContent', () => ({ TextContent: ({ content }: { content: string }) => <div className="turn-text">{content}</div> }));
vi.mock('@/features/chat/ToolCallCard', () => ({ ToolCallCard: ({ toolCall }: { toolCall: ToolCall }) => <div>{toolCall.tool_name} {toolCall.output}</div> }));
vi.mock('@/features/im/IMDeliveries', () => ({ IMReceipt: ({ message }: { message: { posted_ts?: string } }) => <span>{message.posted_ts}</span> }));
import { ERROR_TITLES, ErrorCard, TurnBlock, endpointTrouble, errorTitle } from '@/features/chat/TurnBlock';
import { ChatSessionProvider, deriveChatTasks, type ChatSessionState, type ChatActions } from '@/features/chat/ChatSessionContext';
import { buildTimeline, type ToolCall } from '@/lib/timeline';
import { imMessages, type IMTurnOutcome } from '@/lib/imMessages';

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
  it('opens model connections directly on an endpoint failure', () => {
    const open = vi.fn();
    const { host, unmount } = mount(<ErrorCard message="no API key configured for this agent" onOpenProviders={open} />);
    const button = host.querySelector('.error-card-summary button') as HTMLButtonElement | null;
    expect(button?.textContent).toBe('Open model connections');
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

  it('keeps the thinking choice as the first tool joins the live turn', () => {
    const session = { sessionId: 's1', running: true, compacting: false, agentAvatars: {} };
    const { host, rerender, unmount } = turn(session, actions, { parts: [], isLive: true, reasoning: 'First' });
    expect(host.textContent).toContain('Thinking…');
    expect(host.textContent).not.toContain('First');
    act(() => host.querySelector<HTMLButtonElement>('.process-group-toggle')!.click());
    expect(host.textContent).toContain('First');
    rerender(view(session, actions, { isLive: true, reasoning: 'Second', parts: [
      { type: 'thinking', content: 'First' },
      { type: 'tools', toolCalls: [{ tool_name: 'fetch', tool_call_id: 'a', arguments: '{}', status: 'completed', output: 'ok' }] },
    ] }));
    expect(host.querySelector('.process-timeline')?.textContent).toBe('Firstfetch okSecond');
    act(() => host.querySelector<HTMLButtonElement>('.process-thinking-toggle')!.click());
    expect(host.querySelector('.process-timeline')?.textContent).toBe('fetch ok');
    unmount();
  });

  it('restores a checked Slack answer outside collapsed steps and updates its independent receipts', () => {
    const session = { sessionId: 's1', running: false, compacting: false, im: true, agentAvatars: {} };
    const rows = buildTimeline([
      { id: '1', run_id: 'r', role: 'user', kind: 'item', content: 'Remind me' },
      { id: '2', run_id: 'r', role: 'assistant', kind: 'item', display: { kind: 'tool_call', call_id: 'a', tool_name: 'schedule_followup' } },
      { id: '3', run_id: 'r', role: 'tool', kind: 'item', display: { kind: 'tool_output', call_id: 'a', output: 'scheduled output' } },
      { id: '4', run_id: 'r', role: 'assistant', kind: 'item', display: { kind: 'tool_call', call_id: 'b', tool_name: 'reply_to_chat' } },
      { id: '5', run_id: 'r', role: 'tool', kind: 'item', display: { kind: 'tool_output', call_id: 'b', output: 'raw reply' } },
    ]);
    const row = rows[1];
    if (row.role !== 'turn') throw Error('missing tool turn');
    const { parts } = row;
    const text = '**Checked reply**';
    const result = (posted: boolean) => imMessages({
      runs: [{ id: 'r', destination: 'thread', source: 'slack', status: 'completed' }],
      replies: { r: { text } },
      followups: { r: { status: 'scheduled', fixed_message: true, run_at: '2026-12-27T17:49:12Z', time_zone: 'Asia/Shanghai', message: 'Stand up' } },
      deliveries: [{ id: 'o', revision: 'o.1', run_id: 'r', kind: 'reply', part: 1, parts: 1, status: posted ? 'posted' : 'pending', posted_ts: posted ? '2.000001' : '' }],
    }).outcomes(rows).get(1);
    const { host, rerender, unmount } = turn(session, actions, { parts, runId: undefined });
    expect(host.textContent).not.toContain('raw reply');
    expect(host.querySelector('.turn-text')).toBeNull();
    rerender(view(session, actions, { parts, imOutcome: result(false), runId: undefined }));
    expect(host.querySelector('.turn-text')?.textContent).toBe(text);
    expect(host.textContent).toContain('Sending reply to Slack');
    const steps = host.querySelector<HTMLButtonElement>('.process-group-toggle')!;
    expect(steps.textContent).toBe('2 steps');
    expect(steps.getAttribute('aria-expanded')).toBe('false');
    act(() => steps.click());
    expect(host.querySelector('.process-timeline')?.textContent).toContain('schedule_followup scheduled output');
    expect(host.querySelector('.process-timeline')?.textContent).toContain('reply_to_chat raw reply');
    act(() => steps.click());
    rerender(view(session, actions, { parts: [...parts, { type: 'text', content: text }], imOutcome: result(true) }));
    expect(host.querySelectorAll('.turn-text')).toHaveLength(1);
    expect(host.textContent).not.toContain('raw reply');
    act(() => host.querySelector<HTMLButtonElement>('[aria-label="Copy"]')!.click());
    expect(copy).toHaveBeenCalledWith(text);
    const receipts = host.querySelectorAll<HTMLButtonElement>('.im-turn-receipts button');
    expect([...receipts].map(b => b.textContent)).toEqual(['Reminder scheduled', 'Reply sent to Slack']);
    act(() => receipts[0].click());
    expect(host.textContent).toMatch(/01:49:12.*Asia\/Shanghai.*This Slack thread.*Stand up/);
    expect(host.textContent).not.toContain('2.000001');
    act(() => receipts[1].click());
    expect(host.textContent).toContain('2.000001');
    rerender(view(session, actions, { parts: [{ type: 'text', content: text }, { type: 'text', content: 'Later note' }, ...parts], imOutcome: result(true) }));
    expect(host.querySelector('.im-turn-receipts')?.previousElementSibling?.textContent).toBe(text);
    expect(host.querySelector('.process-group-toggle')?.textContent).toBe('2 steps');
    unmount();
  });

  it.each([
    ['pending', 'Sending reply to Slack… · 1/2 sent'], ['failed', 'Slack reply failed · 1/2 sent'],
    ['unknown', 'Slack delivery unconfirmed · 1/2 sent'], ['cancelled', 'Slack reply cancelled · 1/2 sent'],
    ['posted', 'Reply sent to Slack'], ['missing', 'Slack delivery unconfirmed · 1/2 sent'],
  ])('keeps the planned answer visible for a %s second part', (status, label) => {
    const first = { id: 'a', revision: 'a.1', part: 1, parts: 2, status: 'posted', posted_ts: '1.0' };
    const deliveries = status === 'missing' ? [first] : [first, { ...first, id: 'b', part: 2, status, posted_ts: status === 'posted' ? '2.0' : '' }];
    const imOutcome: IMTurnOutcome = { reply: { text: 'Full reply' }, deliveries };
    const { host, unmount } = turn({ sessionId: 's1', running: false, compacting: false, im: true, agentAvatars: {} }, actions, { parts: [], imOutcome });
    expect(host.querySelector('.turn-text')?.textContent).toBe('Full reply');
    expect(host.querySelector('.im-turn-receipts')?.textContent).toBe(label);
    unmount();
  });

  it.each([
    ['shared', '', 'Reply sent to Slack'],
    ['fallback', '', 'Slack delivery unconfirmed'],
    ['fallback', '3.0', 'Truncated reply sent to Slack'],
  ])('distinguishes file shares from text fallback (%s, %s)', (stage, posted_ts, label) => {
    const deliveries = [{ id: 'a', revision: 'a.1', part: 1, parts: 1, status: 'posted', posted_ts, file: { stage } }];
    const imOutcome = { reply: { text: 'Full answer', truncated: stage === 'fallback' }, deliveries };
    const { host, unmount } = turn({ sessionId: 's1', running: false, compacting: false, im: true, agentAvatars: {} }, actions, { parts: [], imOutcome });
    expect(host.querySelector('.im-turn-receipts')?.textContent).toBe(label);
    unmount();
  });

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
    expect(control(host, 'Fork')?.title).toContain("shares this workspace's files");
    expect(control(host, 'Fork')?.textContent).toBe('Fork');
    expect(got).toContain("Regenerate — the workspace's files keep what the first attempt changed");
    expect(got).toContain("Next attempt — attempts share the workspace's files");
    unmount();
  });

  const session = { sessionId: 's1', running: false, compacting: false, agentAvatars: {} };
  const control = (host: HTMLElement, label: string) =>
    Array.from(host.querySelectorAll('button')).find(b => b.firstChild?.textContent === label || b.ariaLabel === label);
  const more = 'More response actions';
  const toggleMenu = (host: HTMLElement) => act(() => control(host, more)!.click());
  const menuItems = (host: HTMLElement) => Array.from(host.querySelectorAll('[role="menuitem"]'), item => item.firstChild?.textContent);
  const generation = { name: 'model', type: 'generation', data: { model: 'alpha', input: [] } };

  it('opens an earlier run by id without offering Replay before its spans load', () => {
    const openTrace = vi.fn();
    const { host, unmount } = turn(session, { ...actions, openTrace, fork: undefined });
    toggleMenu(host);
    expect(menuItems(host)).toEqual(['Trace']);
    const trace = control(host, 'Trace')!;
    trace.focus();
    act(() => trace.click());
    expect(openTrace).toHaveBeenCalledWith('run1', control(host, more));
    unmount();
  });

  it('keeps common actions inline and the selected replay open after the menu closes', () => {
    const fork = vi.fn(), openTrace = vi.fn(), switchBranch = vi.fn(), regenerate = vi.fn();
    const { host, unmount } = turn(session, { ...actions, fork, openTrace, switchBranch, regenerate },
      { spans: [generation, { ...generation, data: { ...generation.data, model: 'beta' } }, { name: 'tool', type: 'function' }] });
    expect(host.querySelector('.turn-actions')).not.toBeNull();
    expect(labels(host)).toEqual(['Previous attempt', 'Next attempt', 'Copy', 'Regenerate', more]);
    expect(host.querySelectorAll('.turn-actions button')).toHaveLength(5);
    expect(control(host, 'Trace')).toBeUndefined();
    toggleMenu(host);
    expect(menuItems(host)).toEqual(['Trace', 'Replay', 'Fork']);
    expect(host.querySelector('[role="menu"] .description')).toBeNull();
    act(() => control(host, 'Trace')!.click());
    expect(openTrace).toHaveBeenCalledExactlyOnceWith('run1', control(host, more));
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
    expect(regenerate).toHaveBeenCalledWith('e1');
    unmount();
  });

  it('omits Regenerate for an image-only prompt', () => {
    const { host, unmount } = turn(session, actions, { prompt: { entryId: 'e1', content: '' } });
    expect(labels(host)).not.toContain('Regenerate');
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

  it('explains an incomplete request in the menu without selecting another model call', () => {
    const incomplete = { ...generation, data: { ...generation.data, tools: ['[omitted: the stored payload was pruned]'] } };
    const { host, unmount } = turn(session, actions, { spans: [generation, incomplete] });
    toggleMenu(host);
    expect(control(host, 'Replay')?.disabled).toBe(true);
    expect(control(host, 'Replay')?.textContent).toContain('Tool definitions (expired)');
    expect(host.querySelector('[role="dialog"]')).toBeNull();
    unmount();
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

  it('offers context or provider recovery before retry and names completed tools', () => {
    const regenerate = vi.fn(), openContext = vi.fn(), compact = vi.fn(), openSettings = vi.fn();
    const callbacks = { ...actions, regenerate, openContext, compact, openSettings };
    const parts = (code: string) => [
      { type: 'tools' as const, toolCalls: [
        { tool_call_id: 'done', tool_name: 'write_file', arguments: '{}', output: 'ok', status: 'completed' },
        { tool_call_id: 'skipped', tool_name: 'read_file', arguments: '{}', output: null, status: 'not_run' },
      ] },
      { type: 'error' as const, content: 'Raw error', code },
    ];
    const m = turn(session, callbacks, { parts: parts('context_overflow') });
    expect(m.host.querySelector('.error-card-summary button')?.textContent).toBe('Review context');
    expect(m.host.querySelector('.error-card')?.textContent).toMatch(/write_file.*may run again/);
    expect(m.host.querySelector('.error-card')?.textContent).not.toContain('read_file');
    expect(m.host.querySelector('.error-card pre')).toBeNull();
    act(() => control(m.host, 'Review context')!.click());
    expect(openContext).toHaveBeenCalledOnce();
    expect(compact).not.toHaveBeenCalled();
    act(() => control(m.host, 'Compact')!.click());
    expect(compact).toHaveBeenCalledOnce();
    m.rerender(view(session, callbacks, { parts: parts('provider_error') }));
    act(() => control(m.host, 'Open model connections')!.click());
    expect(openSettings).toHaveBeenCalledExactlyOnceWith('providers');
    expect(regenerate).not.toHaveBeenCalled();
    expect(control(m.host, 'Retry')).toBeDefined();
    m.unmount();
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
    expect(regenerate).toHaveBeenCalledWith('e1');
    const trace = host.querySelector<HTMLButtonElement>('.error-card-actions button')!;
    expect(trace.textContent).toBe('View trace');
    act(() => trace.click());
    expect(openTrace).toHaveBeenCalledWith('run1', trace);
    act(() => host.querySelector<HTMLButtonElement>('.disclosure-header')!.click());
    expect(host.querySelector('pre')?.textContent).toBe('timeout');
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
    const a = pause(calls(['exec_command', 'apply_patch', 'configure_workflow', 'memory_write', 'memory_append', 'memory_edit', 'memory_move', 'memory_delete']), approveAll);
    const button = a.host.querySelector('.turn-approve-all button') as HTMLButtonElement | null;
    expect(button?.textContent).toBe('Approve all (2)');
    act(() => button!.click());
    expect(approveAll).toHaveBeenCalledWith('s1', { run_id: 'r1', approval_id: 'v1', tool_call_ids: ['c0', 'c1'] });
    a.unmount();
    const b = pause(calls(['exec_command', 'configure_workflow']));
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

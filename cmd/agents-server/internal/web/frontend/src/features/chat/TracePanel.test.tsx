// @vitest-environment jsdom
import { describe, it, expect, beforeAll, afterAll, vi } from 'vitest';
import { act, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';

// The two lenses mount with their chrome stubbed: Primer (icon buttons keep
// their label and click), the side panel (its title kept) and the octicons.
vi.mock('@primer/react', () => {
  const stub = (): unknown => {
    const C = (p: { children?: ReactNode }) => <div>{p.children}</div>;
    return new Proxy(C, {
      get: (t, k) => (k in t ? (t as never)[k] : typeof k === 'string' && /^[A-Z]/.test(k) ? stub() : undefined),
    });
  };
  const names = ['Button', 'Checkbox', 'CounterLabel', 'Dialog', 'Flash', 'Link', 'SegmentedControl', 'Select', 'SelectPanel', 'Spinner', 'Textarea', 'TextInput'];
  return {
    ...Object.fromEntries(names.map(n => [n, stub()])),
    Button: ({ children, onClick }: { children: ReactNode; onClick?: () => void }) => <button type="button" onClick={onClick}>{children}</button>,
    Tooltip: ({ children, text }: { children: ReactNode; text: string }) => <>{children}{text && <span role="tooltip">{text}</span>}</>,
    IconButton: ({ 'aria-label': label, onClick }: { 'aria-label'?: string; onClick?: () => void }) => <button type="button" aria-label={label} onClick={onClick} />,
  };
});
vi.mock('@/components/Loading', () => ({ Loading: () => <div>loading</div> }));
vi.mock('@/features/chat/ReplayDialog', () => ({
  ReplayDialog: ({ data, onClose }: { data: { model: string }; onClose: () => void }) => (
    <div role="dialog">{data.model}<button onClick={onClose}>Close</button></div>
  ),
}));
vi.mock('@/layout/SidePanel', () => ({
  SidePanel: ({ title, count, children }: { title: string; count?: number; children?: ReactNode }) => <div><h2>{title}{count !== undefined ? ` (${count})` : ''}</h2>{children}</div>,
}));
import { ChatSessionProvider, useDerivedChatTasks, type ChatActions, type ChatSessionState } from '@/features/chat/ChatSessionContext';
import { TraceDrawer, TraceRunPanel, TraceRunMissingPanel, type TraceEventData, type TraceGroupView } from '@/features/chat/TracePanel';
import { TraceInspector } from './TraceInspector';

const g = globalThis as Record<string, unknown>;
let savedActEnv: unknown;
beforeAll(() => {
  savedActEnv = g.IS_REACT_ACT_ENVIRONMENT;
  g.IS_REACT_ACT_ENVIRONMENT = true;
  Element.prototype.scrollIntoView = () => {};
});
afterAll(() => { if (savedActEnv === undefined) delete g.IS_REACT_ACT_ENVIRONMENT; else g.IS_REACT_ACT_ENVIRONMENT = savedActEnv; });

const noop = () => {};
const resolve = async () => {};
const session: ChatSessionState = { sessionId: 's1', running: false, compacting: false, agentAvatars: {} };

function Harness({ children }: { children: ReactNode }) {
  const actions: ChatActions = { openTrace: noop, inspectTask: noop, retryTask: resolve, stopTask: resolve, dismissTask: resolve, loadSpan: resolve };
  const tasks = useDerivedChatTasks({});
  return <ChatSessionProvider session={session} actions={actions} tasks={tasks}>{children}</ChatSessionProvider>;
}

function mount(el: ReactNode) {
  const container = document.createElement('div');
  document.body.appendChild(container);
  const root = createRoot(container);
  const render = (child: ReactNode) => act(() => root.render(<Harness>{child}</Harness>));
  render(el);
  return { container, render, unmount: () => { act(() => root.unmount()); container.remove(); } };
}

const t = (s: number) => new Date(Date.UTC(2026, 9, 21, 0, 0, s)).toISOString();
const gen = (id: string, tokens: number): TraceEventData => ({
  name: 'generation', type: 'generation', span_id: id, started_at: t(0), ended_at: t(1), data: { input_tokens: tokens, output_tokens: 1 },
});
const GROUPS: TraceGroupView[] = [
  { rootId: 'r1', segments: [{ runId: 'r1', events: [gen('g1', 10)] }, { runId: 'w1', events: [gen('g2', 20)] }] },
  { rootId: 'r2', segments: [{ runId: 'r2', events: [{ name: 'a', type: 'agent', span_id: 'a2', started_at: t(0), ended_at: t(1), error: 'boom' }] }] },
];
const LABELS = { r1: 'hello', r2: 'again' };
const lens = { staleRuns: new Set<string>(), markers: {}, onRetry: noop };
const drawer = { ...lens, loading: false, onClose: noop };

it('resolves a wake-up deep link before showing totals and pages back to its root message', () => {
  const wake = [{ ...gen('g2', 20), name: 'child', parent_run_id: 'root' }];
  const state = { messages: [], tracesLoaded: true, traceRuns: { wake }, traceBefore: 'more', before: 'earlier', liveRunId: null };
  const labels = { staleRuns: new Set<string>(), userRunMap: {}, turnRunMap: {}, runLabels: { root: 'question' } };
  const actions = { onLoadTraces: vi.fn(), onLoadEarlier: vi.fn(), onPanelChange: vi.fn() };
  const props = { panel: { kind: 'run', runId: 'wake' } as const, focusRun: 'wake', onOpen: noop, onJump: vi.fn(), actions };
  const m = mount(<TraceInspector {...props} labels={labels} state={state} />);
  expect(actions.onLoadTraces).toHaveBeenCalledExactlyOnceWith('all');
  expect(m.container.textContent).toContain('loading');
  expect(m.container.querySelector('.trace-span')).toBeNull();
  m.render(<TraceInspector {...props} labels={labels} state={{ ...state, tracesError: 'offline', traceRetry: 'all' }} />);
  expect(actions.onLoadTraces).toHaveBeenCalledOnce();
  act(() => Array.from(m.container.querySelectorAll('button')).find(b => b.textContent === 'Retry')!.click());
  expect(actions.onLoadTraces.mock.calls).toEqual([['all'], ['all']]);

  const full = { ...state, traceBefore: undefined, traceRuns: { root: [gen('g1', 10)], wake } };
  m.render(<TraceInspector {...props} labels={labels} state={full} />);
  const heading = m.container.querySelector<HTMLButtonElement>('.lens-head-id')!;
  expect(heading.textContent).toBe('question');
  act(() => heading.click());
  expect(m.container.querySelector('.lens-identity code')?.textContent).toBe('root');
  expect(m.container.querySelector('[aria-label="Copy run ID"]')).not.toBeNull();
  expect(m.container.querySelector('.trace-span-focus')?.textContent).toContain('child');
  act(() => m.container.querySelector<HTMLButtonElement>('[aria-label="Jump to message"]')!.click());
  expect(actions.onLoadEarlier).toHaveBeenCalledOnce();
  expect(props.onJump).not.toHaveBeenCalled();
  m.render(<TraceInspector {...props} labels={{ ...labels, userRunMap: { 0: 'root' } }} state={full} />);
  expect(props.onJump).toHaveBeenCalledExactlyOnceWith('root');
  m.render(<TraceInspector {...props} labels={{ ...labels, staleRuns: new Set(['root']) }} state={full} />);
  expect(m.container.querySelector('[aria-label="Jump to message"]')).toBeNull();
  m.unmount();
});

it('keeps a failed jump retryable in the panel and cancels it when the selected run changes', () => {
  const state = { messages: [], tracesLoaded: true, traceRuns: { a: [gen('a', 1)], b: [gen('b', 2)] }, before: 'older', liveRunId: null };
  const actions = { onLoadTraces: vi.fn(), onLoadEarlier: vi.fn(), onPanelChange: vi.fn() };
  const onJump = vi.fn();
  const panel = (runId: string, changes = {}, userRunMap = {}) => (
    <TraceInspector panel={{ kind: 'run', runId }} actions={actions} focusRun={null} onOpen={noop} onJump={onJump}
      labels={{ staleRuns: new Set(), userRunMap, turnRunMap: {}, runLabels: {} }} state={{ ...state, ...changes }} />
  );
  const m = mount(panel('a'));
  const jump = () => act(() => m.container.querySelector<HTMLButtonElement>('[aria-label="Jump to message"]')!.click());
  jump();
  m.render(panel('a', { loadingEarlier: true }));
  m.render(panel('a', { earlierError: 'Page unavailable' }));
  expect(m.container.textContent).toContain('Page unavailable');
  expect(actions.onLoadEarlier).toHaveBeenCalledOnce();
  act(() => Array.from(m.container.querySelectorAll('button')).find(b => b.textContent === 'Retry')!.click());
  expect(actions.onLoadEarlier).toHaveBeenCalledTimes(2);
  expect(actions.onLoadTraces).not.toHaveBeenCalled();
  m.render(panel('a', { loadingEarlier: true }));
  m.render(panel('a', {}, { 0: 'a' }));
  expect(onJump).toHaveBeenCalledExactlyOnceWith('a');
  m.render(panel('b'));
  jump();
  m.render(panel('a', { loadingEarlier: true }));
  m.render(panel('b', {}, { 0: 'b' }));
  expect(onJump).toHaveBeenCalledTimes(1);
  m.unmount();
});

describe('TraceDrawer', () => {
  it('marks the loaded count as partial and asks for an older page', () => {
    const loadOlder = vi.fn();
    const m = mount(<TraceDrawer {...drawer} groups={GROUPS} runLabels={LABELS} liveRunId={null}
      loadOlder={loadOlder} onOpen={noop} />);
    expect(m.container.querySelector('h2')?.textContent).toContain('2+');
    const more = m.container.querySelector('button')!;
    expect(more.textContent).toBe('Load earlier traces');
    act(() => more.click());
    expect(loadOlder).toHaveBeenCalledTimes(1);
    m.unmount();
  });

  it('reserves empty text for a successful read and keeps live rows after a failed read', () => {
    const onRetry = vi.fn();
    const props = { ...drawer, runLabels: LABELS, liveRunId: null, onOpen: noop, onRetry };
    const pending = mount(<TraceDrawer {...props} groups={[]} loading />);
    expect(pending.container.textContent).toContain('loading');
    expect(pending.container.textContent).not.toContain('No traces');
    pending.unmount();
    const empty = mount(<TraceDrawer {...props} groups={[]} />);
    expect(empty.container.textContent).toContain('No traces yet.');
    empty.unmount();
    for (const groups of [[], GROUPS]) {
      const failed = mount(<TraceDrawer {...props} groups={groups} error="timeout" />);
      expect(failed.container.textContent).toContain('Could not load traces: timeout');
      expect(failed.container.textContent).not.toContain('No traces');
      expect(failed.container.querySelectorAll('.lens-list .trace-row')).toHaveLength(groups.length);
      act(() => failed.container.querySelector('button')!.click());
      failed.unmount();
    }
    expect(onRetry).toHaveBeenCalledTimes(2);
  });

  // One row per exchange, carrying what a chain of runs cost in all and how
  // many spans it left; a click opens the exchange by its root run.
  it('lists one row per exchange and opens it on click', () => {
    const opened: string[] = [];
    const m = mount(<TraceDrawer {...drawer} groups={GROUPS} liveRunId="w1" runLabels={LABELS} staleRuns={new Set(['r2'])} onOpen={id => opened.push(id)} />);
    const rows = Array.from(m.container.querySelectorAll('.trace-row'));
    expect(rows).toHaveLength(2);
    expect(rows[0].querySelector('.trace-row-label')!.textContent).toBe('hello');
    expect(rows[0].getAttribute('data-lens-item')).toBe('r1');
    expect(rows[0].querySelector('.trace-row-question')!.textContent).toBe('hello');
    expect(rows[0].querySelector('.trace-row-meta .trace-row-tokens')!.textContent).toBe('32 tokens');
    expect(rows[0].querySelector('.trace-row-counts')!.textContent).toBe('32 tokens · 2 spans');
    expect(rows[0].querySelector('.trace-row-counts [aria-hidden]')!.textContent?.trim()).toBe('·');
    expect(rows[1].querySelector('.lens-row-duration')?.textContent).toBe('1.0s');
    expect(rows[0].querySelector('.lens-row-duration')?.textContent).toBe('');
    expect(rows[1].querySelector('.trace-row-counts')!.textContent).toBe('1 span');
    expect(rows[0].querySelector('.task-row-status-working')).not.toBeNull(); // live through its wake-up run
    expect(rows[0].querySelector('.trace-row-counts')?.nextElementSibling?.textContent).toBe('Running');
    expect(rows[1].querySelector('.trace-row-tags .trace-outcome-danger')?.textContent).toBe('Failed');
    expect(rows[1].querySelector('.trace-run-stale')).not.toBeNull();
    expect(m.container.querySelector('.disclosure')).toBeNull(); // rows open a lens, nothing expands in place
    act(() => { (rows[0] as HTMLElement).click(); });
    expect(opened).toEqual(['r1']);
    m.unmount();
  });

  it('uses the IM question and source while preserving the exchange, queue, and branch markers', () => {
    const onOpen = vi.fn();
    const imLabels = { r1: { title: 'Check the release', author: 'zzir · team', source: 'Slack', at: t(1) } };
    const m = mount(<TraceDrawer {...drawer} groups={GROUPS} liveRunId={null} runLabels={{ r1: '<external source="slack">history', r2: 'ordinary' }}
      imLabels={imLabels} imRuns={{ r1: { status: 'completed' }, w1: { status: 'running' } }}
      staleRuns={new Set(['r1'])} markers={{ w1: [{ label: 'more', text: 'more' }] }} onOpen={onOpen} />);
    const row = m.container.querySelector<HTMLElement>('.trace-row-im')!;
    expect(row.querySelector('.trace-row-label')?.textContent).toBe(imLabels.r1.title);
    expect(row.querySelector('.trace-row-label')?.getAttribute('title')).toBe(imLabels.r1.title);
    const source = row.querySelector('.trace-row-source')!;
    expect(source.querySelector('bdi')?.textContent).toBe(imLabels.r1.author);
    expect(source.querySelector('span')?.textContent).toBe(imLabels.r1.source);
    expect(source.querySelector('time')?.dateTime).toBe(imLabels.r1.at);
    expect(source.querySelector('time')?.title).toContain('UTC');
    expect(source.textContent?.match(/·/g)).toHaveLength(1);
    expect(row.querySelector('.trace-row-tokens')?.textContent).toBe('32 tokens');
    expect(row.querySelector('.task-row-status-working')).not.toBeNull();
    expect(row.textContent).not.toContain('<external');
    expect(row.textContent).toContain('1 queued');
    expect(row.textContent).toContain('replaced');
    expect(m.container.querySelector('.trace-row:not(.trace-row-im) .trace-row-label')?.textContent).toBe('ordinary');
    act(() => { row.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })); });
    expect(onOpen).toHaveBeenCalledWith('r1');
    m.unmount();
  });

  it.each([
    ['paused', 'Awaiting approval', 'attention'],
    ['cancelled', 'Cancelled', 'secondary'],
    ['expired', 'Approval expired', 'attention'],
    ['interrupted', 'Interrupted', 'danger'],
    ['completed', undefined, undefined],
  ])('uses the %s IM outcome even with an agent error span', (status, label, variant) => {
    const m = mount(<TraceDrawer {...drawer} groups={[GROUPS[1]]} liveRunId={null} runLabels={LABELS}
      imRuns={{ r2: { status } }} onOpen={noop} />);
    const outcome = m.container.querySelector('.trace-row-tags .trace-outcome');
    expect(outcome?.textContent).toBe(label);
    if (variant) expect(outcome?.classList.contains('trace-outcome-' + variant)).toBe(true);
    m.unmount();
  });

  it('flags a failed wake-up even if all recorded spans succeeded', () => {
    const m = mount(<TraceDrawer {...drawer} groups={[GROUPS[0]]} liveRunId={null} runLabels={LABELS}
      imRuns={{ r1: { status: 'completed' }, w1: { status: 'failed' } }} onOpen={noop} />);
    expect(m.container.querySelector('.trace-row-tags .trace-outcome-danger')?.textContent).toBe('Failed');
    m.unmount();
  });

  it('distinguishes a recovered span error from a failed run and opens by Space', () => {
    const group = { rootId: 'r', segments: [{ runId: 'r', events: [{ ...gen('g', 5), error: 'timeout' }, gen('retry', 5)] }] };
    const onOpen = vi.fn();
    const m = mount(<TraceDrawer {...drawer} groups={[group]} liveRunId={null} runLabels={{ r: 'A long question' }} onOpen={onOpen} />);
    const row = m.container.querySelector<HTMLElement>('[data-lens-item="r"]')!;
    expect(row.querySelector('.trace-row-meta')?.firstElementChild?.textContent).toContain('12 tokens');
    expect(row.querySelector('.trace-row-tags .trace-outcome-attention')?.textContent).toBe('Span error');
    expect(row.querySelector('.trace-outcome-danger')).toBeNull();
    act(() => { row.dispatchEvent(new KeyboardEvent('keydown', { key: ' ', bubbles: true })); });
    expect(onOpen).toHaveBeenCalledWith('r');
    m.unmount();
  });
});

describe('TraceRunPanel', () => {
  it.each([
    ['r', 'No trace events yet.'],
    [null, 'No trace events.'],
  ])('keeps the empty waterfall message for a live run ID of %s', (liveRunId, message) => {
    const group = { rootId: 'r', segments: [{ runId: 'r', events: [] }] };
    const m = mount(<TraceRunPanel {...lens} group={group} total={1} liveRunId={liveRunId} onBack={noop} onClose={noop} />);
    expect(m.container.querySelector('.trace-empty')?.textContent).toBe(message);
    m.unmount();
  });

  it('previews the failure without exposing the full diagnostic until the row is opened', () => {
    const error = 'Invalid parameter\r\nRequest details\n' + 'field_'.repeat(60);
    const group = { rootId: 'r', segments: [{ runId: 'r', events: [{ ...gen('g', 45), error }] }] };
    const m = mount(<TraceRunPanel {...lens} group={group} total={1} liveRunId={null} onBack={noop} onClose={noop} />);
    const row = m.container.querySelector<HTMLElement>('.trace-span')!;
    expect(m.container.querySelector('[role=tooltip]')?.textContent).toBe('Invalid parameter…');
    expect(m.container.textContent).not.toContain('Request details');
    expect(row.querySelector('.trace-span-failure')?.textContent).toBe('Error');
    expect(row.querySelector('button, [role=button]')).toBeNull();
    row.focus();
    for (const key of ['Enter', ' ']) {
      act(() => { row.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true })); });
      expect(document.activeElement).toBe(row);
      expect(row.getAttribute('aria-expanded')).toBe(key === 'Enter' ? 'true' : 'false');
      expect(m.container.querySelector('.trace-span-error')?.textContent).toBe(key === 'Enter' ? error : undefined);
      expect(m.container.querySelector('[role=tooltip]') === null).toBe(key === 'Enter');
    }
    m.unmount();
  });

  it('bounds the error description without splitting a Unicode character', () => {
    const prefix = 'x'.repeat(95) + '🔒';
    const event = { ...gen('bad', 1), error: prefix + 'z'.repeat(100) };
    const group = { rootId: 'r', segments: [{ runId: 'r', events: [event] }] };
    const m = mount(<TraceRunPanel {...lens} group={group} total={1} liveRunId={null} onBack={noop} onClose={noop} />);
    expect(m.container.querySelector('[role=tooltip]')?.textContent).toBe(prefix + '…');
    m.unmount();
  });

  it('opens the selected generation in the replay dialog and keeps its span expanded after closing', () => {
    const events = ['first', 'second'].map(model => ({ ...gen(model, 2), data: { model, input: [] } }));
    const group = { rootId: 'r1', segments: [{ runId: 'r1', events }] };
    const m = mount(<TraceRunPanel {...lens} group={group} total={1} liveRunId={null} onBack={noop} onClose={noop} />);
    const spans = m.container.querySelectorAll<HTMLElement>('.trace-span');
    act(() => spans.forEach(span => span.click()));
    const replay = m.container.querySelectorAll<HTMLButtonElement>('button[aria-label="Replay generation"]');
    expect(replay).toHaveLength(2);
    expect(m.container.querySelector('[role="dialog"]')).toBeNull();
    act(() => replay[1].click());
    expect(m.container.querySelector('[role="dialog"]')?.textContent).toContain('second');
    act(() => m.container.querySelector<HTMLButtonElement>('[role="dialog"] button')!.click());
    expect(m.container.querySelector('[role="dialog"]')).toBeNull();
    expect(spans[1].getAttribute('aria-expanded')).toBe('true');
    m.unmount();
  });

  it('explains unavailable requests while keeping the trace readable', () => {
    const spans = [{ ...gen('gone', 1), data: null }, gen('metadata', 12), { ...gen('partial', 10), data: {
      model: 'actual', input: [], tools: [[{ name: 'nested' }], '[omitted: the stored payload was pruned]'], request_id: 'rid',
    } }];
    const group = { rootId: 'r', segments: [{ runId: 'r', events: spans }] };
    const m = mount(<TraceRunPanel {...lens} group={group} total={1} liveRunId={null} onBack={noop} onClose={noop} />);
    act(() => m.container.querySelectorAll<HTMLElement>('.trace-span').forEach(row => row.click()));
    expect(m.container.textContent?.match(/Input items/g)).toHaveLength(2);
    expect(m.container.textContent).toContain('Tool definitions (expired)');
    expect(m.container.textContent).not.toContain('tools (1)');
    expect(m.container.textContent).toContain('Identifiers (1)');
    expect(m.container.querySelector('[aria-label="Replay generation"]')).toBeNull();
    m.unmount();
  });

  it('keeps the waterfall, jump and all tags available if refreshing the run fails', () => {
    const onRetry = vi.fn();
    const m = mount(<TraceRunPanel group={GROUPS[1]} total={2} liveRunId={null} onJump={noop}
      error="timeout" onRetry={onRetry} onBack={noop} onClose={noop}
      markers={{ r2: [{ label: 'more', text: 'more' }] }} staleRuns={new Set(['r2'])} />);
    expect(m.container.querySelector('.trace-span')).not.toBeNull();
    expect(m.container.querySelector('.lens-head [aria-label="Jump to message"]')).not.toBeNull();
    expect(m.container.querySelector('.lens-extra-tags')?.textContent).toContain('1 queued');
    expect(m.container.querySelector('.lens-extra-tags .trace-run-stale')).not.toBeNull();
    expect(m.container.querySelector('.lens-extra-tags .trace-outcome-danger')).not.toBeNull();
    const retry = Array.from(m.container.querySelectorAll('button')).find(b => b.textContent === 'Retry');
    act(() => retry!.click());
    expect(onRetry).toHaveBeenCalledOnce();
    m.unmount();
  });

  it('falls back to the run ID in the header when the question is unavailable', () => {
    let backs = 0, jumps = 0;
    const m = mount(<TraceRunPanel {...lens} group={GROUPS[0]} total={2} liveRunId={null} onJump={() => { jumps++; }} onBack={() => { backs++; }} onClose={noop} />);
    expect(m.container.querySelector('h2')!.textContent).toBe('Traces (2)');
    expect(m.container.querySelector('.lens-head-id')!.textContent).toBe('r1');
    expect(m.container.querySelector('.lens-head-fig')).toBeNull();
    expect(m.container.querySelector('[aria-label="Copy id"]')).toBeNull();
    expect(m.container.querySelector('.trace-span-chevron')).toBeNull();
    expect(m.container.querySelectorAll('.trace-run-segment')).toHaveLength(2);
    act(() => { (m.container.querySelector('[aria-label="Jump to message"]') as HTMLElement).click(); });
    act(() => { (m.container.querySelector('[aria-label="Back to traces"]') as HTMLElement).click(); });
    expect([backs, jumps]).toEqual([1, 1]);
    m.unmount();
  });

  it('offers no jump for a run without a message', () => {
    const m = mount(<TraceRunPanel {...lens} group={GROUPS[1]} total={2} liveRunId={null} onBack={noop} onClose={noop} />);
    expect(m.container.querySelector('[aria-label="Jump to message"]')).toBeNull();
    expect(m.container.querySelector('.lens-head .trace-outcome-danger')).not.toBeNull();
    m.unmount();
  });

  it('keeps an IM cancellation in the head and its error detail on the span', () => {
    const m = mount(<TraceRunPanel {...lens} group={GROUPS[1]} total={2} liveRunId={null}
      imRuns={{ r2: { status: 'cancelled' } }} onBack={noop} onClose={noop} />);
    expect(m.container.querySelector('.lens-head .trace-outcome-secondary')?.textContent).toBe('Cancelled');
    expect(m.container.querySelector('.lens-head .trace-outcome-danger')).toBeNull();
    expect(m.container.querySelector('.trace-span .trace-span-failure')?.textContent).toBe('Error');
    act(() => { m.container.querySelector<HTMLElement>('.trace-span')!.click(); });
    expect(m.container.querySelector('.trace-span-error')?.textContent).toBe('boom');
    m.unmount();
  });
});

describe('TraceRunMissingPanel', () => {
  it('offers Retry when a deep-linked trace read fails before any rows arrive', () => {
    const onRetry = vi.fn();
    const m = mount(<TraceRunMissingPanel runId="r9" total={0} loading error="unavailable" onRetry={onRetry} onBack={noop} onClose={noop} />);
    expect(m.container.textContent).toContain('Could not load traces: unavailable');
    expect(m.container.textContent).not.toContain('no trace in this session');
    expect(m.container.textContent).not.toContain('loading');
    act(() => Array.from(m.container.querySelectorAll('button')).find(b => b.textContent === 'Retry')!.click());
    expect(onRetry).toHaveBeenCalledOnce();
    m.unmount();
  });

  it('waits while traces load, then says the run is not here', () => {
    const m = mount(<TraceRunMissingPanel runId="r9" total={2} loading onRetry={noop} onBack={noop} onClose={noop} />);
    expect(m.container.querySelector('h2')!.textContent).toBe('Traces (2)');
    expect(m.container.querySelector('.lens-head-id')!.textContent).toBe('r9');
    expect(m.container.textContent).not.toContain('no trace in this session');
    m.unmount();
    const m2 = mount(<TraceRunMissingPanel runId="r9" total={2} loading={false} onRetry={noop} onBack={noop} onClose={noop} />);
    expect(m2.container.textContent).toContain('no trace in this session');
    m2.unmount();
  });
});

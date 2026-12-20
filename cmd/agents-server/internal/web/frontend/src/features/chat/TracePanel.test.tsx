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
    Label: ({ children, variant }: { children: ReactNode; variant: string }) => <span data-label={variant}>{children}</span>,
    IconButton: ({ 'aria-label': label, onClick }: { 'aria-label'?: string; onClick?: () => void }) => <button type="button" aria-label={label} onClick={onClick} />,
  };
});
vi.mock('@/components/Loading', () => ({ Loading: () => <div>loading</div> }));
vi.mock('@/layout/SidePanel', () => ({
  SidePanel: ({ title, count, children }: { title: string; count?: number; children?: ReactNode }) => <div><h2>{title}{count !== undefined ? ` (${count})` : ''}</h2>{children}</div>,
}));
import { ChatSessionProvider, useDerivedChatTasks, type ChatActions, type ChatSessionState } from '@/features/chat/ChatSessionContext';
import { TraceDrawer, TraceRunPanel, TraceRunMissingPanel, type TraceEventData, type TraceGroupView } from '@/features/chat/TracePanel';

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
  act(() => { root.render(<Harness>{el}</Harness>); });
  return { container, unmount: () => { act(() => root.unmount()); container.remove(); } };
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

describe('TraceDrawer', () => {
  // One row per exchange, carrying what a chain of runs cost in all and how
  // many spans it left; a click opens the exchange by its root run.
  it('lists one row per exchange and opens it on click', () => {
    const opened: string[] = [];
    const m = mount(<TraceDrawer groups={GROUPS} liveRunId="w1" runLabels={LABELS} staleRuns={new Set(['r2'])} onOpen={id => opened.push(id)} onClose={noop} />);
    const rows = Array.from(m.container.querySelectorAll('.trace-row'));
    expect(rows).toHaveLength(2);
    expect(rows[0].querySelector('.trace-row-label')!.textContent).toBe('hello');
    expect(rows[0].querySelector('.trace-row-tokens')!.textContent).toBe('32 tok');
    expect(rows[0].querySelector('.task-status-dot-working')).not.toBeNull(); // live through its wake-up run
    expect(rows[1].querySelector('.trace-ev-tag-error')).not.toBeNull();
    expect(rows[1].querySelector('.trace-run-stale')).not.toBeNull();
    expect(m.container.querySelector('.disclosure')).toBeNull(); // rows open a lens, nothing expands in place
    act(() => { (rows[0] as HTMLElement).click(); });
    expect(opened).toEqual(['r1']);
    m.unmount();
  });

  it('uses the IM question and source while preserving the exchange, queue, and branch markers', () => {
    const onOpen = vi.fn();
    const imLabels = { r1: { title: 'Check the release', meta: 'zzir · Slack · 12:58' } };
    const m = mount(<TraceDrawer groups={GROUPS} liveRunId={null} runLabels={{ r1: '<external source="slack">history', r2: 'ordinary' }}
      imLabels={imLabels} imRuns={{ r1: { status: 'completed' }, w1: { status: 'running' } }}
      staleRuns={new Set(['r1'])} markers={{ w1: [{ label: 'more', text: 'more' }] }} onOpen={onOpen} onClose={noop} />);
    const row = m.container.querySelector<HTMLElement>('.trace-row-im')!;
    expect(row.querySelector('.trace-row-label')?.textContent).toBe(imLabels.r1.title);
    expect(row.querySelector('.trace-row-label')?.getAttribute('title')).toBe(imLabels.r1.title);
    expect(row.querySelector('.trace-row-source')?.textContent).toBe(imLabels.r1.meta);
    expect(row.querySelector('.trace-row-tokens')?.textContent).toBe('32 tok');
    expect(row.querySelector('.task-status-dot-working')).not.toBeNull();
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
    const m = mount(<TraceDrawer groups={[GROUPS[1]]} liveRunId={null} runLabels={LABELS}
      imRuns={{ r2: { status } }} onOpen={noop} onClose={noop} />);
    expect(m.container.querySelector('.trace-ev-tag-error')).toBeNull();
    expect(m.container.querySelector('[data-label]')?.textContent).toBe(label);
    expect(m.container.querySelector('[data-label]')?.getAttribute('data-label')).toBe(variant);
    m.unmount();
  });

  it('flags a failed wake-up even if all recorded spans succeeded', () => {
    const m = mount(<TraceDrawer groups={[GROUPS[0]]} liveRunId={null} runLabels={LABELS}
      imRuns={{ r1: { status: 'completed' }, w1: { status: 'failed' } }} onOpen={noop} onClose={noop} />);
    expect(m.container.querySelector('[data-label="danger"]')?.textContent).toBe('Error');
    m.unmount();
  });
});

describe('TraceRunPanel', () => {
  // The panel header stays the list's; the lens's own head is one row — back,
  // the run id as plain text, the jump to the message — with no label (the
  // message is in the transcript) and no figure (the Traces row has it). The
  // waterfall below has no meta line of its own, and nothing in it is a chevron.
  it('shows the run under a one-row head with back and jump', () => {
    let backs = 0, jumps = 0;
    const m = mount(<TraceRunPanel group={GROUPS[0]} total={2} liveRunId={null} onJump={() => { jumps++; }} onBack={() => { backs++; }} onClose={noop} />);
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
    const m = mount(<TraceRunPanel group={GROUPS[1]} total={2} liveRunId={null} onBack={noop} onClose={noop} />);
    expect(m.container.querySelector('[aria-label="Jump to message"]')).toBeNull();
    expect(m.container.querySelector('.lens-head .trace-ev-tag-error')).not.toBeNull();
    m.unmount();
  });

  it('keeps an IM cancellation in the head and its error detail on the span', () => {
    const m = mount(<TraceRunPanel group={GROUPS[1]} total={2} liveRunId={null}
      imRuns={{ r2: { status: 'cancelled' } }} onBack={noop} onClose={noop} />);
    expect(m.container.querySelector('.lens-head [data-label="secondary"]')?.textContent).toBe('Cancelled');
    expect(m.container.querySelector('.lens-head .trace-ev-tag-error')).toBeNull();
    expect(m.container.querySelector('.trace-span .trace-ev-tag-error')).not.toBeNull();
    act(() => { m.container.querySelector<HTMLElement>('.trace-span')!.click(); });
    expect(m.container.querySelector('.trace-span-error')?.textContent).toBe('boom');
    m.unmount();
  });
});

describe('TraceRunMissingPanel', () => {
  it('waits while traces load, then says the run is not here', () => {
    const m = mount(<TraceRunMissingPanel runId="r9" total={2} loading onBack={noop} onClose={noop} />);
    expect(m.container.querySelector('h2')!.textContent).toBe('Traces (2)');
    expect(m.container.querySelector('.lens-head-id')!.textContent).toBe('r9');
    expect(m.container.textContent).not.toContain('no trace in this session');
    m.unmount();
    const m2 = mount(<TraceRunMissingPanel runId="r9" total={2} loading={false} onBack={noop} onClose={noop} />);
    expect(m2.container.textContent).toContain('no trace in this session');
    m2.unmount();
  });
});

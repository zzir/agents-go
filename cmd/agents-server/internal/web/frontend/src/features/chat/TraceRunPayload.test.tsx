// @vitest-environment jsdom
import { describe, it, expect, beforeAll, afterAll, vi } from 'vitest';
import { act, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';

// Primer ships CSS the node loader cannot import; every Primer piece the trace
// panel names is a plain element here (statics like Select.Option included).
vi.mock('@primer/react', () => {
  // Statics (Select.Option, …) are stubs too; React's own introspection keys
  // (symbols, $$typeof, defaultProps, …) must read as absent.
  const stub = (): unknown => {
    const C = (p: { children?: ReactNode }) => <div>{p.children}</div>;
    return new Proxy(C, {
      get: (t, k) => (k in t ? (t as never)[k] : typeof k === 'string' && /^[A-Z]/.test(k) ? stub() : undefined),
    });
  };
  const names = ['Button', 'Checkbox', 'CounterLabel', 'Dialog', 'Flash', 'IconButton', 'Link', 'SegmentedControl', 'Select', 'SelectPanel', 'Textarea', 'TextInput'];
  return {
    ...Object.fromEntries(names.map(n => [n, stub()])),
    Tooltip: ({ children }: { children: ReactNode }) => children,
    Button: ({ children, onClick }: { children: ReactNode; onClick?: () => void }) => <button type="button" onClick={onClick}>{children}</button>,
  };
});
// The run lens's loading state reaches Primer's experimental bundle, which ships CSS too.
vi.mock('@/components/Loading', () => ({ Loading: () => null }));
import { ChatSessionProvider, useDerivedChatTasks, type ChatActions, type ChatSessionState } from '@/features/chat/ChatSessionContext';
import { TraceDetail, type TraceEventData } from '@/features/chat/TracePanel';
import traceStyles from './trace.css?raw';
import type { TraceMarker } from '@/lib/queuedInputs';

const g = globalThis as Record<string, unknown>;
let savedActEnv: unknown;
beforeAll(() => {
  savedActEnv = g.IS_REACT_ACT_ENVIRONMENT;
  g.IS_REACT_ACT_ENVIRONMENT = true;
  // jsdom lays nothing out: the focused span's scroll-into-view is a no-op.
  Element.prototype.scrollIntoView = () => {};
});
afterAll(() => { if (savedActEnv === undefined) delete g.IS_REACT_ACT_ENVIRONMENT; else g.IS_REACT_ACT_ENVIRONMENT = savedActEnv; });

const noop = () => {};
const resolve = async () => {};
const session: ChatSessionState = { sessionId: 's1', running: false, compacting: false, agentAvatars: {} };

function Harness({ events, loadSpan, markers = [] }: { events: TraceEventData[]; loadSpan: ChatActions['loadSpan']; markers?: TraceMarker[] }) {
  const actions: ChatActions = { openTrace: noop, inspectTask: noop, retryTask: resolve, stopTask: resolve, dismissTask: resolve, loadSpan };
  const tasks = useDerivedChatTasks({});
  return (
    <ChatSessionProvider session={session} actions={actions} tasks={tasks}>
      <TraceDetail segments={[{ runId: 'r1', events }]} markers={markers} isLive={false} />
    </ChatSessionProvider>
  );
}

// A summary row (payload left out) opens on a fetch: the row says it is
// loading, asks once for exactly this span of this run in this session, and
// renders the payload once the parent has swapped the whole span in.
describe('TraceDetail', () => {
  it('only offers to expand a payload-free span while its label is clipped', () => {
    let measure: () => void;
    vi.stubGlobal('ResizeObserver', class {
      constructor(callback: () => void) { measure = callback; }
      observe() {}
      disconnect() {}
    });
    const container = document.createElement('div');
    const root = createRoot(container);
    const load = vi.fn();
    try {
      const event = { name: 'function:a_very_long_function_name', span_id: 's', type: 'function' };
      act(() => root.render(<Harness events={[event]} loadSpan={load} />));
      const row = container.querySelector<HTMLElement>('.trace-span')!;
      const name = row.querySelector('.trace-span-name')!;
      expect(row.hasAttribute('tabindex')).toBe(false);
      Object.defineProperty(name, 'scrollWidth', { value: 240 });
      act(() => measure());
      expect(row.getAttribute('role')).toBe('button');
      act(() => row.click());
      expect(row.getAttribute('aria-expanded')).toBe('true');
      act(() => row.click());
      Object.defineProperty(name, 'clientWidth', { value: 240 });
      act(() => measure());
      expect(row.hasAttribute('tabindex')).toBe(false);
      expect(load).not.toHaveBeenCalled();
    } finally {
      act(() => root.unmount());
      vi.unstubAllGlobals();
    }
  });

  it('keeps the waterfall between the label and duration except in the narrowest panels', () => {
    const container = document.createElement('div');
    const root = createRoot(container);
    const style = document.createElement('style');
    document.head.append(style);
    document.body.append(container);
    const event = {
      name: 'function:' + 'spawn_task'.repeat(15), span_id: 'sp1', type: 'function',
      started_at: '2026-08-19T00:00:00.000Z', ended_at: '2026-08-19T00:00:00.025Z',
      duration: '25ms', data: { input: '{}' },
    };
    try {
      act(() => root.render(<Harness events={[event]} loadSpan={resolve} />));
      const row = container.querySelector<HTMLElement>('.trace-span')!;
      const name = row.querySelector('.trace-span-name')!;
      const track = row.querySelector('.trace-span-track')!;
      expect(track.previousElementSibling).toBe(name.closest('.trace-span-label'));
      expect(track.nextElementSibling?.textContent).toBe('25ms');
      style.textContent = traceStyles;
      expect(getComputedStyle(name).textOverflow).toBe('ellipsis');
      expect(getComputedStyle(track).gridColumn).toBe('auto');
      act(() => row.click());
      expect(getComputedStyle(name).whiteSpace).toBe('normal');
      expect(name.textContent).toBe(event.name.slice('function:'.length));

      // jsdom parses container and media rules but does not perform layout.
      const rules = Array.from(style.sheet!.cssRules);
      const narrow = rules.find(r => r instanceof CSSContainerRule && r.conditionText === 'inspector (width < 360px)');
      expect(narrow).toBeInstanceOf(CSSContainerRule);
      const phone = rules.filter(r => r instanceof CSSMediaRule && r.conditionText === '(max-width: 767px)');
      for (const rule of [narrow, ...phone]) {
        style.textContent += Array.from((rule as CSSGroupingRule).cssRules, r => r.cssText).join('\n');
      }
      expect(getComputedStyle(track).gridColumn).toBe('1 / -1');
      expect(getComputedStyle(row).minHeight).toBe('var(--touch-target)');
    } finally {
      act(() => root.unmount());
      style.remove();
      container.remove();
    }
  });

  it('fetches an opened span\'s payload once and renders it when it lands', async () => {
    const container = document.createElement('div');
    document.body.appendChild(container);
    const root = createRoot(container);
    const summary: TraceEventData = {
      name: 'generation', type: 'generation', span_id: 'sp1',
      started_at: '2026-08-19T00:00:00.000Z', ended_at: '2026-08-19T00:00:01.000Z',
      data: { model: 'm', input_tokens: 5 }, payloadOmitted: true,
    };
    let release: () => void = noop;
    const calls: string[][] = [];
    const loadSpan = (sid: string, runId: string, spanId: string) => {
      calls.push([sid, runId, spanId]);
      return new Promise<void>(res => { release = res; });
    };
    act(() => { root.render(<Harness events={[summary]} loadSpan={loadSpan} />); });
    const row = container.querySelector('.trace-span-clickable') as HTMLElement | null;
    expect(row).not.toBeNull(); // a payload to fetch is details to open
    act(() => { row!.click(); });
    expect(calls).toEqual([['s1', 'r1', 'sp1']]);
    expect(container.textContent).toContain('Loading the payload');
    // The parent swaps the whole span in (what loadSpanPayload does) and the
    // fetch settles: the payload renders, and nothing is asked again.
    const full: TraceEventData = { ...summary, payloadOmitted: false, data: { ...summary.data, input: [{ role: 'user', content: 'the question' }], output: [] } };
    await act(async () => { root.render(<Harness events={[full]} loadSpan={loadSpan} />); release(); });
    expect(container.textContent).not.toContain('Loading the payload');
    expect(container.textContent).toContain('the question');
    expect(calls).toHaveLength(1);
    act(() => { root.unmount(); });
  });

  // A parent's track carries its children's extents as segments over its own
  // dimmed bar, each in the child's color; a leaf's bar stands alone.
  it('overlays a parent\'s bar with its children\'s extents', () => {
    const container = document.createElement('div');
    document.body.appendChild(container);
    const root = createRoot(container);
    const t = (s: number) => new Date(Date.UTC(2026, 7, 19, 0, 0, s)).toISOString();
    const events: TraceEventData[] = [
      { name: 'a', type: 'agent', span_id: 'p', started_at: t(0), ended_at: t(100) },
      { name: 'a', type: 'generation', span_id: 'c1', parent_id: 'p', started_at: t(0), ended_at: t(10) },
      { name: 'function:ls', type: 'function', span_id: 'c2', parent_id: 'p', started_at: t(50), ended_at: t(51), error: 'boom' },
      { name: 'function:cat', type: 'function', span_id: 'c3', parent_id: 'p', started_at: t(80), ended_at: t(80.2) },
    ];
    act(() => { root.render(<Harness events={events} loadSpan={resolve} />); });
    const tracks = container.querySelectorAll('.trace-span-track');
    expect(tracks).toHaveLength(4);
    expect(tracks[0].querySelector('.trace-span-bar')!.className).toContain('covered');
    const segs = Array.from(tracks[0].querySelectorAll('.trace-span-seg')) as HTMLElement[];
    expect(segs.map(g => [g.style.left, g.style.width])).toEqual([['0%', '10%'], ['50%', '1%'], ['80%', '']]);
    expect(segs[1].getAttribute('style')).toContain('var(--fgColor-danger)');
    // Under 1% of the range: a tick, on the parent's strip and on its own row.
    expect(segs.map(g => g.classList.contains('tick'))).toEqual([false, false, true]);
    expect(tracks[3].querySelector('.trace-span-bar')!.className).toContain('tick');
    expect(tracks[1].querySelector('.trace-span-bar')!.className).not.toContain('covered');
    expect(tracks[1].querySelectorAll('.trace-span-seg')).toHaveLength(0);
    act(() => { root.unmount(); });
  });

  // A run that paused and went on (an approval's resume restarts the loop
  // under the same run id) renders each stretch on its own timeline, the later
  // one headed by the length of the pause, a before-run compaction going with
  // the agent after it; a handoff's agents stay on one timeline.
  it('gives a resumed run\'s stretches their own timelines', () => {
    const container = document.createElement('div');
    document.body.appendChild(container);
    const root = createRoot(container);
    const t = (s: number) => new Date(Date.UTC(2026, 8, 8, 0, 0, s)).toISOString();
    const events: TraceEventData[] = [
      { name: 'a', type: 'agent', span_id: 'a1', started_at: t(0), ended_at: t(2) },
      { name: 'a', type: 'generation', span_id: 'g1', parent_id: 'a1', started_at: t(0), ended_at: t(2) },
      { name: 'compaction', type: 'compaction', span_id: 'c1', started_at: t(134), ended_at: t(135) },
      { name: 'a', type: 'agent', span_id: 'a2', started_at: t(135), ended_at: t(137) },
      { name: 'function:memory_write', type: 'function', span_id: 'f1', parent_id: 'a2', started_at: t(135), ended_at: t(136) },
      { name: 'transfer_to_b', type: 'handoff', span_id: 'h1', parent_id: 'a2', started_at: t(136), ended_at: t(137) },
      { name: 'b', type: 'agent', span_id: 'a3', started_at: t(137), ended_at: t(140) },
    ];
    act(() => { root.render(<Harness events={events} loadSpan={resolve} />); });
    const segs = container.querySelectorAll('.trace-run-segment');
    expect(segs).toHaveLength(2);
    expect(segs[0].querySelector('.trace-segment-label')).toBeNull();
    expect((segs[0].querySelector('.trace-span-bar') as HTMLElement).style.width).toBe('100%');
    expect(segs[1].querySelector('.trace-segment-label')!.textContent).toBe('2m12s later');
    const lefts = Array.from(segs[1].querySelectorAll('.trace-span-bar')).map(b => (b as HTMLElement).style.left);
    expect(lefts).toEqual(['0%', '16.67%', '16.67%', '33.33%', '50%']);
    act(() => { root.unmount(); });
  });

  // A user message's pictures show on its line, resolved through the span's
  // attachments; the stored reference itself never reaches the page.
  it('shows the images a span\'s input carries', () => {
    const container = document.createElement('div');
    document.body.appendChild(container);
    const root = createRoot(container);
    const gen: TraceEventData = {
      name: 'generation', type: 'generation', span_id: 'g1',
      started_at: '2026-09-09T00:00:00.000Z', ended_at: '2026-09-09T00:00:01.000Z',
      data: {
        model: 'm', input_tokens: 5, cached_tokens: 3,
        input: [{ type: 'message', role: 'user', content: [
          { type: 'input_text', text: 'what is this' }, { type: 'input_image', image_url: 'agents-attachment:att1' },
        ] }],
        output: [],
      },
      attachments: [{ id: 'att1', url: 'https://cdn.example/a.png' }],
    };
    act(() => { root.render(<Harness events={[gen]} loadSpan={resolve} />); });
    expect(container.querySelector('.trace-ev-tokens-cached')?.getAttribute('title')).toBe('3 cached input tokens');
    act(() => { (container.querySelector('.trace-span-clickable') as HTMLElement).click(); });
    expect(container.querySelector('img.trace-payload-thumb')?.getAttribute('src')).toBe('https://cdn.example/a.png');
    act(() => container.querySelector<HTMLElement>('.trace-payload-line')!.click());
    expect(container.querySelector('button[aria-label="Zoom image 1"] img')?.getAttribute('src')).toBe('https://cdn.example/a.png');
    expect(container.textContent).toContain('what is this');
    expect(container.textContent).not.toContain('agents-attachment:');
    act(() => { root.unmount(); });
  });

  // A run whose loop failed says so on its meta line, and a stretch after a
  // pause for approval is headed by how long the approval took.
  it('marks a failed run and names the pause a resume waited through', () => {
    const container = document.createElement('div');
    document.body.appendChild(container);
    const root = createRoot(container);
    const t = (s: number) => new Date(Date.UTC(2026, 8, 9, 0, 0, s)).toISOString();
    const events: TraceEventData[] = [
      { name: 'a', type: 'agent', span_id: 'a1', started_at: t(0), ended_at: t(2), data: { ended_by: 'interruption', pending_tools: ['exec_command'] } },
      { name: 'a', type: 'agent', span_id: 'a2', started_at: t(134), ended_at: t(137), error: 'boom' },
    ];
    act(() => { root.render(<Harness events={events} loadSpan={resolve} />); });
    // The failed row's tag; the run's own is the lens head's, not the waterfall's.
    expect(container.querySelectorAll('.trace-span-failure')).toHaveLength(1);
    expect(container.querySelector('[title="awaiting approval: exec_command"]')?.textContent).toBe('paused');
    const segs = container.querySelectorAll('.trace-run-segment');
    expect(segs).toHaveLength(2);
    expect(segs[1].querySelector('.trace-segment-label')!.textContent).toBe('waited 2m12s for approval');
    act(() => { root.unmount(); });
  });

  // A function's mcp child is the same call's transport: hidden until the row
  // opens, absent from the bar's overlay, hinted by "mcp" after the name. Only
  // the agent row carries a type tag; the icon says it for the rest.
  it('folds a function\'s mcp transport row until the row opens', () => {
    const container = document.createElement('div');
    document.body.appendChild(container);
    const root = createRoot(container);
    const t = (s: number) => new Date(Date.UTC(2026, 8, 8, 0, 0, s)).toISOString();
    const events: TraceEventData[] = [
      { name: 'a', type: 'agent', span_id: 'a1', started_at: t(0), ended_at: t(10) },
      { name: 'function:search', type: 'function', span_id: 'f1', parent_id: 'a1', started_at: t(1), ended_at: t(3), data: { input: '{}', output: 'ok' } },
      { name: 'mcp.call_tool', type: 'mcp', span_id: 'm1', parent_id: 'f1', started_at: t(1), ended_at: t(3) },
    ];
    act(() => { root.render(<Harness events={events} loadSpan={resolve} />); });
    const names = () => Array.from(container.querySelectorAll('.trace-span-name')).map(n => n.textContent);
    expect(names()).toEqual(['a', 'search']);
    const fn = container.querySelectorAll('.trace-span')[1] as HTMLElement;
    expect(fn.textContent).toContain('mcp');
    expect(fn.querySelectorAll('.trace-span-seg')).toHaveLength(0);
    act(() => { fn.click(); });
    expect(names()).toEqual(['a', 'search', 'mcp.call_tool']);
    expect(Array.from(container.querySelectorAll('.trace-ev-tag-span')).map(e => e.textContent)).toEqual(['agent']);
    act(() => { root.unmount(); });
  });

  it('says so when the payload cannot be fetched', async () => {
    const container = document.createElement('div');
    document.body.appendChild(container);
    const root = createRoot(container);
    const summary: TraceEventData = { name: 'function:ls', type: 'function', span_id: 'sp2', payloadOmitted: true };
    const loadSpan = () => Promise.reject(new Error('not found'));
    act(() => { root.render(<Harness events={[summary]} loadSpan={loadSpan} />); });
    await act(async () => { (container.querySelector('.trace-span-clickable') as HTMLElement).click(); });
    expect(container.textContent).toContain('not stored yet');
    act(() => { root.unmount(); });
  });

  it('can retry a completed span without closing it or hiding its failure', async () => {
    const container = document.createElement('div');
    const root = createRoot(container);
    const summary: TraceEventData = { name: 'function:check', type: 'function', span_id: 'sp2', payloadOmitted: true,
      ended_at: '2026-09-09T00:00:01.000Z', error: 'The check failed' };
    const loadSpan = vi.fn().mockRejectedValueOnce(new Error('timeout')).mockResolvedValueOnce(undefined);
    act(() => { root.render(<Harness events={[summary]} loadSpan={loadSpan} />); });
    await act(async () => { container.querySelector<HTMLElement>('.trace-span')!.click(); });
    expect(container.textContent).toContain('Could not load the payload: timeout');
    expect(container.textContent).not.toContain('not stored yet');
    await act(async () => { container.querySelector('button')!.click(); });
    expect(loadSpan).toHaveBeenCalledTimes(2);
    expect(container.querySelector('.trace-span')?.getAttribute('aria-expanded')).toBe('true');
    expect(container.querySelector('.trace-span-error')?.textContent).toBe(summary.error);
    act(() => root.unmount());
  });

  it('keeps model changes and incomplete status visible above metrics and optional IDs', () => {
    const container = document.createElement('div');
    const root = createRoot(container);
    const data = {
      model: 'alias', model_used: 'actual', input: [], status: 'incomplete', incomplete_reason: 'length', fallback_index: 0,
      time_to_first_token_ms: 0, cached_tokens: 21452, cache_write_tokens: 0, reasoning_tokens: 4096,
      request_id: 'req_1', previous_response_id: 'resp_2', conversation_id: 'conv_3',
    };
    const generation = { name: 'generation', type: 'generation', span_id: 'sp', data };
    act(() => root.render(<Harness events={[generation]} loadSpan={resolve} />));
    act(() => container.querySelector<HTMLElement>('.trace-span')!.click());
    const heading = container.querySelector('.trace-payload-heading')!;
    expect(heading.querySelector('strong')?.textContent).toBe('alias → actual');
    expect(heading.textContent).toContain('incomplete (length)');
    expect(heading.textContent).toContain('Fallback #0');
    expect(Array.from(container.querySelectorAll('.trace-metrics dt'), el => el.textContent)).toEqual([
      'TTFT', 'Cached', 'Cache write', 'Reasoning',
    ]);
    expect(Array.from(container.querySelectorAll('.trace-metrics dd'), el => el.textContent)).toEqual([
      '0 ms', (21452).toLocaleString(), '0', (4096).toLocaleString(),
    ]);
    const toggle = container.querySelector<HTMLButtonElement>('.trace-identifiers button')!;
    expect(toggle.textContent).toBe('Identifiers (3)');
    expect(toggle.getAttribute('aria-expanded')).toBe('false');
    expect(container.textContent).not.toContain(data.request_id);
    act(() => toggle.click());
    expect(toggle.getAttribute('aria-expanded')).toBe('true');
    expect(Array.from(container.querySelectorAll('.trace-identifiers dd'), el => el.textContent)).toEqual([
      data.request_id, data.previous_response_id, data.conversation_id,
    ]);
    act(() => toggle.click());
    expect(container.textContent).not.toContain(data.request_id);
    expect(container.querySelector('.trace-span')?.getAttribute('aria-expanded')).toBe('true');
    act(() => root.unmount());
  });

  it('opens full string payloads from the keyboard and shows the metadata and token counts', () => {
    const container = document.createElement('div');
    const root = createRoot(container);
    const input = 'question '.repeat(80);
    const output = 'answer '.repeat(80);
    const data = { input, output, model: 'long-model-name', request_id: 'x'.repeat(120), input_tokens: 51345, output_tokens: 4512 };
    const generation = { name: 'generation', type: 'generation', span_id: 'sp3', data };
    act(() => { root.render(<Harness events={[generation]} loadSpan={resolve} />); });
    const row = container.querySelector<HTMLElement>('.trace-span')!;
    expect(row.textContent).toContain((51345).toLocaleString());
    expect(row.textContent).toContain((4512).toLocaleString());
    act(() => { row.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })); });
    expect(container.querySelector('.trace-payload-heading')?.textContent).toBe(data.model);
    expect(container.querySelector('.trace-metrics')).toBeNull();
    act(() => container.querySelector<HTMLButtonElement>('.trace-identifiers button')!.click());
    expect(container.querySelector('.trace-identifiers code')?.textContent).toBe(data.request_id);
    const lines = container.querySelectorAll('.trace-payload-line');
    expect(lines).toHaveLength(2);
    act(() => { lines.forEach(line => line.dispatchEvent(new KeyboardEvent('keydown', { key: ' ', bubbles: true }))); });
    expect(Array.from(container.querySelectorAll('.trace-payload-full')).map(e => e.textContent)).toEqual([input, output]);
    act(() => root.unmount());
  });

  // A queued input the run read mid-way is a row between the spans it fell
  // between, its tick where it landed on the time axis; the lens head, not the
  // waterfall, counts it.
  it('places a queued input between the spans it was read between', () => {
    const container = document.createElement('div');
    document.body.appendChild(container);
    const root = createRoot(container);
    const t = (s: number) => new Date(Date.UTC(2026, 7, 19, 0, 0, s)).toISOString();
    const at = (s: number) => Date.UTC(2026, 7, 19, 0, 0, s);
    const events: TraceEventData[] = [
      { name: 'a', type: 'agent', span_id: 'p', started_at: t(0), ended_at: t(100) },
      { name: 'a', type: 'generation', span_id: 'g1', parent_id: 'p', started_at: t(0), ended_at: t(10) },
      { name: 'a', type: 'generation', span_id: 'g2', parent_id: 'p', started_at: t(60), ended_at: t(70) },
    ];
    act(() => { root.render(<Harness events={events} loadSpan={resolve} markers={[{ at: at(50), label: 'also add a test', text: 'also add a test' }]} />); });
    const rows = Array.from(container.querySelectorAll('.trace-span')) as HTMLElement[];
    const names = rows.map(r => r.querySelector('.trace-span-name')?.textContent);
    // Under the agent root, between the generation it followed and the one
    // that read it.
    expect(names).toEqual(['a', 'a', 'Queued input', 'a']);
    const marker = rows.find(r => r.classList.contains('trace-marker'))!;
    // The text is a payload: shown once the row is opened, like a span's.
    expect(marker.textContent).not.toContain('also add a test');
    act(() => { marker.click(); });
    expect(container.textContent).toContain('also add a test');
    expect((marker.querySelector('.trace-marker-tick') as HTMLElement).style.left).toBe('50%');
    act(() => { root.unmount(); });
  });
});

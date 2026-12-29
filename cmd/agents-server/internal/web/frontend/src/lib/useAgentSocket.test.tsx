// @vitest-environment jsdom
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { imMessages } from './imMessages';

vi.mock('@/lib/apiCache', async importOriginal => ({ ...(await importOriginal<typeof import('@/lib/apiCache')>()), invalidate: vi.fn() }));
const apiMock = vi.hoisted(() => ({
  sessions: {
    messagePage: vi.fn<(_: string, cursor?: { before?: string; after?: string }) => Promise<{
      entries: unknown[]; after: string; before?: string; reset?: boolean;
    }>>(),
    messages: vi.fn(async (_sid: string) => [] as unknown[]),
    approvals: vi.fn(async (_sid: string) => [] as unknown[]),
    tasks: vi.fn(async (_sid: string) => [] as unknown[]),
    traces: vi.fn(async (_sid: string, _o?: unknown) => [] as unknown[]),
    traceSpan: vi.fn(),
  },
}));
vi.mock('@/lib/api', () => ({ api: apiMock, getToken: () => 'tok', clearToken: vi.fn() }));
vi.mock('@/lib/composer', () => ({ putBackInComposer: vi.fn() }));
vi.mock('@/lib/toast', () => ({ toast: { error: vi.fn(), info: vi.fn(), success: vi.fn() } }));

import { invalidate } from '@/lib/apiCache';
import { SESSION_LISTS } from '@/lib/sessionPages';
import { putBackInComposer } from '@/lib/composer';
import { draftsFor } from '@/lib/drafts';
import { toast } from '@/lib/toast';
import { EV, ERR } from '@/lib/protocol';
import { useAgentSocket, type SessionEvents } from '@/lib/useAgentSocket';
import { useSessionState, defaultSS, type SessionState } from '@/lib/useSessionState';
import { findToolCall, type TurnEntry } from '@/lib/timeline';

// The socket the hook opens: the test drives open/auth/events/drop by hand.
class FakeSocket {
  static instances: FakeSocket[] = [];
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSED = 3;
  readyState = 0;
  sent: Array<{ type: string; payload?: unknown }> = [];
  onopen: (() => void) | null = null;
  onmessage: ((e: { data: string }) => void) | null = null;
  onclose: (() => void) | null = null;
  onerror: (() => void) | null = null;
  constructor() { FakeSocket.instances.push(this); }
  send(data: string) { this.sent.push(JSON.parse(data)); }
  close() { this.readyState = FakeSocket.CLOSED; }
  // Opens and authenticates in one step.
  up() { this.readyState = FakeSocket.OPEN; this.onopen?.(); this.receive(EV.authOk); }
  receive(type: string, payload?: unknown) { this.onmessage?.({ data: JSON.stringify({ type, payload }) }); }
  drop() { this.readyState = FakeSocket.CLOSED; this.onclose?.(); }
  sentOf(type: string) { return this.sent.filter(m => m.type === type).map(m => m.payload); }
}

const g = globalThis as Record<string, unknown>;
let savedActEnv: unknown;
let savedWS: unknown;
let savedRAF: unknown;
beforeAll(() => {
  savedActEnv = g.IS_REACT_ACT_ENVIRONMENT; g.IS_REACT_ACT_ENVIRONMENT = true;
  savedWS = g.WebSocket; g.WebSocket = FakeSocket;
  // Delta frames flush synchronously, so an assertion reads state right after
  // an event; the id is 0 so the hook never thinks a frame is still pending.
  savedRAF = g.requestAnimationFrame; g.requestAnimationFrame = (cb: FrameRequestCallback) => { cb(0); return 0; };
});
afterAll(() => {
  if (savedActEnv === undefined) delete g.IS_REACT_ACT_ENVIRONMENT; else g.IS_REACT_ACT_ENVIRONMENT = savedActEnv;
  g.WebSocket = savedWS; g.requestAnimationFrame = savedRAF;
});

let visibility: DocumentVisibilityState = 'visible';
beforeEach(() => {
  FakeSocket.instances = [];
  visibility = 'visible';
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => visibility });
  vi.mocked(invalidate).mockClear();
  vi.mocked(putBackInComposer).mockClear();
  vi.mocked(toast.error).mockClear();
  for (const fn of Object.values(apiMock.sessions)) fn.mockClear();
  apiMock.sessions.messages.mockImplementation(async () => []);
  apiMock.sessions.messagePage.mockImplementation(async sid => ({
    entries: await apiMock.sessions.messages(sid), after: 'current', reset: true,
  }));
});
afterEach(() => { vi.useRealTimers(); });

const drafts = draftsFor('u1');
const S1 = 's1'; const S2 = 's2'; const RUN = 'run-1';
const userRow = (sid: string, text: string) => ({ id: sid + '-u', run_id: RUN, kind: 'item', role: 'user', content: text, entry_id: sid + '-e' });

// Mounts the hook against a plain store; `events` is what the app would pass.
async function mount(active: () => string | null) {
  const store: Record<string, SessionState> = {};
  const updateSS = vi.fn((sid: string, fn: (s: SessionState) => SessionState) => {
    const cur = store[sid] || defaultSS();
    const next = fn(cur);
    if (next !== cur) store[sid] = next;
  });
  const events: SessionEvents = { activeSession: active, onDetailsChanged: vi.fn(), onTitleUpdated: vi.fn(), onWorkspaceBound: vi.fn(), onStatus: vi.fn() };
  let hook!: ReturnType<typeof useAgentSocket>;
  const getSession = (sid: string | null) => (sid && store[sid]) || defaultSS();
  function Probe() { hook = useAgentSocket({ updateSS, getSession, onEvict: vi.fn() }, events, drafts); return null; }
  const root = createRoot(document.createElement('div'));
  await act(async () => { root.render(<Probe />); });
  const sock = () => FakeSocket.instances[FakeSocket.instances.length - 1];
  await act(async () => { sock().up(); });
  return {
    store, events, sock, updateSS,
    hook: () => hook,
    render: () => act(async () => root.render(<Probe />)),
    // Drops the socket and lets the client reconnect; the new socket comes up authenticated.
    reconnect: async () => {
      vi.useFakeTimers();
      await act(async () => { sock().drop(); });
      await act(async () => { vi.advanceTimersByTime(1000); });
      vi.useRealTimers();
      await act(async () => { sock().up(); });
    },
    unmount: () => act(async () => { root.unmount(); }),
  };
}

const textParts = (s: SessionState | undefined) =>
  (s?.messages || []).filter(m => m.role === 'turn').flatMap(m => (m as TurnEntry).parts.filter(p => p.type === 'text').map(p => (p as { content: string }).content));

it('renders only the selected snapshot while preserving background output for navigation', async () => {
  let sessions!: ReturnType<typeof useSessionState>;
  let renders = 0;
  function Probe({ sid }: { sid: string | null }) {
    sessions = useSessionState(sid);
    renders++;
    return <div>{sessions.currentSS.streaming}</div>;
  }
  const host = document.createElement('div');
  const root = createRoot(host);
  const select = (sid: string | null) => act(() => root.render(<Probe sid={sid} />));
  const append = () => act(() => sessions.updateSS(S2, s => ({ ...s, streaming: s.streaming + 'x' })));
  select(S1);
  const initial = renders;
  for (let frame = 0; frame < 20; frame++) append();
  expect(renders).toBe(initial);
  select(S2);
  expect(host.textContent).toBe('x'.repeat(20));
  append();
  expect(host.textContent).toBe('x'.repeat(21));
  select(null);
  const hub = renders;
  append();
  expect(renders).toBe(hub);
  select(S2);
  expect(host.textContent).toBe('x'.repeat(22));
  act(() => sessions.removeSession(S2));
  expect(host.textContent).toBe('');
  act(() => root.unmount());
});

it('bounds background completions without dropping live work, queues, decisions or branch fences', async () => {
  const root = createRoot(document.createElement('div'));
  let state!: ReturnType<typeof useSessionState>;
  function Probe() { state = useSessionState('selected'); return null; }
  await act(async () => root.render(<Probe />));
  act(() => {
    const put = (sid: string, patch: Partial<SessionState>) => state.updateSS(sid, s => ({ ...s, loaded: true, ...patch }));
    put('selected', {});
    put('live', { running: true, liveRunId: RUN, streaming: 'partial' });
    put('queue', { queued: [{ clientMsgId: 'msg', runId: RUN, text: 'unread', queue: 'steer' }] });
    put('branch', { branchPending: { leaf: 'other' } });
    put('blocked', { messages: [{ role: 'turn', parts: [{ type: 'error', content: 'blocked', code: ERR.guardrailTripwire }] }] });
    put('task', { tasks: { t: { taskId: 't', label: 'worker', status: 'input_required' } } });
    put('pause', { messages: [{ role: 'turn', parts: [{ type: 'tools', toolCalls: [{
      tool_call_id: 'c', tool_name: 'exec_command', arguments: '{}', status: null, needs_approval: true, output: null,
    }] }] }] });
    for (let i = 0; i < 50; i++) put('done-' + i, {});
  });
  for (const id of ['selected', 'live', 'queue', 'task', 'branch', 'pause', 'blocked', 'done-49']) {
    expect(state.getSession(id).loaded, id).toBe(true);
  }
  expect(state.getSession('done-0').loaded).toBe(false);
  await act(async () => root.unmount());
});

it('keeps eight idle conversations, fences stale pages and restores evicted history on demand', async () => {
  const root = createRoot(document.createElement('div'));
  let state!: ReturnType<typeof useSessionState>;
  let socket!: ReturnType<typeof useAgentSocket>;
  function Probe({ sid }: { sid: string }) {
    state = useSessionState(sid);
    socket = useAgentSocket(state, {
      activeSession: () => sid, onTitleUpdated: vi.fn(), onWorkspaceBound: vi.fn(), onStatus: vi.fn(),
    }, drafts);
    return null;
  }
  const visit = async (sid: string) => {
    await act(async () => root.render(<Probe sid={sid} />));
    await act(async () => socket.loadSession(sid));
  };
  const { messagePage, tasks, traces } = apiMock.sessions;
  messagePage.mockImplementation(async sid => ({
    entries: Array.from({ length: 50 }, (_, i) => userRow(sid + i, 'x'.repeat(1024))),
    before: 'older', after: 'latest',
  }));
  let finish!: () => void;
  try {
    drafts.saveDraft('chat-0', 'unsent');
    traces.mockResolvedValueOnce([{ kind: 'span', run_id: RUN, span_id: 'span', data: '{"input":"expanded"}' }]);
    tasks.mockResolvedValueOnce([{ task_id: 'done', status: 'completed', attempt: 1 }]);
    await visit('chat-0');
    expect(state.currentSS.traceRuns[RUN]).toHaveLength(1);
    expect(state.currentSS.tasks.done.status).toBe('completed');
    messagePage.mockImplementationOnce(() => new Promise(resolve => {
      finish = () => resolve({ entries: [userRow('late', 'stale')], after: 'stale' });
    }));
    act(() => { void socket.loadEarlier('chat-0'); });
    const ids = Array.from({ length: 100 }, (_, i) => 'chat-' + i);
    for (const sid of ids.slice(1)) await visit(sid);
    const cached = ids.map(state.getSession);
    expect(cached.reduce((n, s) => n + s.entries.length, 0)).toBe(450);
    expect(cached.reduce((n, s) => n + s.messages.length, 0)).toBe(450);
    expect(cached[0]).toEqual(defaultSS());
    await visit('chat-92');
    await visit('chat-0');
    expect(state.getSession('chat-91')).toEqual(defaultSS());
    expect(state.getSession('chat-92').loaded).toBe(true);
    for (const read of [messagePage, tasks, traces]) {
      expect(read.mock.calls.filter(([id]) => id === 'chat-92')).toHaveLength(1);
    }
    expect(messagePage).toHaveBeenLastCalledWith('chat-0', undefined);
    expect(tasks).toHaveBeenCalledTimes(101);
    expect(traces).toHaveBeenCalledTimes(101);
    await act(async () => finish());
    expect(state.currentSS.entries).toHaveLength(50);
    expect(drafts.loadDraft('chat-0')).toBe('unsent');
  } finally {
    drafts.clearDraft('chat-0');
    await act(async () => root.unmount());
  }
});

describe('useAgentSocket reconnect', () => {
  it('re-reads the open session, forgets the others until their next select, and relists the sidebar', async () => {
    apiMock.sessions.messages.mockImplementation(async (sid: string) => [userRow(sid, 'before')]);
    const t = await mount(() => S1);
    await act(async () => { await t.hook().loadSession(S1); await t.hook().loadSession(S2); });
    expect(apiMock.sessions.messages.mock.calls.map(c => c[0])).toEqual([S1, S2]);
    expect(t.store[S1].messages).toHaveLength(1);
    // A second load of a loaded session is a no-op.
    await act(async () => { await t.hook().loadSession(S1); });
    expect(apiMock.sessions.messages).toHaveBeenCalledTimes(2);

    apiMock.sessions.messages.mockImplementation(async (sid: string) => [userRow(sid, 'before'), { ...userRow(sid, 'while away'), id: sid + '-u2', run_id: 'run-2' }]);
    await t.reconnect();
    // The open conversation was re-read at once; the other was not.
    expect(apiMock.sessions.messages.mock.calls.slice(2).map(c => c[0])).toEqual([S1]);
    expect(t.store[S1].messages.map(m => (m as { content?: string }).content)).toEqual(['before', 'while away']);
    expect(vi.mocked(invalidate)).toHaveBeenCalledWith(SESSION_LISTS);
    // The other one refetches on its next select instead of serving its stale copy.
    await act(async () => { await t.hook().loadSession(S2); });
    expect(apiMock.sessions.messages.mock.calls.slice(3).map(c => c[0])).toEqual([S2]);
    expect(t.store[S2].messages).toHaveLength(2);
    await t.unmount();
  });

  it('keeps the live turn across the re-read and re-subscribes its run', async () => {
    apiMock.sessions.messages.mockImplementation(async (sid: string) => [userRow(sid, 'q')]);
    const t = await mount(() => S1);
    await act(async () => { await t.hook().loadSession(S1); });
    await act(async () => {
      t.sock().receive(EV.runStarted, { session_id: S1, run_id: RUN, input: 'q' });
      t.sock().receive(EV.runMessage, { run_id: RUN, text: 'partial', item_id: 'm1' });
    });
    expect(textParts(t.store[S1])).toEqual(['partial']);
    await t.reconnect();
    expect(t.sock().sentOf(EV.runSubscribe)).toEqual([{ run_id: RUN }]);
    expect(t.store[S1].running).toBe(true);
    expect(textParts(t.store[S1])).toEqual(['partial']);
    await t.unmount();
  });

  it.each(['output', 'expired', 'error', 'cancel'])('keeps the new run live when the previous subscription ends (%s)', async ending => {
    const t = await mount(() => S1);
    const first = { session_id: S1, run_id: RUN, input: 'first' };
    t.sock().receive(EV.runStarted, first);
    for (const text of ['read', 'unread']) {
      t.hook().queueInput(S1, { runId: RUN, clientMsgId: text, text, queue: 'steer' });
    }
    await t.reconnect();
    expect(t.sock().sentOf(EV.runSubscribe)).toEqual([{ run_id: RUN }]);
    // The server attaches the new run before the old subscription answers.
    t.sock().receive(EV.runStarted, { session_id: S1, run_id: 'next', input: 'second' });
    t.sock().receive(EV.runStep, { run_id: 'next', delta: 'writing' });
    const current = t.store[S1].messages;
    if (ending === 'expired') {
      t.sock().receive(EV.runError, { run_id: RUN, code: ERR.runNotFound });
    } else {
      t.sock().receive(EV.runStarted, first);
      t.sock().receive(EV.runInjected, { run_id: RUN, input: 'read', index: 1 });
      t.sock().receive(EV.runStep, { run_id: RUN, delta: 'old' });
      t.sock().receive(EV.runMessage, { run_id: RUN, text: 'old' });
      t.sock().receive(EV.runInterrupted, { run_id: RUN });
      const event = ending === 'output' ? EV.runOutput : ending === 'error' ? EV.runError : EV.runCancelled;
      t.sock().receive(event, { run_id: RUN, message: 'old error', final_output: 'old answer' });
    }
    expect(t.store[S1]).toMatchObject({ running: true, liveRunId: 'next', streaming: 'writing', queued: [] });
    expect(t.store[S1].messages).toBe(current);
    expect(t.hook().sessionRunRef.current[S1]).toBe('next');
    expect(putBackInComposer).toHaveBeenCalledExactlyOnceWith(drafts, S1, ending === 'expired' ? 'read\nunread' : 'unread');
    await t.unmount();
  });

  it.each(['cold open', 'route change'])('hydrates a hidden %s on return before the socket reconnects', async mode => {
    let active = S1;
    if (mode === 'cold open') visibility = 'hidden';
    const t = await mount(() => active);
    vi.useFakeTimers();
    await act(async () => t.sock().drop());
    if (mode === 'route change') {
      visibility = 'hidden';
      active = S2;
      await t.render();
    }
    expect(apiMock.sessions.messages).not.toHaveBeenCalled();
    visibility = 'visible';
    await act(async () => { document.dispatchEvent(new Event('visibilitychange')); });
    expect(t.events.onDetailsChanged).toHaveBeenCalledOnce();
    expect(apiMock.sessions.messages).toHaveBeenCalledExactlyOnceWith(active);
    await t.unmount();
  });

  it('defers the re-read of a reconnect while hidden to the next visible moment', async () => {
    const t = await mount(() => S1);
    await act(async () => { await t.hook().loadSession(S1); });
    visibility = 'hidden';
    vi.mocked(invalidate).mockClear();
    vi.mocked(t.events.onStatus).mockClear();
    await t.reconnect();
    expect(apiMock.sessions.messages).toHaveBeenCalledTimes(1);
    // The sidebar is relisted at once: the title's count is read by exactly
    // the person who is not looking at this tab.
    expect(invalidate).toHaveBeenCalledWith(SESSION_LISTS);
    expect(t.events.onStatus).toHaveBeenCalledWith(null);
    visibility = 'visible';
    await act(async () => { document.dispatchEvent(new Event('visibilitychange')); });
    expect(apiMock.sessions.messages).toHaveBeenCalledTimes(2);
    // Once repaired, a later visibility flip does nothing.
    await act(async () => { document.dispatchEvent(new Event('visibilitychange')); });
    expect(apiMock.sessions.messages).toHaveBeenCalledTimes(2);
    await t.unmount();
  });
});

describe('visible conversation reads', () => {
  const { messages, approvals, tasks, traces } = apiMock.sessions;
  const reads = () => [messages, approvals, tasks, traces].map(fn => fn.mock.calls.map(([sid]) => sid));
  const task = { task_id: 'task', parent_session_id: S2, kind: 'workflow', attempt: 1 };
  const pause = { task_id: task.task_id, run_id: 'child', tool_calls: [
    { tool_call_id: 'call', tool_name: 'run', approval_id: 'old' },
  ] };

  it('waits for the committed IM reply after a terminal tool and retains the tool details', async () => {
    const t = await mount(() => S1);
    const ws = t.sock();
    ws.receive(EV.runStarted, { session_id: S2, run_id: RUN, origin: 'im', source: 'slack', destination: 'thread', input: 'go' });
    ws.receive(EV.runToolCall, { run_id: RUN, tool_call_id: 'post', tool_name: 'reply_to_chat', arguments: '{}' });
    ws.receive(EV.runToolResult, { run_id: RUN, tool_call_id: 'post', output: 'tool result' });
    ws.receive(EV.runOutput, { run_id: RUN, final_output: 'not yet committed' });
    const rows = t.store[S2].messages;
    expect(findToolCall(rows, 'post')?.output).toBe('tool result');
    expect(rows.some(m => m.role === 'turn' && m.parts.some(p => p.type === 'text'))).toBe(false);
    ws.receive(EV.runStarted, { session_id: S2, run_id: 'local', origin: 'im', source: 'workbench', destination: 'local', input: 'go' });
    ws.receive(EV.runOutput, { run_id: 'local', final_output: 'Workbench answer' });
    expect(t.store[S2].messages).toContainEqual(expect.objectContaining({ role: 'turn', parts: [{ type: 'text', content: 'Workbench answer' }] }));
    await t.unmount();
  });

  it('folds background status, approval and queued input events without fetching history until selected', async () => {
    let active = S2;
    const t = await mount(() => active);
    await t.hook().loadSession(S2);
    active = S1;
    t.sock().receive(EV.runStarted, { session_id: S2, run_id: RUN, input: 'start' });
    t.hook().queueInput(S2, { runId: RUN, clientMsgId: 'unread', text: 'keep me', queue: 'steer' });
    t.sock().receive(EV.runOutput, { run_id: RUN, final_output: 'done' });
    expect(putBackInComposer).toHaveBeenCalledWith(drafts, S2, 'keep me');
    t.sock().receive(EV.taskUpdated, { ...task, status: 'input_required', pending_call_id: 'call',
      pending_run_id: 'child', pending_approval_id: 'new' });
    const status = { session_id: S2, status: 'requires_action', pending_count: 1 };
    t.sock().receive(EV.sessionStatus, status);
    expect(t.events.onStatus).toHaveBeenCalledWith(status);
    expect(t.store[S2].tasks.task.pendingDecision).toEqual({ run_id: 'child', approval_id: 'new' });
    expect(invalidate).toHaveBeenCalledWith('workflow-runs');
    expect(reads()).toEqual(Array(4).fill([S2]));

    active = S2;
    messages.mockResolvedValueOnce([userRow(S2, 'stored')]);
    tasks.mockResolvedValueOnce([{ ...task, status: 'completed' }]);
    traces.mockResolvedValueOnce([{ kind: 'span', run_id: RUN, span_id: 'sp1', name: 'stored' }]);
    await Promise.all([t.hook().loadSession(S2), t.hook().loadSession(S2)]);
    expect(reads()).toEqual(Array(4).fill([S2, S2]));
    expect(t.store[S2].messages).toMatchObject([{ content: 'stored' }]);
    expect(t.store[S2].tasks.task).toMatchObject({ status: 'completed', pendingDecision: undefined });
    expect(t.store[S2].traceRuns[RUN]).toMatchObject([{ name: 'stored' }]);
    await t.unmount();
  });

  it('does not open a conversation behind a hub, including after reconnect or an IM update', async () => {
    const t = await mount(() => null);
    vi.useFakeTimers();
    t.sock().receive(EV.runStarted, { session_id: S2, run_id: RUN, origin: 'im', source: 'slack' });
    t.sock().receive(EV.runCancelled, { run_id: RUN });
    t.sock().receive(EV.runError, { session_id: S2, message: 'failed' });
    vi.advanceTimersByTime(150);
    expect(invalidate).toHaveBeenCalledWith('im:history:' + S2);
    await t.hook().reloadSession(S2);
    await t.reconnect();
    expect(t.events.onDetailsChanged).not.toHaveBeenCalled();
    expect(reads()).toEqual([[], [], [], []]);
    await t.unmount();
  });

  it('defers hidden approval expiry, coalescing detail reads until visible', async () => {
    const t = await mount(() => S1);
    approvals.mockResolvedValueOnce([{ ...pause, task_id: undefined }]);
    await t.hook().loadSession(S1);
    expect(findToolCall(t.store[S1].messages, 'call')).toMatchObject({ needs_approval: true });
    visibility = 'hidden';
    t.sock().receive(EV.sessionStatus, { session_id: S1, status: 'idle', pending_count: 0 });
    t.sock().receive(EV.runError, { session_id: S1, code: ERR.approvalFailed, message: 'expired' });
    expect(reads()).toEqual(Array(4).fill([S1]));
    visibility = 'visible';
    await act(async () => { document.dispatchEvent(new Event('visibilitychange')); });
    expect(findToolCall(t.store[S1].messages, 'call')).toBeFalsy();
    expect(reads()).toEqual(Array(4).fill([S1, S1]));
    await t.unmount();
  });

  it.each(['background', 'first read'])('keeps the retracted answer across a %s refresh until the next run or explicit reload', async mode => {
    let active = S2;
    const t = await mount(() => active);
    const prior = { ...userRow(S2, 'earlier'), run_id: 'prior' };
    messages.mockResolvedValueOnce([prior]);
    const opening = t.hook().loadSession(S2);
    if (mode === 'background') {
      await opening;
      active = S1;
      messages.mockResolvedValueOnce([prior, userRow('later', 'question'), {
        id: 'blocked', run_id: RUN, kind: 'annotation', role: 'system', content: 'blocked',
        display: { kind: 'error', extra: { code: ERR.guardrailTripwire, guardrail: 'policy', stage: 'output' } },
      }]);
    }
    const session = { session_id: S2, pending_count: 0 };
    t.sock().receive(EV.runStarted, { session_id: S2, run_id: RUN, input: 'question' });
    t.sock().receive(EV.sessionStatus, { ...session, status: 'running', live_run_id: RUN });
    t.sock().receive(EV.runStep, { run_id: RUN, delta: 'retracted' });
    t.sock().receive(EV.runError, { run_id: RUN, code: ERR.guardrailTripwire, guardrail: 'policy', stage: 'output', message: 'blocked' });
    t.sock().receive(EV.sessionStatus, { ...session, status: 'failed' });
    await opening;
    active = S2;
    await t.hook().loadSession(S2);
    expect(t.store[S2].messages).toMatchObject([{ content: 'earlier' }, { content: 'question' }, {
      role: 'turn', parts: [{ type: 'text', content: 'retracted' }, { type: 'error', guardrail: 'policy' }],
    }]);

    messages.mockResolvedValueOnce([userRow('new', 'current')]);
    if (mode === 'background') {
      active = S1;
      await t.hook().reloadSession(S2);
      active = S2;
      await t.hook().loadSession(S2);
    } else await act(async () => {
      t.sock().receive(EV.runStarted, { session_id: S2, run_id: 'next' });
      t.sock().receive(EV.runOutput, { run_id: 'next' });
    });
    expect(t.store[S2].messages).toMatchObject([{ content: 'current' }]);
    await t.unmount();
  });

  it('drops the retracted turn when another tab switched branches during an outage', async () => {
    const t = await mount(() => S2);
    await t.hook().loadSession(S2);
    t.sock().receive(EV.runStarted, { session_id: S2, run_id: RUN, input: 'old' });
    t.sock().receive(EV.runStep, { run_id: RUN, delta: 'retracted' });
    t.sock().receive(EV.runError, { run_id: RUN, code: ERR.guardrailTripwire, message: 'blocked' });
    expect(textParts(t.store[S2])).toEqual(['retracted']);
    messages.mockResolvedValueOnce([
      { ...userRow('old', 'old'), on_path: false },
      { ...userRow('new', 'current'), run_id: 'new', on_path: true },
    ]);
    await t.reconnect();
    expect(t.store[S2].messages).toMatchObject([{ content: 'current' }]);
    await t.unmount();
  });

  it.each(['working', 'completed'])('reconciles a late %s task list with an approval that arrived first', async status => {
    const t = await mount(() => S2);
    let finish!: (rows: unknown[]) => void;
    tasks.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
    approvals.mockResolvedValueOnce([pause]);
    await t.hook().loadSession(S2);
    expect(t.store[S2].tasks.task.pendingDecision).toBeDefined();
    await act(async () => finish([{ ...task, status, label: 'job' }]));
    expect(t.store[S2].tasks.task).toMatchObject({ attempt: 1, label: 'job',
      status: status === 'working' ? 'input_required' : status,
      pendingDecision: status === 'working' ? { run_id: 'child', approval_id: 'old' } : undefined,
    });
    tasks.mockResolvedValueOnce([{ ...task, attempt: 2, status: 'working' }]);
    await t.reconnect();
    expect(t.store[S2].tasks.task).toMatchObject({ attempt: 2, status: 'working', pendingDecision: undefined });
    await t.unmount();
  });

  it.each([
    ['retry', 'failed', 2, 'input_required'],
    ['same attempt', 'working', 1, 'working'],
  ] as const)('keeps a fresh pause when tasks arrive last for a %s', async (_, previous, attempt, status) => {
    const t = await mount(() => S2);
    tasks.mockResolvedValueOnce([{ ...task, run_id: attempt === 2 ? 'prior' : 'child', status: previous }]);
    await t.hook().loadSession(S2);
    let finish!: (rows: unknown[]) => void;
    tasks.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
    approvals.mockResolvedValueOnce([pause]);
    await t.reconnect();
    await act(async () => finish([{ ...task, attempt, run_id: 'child', status }]));
    expect(t.store[S2].tasks.task).toMatchObject({
      attempt, status: 'input_required', pendingCallId: 'call', pendingDecision: { run_id: 'child', approval_id: 'old' },
    });
    await t.unmount();
  });

  it.each(['completed', 'working'])('ignores an old approval after a %s row arrives first', async status => {
    const t = await mount(() => S2);
    tasks.mockResolvedValueOnce([{ ...task, status, run_id: status === 'working' ? 'new-step' : 'child' }]);
    approvals.mockResolvedValueOnce([pause]);
    await t.hook().loadSession(S2);
    expect(t.store[S2].tasks.task).toMatchObject({ status, pendingDecision: undefined });
    await t.unmount();
  });

  it('keeps a socket decision over older task and approval responses from the same attempt', async () => {
    const t = await mount(() => S2);
    approvals.mockResolvedValueOnce([pause]);
    tasks.mockResolvedValueOnce([{ ...task, status: 'working' }]);
    const loading = t.hook().loadSession(S2);
    t.sock().receive(EV.taskUpdated, { ...task, status: 'input_required', pending_call_id: 'call',
      pending_run_id: 'child', pending_approval_id: 'new' });
    await loading;
    expect(t.store[S2].tasks.task).toMatchObject({ status: 'input_required', pendingDecision: { approval_id: 'new' } });
    await t.unmount();
  });

  it.each([true, false])('drops an expired approval in flight and rereads only when selected (still selected: %s)', async selected => {
    let active = S1;
    const t = await mount(() => active);
    approvals.mockResolvedValueOnce([{ ...pause, task_id: undefined }]);
    const loading = t.hook().loadSession(S1);
    t.sock().receive(EV.sessionStatus, { session_id: S1, status: 'idle', pending_count: 0 });
    if (!selected) active = S2;
    await loading;
    if (!selected) {
      expect(reads()).toEqual(Array(4).fill([S1]));
      active = S1;
      await t.hook().loadSession(S1);
    }
    expect(t.store[S1].messages).toEqual([]);
    expect(approvals).toHaveBeenCalledTimes(2);
    expect(tasks).toHaveBeenCalledTimes(selected ? 1 : 2);
    await t.unmount();
  });

  it('keeps a restored card when reading approvals fails and retries the timeline', async () => {
    const t = await mount(() => S1);
    approvals.mockResolvedValueOnce([{ ...pause, task_id: undefined }]).mockRejectedValueOnce(new Error('unavailable'));
    await t.hook().loadSession(S1);
    await t.hook().reloadSession(S1);
    expect(t.store[S1].loadError).toBe('unavailable');
    expect(findToolCall(t.store[S1].messages, 'call')).toMatchObject({ needs_approval: true });
    await t.hook().loadSession(S1);
    expect(t.store[S1].loadError).toBeUndefined();
    expect(t.store[S1].messages).toEqual([]);
    await t.unmount();
  });

  it('drops stale messages, approval side effects and errors when a newer read wins', async () => {
    const t = await mount(() => S1);
    let finish!: (rows: unknown[]) => void;
    let fail!: (err: Error) => void;
    messages.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }))
      .mockReturnValueOnce(new Promise((_, reject) => { fail = reject; }))
      .mockResolvedValueOnce([userRow(S1, 'current')]);
    approvals.mockResolvedValueOnce([pause, { ...pause, task_id: undefined }]);
    const stale = t.hook().loadSession(S1);
    const staleBranch = t.hook().reloadSession(S1);
    await t.reconnect();
    finish([userRow(S1, 'old')]);
    fail(new Error('old branch failed'));
    await Promise.all([stale, staleBranch]);
    t.sock().receive(EV.sessionStatus, { session_id: S1, status: 'idle', pending_count: 0 });
    await t.hook().loadSession(S1);
    expect(messages).toHaveBeenCalledTimes(3);
    expect(t.store[S1].messages).toMatchObject([{ content: 'current' }]);
    expect(t.store[S1].tasks).toEqual({});
    expect(t.store[S1].loadError).toBeUndefined();
    expect(toast.error).not.toHaveBeenCalled();
    await t.unmount();
  });
});

describe('streaming frames', () => {
  const call = { run_id: RUN, tool_call_id: 'c', tool_name: 'exec_command', arguments: '{}' };
  const chunk = { run_id: RUN, call_id: 'c', delta: 'a' };
  let frame: FrameRequestCallback;
  beforeEach(() => {
    const raf = vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation(cb => { frame = cb; return 1; });
    return () => { raf.mockRestore(); };
  });

  it('skips a pending preview frame when the full item already arrived', async () => {
    const t = await mount(() => S1);
    const ws = t.sock();
    ws.receive(EV.runStarted, { session_id: S1, run_id: RUN });
    ws.receive(EV.runStep, { run_id: RUN, delta: 'draft' });
    ws.receive(EV.runMessage, { run_id: RUN, text: 'complete' });
    const completed = t.store[S1];
    frame(0);
    expect(t.store[S1]).toBe(completed);
    await t.unmount();
  });

  it('writes once per run and call with all deltas and the last renderer hint', async () => {
    const t = await mount(() => S1);
    const ws = t.sock();
    ws.receive(EV.runStarted, { session_id: S1, run_id: RUN });
    ws.receive(EV.runToolCall, call);
    ws.receive(EV.runToolCall, { ...call, tool_call_id: 'other' });
    ws.receive(EV.runStarted, { session_id: S2, run_id: 'second' });
    ws.receive(EV.runToolCall, { ...call, run_id: 'second' });
    t.updateSS.mockClear();
    ws.receive(EV.runToolProgress, { ...chunk, renderer: 'plain' });
    ws.receive(EV.runToolProgress, { ...chunk, run_id: 'second', delta: 'other session' });
    ws.receive(EV.runToolProgress, { ...chunk, delta: 'b', renderer: 'terminal' });
    ws.receive(EV.runToolProgress, { ...chunk, call_id: 'other', delta: 'other call' });
    ws.receive(EV.runToolProgress, chunk);
    expect(t.updateSS).not.toHaveBeenCalled();
    frame(0);
    expect(t.updateSS).toHaveBeenCalledTimes(3);
    expect(findToolCall(t.store[S1].messages, 'c')).toMatchObject({ progress: 'aba', renderer: 'terminal' });
    expect(findToolCall(t.store[S1].messages, 'other')?.progress).toBe('other call');
    expect(findToolCall(t.store[S2].messages, 'c')?.progress).toBe('other session');
    ws.receive(EV.runToolProgress, chunk);
    frame(1);
    expect(findToolCall(t.store[S1].messages, 'c')?.progress).toBe('abaa');
    await t.unmount();
  });

  it('keeps a final result over pending and late deltas', async () => {
    const t = await mount(() => S1);
    const ws = t.sock();
    ws.receive(EV.runStarted, { session_id: S1, run_id: RUN });
    ws.receive(EV.runToolCall, call);
    ws.receive(EV.runToolProgress, { ...chunk, renderer: 'terminal' });
    ws.receive(EV.runToolResult, { run_id: RUN, tool_call_id: 'c', output: 'done' });
    ws.receive(EV.runToolProgress, chunk);
    frame(0);
    expect(findToolCall(t.store[S1].messages, 'c')).toMatchObject({ output: 'done', renderer: 'terminal' });
    expect(findToolCall(t.store[S1].messages, 'c')?.progress).toBeFalsy();
    await t.unmount();
  });

  it('does not append to a newer run reusing the same call id', async () => {
    const t = await mount(() => S1);
    const ws = t.sock();
    ws.receive(EV.runStarted, { session_id: S1, run_id: RUN });
    ws.receive(EV.runToolCall, call);
    ws.receive(EV.runToolProgress, chunk);
    ws.receive(EV.runStarted, { session_id: S1, run_id: 'next' });
    ws.receive(EV.runToolCall, { ...call, run_id: 'next' });
    frame(0);
    expect(findToolCall(t.store[S1].messages, 'c')?.progress).toBeUndefined();
    await t.unmount();
  });

  it('flushes a dropped connection once before accepting new progress', async () => {
    const t = await mount(() => null);
    t.sock().receive(EV.runStarted, { session_id: S1, run_id: RUN });
    t.sock().receive(EV.runToolCall, call);
    t.sock().receive(EV.runToolProgress, chunk);
    await t.reconnect();
    expect(findToolCall(t.store[S1].messages, 'c')?.progress).toBe('a');
    t.sock().receive(EV.runToolProgress, { ...chunk, delta: 'b' });
    frame(0);
    expect(findToolCall(t.store[S1].messages, 'c')?.progress).toBe('ab');
    await t.unmount();
  });

  it('batches child output only for the same Inspector watch', async () => {
    const t = await mount(() => S1);
    const ws = t.sock();
    const watch = () => act(async () => { t.hook().watchTask(S1, 'task', S2); });
    await watch();
    ws.receive(EV.runStarted, { parent_session_id: S1, task_id: 'task', attempt: 1, session_id: S2, run_id: RUN });
    ws.receive(EV.runToolCall, call);
    ws.receive(EV.runToolProgress, chunk);
    t.hook().unwatchTask(S1);
    await watch();
    ws.receive(EV.runToolCall, call);
    t.updateSS.mockClear();
    ws.receive(EV.runToolProgress, { ...chunk, delta: 'b' });
    ws.receive(EV.runToolProgress, { ...chunk, delta: 'c' });
    expect(t.updateSS).not.toHaveBeenCalled();
    frame(0);
    expect(t.updateSS).toHaveBeenCalledTimes(1);
    expect(findToolCall(t.store[S1].taskView!.messages, 'c')?.progress).toBe('bc');
    expect(t.store[S1].messages).toEqual([]);
    await t.unmount();
  });
});

it('keeps the same memory preview when a live pause is replayed or reloaded', async () => {
  const call = {
    tool_call_id: 'c1', tool_name: 'memory_edit', arguments: '{"path":"user/notes.md"}',
    memory_preview: { path: 'user/notes.md', before: 'before', after: 'after' },
  };
  const t = await mount(() => S1);
  await act(async () => {
    t.sock().receive(EV.runStarted, { session_id: S1, run_id: RUN, input: 'edit' });
    t.sock().receive(EV.runToolCall, { run_id: RUN, ...call });
    t.sock().receive(EV.runToolCall, { run_id: RUN, ...call, needs_approval: true });
    t.sock().receive(EV.runInterrupted, { run_id: RUN });
  });
  const calls = (sid: string) => t.store[sid].messages.flatMap(m => m.role === 'turn' ? m.parts.flatMap(p => p.type === 'tools' ? p.toolCalls : []) : []);
  expect(calls(S1)).toEqual([{ ...call, approvalRunId: RUN, needs_approval: true, output: null, status: null }]);
  apiMock.sessions.approvals.mockResolvedValueOnce([{ run_id: RUN, tool_calls: [call] }]);
  await act(async () => { await t.hook().loadSession(S2); });
  expect(calls(S2)).toEqual(calls(S1));
  await t.unmount();
});

describe('Inspector reads', () => {
  const span = { kind: 'span', run_id: RUN, span_id: 'sp1', name: 'model' };

  it('keeps expanded data through a replayed start and summary', async () => {
    const t = await mount(() => S1);
    t.sock().receive(EV.runStarted, { session_id: S1, run_id: RUN, input: 'go' });
    const summary = { ...span, ended_at: '2026-10-01T00:00:00Z', payload_omitted: true };
    t.sock().receive(EV.traceSpan, span);
    t.sock().receive(EV.traceSpan, summary);
    expect(t.store[S1].traceRuns[RUN][0].payloadOmitted).toBe(true);
    apiMock.sessions.traceSpan.mockResolvedValueOnce({ ...span, data: JSON.stringify({ input: 'request' }) });
    await act(async () => { await t.hook().loadSpanPayload(S1, S1, RUN, 'sp1'); });
    for (const ev of [span, summary]) {
      t.sock().receive(EV.traceSpan, ev);
      expect(t.store[S1].traceRuns[RUN][0]).toMatchObject({ data: { input: 'request' }, payloadOmitted: false });
    }
    await t.unmount();
  });

  it('keeps a failed summary retryable and retains rows across a failed reconnect', async () => {
    const t = await mount(() => S1);
    apiMock.sessions.traces.mockRejectedValueOnce(new Error('traces unavailable'));
    await act(async () => { t.hook().loadTraces(S1); });
    expect(t.store[S1]).toMatchObject({ tracesLoaded: true, tracesError: 'traces unavailable' });
    const summary = { ...span, ended_at: '2026-10-01T00:00:00Z', payload_omitted: true };
    apiMock.sessions.traces.mockResolvedValueOnce([summary]);
    await act(async () => { t.hook().loadTraces(S1); t.hook().loadTraces(S1); });
    expect(apiMock.sessions.traces).toHaveBeenCalledTimes(2);
    expect(apiMock.sessions.traces).toHaveBeenLastCalledWith(S1, { summary: true, runLimit: 21 });
    expect(t.store[S1].tracesError).toBeUndefined();
    apiMock.sessions.traceSpan.mockResolvedValueOnce({ ...span, data: JSON.stringify({ input: 'request' }) });
    await act(async () => { await t.hook().loadSpanPayload(S1, S1, RUN, 'sp1'); });
    apiMock.sessions.traces.mockRejectedValueOnce(new Error('read failed'));
    apiMock.sessions.tasks.mockRejectedValueOnce(new Error('tasks failed'));
    await t.reconnect();
    expect(t.store[S1]).toMatchObject({ tracesError: 'read failed', tasksError: 'tasks failed' });
    expect(t.store[S1].traceRuns[RUN][0].name).toBe('model');
    apiMock.sessions.traces.mockResolvedValueOnce([summary, { ...span, span_id: 'sp2' }]);
    await act(async () => { t.hook().loadTraces(S1); t.hook().loadTasks(S1); });
    expect(t.store[S1].traceRuns[RUN]).toHaveLength(2);
    expect(t.store[S1].traceRuns[RUN][0]).toMatchObject({ data: { input: 'request' }, payloadOmitted: false });
    expect(t.store[S1].tasksError).toBeUndefined();
    expect(t.store[S1].tracesError).toBeUndefined();
    expect(toast.error).not.toHaveBeenCalled();
    await t.unmount();
  });

  it('ignores late failures after a reconnect or session deletion', async () => {
    const t = await mount(() => S1);
    let reject!: (reason: Error) => void;
    const stale = new Promise<unknown[]>((_, fail) => { reject = fail; });
    apiMock.sessions.traces.mockReturnValueOnce(stale).mockReturnValueOnce(stale);
    apiMock.sessions.tasks.mockReturnValueOnce(stale).mockReturnValueOnce(stale);
    await act(async () => {
      for (const id of [S1, S2]) { t.hook().loadTraces(id); t.hook().loadTasks(id); }
      t.hook().deleteSession(S2);
    });
    await t.reconnect();
    await act(async () => { reject(new Error('too late')); });
    expect(t.store[S2]).toBeUndefined();
    expect(t.store[S1].tasksError).toBeUndefined();
    expect(t.store[S1].tracesError).toBeUndefined();
    await t.unmount();
  });

  it('keeps the terminal child transcript and still uses the opening trace response', async () => {
    const t = await mount(() => S1);
    t.sock().receive(EV.runStarted, { session_id: S2, run_id: RUN, parent_session_id: S1, task_id: 'task', attempt: 1 });
    let finish!: (rows: unknown[]) => void;
    apiMock.sessions.messages.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }))
      .mockResolvedValueOnce([userRow(S2, 'final')]);
    apiMock.sessions.traces.mockResolvedValueOnce([span]);
    t.hook().watchTask(S1, 'task', S2);
    await act(async () => t.sock().receive(EV.runOutput, { run_id: RUN, final_output: 'done' }));
    expect(t.store[S1].taskView?.messages).toMatchObject([{ content: 'final' }]);
    await act(async () => finish([userRow(S2, 'old')]));
    expect(t.store[S1].taskView?.messages).toMatchObject([{ content: 'final' }]);
    expect(t.store[S1].taskView?.traceRuns[RUN][0].name).toBe('model');
    expect(apiMock.sessions.traces).toHaveBeenCalledOnce();
    await t.unmount();
  });

  it('keeps a new child turn that starts during the Inspector read', async () => {
    const t = await mount(() => S1);
    apiMock.sessions.messages.mockResolvedValueOnce([{ ...userRow(S2, 'earlier'), run_id: 'previous' }]);
    await act(async () => {
      t.hook().watchTask(S1, 'task', S2);
      t.sock().receive(EV.runStarted, { session_id: S2, run_id: RUN, parent_session_id: S1, task_id: 'task', attempt: 2 });
      t.sock().receive(EV.runMessage, { run_id: RUN, text: 'live' });
    });
    expect(t.store[S1].taskView?.messages).toMatchObject([
      { content: 'earlier' }, { runId: RUN, parts: [{ content: 'live' }] },
    ]);
    await t.unmount();
  });

  it('recovers only an open Inspector after the child finishes offline', async () => {
    const t = await mount(() => S1);
    const task = { parent_session_id: S1, child_session_id: S2, task_id: 'task', attempt: 1 };
    t.sock().receive(EV.runStarted, { ...task, run_id: RUN, session_id: S2 });
    await act(async () => t.hook().watchTask(S1, 'task', S2));
    t.sock().receive(EV.runStep, { run_id: RUN, delta: 'old preview' });
    apiMock.sessions.tasks.mockResolvedValueOnce([{ ...task, status: 'completed' }]);
    apiMock.sessions.messages.mockResolvedValueOnce([]).mockResolvedValueOnce([userRow(S2, 'final')]);
    apiMock.sessions.traces.mockResolvedValueOnce([]).mockResolvedValueOnce([span]);
    visibility = 'hidden';
    await t.reconnect();
    expect(apiMock.sessions.messages).toHaveBeenCalledOnce();
    visibility = 'visible';
    await act(async () => { document.dispatchEvent(new Event('visibilitychange')); });
    expect(t.store[S1].tasks.task.status).toBe('completed');
    expect(t.store[S1].taskView).toMatchObject({ messages: [{ content: 'final' }], streaming: '' });
    expect(t.store[S1].taskView?.traceRuns[RUN][0].name).toBe('model');
    t.hook().unwatchTask(S1);
    await t.reconnect();
    expect(apiMock.sessions.messages.mock.calls.map(([id]) => id)).toEqual([S2, S1, S2, S1]);
    await t.unmount();
  });

  it('retries the watched task without dropping its successful transcript or trace', async () => {
    const t = await mount(() => S1);
    const read = () => act(async () => { t.hook().watchTask(S1, 'task', S2); });
    apiMock.sessions.messages.mockResolvedValueOnce([userRow(S2, 'child question')]);
    apiMock.sessions.traces.mockRejectedValueOnce(new Error('spans failed'));
    await read();
    expect(t.store[S1].taskView).toMatchObject({ loaded: true, tracesError: 'spans failed', messages: [{ content: 'child question' }] });
    apiMock.sessions.messages.mockRejectedValueOnce(new Error('transcript failed'));
    apiMock.sessions.traces.mockResolvedValueOnce([span]);
    await read();
    expect(t.store[S1].taskView?.tracesError).toBeUndefined();
    expect(t.store[S1].taskView).toMatchObject({ transcriptError: 'transcript failed', messages: [{ content: 'child question' }] });
    apiMock.sessions.messages.mockResolvedValueOnce([userRow(S2, 'updated')]);
    await read();
    expect(t.store[S1].taskView?.transcriptError).toBeUndefined();
    expect(t.store[S1].taskView?.traceRuns[RUN][0].name).toBe('model');
    expect(t.store[S1].taskView?.messages).toMatchObject([{ content: 'updated' }]);
    await t.unmount();
  });
});

describe('useAgentSocket session status', () => {
  it('reloads a branch changed in another window even when both attempts are idle', async () => {
    const t = await mount(() => S1);
    const { messages, messagePage, approvals } = apiMock.sessions;
    messages.mockResolvedValueOnce([userRow(S1, 'original')]);
    await t.hook().loadSession(S1);
    const idle = { session_id: S1, status: 'idle', pending_count: 0 };
    await act(async () => t.sock().receive(EV.sessionStatus, idle));
    expect(messagePage).toHaveBeenCalledTimes(1);
    messages.mockResolvedValueOnce([userRow(S1, 'other attempt')]);
    await act(async () => t.sock().receive(EV.sessionStatus, { ...idle, branch_leaf: 'other' }));
    expect(t.store[S1].messages).toMatchObject([{ content: 'other attempt' }]);
    expect(approvals).toHaveBeenCalledTimes(2);
    expect(messagePage).toHaveBeenLastCalledWith(S1, undefined);
    await t.unmount();
  });

  it('ignores its own branch echo but lets another move supersede a slow read', async () => {
    const t = await mount(() => S1);
    const { messages } = apiMock.sessions;
    const signal = (leaf: string) => t.sock().receive(EV.sessionStatus, {
      session_id: S1, status: 'idle', pending_count: 0, branch_leaf: leaf,
    });
    let finish!: (rows: unknown[]) => void;
    messages.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
    const loading = t.hook().reloadSession(S1, 'mine');
    signal('mine');
    expect(messages).toHaveBeenCalledTimes(1);
    messages.mockResolvedValueOnce([userRow(S1, 'theirs')]);
    await act(async () => signal('theirs'));
    finish([userRow(S1, 'mine')]);
    await loading;
    expect(t.store[S1].messages).toMatchObject([{ content: 'theirs' }]);
    await t.unmount();
  });

  it('defers a branch change while hidden and keeps the draft blocked through a failed reload until retry', async () => {
    const t = await mount(() => S1);
    const { messages, approvals } = apiMock.sessions;
    messages.mockResolvedValueOnce([userRow(S1, 'previous attempt')]);
    await t.hook().loadSession(S1);
    visibility = 'hidden';
    t.sock().receive(EV.sessionStatus, { session_id: S1, status: 'requires_action', pending_count: 1, branch_leaf: 'other' });
    expect(messages).toHaveBeenCalledTimes(1);
    expect(t.store[S1].branchPending).toEqual({ leaf: 'other' });
    approvals.mockRejectedValueOnce(new Error('offline'));
    visibility = 'visible';
    await act(async () => document.dispatchEvent(new Event('visibilitychange')));
    expect(t.store[S1]).toMatchObject({ branchPending: { leaf: 'other' }, loadError: 'offline' });
    messages.mockResolvedValueOnce([userRow(S1, 'new attempt')]);
    await t.hook().loadSession(S1);
    expect(t.store[S1].messages).toMatchObject([{ content: 'new attempt' }]);
    expect(t.store[S1].branchPending).toBeFalsy();
    expect(t.store[S1].loadError).toBeUndefined();
    await t.unmount();
  });

  it('retires a restored requester card on expiry without a live run subscription', async () => {
    const t = await mount(() => S1);
    apiMock.sessions.approvals.mockResolvedValueOnce([{ run_id: RUN, tool_calls: [{
      tool_call_id: 'post', tool_name: 'schedule_followup', arguments: '{}', approval_id: 'a', requester_confirmation: true,
    }] }]);
    await act(async () => { await t.hook().loadSession(S1); });
    expect(findToolCall(t.store[S1].messages, 'post')).toMatchObject({ needs_approval: true, requester_confirmation: true });
    await act(async () => { t.sock().receive(EV.sessionStatus, { session_id: S1, status: 'awaiting_requester', pending_count: 1 }); });
    expect(apiMock.sessions.messages).toHaveBeenCalledTimes(1);
    apiMock.sessions.messages.mockResolvedValueOnce([
      { id: '1', run_id: RUN, kind: 'annotation', role: 'assistant', display: { kind: 'tool_call', call_id: 'post', tool_name: 'schedule_followup', extra: { not_run: 'expired' } } },
      { id: '2', run_id: RUN, kind: 'annotation', role: 'system', display: { kind: 'cancelled' } },
    ]);
    const idle = { session_id: S1, status: 'idle', pending_count: 0 };
    await act(async () => { t.sock().receive(EV.sessionStatus, idle); });
    expect(findToolCall(t.store[S1].messages, 'post')).toMatchObject({ status: 'not_run', not_run: 'expired' });
    await act(async () => { t.sock().receive(EV.sessionStatus, idle); });
    expect(apiMock.sessions.messages).toHaveBeenCalledTimes(2);
    await t.unmount();
  });

  // The sidebar's markers are the server's word (invariant 3): the event is
  // handed on as it came, for a conversation this tab never opened too.
  it('hands the server\'s status on, and drops what it heard once an outage may have missed some', async () => {
    const t = await mount(() => S1);
    const st = { session_id: S2, status: 'requires_action', pending_count: 1, oldest_pending_at: '2026-01-01T00:00:00Z' };
    await act(async () => { t.sock().receive(EV.sessionStatus, st); });
    expect(t.events.onStatus).toHaveBeenCalledWith(st);
    // Nothing of the conversation was loaded to derive it from.
    expect(t.store[S2]).toBeUndefined();

    vi.mocked(t.events.onStatus).mockClear();
    await t.reconnect();
    // The reset comes with the relisting that answers in its place.
    expect(t.events.onStatus).toHaveBeenCalledWith(null);
    expect(vi.mocked(invalidate)).toHaveBeenCalledWith(SESSION_LISTS);
    await t.unmount();
  });
});

describe('useAgentSocket queued input', () => {
  const queued = (clientMsgId: string, text: string, queue: 'steer' | 'follow_up') => ({ clientMsgId, runId: RUN, text, queue });
  const roles = (s: SessionState) => s.messages.map(m => m.role + ('content' in m && m.content ? ':' + m.content : ''));

  it('uses the session queue when appending and withdrawing inputs', async () => {
    const t = await mount(() => S1);
    t.sock().receive(EV.runStarted, { session_id: S1, run_id: RUN });
    t.store[S1].queued = [queued('c1', 'first', 'steer')];
    t.hook().queueInput(S1, queued('c2', 'second', 'follow_up'));
    expect(t.hook().dropQueued(S1, 'c1')).toBe(true);
    expect(t.store[S1].queued).toEqual([queued('c2', 'second', 'follow_up')]);
    await t.unmount();
  });

  // The run reads one queue in arrival order, but each kind at its own point:
  // a follow-up queued first is still waiting when a later steer is read. So
  // the event names what was read, and the tab drops that one — never the head.
  it('drops the queued input the run read, by its text, and splits the turn there', async () => {
    const t = await mount(() => S1);
    await act(async () => {
      t.sock().receive(EV.runStarted, { session_id: S1, run_id: RUN, input: 'deploy' });
      t.hook().queueInput(S1, queued('c1', 'then write the changelog', 'follow_up'));
      t.hook().queueInput(S1, queued('c2', 'use staging', 'steer'));
      t.sock().receive(EV.runMessage, { run_id: RUN, text: 'deploying to prod', item_id: 'm1' });
    });
    expect(t.store[S1].queued.map(q => q.clientMsgId)).toEqual(['c1', 'c2']);

    await act(async () => { t.sock().receive(EV.runInjected, { run_id: RUN, input: 'use staging', index: 1 }); });
    expect(t.store[S1].queued.map(q => q.clientMsgId)).toEqual(['c1']);
    expect(roles(t.store[S1])).toEqual(['user:deploy', 'turn', 'user:use staging', 'turn']);
    // What follows lands in the new turn.
    await act(async () => { t.sock().receive(EV.runMessage, { run_id: RUN, text: 'switched', item_id: 'm2' }); });
    expect(textParts(t.store[S1])).toEqual(['deploying to prod', 'switched']);
    expect((t.store[S1].messages[3] as TurnEntry).parts).toEqual([{ type: 'text', content: 'switched' }]);

    // A hub replay re-delivers the event: nothing moves.
    await act(async () => { t.sock().receive(EV.runInjected, { run_id: RUN, input: 'use staging', index: 1 }); });
    expect(roles(t.store[S1])).toHaveLength(4);
    // An input another tab or a REST client queued matches nothing here: the
    // timeline shows it, the queue is left alone.
    await act(async () => { t.sock().receive(EV.runInjected, { run_id: RUN, input: 'from elsewhere', index: 2 }); });
    expect(t.store[S1].queued.map(q => q.clientMsgId)).toEqual(['c1']);
    expect(roles(t.store[S1]).slice(4)).toEqual(['user:from elsewhere', 'turn']);
    await t.unmount();
  });

  it('returns what an ended run never read to the box it was typed in; a pause keeps it queued', async () => {
    const t = await mount(() => S1);
    await act(async () => {
      t.sock().receive(EV.runStarted, { session_id: S1, run_id: RUN, input: 'deploy' });
      t.hook().queueInput(S1, queued('c1', 'first', 'steer'));
      t.hook().queueInput(S1, queued('c2', 'second', 'follow_up'));
    });
    // Paused for approval is not over: the run still holds its queue.
    await act(async () => { t.sock().receive(EV.runInterrupted, { run_id: RUN }); });
    expect(t.store[S1].queued).toHaveLength(2);
    expect(putBackInComposer).not.toHaveBeenCalled();

    await act(async () => {
      t.sock().receive(EV.runStarted, { session_id: S1, run_id: RUN });
      t.sock().receive(EV.runCancelled, { run_id: RUN, reason: 'stopped' });
    });
    expect(t.store[S1].queued).toEqual([]);
    expect(vi.mocked(putBackInComposer).mock.calls).toEqual([[drafts, S1, 'first\nsecond']]);
    await t.unmount();
  });

  // The server no longer knows the run (it restarted, or the run ended long
  // ago): what was queued on it comes back, as when the run ends in sight.
  it('returns what was queued on a run the server no longer knows', async () => {
    const t = await mount(() => S1);
    await act(async () => {
      t.sock().receive(EV.runStarted, { session_id: S1, run_id: RUN, input: 'deploy' });
      t.hook().queueInput(S1, queued('c1', 'then tag it', 'follow_up'));
    });
    await act(async () => { t.sock().receive(EV.runError, { run_id: RUN, code: ERR.runNotFound, message: 'run not found' }); });
    expect(t.store[S1].queued).toEqual([]);
    expect(vi.mocked(putBackInComposer).mock.calls).toEqual([[drafts, S1, 'then tag it']]);
    await t.unmount();
  });

  it('a withdrawn input is gone from the queue once, and only once', async () => {
    const t = await mount(() => S1);
    await act(async () => {
      t.sock().receive(EV.runStarted, { session_id: S1, run_id: RUN, input: 'deploy' });
      t.hook().queueInput(S1, queued('c1', 'first', 'steer'));
    });
    let first = false;
    let second = true;
    await act(async () => { first = t.hook().dropQueued(S1, 'c1'); second = t.hook().dropQueued(S1, 'c1'); });
    expect([first, second]).toEqual([true, false]);
    expect(t.store[S1].queued).toEqual([]);
    await t.unmount();
  });
});

describe('useAgentSocket replay', () => {
  it('keeps reasoning and answer previews independent across renders and item replays', async () => {
    const t = await mount(() => S1);
    const socket = t.sock();
    socket.receive(EV.runStarted, { session_id: S1, run_id: RUN, input: 'q' });
    socket.receive(EV.runStep, { run_id: RUN, delta: 'answer' });
    socket.receive(EV.runReasoning, { run_id: RUN, delta: 'thought' });
    await t.render();
    expect(t.sock()).toBe(socket);
    expect(t.store[S1]).toMatchObject({ streaming: 'answer', reasoning: 'thought' });
    for (let i = 0; i < 2; i++) {
      socket.receive(EV.runReasoningItem, { run_id: RUN, item_id: 'r1', text: 'reason' });
    }
    expect(t.store[S1]).toMatchObject({ streaming: 'answer', reasoning: '' });
    socket.receive(EV.runMessage, { run_id: RUN, item_id: 'm1', text: 'reply' });
    expect(t.store[S1].messages[1]).toMatchObject({
      parts: [{ type: 'thinking', content: 'reason' }, { type: 'text', content: 'reply' }],
    });
    await t.unmount();
  });

  it('a gap drops the delta preview and ignores deltas until the next complete item', async () => {
    const t = await mount(() => S1);
    await act(async () => {
      t.sock().receive(EV.runStarted, { session_id: S1, run_id: RUN, input: 'q' });
      t.sock().receive(EV.runStep, { run_id: RUN, delta: 'Hel' });
    });
    expect(t.store[S1].streaming).toBe('Hel');
    await act(async () => { t.sock().receive(EV.runGap, { run_id: RUN, dropped: 2, last_good: 5 }); });
    expect(t.sock().sentOf(EV.runSubscribe)).toEqual([{ run_id: RUN, from_seq: 5 }]);
    expect(t.store[S1].streaming).toBe('');
    // What the old subscription still pushes, and what the replay re-delivers,
    // cannot be told apart: neither reaches the preview.
    await act(async () => {
      t.sock().receive(EV.runStep, { run_id: RUN, delta: 'lo' });
      t.sock().receive(EV.runStep, { run_id: RUN, delta: 'lo' });
    });
    expect(t.store[S1].streaming).toBe('');
    await act(async () => {
      t.sock().receive(EV.runMessage, { run_id: RUN, text: 'Hello', item_id: 'm1' });
      t.sock().receive(EV.runStep, { run_id: RUN, delta: ' world' });
    });
    expect(textParts(t.store[S1])).toEqual(['Hello']);
    expect(t.store[S1].streaming).toBe(' world');
    await t.unmount();
  });

  it('a reconnect clears the live run\'s preview and lets the replay rebuild it, deltas included', async () => {
    const t = await mount(() => S1);
    await act(async () => {
      t.sock().receive(EV.runStarted, { session_id: S1, run_id: RUN, input: 'q' });
      t.sock().receive(EV.runMessage, { run_id: RUN, text: 'first', item_id: 'm1' });
      t.sock().receive(EV.runStep, { run_id: RUN, delta: 'sec' });
    });
    expect(t.store[S1].streaming).toBe('sec');
    await t.reconnect();
    expect(t.store[S1].streaming).toBe('');
    // A fresh socket has no old subscription pushing: the hub's replay is the
    // only source, so its deltas show at once — a stream that is mid-message
    // when the socket drops is not blank until the message completes.
    await act(async () => {
      t.sock().receive(EV.runStarted, { session_id: S1, run_id: RUN, input: 'q' });
      t.sock().receive(EV.runStep, { run_id: RUN, delta: 'fir' });
    });
    expect(t.store[S1].streaming).toBe('fir');
    await act(async () => {
      t.sock().receive(EV.runMessage, { run_id: RUN, text: 'first', item_id: 'm1' });
      t.sock().receive(EV.runStep, { run_id: RUN, delta: 'sec' });
      t.sock().receive(EV.runStep, { run_id: RUN, delta: 'ond' });
    });
    expect(textParts(t.store[S1])).toEqual(['first']);
    expect(t.store[S1].streaming).toBe('second');
    expect(t.store[S1].messages.filter(m => m.role === 'turn')).toHaveLength(1);
    await t.unmount();
  });
});

describe('useAgentSocket run events', () => {
  it('a pause for approval stands the run down, and the resume on the same id brings it back without a second turn', async () => {
    const t = await mount(() => S1);
    await act(async () => {
      t.sock().receive(EV.runStarted, { session_id: S1, run_id: RUN, input: 'q' });
      t.sock().receive(EV.runStep, { run_id: RUN, delta: 'thinking about it' });
      t.sock().receive(EV.runToolCall, { run_id: RUN, tool_call_id: 'tc1', tool_name: 'exec', arguments: '{}', needs_approval: true });
      t.sock().receive(EV.runInterrupted, { run_id: RUN });
    });
    let s = t.store[S1];
    expect(s.running).toBe(false);
    expect(s.liveRunId).toBeNull();
    expect(s.streaming).toBe('');
    await act(async () => {
      t.sock().receive(EV.runStarted, { session_id: S1, run_id: RUN, input: 'q' });
      t.sock().receive(EV.runToolResult, { run_id: RUN, tool_call_id: 'tc1', output: 'ok' });
    });
    s = t.store[S1];
    expect(s.running).toBe(true);
    expect(s.liveRunId).toBe(RUN);
    const turns = s.messages.filter(m => m.role === 'turn') as TurnEntry[];
    expect(turns).toHaveLength(1);
    const tools = turns[0].parts.find(p => p.type === 'tools');
    expect(tools && tools.type === 'tools' ? tools.toolCalls.map(tc => [tc.tool_call_id, tc.status]) : null).toEqual([['tc1', 'completed']]);
    await t.unmount();
  });

  it('an abandoned run\'s cancel leaves its successor live', async () => {
    const t = await mount(() => S1);
    await act(async () => {
      t.sock().receive(EV.runStarted, { session_id: S1, run_id: RUN, input: 'q' });
      t.sock().receive(EV.runToolCall, { run_id: RUN, tool_call_id: 'c1', tool_name: 'exec_command', arguments: '{"cmd":"ls"}', needs_approval: true });
      t.sock().receive(EV.runInterrupted, { run_id: RUN });
      // The newer message's run starts; the abandoned run's cancel lands after it.
      t.sock().receive(EV.runStarted, { session_id: S1, run_id: 'run-2', input: 'again' });
      t.sock().receive(EV.runStep, { run_id: 'run-2', delta: 'on it' });
      t.sock().receive(EV.runCancelled, { run_id: RUN, reason: 'superseded' });
    });
    expect(t.store[S1].liveRunId).toBe('run-2');
    expect(t.store[S1].running).toBe(true);
    expect(t.store[S1].streaming).toBe('on it');
    const notRun = t.store[S1].messages.filter(m => m.role === 'turn')
      .flatMap(m => (m as TurnEntry).parts).filter(p => p.type === 'tools')
      .flatMap(p => (p as { toolCalls: { not_run?: string }[] }).toolCalls).filter(c => c.not_run === 'superseded');
    expect(notRun).toHaveLength(1);
    await t.unmount();
  });

  it('a failed first load records why, and the retry clears it', async () => {
    apiMock.sessions.messages.mockImplementation(async () => { throw new Error('502 bad gateway'); });
    const t = await mount(() => S1);
    await act(async () => { await t.hook().loadSession(S1).catch(() => undefined); });
    expect(t.store[S1].loaded).toBe(false);
    expect(t.store[S1].loadError).toBe('502 bad gateway');
    apiMock.sessions.messages.mockImplementation(async (sid: string) => [userRow(sid, 'hi')]);
    await act(async () => { await t.hook().loadSession(S1); });
    expect(t.store[S1].loadError).toBeUndefined();
    expect(t.store[S1].loaded).toBe(true);
    expect(t.store[S1].messages).toHaveLength(1);
    await t.unmount();
  });

  // Invariant 79: a failed read is the list's own state, shown with Retry;
  // no toast, and the retry re-reads.
  it('a failed task-list read is kept on the session for its Retry, never toasted', async () => {
    apiMock.sessions.tasks.mockImplementation(async () => { throw new Error('503 unavailable'); });
    const t = await mount(() => S1);
    await act(async () => { await t.hook().loadSession(S1); });
    expect(t.store[S1].tasksLoaded).toBe(true);
    expect(t.store[S1].tasksError).toBe('503 unavailable');
    expect(toast.error).not.toHaveBeenCalled();
    apiMock.sessions.tasks.mockImplementation(async () => [{ task_id: 'task-1', attempt: 1, status: 'working', label: 'probe', child_session_id: 'c1', run_id: 'r1' }]);
    await act(async () => { t.hook().loadTasks(S1); });
    expect(t.store[S1].tasksError).toBeUndefined();
    expect(Object.keys(t.store[S1].tasks)).toEqual(['task-1']);
    await t.unmount();
  });

  it('a deleted session takes no writes until it is loaded again', async () => {
    const t = await mount(() => S1);
    await act(async () => { t.hook().deleteSession(S1); });
    await act(async () => { t.sock().receive(EV.runStarted, { session_id: S1, run_id: RUN, input: 'late' }); });
    expect(t.store[S1]).toBeUndefined();
    // Transferred back: the select loads it, and its runs render again.
    await act(async () => { await t.hook().loadSession(S1); });
    await act(async () => { t.sock().receive(EV.runStarted, { session_id: S1, run_id: 'run-2', input: 'again' }); });
    expect(t.store[S1].running).toBe(true);
    await t.unmount();
  });

  it('an approval refused without a session or run id rebuilds the session on screen', async () => {
    const t = await mount(() => S1);
    await act(async () => { t.sock().receive(EV.runError, { code: ERR.approvalFailed, message: 'approval not found' }); });
    expect(apiMock.sessions.messages).toHaveBeenCalledWith(S1);
    await t.unmount();
  });

  it('keeps the losing draft and the winning turn when two tabs send the same text', async () => {
    const t = await mount(() => S1);
    const payload = { session_id: S1, input: 'again', input_id: 'mine', attachment_ids: ['image'] };
    const sent = t.hook().sendRun(payload);
    expect(t.sock().sentOf(EV.runCreate)).toEqual([payload]);
    t.sock().receive(EV.runStarted, { session_id: S1, run_id: RUN, input_id: 'other', input: payload.input });
    t.sock().receive(EV.runError, { session_id: S1, run_id: RUN, input_id: 'mine', code: ERR.sessionBusy, message: 'busy' });
    expect(await sent).toBe(false);
    expect(t.store[S1]).toMatchObject({ running: true, liveRunId: RUN, messages: [
      { role: 'user', content: 'again', runId: RUN }, { role: 'turn', runId: RUN },
    ] });
    await t.unmount();
  });

  it('accepts the matching start once, even on replay', async () => {
    const t = await mount(() => S1);
    const payload = { session_id: S1, input: 'hello', input_id: 'mine' };
    const sent = t.hook().sendRun(payload);
    t.sock().receive(EV.runError, { ...payload, session_id: S2, message: 'unrelated' });
    const start = { ...payload, run_id: RUN, attachments: [{ id: 'image', url: 'img' }] };
    t.sock().receive(EV.runStarted, start);
    t.sock().receive(EV.runStarted, start);
    expect(await sent).toBe(true);
    expect(t.store[S1].messages).toMatchObject([{ role: 'user', attachments: start.attachments }, { role: 'turn' }]);
    await t.unmount();
  });

  it('does not accept an unconfirmed send on timeout or disconnect', async () => {
    const t = await mount(() => S1);
    vi.useFakeTimers();
    const payload = { session_id: S1, input: 'again', input_id: 'mine' };
    const first = t.hook().sendRun(payload);
    vi.advanceTimersByTime(15000);
    expect(await first).toBe(false);
    const second = t.hook().sendRun({ ...payload, input_id: 'retry' });
    await act(async () => { t.sock().drop(); });
    expect(await second).toBe(false);
    await t.unmount();
  });
});

describe('IM socket', () => {
  it('marks automatic Slack turns on arrival and replay before history loads', async () => {
    const t = await mount(() => S1);
    const input = '[Alice · 2026-12-20 04:58 UTC]\nIs the release ready?';
    const start = { session_id: S1, run_id: RUN, origin: 'im', source: 'slack', destination: 'thread', input, proactive: true };
    for (let i = 0; i < 2; i++) {
      t.sock().receive(EV.runStarted, start);
      const view = imMessages(undefined, t.store[S1].liveIM);
      expect(view.labels[RUN].source).toBe('Slack · automatic reply');
      expect(view.find(RUN, input)?.source).toBe('Slack · automatic reply');
    }
    await t.unmount();
  });

  it('rotates the version of calls carried over to a new pause and restores the current one from REST', async () => {
    const t = await mount(() => S1);
    const started = { session_id: S1, run_id: RUN, origin: 'im', source: 'peer', destination: 'thread' };
    const call = { tool_call_id: 'repeated', tool_name: 'exec_command', arguments: '{}' };
    const current = (sid: string) => t.store[sid].messages.flatMap(m => m.role === 'turn' ? m.parts.flatMap(p => p.type === 'tools' ? p.toolCalls : []) : []);
    for (const version of ['v1', 'v2']) {
      t.sock().receive(EV.runStarted, started);
      t.sock().receive(EV.runToolCall, { run_id: RUN, ...call });
      t.sock().receive(EV.runToolCall, { run_id: RUN, ...call, needs_approval: true, approval_id: version });
      t.sock().receive(EV.runInterrupted, { run_id: RUN });
      expect(current(S1)).toMatchObject([{ ...call, needs_approval: true, approval_id: version, approvalRunId: RUN }]);
    }
    apiMock.sessions.approvals.mockResolvedValueOnce([{ run_id: RUN, tool_calls: [{ ...call, approval_id: 'v2' }] }]);
    await act(async () => { await t.hook().loadSession(S2); });
    expect(current(S2)).toEqual(current(S1));
    await t.unmount();
  });

  it('correlates a refused start to the local draft without ending the competing Slack run', async () => {
    const t = await mount(() => S1);
    const payload = { session_id: S1, input: 'private draft', intent: 'local' as const, input_id: 'tab-1' };
    const sent = t.hook().sendRun(payload);
    expect(t.sock().sentOf(EV.runCreate)).toEqual([payload]);
    t.sock().receive(EV.runStarted, { session_id: S1, run_id: RUN, origin: 'im', source: 'slack', destination: 'thread', channel_id: 'C', input_id: 'inbound', input: '[someone] question' });
    t.sock().receive(EV.runError, { session_id: S1, run_id: RUN, input_id: 'tab-1', code: ERR.sessionBusy, message: 'busy' });
    expect(await sent).toBe(false);
    expect(t.store[S1].liveIM).toMatchObject({ id: RUN, input: '[someone] question', source: 'slack', destination: 'thread', channel_id: 'C' });
    expect(t.store[S1].running).toBe(true);
    expect(t.store[S1].messages).toHaveLength(2);
    await t.unmount();
  });

  it('acknowledges the exact wrapped input, coalesces cache invalidations and matches injected IDs', async () => {
    const t = await mount(() => S1);
    vi.useFakeTimers();
    const sent = t.hook().sendRun({ session_id: S1, input: 'q', intent: 'local', input_id: 'own' });
    t.sock().receive(EV.runStarted, { session_id: S1, run_id: RUN, origin: 'im', input: '[me] q', input_id: 'own', source: 'workbench', destination: 'local' });
    expect(await sent).toBe(true);
    t.hook().queueInput(S1, { clientMsgId: 'queue-1', runId: RUN, queue: 'steer', text: 'same' });
    t.sock().receive(EV.runInjected, { run_id: RUN, input_id: 'other-tab', input: 'same', index: 1 });
    expect(invalidate).toHaveBeenCalledWith('im:history:s1');
    expect(t.store[S1].queued).toHaveLength(1);
    t.sock().receive(EV.runInjected, { run_id: RUN, input_id: 'queue-1', input: '[me] same', index: 2 });
    expect(t.store[S1].queued).toEqual([]);
    t.sock().receive(EV.imChanged, { account_id: 'app', session_id: S1 });
    t.sock().receive(EV.imChanged, { account_id: 'app', session_id: S2 });
    vi.advanceTimersByTime(150);
    const keys = vi.mocked(invalidate).mock.calls.map(args => args[0]);
    expect(keys).toEqual(expect.arrayContaining(['im:accounts', 'im:approvals', 'im:history:s1', 'im:history:s2', 'im:deliveries:app', SESSION_LISTS]));
    expect(keys.filter(k => k === 'im:accounts')).toHaveLength(1);
    expect(keys.filter(k => k === 'im:memory-proposals')).toHaveLength(1);
    await t.unmount();
  });
});

describe('paged conversation reads', () => {
  const { messagePage, approvals, traces } = apiMock.sessions;
  const row = (run_id: string) => ({ ...userRow(run_id, run_id), run_id });
  const recent = { entries: [row('recent')], before: 'edge', after: 'tail' };
  const earlier = { entries: [row('older')], after: 'old-tail' };

  it('prepends once while streaming and appends only the next stored turn on completion', async () => {
    messagePage.mockResolvedValueOnce(recent).mockResolvedValueOnce(earlier)
      .mockResolvedValueOnce({ entries: [row(RUN)], after: 'new-tail' });
    const t = await mount(() => S1);
    await t.hook().loadSession(S1);
    t.sock().receive(EV.runStarted, { run_id: RUN, session_id: S1, input: RUN });
    t.sock().receive(EV.runStep, { run_id: RUN, delta: 'live' });
    const turn = t.store[S1].messages[2];
    await Promise.all([t.hook().loadEarlier(S1), t.hook().loadEarlier(S1)]);
    expect(messagePage.mock.calls).toEqual([[S1, undefined], [S1, { before: 'edge' }]]);
    expect(approvals).toHaveBeenCalledTimes(1);
    expect(t.store[S1].messages[3]).toBe(turn);
    expect(t.store[S1]).toMatchObject({ streaming: 'live', after: 'tail', loadingEarlier: false });
    await act(async () => t.sock().receive(EV.runOutput, { run_id: RUN }));
    expect(messagePage).toHaveBeenLastCalledWith(S1, { after: 'tail' });
    expect(t.store[S1].entries.map(r => r.run_id)).toEqual(['older', 'recent', RUN]);
    expect(t.store[S1].messages.map(m => m.role)).toEqual(['user', 'user', 'user']);
    expect(t.store[S1].after).toBe('new-tail');
    expect(t.store[S1].before).toBeUndefined();
    expect(traces).toHaveBeenCalledTimes(1);
    await t.unmount();
  });

  it('retains a completed prefix by identity but rebuilds a continuation of the same run', async () => {
    const answer = (run: string, id: string) => ({ ...row(run), id, role: 'assistant', content: id });
    messagePage.mockResolvedValueOnce({ entries: [row('first'), answer('first', 'a')], after: 'one' })
      .mockResolvedValueOnce({ entries: [row(RUN), answer(RUN, 'b')], after: 'two' })
      .mockResolvedValueOnce({ entries: [answer(RUN, 'c')], after: 'three' });
    const t = await mount(() => S1);
    await t.hook().loadSession(S1);
    const prefix = t.store[S1].messages[1];
    const complete = async () => {
      t.sock().receive(EV.runStarted, { run_id: RUN, session_id: S1, input: RUN });
      await act(async () => t.sock().receive(EV.runOutput, { run_id: RUN }));
    };
    await complete();
    expect(t.store[S1].messages[1]).toBe(prefix);
    expect(textParts(t.store[S1])).toEqual(['a', 'b']);
    await complete();
    expect(messagePage).toHaveBeenLastCalledWith(S1, { after: 'two' });
    expect(textParts(t.store[S1])).toEqual(['a', 'b', 'c']);
    expect(t.store[S1].messages).toHaveLength(4);
    await t.unmount();
  });

  it('retries just the earlier page and rejects a late prepend across a branch switch', async () => {
    let finish!: (page: typeof earlier) => void;
    messagePage.mockResolvedValueOnce(recent).mockRejectedValueOnce(new Error('offline'))
      .mockReturnValueOnce(new Promise(resolve => { finish = resolve; }))
      .mockResolvedValueOnce({ entries: [row('other')], after: 'new' });
    const t = await mount(() => S1);
    await t.hook().loadSession(S1);
    await t.hook().loadEarlier(S1);
    expect(t.store[S1]).toMatchObject({ earlierError: 'offline', before: 'edge', loaded: true });
    const stale = t.hook().loadEarlier(S1);
    await t.hook().reloadSession(S1);
    finish(earlier);
    await stale;
    expect(messagePage).toHaveBeenLastCalledWith(S1, undefined);
    expect(t.store[S1].entries).toEqual([row('other')]);
    expect(t.store[S1].earlierError).toBeUndefined();
    await t.unmount();
  });

  it('discards a late prepend when an amendment resets the same page boundary', async () => {
    let finish!: (page: typeof earlier) => void;
    messagePage.mockResolvedValueOnce(recent)
      .mockReturnValueOnce(new Promise(resolve => { finish = resolve; }))
      .mockResolvedValueOnce({ ...recent, reset: true, after: 'amendment' })
      .mockResolvedValueOnce({ entries: [row('updated')], after: 'old-tail' });
    const t = await mount(() => S1);
    await t.hook().loadSession(S1);
    const stale = t.hook().loadEarlier(S1);
    t.sock().receive(EV.runStarted, { run_id: RUN, session_id: S1, input: 'q' });
    await act(async () => t.sock().receive(EV.runOutput, { run_id: RUN }));
    expect(t.store[S1]).toMatchObject({ before: 'edge', after: 'amendment', loadingEarlier: false });
    const fresh = t.hook().loadEarlier(S1);
    finish(earlier);
    await Promise.all([stale, fresh]);
    expect(t.store[S1].entries).toEqual([row('updated'), row('recent')]);
    await t.unmount();
  });

  it('replaces both cursors on a reset and starts fresh on reconnect', async () => {
    messagePage.mockResolvedValueOnce(recent)
      .mockResolvedValueOnce({ reset: true, entries: [row('replacement')], after: 'reset-tail' })
      .mockResolvedValueOnce(recent);
    const t = await mount(() => S1);
    await t.hook().loadSession(S1);
    t.sock().receive(EV.runStarted, { run_id: RUN, session_id: S1, input: 'q' });
    await act(async () => t.sock().receive(EV.runOutput, { run_id: RUN }));
    expect(t.store[S1].entries).toEqual([row('replacement')]);
    expect(t.store[S1].before).toBeUndefined();
    expect(t.store[S1].after).toBe('reset-tail');
    await t.reconnect();
    expect(messagePage).toHaveBeenLastCalledWith(S1, undefined);
    expect(t.store[S1].entries).toEqual(recent.entries);
    await t.unmount();
  });

  it('pages complete trace runs despite interleaving and preserves the loaded payload', async () => {
    const span = (id: number, run = id) => ({
      id: String(id), run_id: 'r' + run, span_id: 's' + id, name: 'model', kind: 'span',
      ended_at: '2026-01-01T00:00:01Z', payload_omitted: true,
    });
    const page = [...Array.from({ length: 21 }, (_, i) => span(i)), span(21, 0)];
    traces.mockResolvedValueOnce(page).mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce([span(0), span(21, 0)]).mockResolvedValueOnce(page);
    const t = await mount(() => S1);
    await act(async () => t.hook().loadTraces(S1));
    expect(t.store[S1].traceBefore).toBe('1');
    expect(t.store[S1].traceRuns.r0).toBeUndefined();
    apiMock.sessions.traceSpan.mockResolvedValueOnce({ ...span(4), data: '{"input":"expanded"}' });
    await t.hook().loadSpanPayload(S1, S1, 'r4', 's4');
    await act(async () => {
      t.hook().loadTraces(S1, 'older');
      t.hook().loadTraces(S1, 'older');
    });
    expect(traces).toHaveBeenCalledTimes(2);
    expect(traces).toHaveBeenLastCalledWith(S1, { summary: true, runLimit: 21, before: '1' });
    expect(t.store[S1]).toMatchObject({ traceRetry: 'older', traceBefore: '1', tracesError: 'offline' });
    await act(async () => t.hook().loadTraces(S1, t.store[S1].traceRetry));
    expect(Object.keys(t.store[S1].traceRuns)[0]).toBe('r0');
    expect(t.store[S1].traceRuns.r0).toHaveLength(2);
    expect(t.store[S1].traceBefore).toBeUndefined();
    await act(async () => t.hook().loadTraces(S1, 'all'));
    expect(traces).toHaveBeenLastCalledWith(S1, { summary: true });
    expect(t.store[S1].traceRuns.r4[0].data).toEqual({ input: 'expanded' });
    await t.unmount();
  });
});

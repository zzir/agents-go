// @vitest-environment jsdom
import { act, useState } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { SESSION_REMOVED } from '@/features/sessions/SessionPicker';
import { draftsFor } from './drafts';
import { MAX_FRAME_BYTES } from './messageSize';
import { EV } from './protocol';
import { createTaskRouter } from './taskEvents';
import { findToolCall, type TimelineEntry } from './timeline';
import type { SessionEvents } from './useAgentSocket';
import { useRunActions } from './useRunActions';
import { useSessionController } from './useSessionController';

const confirm = vi.fn();
vi.mock('@primer/react', () => ({ useConfirm: () => confirm }));
vi.mock('./toast', () => ({ toast: { error: vi.fn(), info: vi.fn(), success: vi.fn() } }));
const { sessions, workflows, inject } = vi.hoisted(() => ({
  sessions: { get: vi.fn(), create: vi.fn(), fork: vi.fn(), branch: vi.fn(), approveAll: vi.fn() },
  workflows: { list: vi.fn(), run: vi.fn() },
  inject: vi.fn(),
}));
vi.mock('./api', () => ({ api: { sessions, workflows, runs: { inject } }, getToken: () => 'token' }));

let events: SessionEvents;
const send = vi.fn();
const socket = {
  wsRef: { current: { isConnected: () => true, send } },
  sessionRunRef: { current: { a: 'run-a' } },
  loadSession: vi.fn(async () => {}), reloadSession: vi.fn(), deleteSession: vi.fn(),
  sendRun: vi.fn(), queueInput: vi.fn(), dropQueued: vi.fn(),
};
vi.mock('./useAgentSocket', () => ({
  useAgentSocket: (_update: unknown, next: SessionEvents) => { events = next; return { ...socket }; },
}));

let root: Root;
let session: ReturnType<typeof useSessionController>;
let run: ReturnType<typeof useRunActions>;
const setActivePanel = vi.fn();
const drafts = draftsFor('account');
function Probe({ hub }: { hub: boolean }) {
  const [activeSession, setActiveSession] = useState<string | null>(null);
  session = useSessionController({ activeSession, visibleSession: hub ? null : activeSession, setActiveSession, setActivePanel, drafts });
  run = useRunActions(session.run);
  return null;
}

const select = (id: string) => act(async () => session.selectSession(id));

beforeEach(async () => {
  vi.clearAllMocks();
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  sessions.get.mockResolvedValue({});
  sessions.create.mockResolvedValue({ id: 'new' });
  send.mockReturnValue(true);
  root = createRoot(document.createElement('div'));
  await act(async () => root.render(<Probe hub={false} />));
});

afterEach(() => {
  act(() => root.unmount());
  localStorage.clear();
  vi.unstubAllGlobals();
});

it('keeps current metadata, bindings and pending decisions when older reads arrive late', async () => {
  let first!: (detail: object) => void;
  let second!: (detail: object) => void;
  sessions.get.mockReturnValueOnce(new Promise(resolve => { first = resolve; }))
    .mockReturnValueOnce(new Promise(resolve => { second = resolve; }));
  await select('a');
  await select('b');
  act(() => {
    events.onWorkspaceBound('b', 'bound');
    events.onTitleUpdated('b', 'Broadcast title');
    events.onStatus({ session_id: 'b', status: 'idle', pending_count: 0 });
  });
  await act(async () => {
    second({ workspace_id: 'old', name: 'New Session', pending: [{ run_id: 'ended' }] });
    first({ name: 'A' });
  });
  expect(session.meta?.name).toBe('Broadcast title');
  expect(session.binding).toEqual({ workspaceId: 'bound' });
  expect(session.meta?.ownPending).toBeUndefined();
  expect(socket.loadSession.mock.calls).toEqual([['b']]);
  act(() => session.rename('b', 'New title'));
  expect(session.meta?.name).toBe('New title');
  act(() => events.onTitleUpdated('a', 'Late title'));
  expect(session.meta?.name).toBe('New title');
});

it('ignores replayed automatic titles before and after loading a manual name', async () => {
  let finish!: (detail: object) => void;
  sessions.get.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
  await select('a');
  act(() => events.onTitleUpdated('a', 'Automatic title'));
  await act(async () => finish({ name: 'Manual title' }));
  expect(session.meta?.name).toBe('Manual title');
  act(() => events.onTitleUpdated('a', 'Automatic title'));
  expect(session.meta?.name).toBe('Manual title');
});

it('keeps a local rename over a pending refresh but accepts the next snapshot', async () => {
  await select('a');
  let finish!: (detail: object) => void;
  sessions.get.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
  act(() => events.onDetailsChanged?.());
  act(() => {
    session.rename('a', 'Local title');
    events.onTitleUpdated('a', 'Replayed title');
  });
  await act(async () => finish({ name: 'Stale title' }));
  expect(session.meta?.name).toBe('Local title');

  sessions.get.mockResolvedValueOnce({ name: 'Server title' });
  await act(async () => events.onDetailsChanged?.());
  expect(session.meta?.name).toBe('Server title');
});

it('keeps action identities across streaming and ignores a late fork after switching', async () => {
  await select('a');
  const actions = session.actions, handlers = run;
  act(() => session.run.updateSS('a', s => ({ ...s, streaming: 'text' })));
  expect(session.actions).toBe(actions);
  expect(run).toBe(handlers);
  let finish!: (detail: object) => void;
  sessions.fork.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
  session.actions.onFork('message');
  expect(sessions.fork).toHaveBeenCalledWith('a', 'message');
  await select('b');
  await act(async () => finish({ id: 'fork' }));
  expect(session.run.activeSession).toBe('b');
  expect(session.currentSS.streaming).toBe('');
});

it('keeps newer task events and approvals when action responses arrive late', async () => {
  await select('a');
  const router = createTaskRouter(() => ({
    updateSS: session.run.updateSS, refreshTranscript: vi.fn(), scheduleFrame: vi.fn(),
    sessionOfRun: () => undefined, isDeleted: () => false,
  }));
  const task = { parent_session_id: 'a', task_id: 'task', attempt: 2 };
  const reply = session.actions.onPatchTask;
  act(() => router.taskUpdated({ ...task, status: 'input_required', pending_run_id: 'r2',
    pending_call_id: 'c2', pending_tool_name: 'lookup', pending_approval_id: 'pause2' }));
  const paused = session.currentSS.tasks.task;
  expect(paused.pendingDecision).toEqual({ run_id: 'r2', approval_id: 'pause2' });
  act(() => reply('a', 'task', { attempt: 2, status: 'working' }));
  expect.soft(session.currentSS.tasks.task).toBe(paused);
  act(() => reply('a', 'task', { attempt: 1, status: 'cancelled' }));
  expect.soft(session.currentSS.tasks.task).toBe(paused);
  act(() => reply('a', 'task', { attempt: 1, dismissed: true }));
  expect.soft(session.currentSS.tasks.task).toBe(paused);

  act(() => router.taskUpdated({ ...task, status: 'completed', summary: 'done' }));
  act(() => reply('a', 'task', { attempt: 2, status: 'working' }));
  expect(session.currentSS.tasks.task).toMatchObject({ status: 'completed', summary: 'done' });
});

it('clears a removed session behind a hub, including saved drafts and cached state', async () => {
  await select('a');
  drafts.saveDraft('a', 'pending');
  act(() => session.run.updateSS('a', s => ({ ...s, streaming: 'text' })));
  await act(async () => root.render(<Probe hub />));
  expect(events.activeSession()).toBeNull();
  act(() => { window.dispatchEvent(new CustomEvent(SESSION_REMOVED, { detail: 'a' })); });
  expect(socket.deleteSession).toHaveBeenCalledWith('a');
  expect(session.run.activeSession).toBeNull();
  expect(session.run.getSession('a').streaming).toBe('');
  expect(drafts.loadDraft('a')).toBe('');
});

it('creates only for a valid message and adopts the picks only after the matching start', async () => {
  drafts.saveSessionAgent('', 'agent');
  expect(await run.onSend('x'.repeat(MAX_FRAME_BYTES), 'agent')).toBe(false);
  expect(sessions.create).not.toHaveBeenCalled();
  socket.sendRun.mockResolvedValueOnce(false).mockResolvedValueOnce(true);
  expect(await run.onSend('first', 'agent')).toBe(false);
  expect(session.run.activeSession).toBeNull();
  expect(drafts.loadSessionAgent('')).toBe('agent');
  await act(async () => { expect(await run.onSend('second', 'agent', 'w')).toBe(true); });
  expect(session.run.activeSession).toBe('new');
  expect(socket.sendRun).toHaveBeenLastCalledWith(expect.objectContaining({
    input: 'second', input_id: expect.any(String), session_id: 'new', agent_config_id: 'agent', workspace_id: 'w',
  }));
  expect(drafts.loadSessionAgent('new')).toBe('agent');
  expect(drafts.loadSessionWorkspace('new')).toBe('w');
});

it('adopts an acknowledged first send without switching away from a later selection', async () => {
  let accept!: (ok: boolean) => void;
  socket.sendRun.mockReturnValueOnce(new Promise(resolve => { accept = resolve; }));
  const sent = run.onSend('first', 'agent', 'w');
  await select('b');
  expect(socket.sendRun).toHaveBeenCalledOnce();
  await act(async () => { accept(true); expect(await sent).toBe(true); });
  expect(session.run.activeSession).toBe('b');
  expect(drafts.loadSessionAgent('new')).toBe('agent');
  expect(drafts.loadSessionAgent('b')).toBe('');
});

it('drops late confirmation of a local IM reply after leaving that conversation', async () => {
  sessions.get.mockResolvedValueOnce({ origin: 'im', pending: [{ task_id: 'child' }, { run_id: 'paused' }] });
  await select('a');
  let accept!: (ok: boolean) => void;
  confirm.mockReturnValueOnce(new Promise(resolve => { accept = resolve; }));
  const sent = run.onLocalSend('call off the reply');
  expect(confirm).toHaveBeenCalledWith(expect.objectContaining({ content: expect.stringContaining('Run paused') }));
  await select('b');
  accept(true);
  expect(await sent).toBe(false);
  expect(socket.sendRun).not.toHaveBeenCalled();
});

it('uses the same first-send path for a picked workflow without losing the brief', async () => {
  const pick = { id: 'first', name: 'Review', revision: 'v1' };
  workflows.list.mockResolvedValue([pick, { id: 'second', name: 'Review docs' }]);
  await act(async () => { expect(await run.onSend('/workflow Review docs now', 'agent', 'w', [], pick)).toBe(true); });
  expect(workflows.run).toHaveBeenCalledWith('first', { session_id: 'new', input: 'docs now', workspace_id: 'w' }, expect.objectContaining({ revision: 'v1' }));
  expect(session.run.activeSession).toBe('new');
  expect(socket.reloadSession).toHaveBeenCalledWith('new');
  expect(socket.sendRun).not.toHaveBeenCalled();
});

it('controls the original live run and returns rejected input to the session that queued it', async () => {
  await select('a');
  expect(run.onCancel(true)).toBe(true);
  expect(send).toHaveBeenCalledWith(EV.runCancel, { run_id: 'run-a', mode: 'graceful' });
  act(() => session.run.updateSS('a', s => ({ ...s, liveRunId: 'run-a' })));
  let fail!: () => void;
  inject.mockReturnValueOnce(new Promise((_, reject) => { fail = () => reject(new Error('offline')); }));
  socket.dropQueued.mockReturnValueOnce(true);
  expect(run.onInject('steer me', 'steer')).toBe(true);
  await select('b');
  expect(run.onCancel()).toBe(false);
  await act(async () => fail());
  expect(drafts.loadDraft('a')).toBe('steer me');
  expect(drafts.loadDraft('b')).toBe('');
});

it('waits for the selected branch before deciding, then reloads conflicting approvals without resubmitting', async () => {
  await select('a');
  const decision = { run_id: 'run', approval_id: 'old' };
  const batch = { ...decision, tool_call_ids: ['x', 'y'] };
  act(() => session.run.updateSS('a', s => ({ ...s, branchPending: { leaf: 'new' } })));
  act(() => run.onApprove('x', 'once', decision));
  await act(async () => run.onApproveAll('a', batch));
  expect(send).not.toHaveBeenCalled();
  expect(sessions.approveAll).not.toHaveBeenCalled();
  act(() => session.run.updateSS('a', s => ({ ...s, branchPending: undefined })));
  sessions.approveAll.mockRejectedValueOnce({ status: 409 });
  await act(async () => run.onApproveAll('a', batch));
  expect(sessions.approveAll).toHaveBeenCalledOnce();
  expect(socket.reloadSession).toHaveBeenCalledWith('a');
});

it('prevents expired individual and batch decisions without carrying the deadline across pauses', async () => {
  const old = { run_id: 'run', approval_id: 'old' };
  sessions.get.mockResolvedValueOnce({ pending: [{ ...old, expires_at: '2000-01-01T00:00:00Z' }] });
  await select('a');
  act(() => run.onApprove('x', 'once', old));
  await act(async () => run.onApproveAll('a', { ...old, tool_call_ids: ['x', 'y'] }));
  expect(send).not.toHaveBeenCalled();
  expect(sessions.approveAll).not.toHaveBeenCalled();
  expect(socket.reloadSession).toHaveBeenCalledWith('a');
  act(() => run.onApprove('x', 'once', { ...old, approval_id: 'new' }));
  expect(send).toHaveBeenCalledOnce();
});

it('never marks an unsent decision and limits IM approval to one use', async () => {
  sessions.get.mockResolvedValueOnce({ origin: 'im', pending: [{ task_id: 'child', run_id: 'r' }] });
  await select('a');
  expect(session.meta?.ownPending).toBeUndefined();
  const decision = { run_id: 'r', approval_id: 'v' };
  const messages: TimelineEntry[] = [{ role: 'turn', runId: 'r', parts: [{ type: 'tools', toolCalls: [{
    tool_call_id: 'c', tool_name: 'tool', arguments: '{}', needs_approval: true, approval_id: 'v', status: null, output: null,
  }] }] }];
  act(() => session.run.updateSS('a', s => ({ ...s, messages })));
  send.mockReturnValueOnce(false);
  act(() => run.onReject('c', 'retry', decision));
  expect(send).toHaveBeenCalledWith(EV.toolReject, { ...decision, tool_call_id: 'c', reason: 'retry' });
  expect(session.currentSS.messages).toBe(messages);
  act(() => run.onApprove('c', 'always', decision));
  expect(send).toHaveBeenLastCalledWith(EV.toolApprove, { ...decision, tool_call_id: 'c', scope: 'once' });
  expect(findToolCall(session.currentSS.messages, 'c')?.status).toBe('approved');
});

it('keeps the draft and refuses sends and regeneration until the selected branch has loaded', async () => {
  await select('a');
  drafts.saveDraft('a', 'still editing');
  sessions.branch.mockResolvedValueOnce({ previous_leaf: 'old' });
  socket.reloadSession.mockImplementationOnce(async () => {
    session.run.updateSS('a', s => ({ ...s, loadError: 'offline', branchPending: { leaf: 'selected' } }));
  });
  await act(async () => { await run.onRegenerate('selected', 'agent'); });
  expect(send).not.toHaveBeenCalled();
  expect(await run.onSend('still editing', 'agent')).toBe(false);
  expect(await run.onSend('/workflow Review', 'agent')).toBe(false);
  expect(workflows.list).not.toHaveBeenCalled();
  expect(socket.sendRun).not.toHaveBeenCalled();
  expect(drafts.loadDraft('a')).toBe('still editing');
  act(() => session.actions.onRetryLoad());
  expect(socket.loadSession).toHaveBeenLastCalledWith('a');
});

it('does not regenerate if another window has already changed the selected attempt again', async () => {
  await select('a');
  sessions.branch.mockResolvedValueOnce({ previous_leaf: 'old' });
  socket.reloadSession.mockImplementationOnce(async () => {
    session.run.updateSS('a', s => ({ ...s, branchPending: undefined,
      messages: [{ role: 'user', content: 'another question', entryId: 'other' }] }));
  });
  await act(async () => { await run.onRegenerate('selected', 'agent'); });
  expect(send).not.toHaveBeenCalled();
  expect(sessions.branch).toHaveBeenCalledTimes(1);
});

it('restores the previous branch if the connection drops during regeneration', async () => {
  sessions.branch.mockResolvedValueOnce({ previous_leaf: 'previous' }).mockResolvedValueOnce({ previous_leaf: 'selected' });
  await select('a');
  const reload = async (sid: string, entryId: string) => {
    session.run.updateSS(sid, s => ({ ...s, branchPending: undefined,
      messages: [{ role: 'user', content: 'original prompt', entryId }] }));
  };
  socket.reloadSession.mockImplementationOnce(reload).mockImplementationOnce(reload);
  send.mockReturnValueOnce(false);
  await act(async () => { await run.onRegenerate('selected', 'agent', 'w'); });
  expect(send).toHaveBeenCalledWith(EV.runCreate, { session_id: 'a', input: '', workspace_id: 'w', agent_config_id: 'agent' });
  expect(sessions.branch.mock.calls).toEqual([['a', 'selected'], ['a', 'previous']]);
  expect(socket.reloadSession.mock.calls).toEqual([['a', 'selected'], ['a', 'previous']]);
});

// @vitest-environment jsdom
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { act } from 'react';
import { createRoot } from 'react-dom/client';

// The list filters the current conversations on each read.
const { rows } = vi.hoisted(() => ({ rows: { value: [] as { id: string; name: string; status?: string }[], lists: 0 } }));
vi.mock('@/lib/api', () => ({ api: { sessions: { list: async (opts?: { attention?: boolean }) => {
  rows.lists++;
  return opts?.attention ? rows.value.filter(r => r.status === 'requires_action' || r.status === 'failed') : rows.value;
} } } }));
vi.mock('@primer/react', () => ({ useConfirm: () => async () => true }));
import { invalidate } from '@/lib/apiCache';
import { SESSION_LISTS } from '@/lib/sessionPages';
const notify = vi.hoisted(() => vi.fn());
vi.mock('@/lib/attention', async importOriginal => ({ ...(await importOriginal<typeof import('@/lib/attention')>()), notifyAttention: notify }));
import { useSessionAttention } from '@/features/sessions/useSessionAttention';
import type { SessionStatus } from '@/lib/protocol';

const g = globalThis as Record<string, unknown>;
let savedActEnv: unknown;
beforeAll(() => { savedActEnv = g.IS_REACT_ACT_ENVIRONMENT; g.IS_REACT_ACT_ENVIRONMENT = true; });
afterAll(() => { if (savedActEnv === undefined) delete g.IS_REACT_ACT_ENVIRONMENT; else g.IS_REACT_ACT_ENVIRONMENT = savedActEnv; });
beforeEach(() => { invalidate(SESSION_LISTS); notify.mockClear(); rows.lists = 0; document.title = 'agents-go'; });

function Signals({ announced }: { announced: Record<string, SessionStatus> }) {
  const { waiting, spoken } = useSessionAttention(announced);
  return <><output>{waiting}</output><div aria-live="polite">{spoken}</div></>;
}

async function mount(announced: Record<string, SessionStatus>) {
  const host = document.createElement('div');
  document.body.appendChild(host);
  const root = createRoot(host);
  const render = (next: Record<string, SessionStatus>) => act(async () => { root.render(<Signals announced={next} />); });
  await render(announced);
  await act(async () => {});
  const spoken = () => host.querySelector('[aria-live="polite"]')!.textContent;
  const waiting = () => Number(host.querySelector('output')!.textContent);
  return { render, spoken, waiting, unmount: () => { act(() => root.unmount()); host.remove(); } };
}

describe('useSessionAttention', () => {
  // The title counts what the server says is waiting — the list's rows under
  // the statuses announced since — and nothing at load is spoken as news.
  it('counts the waiting conversations in the title, and is quiet about what was already so', async () => {
    rows.value = [
      { id: 'a', name: 'Alpha', status: 'requires_action' },
      { id: 'b', name: 'Beta', status: 'running' },
    ];
    const m = await mount({});
    expect(document.title).toBe('(1) waiting · agents-go');
    expect(m.waiting()).toBe(1);
    expect(m.spoken()).toBe('');
    expect(notify).not.toHaveBeenCalled();

    await m.render({ b: 'running', unknown: 'awaiting_requester' });
    expect(rows.lists).toBe(1);
    rows.value[1].status = 'requires_action';
    await m.render({ b: 'requires_action' });
    expect(rows.lists).toBe(2);
    expect(document.title).toBe('(2) waiting · agents-go');
    expect(m.waiting()).toBe(2);
    expect(m.spoken()).toBe('Beta needs your approval');
    expect(notify.mock.calls).toEqual([['Beta needs your approval', 'b']]);

    // The decision was made: the count drops, the line is cleared, and the
    // next time it waits it is said again.
    await m.render({ b: 'running' });
    expect(document.title).toBe('(1) waiting · agents-go');
    expect(m.spoken()).toBe('');
    await m.render({ b: 'requires_action' });
    expect(m.spoken()).toBe('Beta needs your approval');
    expect(notify).toHaveBeenCalledTimes(2);
    await m.render({ a: 'idle', b: 'running' });
    expect(m.waiting()).toBe(0);
    expect(document.title).toBe('agents-go');
    expect(rows.lists).toBe(2);

    m.unmount();
    expect(document.title).toBe('agents-go');
  });

  it('says a failure, and repeats nothing a row already said', async () => {
    rows.value = [
      { id: 'a', name: 'Alpha', status: 'requires_action' },
      { id: 'b', name: 'Beta', status: 'running' },
    ];
    const m = await mount({});
    // The announcement only confirms the row: not news.
    await m.render({ a: 'requires_action' });
    expect(m.spoken()).toBe('');
    expect(notify).not.toHaveBeenCalled();
    rows.value[1].status = 'failed';
    await m.render({ a: 'requires_action', b: 'failed' });
    expect(m.spoken()).toBe('Beta failed');
    expect(notify.mock.calls).toEqual([['Beta failed', 'b']]);
    // Two changes in one render: the one with nothing to say does not swallow
    // the other's line.
    await m.render({ a: 'idle', b: 'requires_action' });
    expect(m.spoken()).toBe('Beta needs your approval');
    m.unmount();
  });

  // A conversation made in another tab is not in this one's list: the status
  // announced for it relists once, and it is then counted and named.
  it('relists once for a conversation it has not listed, then counts and names it', async () => {
    rows.value = [{ id: 'a', name: 'Alpha', status: 'idle' }];
    const m = await mount({});
    expect(rows.lists).toBe(1);
    rows.value = [...rows.value, { id: 'n', name: 'Nightly', status: 'requires_action' }];
    await m.render({ n: 'requires_action' });
    await act(async () => {});
    expect(rows.lists).toBe(2);
    expect(document.title).toBe('(1) waiting · agents-go');
    expect(m.spoken()).toBe('Nightly needs your approval');
    expect(notify.mock.calls).toEqual([['Nightly needs your approval', 'n']]);
    // One the list never returns (deleted since) is asked for once, not forever.
    await m.render({ n: 'requires_action', gone: 'failed' });
    await act(async () => {});
    await act(async () => {});
    expect(rows.lists).toBe(3);
    // After the list drops a resolved alert, the next one needs a fresh lookup.
    rows.value = [];
    await m.render({ n: 'idle' });
    await act(async () => { invalidate(SESSION_LISTS); });
    rows.value = [{ id: 'n', name: 'Nightly', status: 'requires_action' }];
    await m.render({ n: 'requires_action' });
    expect(m.waiting()).toBe(1);
    expect(notify).toHaveBeenCalledTimes(2);
    m.unmount();
  });

  // After an outage the announcements start over and the list is read again:
  // what moved in between is still news.
  it('says what a relist shows to have changed', async () => {
    rows.value = [{ id: 'a', name: 'Alpha', status: 'running' }];
    const m = await mount({ a: 'running' });
    rows.value = [{ id: 'a', name: 'Alpha', status: 'failed' }, { id: 'q', name: 'Quiet', status: 'idle' }];
    await m.render({});
    await act(async () => { invalidate(SESSION_LISTS); });
    expect(m.spoken()).toBe('Alpha failed');
    expect(notify.mock.calls).toEqual([['Alpha failed', 'a']]);
    m.unmount();
  });
});

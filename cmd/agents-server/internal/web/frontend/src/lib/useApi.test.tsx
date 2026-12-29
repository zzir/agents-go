// @vitest-environment jsdom
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
// hooks.ts imports useConfirm; Primer's dist drags CSS vitest can't load.
vi.mock('@primer/react', () => ({ useConfirm: () => async () => true }));
import { invalidate, useApi } from '@/lib/hooks';
import { CACHE_TTL_MS, fetchShared, getCached, publish } from '@/lib/apiCache';
import { useMeLoader } from '@/lib/me';

const g = globalThis as Record<string, unknown>;
let savedActEnv: unknown;
beforeAll(() => { savedActEnv = g.IS_REACT_ACT_ENVIRONMENT; g.IS_REACT_ACT_ENVIRONMENT = true; });
afterAll(() => { if (savedActEnv === undefined) delete g.IS_REACT_ACT_ENVIRONMENT; else g.IS_REACT_ACT_ENVIRONMENT = savedActEnv; });

type Result = ReturnType<typeof useApi<string[]>>;

// Mounts one useApi consumer of `key` and exposes what it returned last.
async function mount(key: string, fetcher: () => Promise<string[]>) {
  let last!: Result;
  function Probe() { last = useApi(fetcher, [], key); return null; }
  const root = createRoot(document.createElement('div'));
  await act(async () => { root.render(<Probe />); });
  return { last: () => last, unmount: () => act(async () => { root.unmount(); }) };
}

describe('useApi shared cache', () => {
  it('shares one request between concurrent consumers and serves the answer to a later mount', async () => {
    const fetcher = vi.fn(async () => ['a']);
    const a = await mount('k1', fetcher);
    const b = await mount('k1', fetcher);
    expect(fetcher).toHaveBeenCalledTimes(1);
    expect(a.last().data).toEqual(['a']);
    expect(b.last().data).toEqual(['a']);

    const c = await mount('k1', fetcher);
    expect(fetcher).toHaveBeenCalledTimes(1);
    expect(c.last().loading).toBe(false);
    expect(c.last().data).toEqual(['a']);
    await a.unmount(); await b.unmount(); await c.unmount();
  });

  it('drops cached and in-flight private IM data before another in-place sign-in', async () => {
    const account = await mount('im:accounts', async () => ['private alias']);
    await account.unmount();
    let resolve!: (value: string[]) => void;
    const pending = fetchShared('im:schedules', () => new Promise<string[]>(done => { resolve = done; }));
    function SignedOut() {
      useMeLoader(false);
      return null;
    }
    const root = createRoot(document.createElement('div'));
    await act(async () => { root.render(<SignedOut />); });
    resolve(['private schedule']);
    await pending;
    expect(getCached('im:accounts')).toBeUndefined();
    expect(getCached('im:schedules')).toBeUndefined();
    const next = await mount('im:accounts', async () => ['new account']);
    expect(next.last().data).toEqual(['new account']);
    await next.unmount();
    await act(async () => { root.unmount(); });
  });

  it('a reload anywhere reaches every consumer of the key', async () => {
    let n = 0;
    const fetcher = vi.fn(async () => ['v' + ++n]);
    const a = await mount('k2', fetcher);
    const b = await mount('k2', fetcher);
    await act(async () => { await a.last().reload(); });
    expect(b.last().data).toEqual(['v2']);
    await a.unmount(); await b.unmount();
  });

  it('invalidate drops the entry and refetches the mounted consumers', async () => {
    let n = 0;
    const fetcher = vi.fn(async () => ['v' + ++n]);
    const a = await mount('k3', fetcher);
    expect(a.last().data).toEqual(['v1']);
    await act(async () => { invalidate(/^k3$/); });
    expect(fetcher).toHaveBeenCalledTimes(2);
    expect(a.last().data).toEqual(['v2']);
    await a.unmount();

    // Gone from the cache: the next mount fetches afresh.
    await act(async () => { invalidate('k3'); });
    const b = await mount('k3', fetcher);
    expect(fetcher).toHaveBeenCalledTimes(3);
    expect(b.last().data).toEqual(['v3']);
    await b.unmount();
  });

  it('mutateData reaches every consumer of the key and a later mount', async () => {
    const fetcher = vi.fn(async () => ['a']);
    const a = await mount('k5', fetcher);
    const b = await mount('k5', fetcher);
    await act(async () => { a.last().mutateData(prev => [...(prev || []), 'b']); });
    expect(a.last().data).toEqual(['a', 'b']);
    expect(b.last().data).toEqual(['a', 'b']);
    const c = await mount('k5', fetcher);
    expect(c.last().data).toEqual(['a', 'b']);
    expect(fetcher).toHaveBeenCalledTimes(1);
    await a.unmount(); await b.unmount(); await c.unmount();
  });

  it.each(['success', 'error'])('ignores an old %s on both mounts while a post-mutation reload runs', async outcome => {
    const key = 'workspaces:' + outcome;
    let finishOld!: () => void, finishNew!: () => void;
    const old = new Promise<string[]>((resolve, reject) => {
      finishOld = () => outcome === 'success' ? resolve(['old']) : reject(new Error('stale'));
    });
    const fresh = new Promise<string[]>(resolve => { finishNew = () => resolve(['old', 'created']); });
    const fetcher = vi.fn(() => fresh).mockReturnValueOnce(old);
    const a = await mount(key, fetcher);
    const b = await mount(key, fetcher);
    expect(fetcher).toHaveBeenCalledTimes(1);
    act(() => {
      a.last().mutateData(prev => [...(prev ?? []), 'created']);
      void a.last().reload();
    });
    const c = await mount(key, fetcher);
    expect.soft(c.last().data).toEqual(['created']);
    expect.soft(fetcher).toHaveBeenCalledTimes(2);
    await act(async () => finishOld());
    expect.soft(a.last()).toMatchObject({ data: ['created'], loading: true, error: null });
    expect.soft(b.last()).toMatchObject({ data: ['created'], loading: false, error: null });
    expect.soft(getCached(key)?.data).toEqual(['created']);
    await act(async () => finishNew());
    expect(a.last()).toMatchObject({ data: ['old', 'created'], loading: false, error: null });
    expect(b.last().data).toEqual(a.last().data);
    expect(c.last().data).toEqual(a.last().data);
    expect(getCached(key)?.data).toEqual(a.last().data);
    await a.unmount(); await b.unmount(); await c.unmount();
  });

  it('keeps the original expiry after an edit and lets a no-op leave revalidation alone', async () => {
    const key = 'expired';
    const at = Date.now() - CACHE_TTL_MS - 1;
    publish(key, ['cached'], at);
    let finish!: (rows: string[]) => void;
    const fetcher = vi.fn(() => new Promise<string[]>(resolve => { finish = resolve; }));
    const a = await mount(key, fetcher);
    const finishOld = finish;
    act(() => a.last().mutateData(() => ['edited']));
    expect(getCached(key)?.at).toBe(at);
    const b = await mount(key, fetcher);
    expect(fetcher).toHaveBeenCalledTimes(2);
    expect(b.last().data).toEqual(['edited']);
    act(() => a.last().mutateData(prev => prev));
    await act(async () => finish(['confirmed']));
    await act(async () => finishOld(['stale']));
    expect(a.last().data).toEqual(['confirmed']);
    expect(b.last().data).toEqual(['confirmed']);
    expect(getCached(key)?.data).toEqual(['confirmed']);
    await a.unmount(); await b.unmount();
  });

  it('a failed fetch is not cached: the next mount retries', async () => {
    let fail = true;
    const fetcher = vi.fn(async () => { if (fail) throw new Error('boom'); return ['ok']; });
    const a = await mount('k4', fetcher);
    expect(a.last().error).toBe('boom');
    expect(a.last().data).toBeNull();
    await a.unmount();
    fail = false;
    const b = await mount('k4', fetcher);
    expect(fetcher).toHaveBeenCalledTimes(2);
    expect(b.last().data).toEqual(['ok']);
    await b.unmount();
  });
});

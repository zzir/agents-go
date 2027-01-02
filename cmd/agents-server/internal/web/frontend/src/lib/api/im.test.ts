// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest';
import { api, authConfig, clearToken, exchangeCode, login, setToken } from '../api';

afterEach(() => { clearToken(); vi.unstubAllGlobals(); });

it('keeps public authentication anonymous even if another credential exists', async () => {
  setToken('old', { persist: false });
  const requests: Request[] = [];
  vi.stubGlobal('fetch', async (request: Request) => {
    requests.push(request);
    return Response.json({ ok: true, mode: 'oauth', token: 'session', user: { id: 'viewer' } });
  });
  await authConfig();
  await login('new');
  await exchangeCode('once');
  await api.auth.me();
  expect(requests.map(r => r.headers.get('Authorization'))).toEqual([null, null, null, 'Bearer session']);
  expect(await requests[1].json()).toEqual({ token: 'new' });
  expect(await requests[2].json()).toEqual({ code: 'once' });
});

it('distinguishes complete IM history, metadata alone and a run filter on the wire', async () => {
  const paths: string[] = [];
  vi.stubGlobal('fetch', async (request: Request) => {
    paths.push(new URL(request.url).search);
    return Response.json({});
  });
  await api.im.history('s');
  await api.im.history('s', []);
  await api.im.history('s', ['r1', 'r2']);
  expect(paths).toEqual(['', '?run_ids=', '?run_ids=r1%2Cr2']);
});

it('binds a retry to the original schedule review and command identity', async () => {
  const requests: Request[] = [];
  vi.stubGlobal('fetch', async (r: Request) => {
    requests.push(r);
    if (requests.length === 1) throw new TypeError('connection closed');
    return Response.json({ id: 'execution' });
  });
  const retry = () => api.im.schedules.fire('s', 's.4', 'request');
  await expect(retry()).rejects.toThrow();
  expect(requests).toHaveLength(1);
  await retry();
  for (const r of requests) {
    expect(r.headers.get('Expected-Revision')).toBe('s.4');
    expect(await r.json()).toEqual({ request_id: 'request' });
  }
});

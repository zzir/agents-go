// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest';
import { api } from '../api';

afterEach(() => vi.unstubAllGlobals());

it('keeps an explicit unpin and the reviewed tree on deletion', async () => {
  const requests: Request[] = [];
  vi.stubGlobal('fetch', async (r: Request) => {
    requests.push(r);
    return r.method === 'DELETE' ? new Response(null, { status: 204 }) : Response.json({});
  });
  const original = { revision: 'session.2', set_revision: 'children' };
  await api.sessions.pin('s', false, original);
  await api.sessions.delete('s', original);
  expect(requests[0].method).toBe('PATCH');
  expect(await requests[0].json()).toEqual({ pinned: false });
  expect(requests[0].headers.get('Expected-Revision')).toBe(original.revision);
  expect(requests[1].headers.get('Expected-Set-Revision')).toBe(original.set_revision);
});

it('encodes a nested memory key once without creating a query or fragment', async () => {
  const key = 'notes/研发 +?#/%2F';
  const fetch = vi.fn().mockResolvedValue(Response.json({}));
  vi.stubGlobal('fetch', fetch);
  await api.sessions.memoryKey('s', key);
  const url = new URL(fetch.mock.calls[0][0].url);
  expect(decodeURIComponent(url.pathname)).toBe('/api/v1/sessions/s/memory/' + key);
  expect(url.search + url.hash).toBe('');
});

it('only interprets workflow state on workflow tasks', async () => {
  const graph = { step_id: 'start', steps: [{ id: 'start' }] };
  vi.stubGlobal('fetch', async () => Response.json([
    { task_id: 'shell', kind: 'command', state: { call_id: 'private' } },
    { task_id: 'invalid', kind: 'workflow', state: { steps: [null] } },
    { task_id: 'valid', kind: 'workflow', state: graph },
  ]));
  const tasks = await api.sessions.tasks('s');
  expect(tasks.map(t => t.state)).toEqual([undefined, undefined, graph]);
});
// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest';
import { api, setToken } from '../api';

afterEach(() => vi.unstubAllGlobals());

it('sends only the original workflow versions and does not retry a stale write', async () => {
  setToken('test', { persist: false });
  const review = { revision: 'first.7', set_revision: 'reviewed' };
  const input = { name: 'Review', description: 'Check', steps: [{ id: 'step', prompt: 'check', agent_config_id: 'agent' }], budget: {} };
  const requests: Request[] = [];
  vi.stubGlobal('fetch', async (r: Request) => {
    requests.push(r);
    if (r.method === 'DELETE') return new Response(null, { status: 204 });
    return Response.json({ error: { code: 'revision_conflict', message: 'Review again' } }, { status: 409 });
  });
  await expect(api.workflows.update('abc', input, review)).rejects.toMatchObject({ status: 409, code: 'revision_conflict' });
  await expect(api.workflows.delete('abc', review)).resolves.toBeNull();
  expect(requests.map(r => r.method)).toEqual(['PUT', 'DELETE']);
  for (const r of requests) {
    expect(r.url).toBe(location.origin + '/api/v1/workflows/abc');
    expect(r.headers.get('expected-revision')).toBe('first.7');
    expect(r.headers.get('authorization')).toBe('Bearer test');
  }
  expect(await requests[0].json()).toEqual(input);
  expect(requests[1].headers.get('expected-set-revision')).toBe('reviewed');
  expect(requests[1].body).toBeNull();
});

it('serializes a reviewed trigger without fields from the previous target or schedule', async () => {
  setToken('test', { persist: false });
  const requests: Request[] = [];
  vi.stubGlobal('fetch', async (request: Request) => {
    requests.push(request);
    return Response.json({});
  });
  const row = { kind: 'webhook' as const, target: 'agent' as const, agent_config_id: 'a', session_id: 's', enabled: false, revision: 't.4', workflow_id: 'old', schedule: '@hourly' };
  await api.triggers.update('t', row);
  expect(requests).toHaveLength(1);
  expect(requests[0].headers.get('expected-revision')).toBe('t.4');
  expect(await requests[0].json()).toEqual({ kind: 'webhook', target: 'agent', agent_config_id: 'a', session_id: 's', enabled: false });
});

it('normalizes untrusted task state on the cross-session workflow list', async () => {
  setToken('test', { persist: false });
  const state = { step_id: 'first', steps: [{ id: 'first' }] };
  vi.stubGlobal('fetch', async () => Response.json({
    items: [{ task_id: 'a', kind: 'workflow', state }, { task_id: 'b', kind: 'workflow', state: { step_id: 'first' } }],
    total: 2,
  }));
  const page = await api.tasks.list();
  expect(page.items.map(row => row.state)).toEqual([state, undefined]);
});

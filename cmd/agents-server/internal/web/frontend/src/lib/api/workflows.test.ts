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

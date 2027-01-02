// @vitest-environment jsdom
import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { invalidate } from '@/lib/apiCache';
import { remember } from '@/lib/recent';
import type { Filter } from './commands';
import { useResults } from './useResults';

vi.mock('@primer/react', () => ({ useConfirm: () => async () => true }));

let root: Root;
let result: ReturnType<typeof useResults>;
const requests: string[] = [];
function Probe({ filter, query }: { filter: Filter; query: string }) {
  result = useResults('me', [], false, query, filter, 100);
  return null;
}
async function show(filter: Filter, query = '') {
  await act(async () => { root.render(<Probe filter={filter} query={query} />); });
}

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  root = createRoot(document.createElement('div'));
  vi.stubGlobal('fetch', vi.fn(async (request: string | Request) => {
    const url = typeof request === 'string' ? request : new URL(request.url).pathname + new URL(request.url).search;
    requests.push(url.slice('/api/v1/'.length));
    return Response.json([]);
  }));
});
afterEach(async () => {
  await act(async () => root.unmount());
  invalidate(/.*/);
  requests.length = 0;
  localStorage.clear();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const resources = ['providers', 'skills', 'mcp-servers', 'sandboxes'];
it.each<[Filter, string[]]>([
  ['All', ['sessions?limit=5']],
  ['Settings', []],
  ['Sessions', ['sessions?limit=100']],
  ['Workspaces', ['workspaces', 'sandboxes']],
  ['Agents', ['agents']],
  ['Workflows', ['workflows']],
  ['Resources', resources],
])('limits %s to the sources it displays', async (scope, paths) => {
  await show(scope);
  expect(requests.sort()).toEqual([...paths].sort());
  expect(result.busy).toBe(false);
});

it('resolves only this account’s recent catalogs and stops listening when hidden', async () => {
  remember('me', 'workflow', 'w');
  remember('other', 'agent', 'a');
  await show('All');
  await show('Settings');
  await act(async () => invalidate('workflows'));
  expect(requests).toEqual(['sessions?limit=5', 'workflows']);
  await show('Workflows');
  expect(requests).toEqual(['sessions?limit=5', 'workflows', 'workflows']);
});

it('searches across catalogs once, debounces session titles and discards a slow answer', async () => {
  vi.useFakeTimers();
  let resolve!: (response: Response) => void;
  vi.mocked(fetch).mockReturnValueOnce(new Promise<Response>(done => { resolve = done; }));
  await show('All');
  await show('All', 'a');
  await show('All', 'ab');
  await act(async () => vi.advanceTimersByTimeAsync(180));
  await act(async () => resolve(Response.json([{ id: 'old', name: 'Old result' }])));
  expect(requests.sort()).toEqual([...resources, 'workspaces', 'agents', 'workflows', 'sessions?limit=5&q=ab'].sort());
  expect(result.groups.flatMap(g => g.rows).some(r => r.id === 'old')).toBe(false);
  expect(result.busy).toBe(false);
});

it('retries only a failed visible catalog', async () => {
  vi.mocked(fetch).mockResolvedValueOnce(Response.json({ error: 'offline' }, { status: 503 }));
  await show('Workflows');
  expect(result.retry).toBeTruthy();
  await act(async () => result.retry!());
  expect(requests).toEqual(['workflows']);
  expect(result.retry).toBeNull();
});

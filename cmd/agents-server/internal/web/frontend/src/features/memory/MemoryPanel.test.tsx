// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, type ReactNode, type HTMLAttributes, type InputHTMLAttributes } from 'react';
import { createRoot } from 'react-dom/client';

const confirm = vi.hoisted(() => vi.fn(async (_options: { content: ReactNode }) => true));
vi.mock('@primer/react', () => {
  const Box = ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  const Input = ({ value, onChange }: InputHTMLAttributes<HTMLInputElement>) => <input value={value} onChange={onChange} />;
  return {
    PageHeader: Object.assign(Box, { Title: Box, TitleArea: Box, Actions: Box }),
    FormControl: Object.assign(Box, { Label: Box, Caption: Box }),
    Button: ({ children, onClick, disabled }: HTMLAttributes<HTMLButtonElement> & { disabled?: boolean }) => (
      <button type="button" onClick={onClick} disabled={disabled}>{children}</button>
    ),
    TextInput: Input, Textarea: Input, Stack: Box, Label: Box, Flash: Box, useConfirm: () => confirm,
  };
});
vi.mock('@/components/Loading', () => ({ Loading: () => null }));
vi.mock('@/lib/markdown', () => ({ useAsyncMarkdown: (text: string) => text }));
import { MemoryPanel } from './MemoryPanel';

const file = (key: string) => ({ id: key.replace('/', '-'), key, bytes: 13, version: 'v+' + key });
const scopes = [
  { scope_kind: 'global', scope_id: '', name: 'Global', can_write: false, can_delete: false },
  { scope_kind: 'user', scope_id: 'me', name: 'Personal', can_write: true, can_delete: true },
  { scope_kind: 'agent', scope_id: 'mine', name: 'Writer', can_write: true, can_delete: true },
  { scope_kind: 'agent', scope_id: 'other', name: 'Reader', can_write: false, can_delete: false },
  { scope_kind: 'agent', scope_id: 'one', name: 'Twin', can_write: true, can_delete: true },
  { scope_kind: 'agent', scope_id: 'two', name: 'Twin', can_write: false, can_delete: false },
  { scope_kind: 'chat', scope_id: 'place', name: 'team', account_id: 'a1', account_name: 'Scout', can_write: true, can_delete: true },
  { scope_kind: 'chat', scope_id: 'dm', name: 'Alice', dm: true, account_id: 'a2', account_name: 'Ops', can_write: true, can_delete: true },
];
const requests: { path: string; method: string; body?: unknown }[] = [];
const fetchMock = vi.fn(async (url: string, opts: RequestInit) => {
  const path = url.slice('/api/v1/memories'.length);
  requests.push({ path, method: opts.method ?? 'GET', body: opts.body && JSON.parse(String(opts.body)) });
  const { searchParams } = new URL(url, 'http://localhost');
  if (opts.method === 'PUT' || opts.method === 'POST' && !path) {
    return Response.json({ error: { message: 'File changed' } }, { status: 409 });
  }
  if (opts.method) return new Response(null, { status: 204 });
  if (path === '/scopes') return Response.json(scopes);
  if (path.startsWith('/files?')) {
    const kind = searchParams.get('scope_kind');
    const personal = kind === 'user';
    const first = personal && !searchParams.has('after');
    const files = first ? ['a', 'a/notes.md'] : personal ? ['ab/k', 'MEMORY.md'] : ['root.md'];
    return Response.json({ files: files.map(file), can_write: personal || kind === 'agent' || kind === 'chat', can_delete: personal || kind === 'chat', next: first ? 'a/notes.md' : '' });
  }
  return Response.json({ ...file('a/notes.md'), content: 'Current note', metadata: '{"tag":42}' });
});

let host: HTMLElement;
let root: ReturnType<typeof createRoot>;
beforeEach(async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal('fetch', fetchMock);
  requests.length = 0;
  confirm.mockClear();
  host = document.createElement('div');
  document.body.append(host);
  root = createRoot(host);
  await act(async () => { root.render(<MemoryPanel />); });
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

const button = (label: string) => [...host.querySelectorAll('button')].find(b => (b.getAttribute('aria-label') || b.textContent) === label);
const click = async (label: string) => act(async () => { button(label)!.click(); });
const input = async (index: number, text: string) => act(async () => {
  const el = host.querySelectorAll('input')[index];
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(el, text);
  el.dispatchEvent(new Event('input', { bubbles: true }));
});

describe('MemoryPanel', () => {
  it('groups Slack locations by account and clears just one location by its entire versioned set', async () => {
    expect(button('#team')?.closest('details')?.textContent).toContain('Scout');
    expect(button('DM with Alice')?.closest('details')?.textContent).toContain('Ops');
    await click('#team');
    expect(requests[requests.length - 1].path).toBe('/files?scope_kind=chat&scope_id=place&limit=100');
    await click('Clear chat memory');
    expect(confirm).toHaveBeenCalledTimes(1);
    expect(requests.find(r => r.method === 'POST')?.body).toEqual({
      scope_kind: 'chat', scope_id: 'place', key: '/', expected: [{ key: 'root.md', version: 'v+root.md' }],
    });
  });

  it('checks scope and directory permissions, fetches only selected metadata and opens bodies by id', async () => {
    expect(button('New file')).toBeUndefined();
    expect(button('Delete memory root.md')).toBeUndefined();
    expect(requests.map(r => r.path)).toEqual(['/scopes', '/files?scope_kind=global&scope_id=&limit=100']);
    await click('Writer');
    expect(button('New file')).toBeDefined();
    expect(button('Delete memory root.md')).toBeUndefined();
    expect(button('Twin · one')).toBeDefined();
    expect(button('Twin · two')).toBeDefined();
    await click('Reader');
    expect(button('New file')).toBeUndefined();
    await click('Personal');
    expect(requests.slice(-2).map(r => r.path)).toEqual([
      '/files?scope_kind=user&scope_id=me&limit=100',
      '/files?scope_kind=user&scope_id=me&limit=100&after=a%2Fnotes.md',
    ]);
    expect(host.querySelector('.memory-tree .memory-node')?.getAttribute('aria-label')).toBe('MEMORY.md');
    expect(host.textContent).toContain('Rename the file');
    await click('a/notes.md');
    expect(requests[requests.length - 1]?.path).toBe('/a-notes.md');
    expect(host.textContent).toContain('Current note');
  });

  it('pins the rename to the opened version, keeps metadata and does not discard a conflicting edit', async () => {
    await click('Personal');
    await click('a/notes.md');
    await click('Edit');
    await input(0, 'team/notes.md');
    await input(1, 'new text');
    await click('Save');
    expect(confirm).toHaveBeenCalledTimes(1);
    expect(requests[requests.length - 1]).toEqual({ method: 'PUT', path: '/a-notes.md', body: {
      scope_kind: 'user', scope_id: 'me', key: 'team/notes.md', content: 'new text', metadata: '{"tag":42}', version: 'v+a/notes.md',
    } });
    expect(host.textContent).toContain('File changed');
    expect(host.querySelectorAll('input')[1].value).toBe('new text');
    confirm.mockResolvedValueOnce(false);
    await click('Cancel');
    expect(host.querySelectorAll('input')[1].value).toBe('new text');
  });

  it('confirms a subtree once, excluding both an old same-name file and adjacent prefixes', async () => {
    await click('Personal');
    await click('Delete memory a/');
    expect(confirm).toHaveBeenCalledTimes(1);
    expect(requests.find(r => r.method === 'POST')).toEqual({
      method: 'POST', path: '/delete-directory',
      body: { scope_kind: 'user', scope_id: 'me', key: 'a/', expected: [{ key: 'a/notes.md', version: 'v+a/notes.md' }] },
    });
    await click('Delete memory a');
    expect(requests.find(r => r.method === 'DELETE')?.path).toBe('/a?version=v%2Ba');
  });

  it('offers a missing index as a create-only new file', async () => {
    await click('Writer');
    await click('Create MEMORY.md');
    await input(1, 'Topics');
    await click('Save');
    expect(requests[requests.length - 1]?.body).toEqual({
      scope_kind: 'agent', scope_id: 'mine', key: 'MEMORY.md', content: 'Topics', metadata: '', create_only: true,
    });
    expect(confirm).not.toHaveBeenCalled();
  });
});

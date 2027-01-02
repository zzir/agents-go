// @vitest-environment jsdom
import { mockRequest } from '@/lib/api/mockRequest';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, type ReactNode, type InputHTMLAttributes } from 'react';
import type { TreeViewItemProps } from '@primer/react';
import { createRoot } from 'react-dom/client';

const confirm = vi.hoisted(() => vi.fn(async (_options: { content: ReactNode }) => true));
vi.mock('@primer/react', async () => {
  const Box = ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  const Item = ({ id, children, 'aria-label': label, current, expanded, onExpandedChange, onSelect, secondaryActions }: TreeViewItemProps) => (
    <li id={id} role="treeitem" aria-label={label} aria-current={current} aria-expanded={expanded ?? undefined} tabIndex={-1}
      onClick={e => {
        e.stopPropagation();
        if (onSelect) onSelect(e);
        else onExpandedChange?.(!expanded);
      }}>
      {children}
      {secondaryActions?.map(action => (
        <button key={action.label} aria-label={action.label} onClick={e => { e.stopPropagation(); action.onClick(); }} />
      ))}
    </li>
  );
  const Crumb = ({ children, onClick }: { children: ReactNode; onClick?: () => void }) =>
    onClick ? <button onClick={onClick}>{children}</button> : <span>{children}</span>;
  const Input = ({ value, onChange, autoFocus }: InputHTMLAttributes<HTMLInputElement>) => <input value={value} onChange={onChange} autoFocus={autoFocus} />;
  return {
    ...(await import('@/components/splitButtonTestStub')).splitButtonStub,
    TreeView: Object.assign(({ children }: { children: ReactNode }) => <ul role="tree">{children}</ul>, {
      Item, LeadingVisual: Box, TrailingVisual: Box, DirectoryIcon: () => null,
      SubTree: ({ children }: { children?: ReactNode }) => <ul>{children}</ul>,
    }),
    Breadcrumbs: Object.assign(({ children }: { children: ReactNode }) => <nav>{children}</nav>, { Item: Crumb }),
    PageHeader: Object.assign(Box, { Title: Box, TitleArea: Box, Actions: Box }),
    FormControl: Object.assign(Box, { Label: Box, Caption: Box }),
    TextInput: Input, Textarea: Input, Stack: Box, Label: Box, Flash: Box, useConfirm: () => confirm,
  };
});
vi.mock('@/components/Loading', () => ({ Loading: () => null }));
vi.mock('@/lib/markdown', () => ({ useAsyncMarkdown: (text: string) => text }));
import { MemoryPanel } from './MemoryPanel';

const file = (key: string) => ({ id: key.replace('/', '-'), key, bytes: 13, revision: 'v+' + key });
const scopes = [
  { scope_kind: 'global', scope_id: '', name: 'Global', can_write: false, can_delete: false },
  { scope_kind: 'user', scope_id: 'me', name: 'Personal', can_write: true, can_delete: true },
  { scope_kind: 'agent', scope_id: 'mine', name: 'Writer', can_write: true, can_delete: true },
  { scope_kind: 'agent', scope_id: 'other', name: 'Reader', can_write: false, can_delete: false },
  { scope_kind: 'agent', scope_id: 'one', name: 'Twin', can_write: true, can_delete: true },
  { scope_kind: 'agent', scope_id: 'two', name: 'Twin', can_write: false, can_delete: false },
  { scope_kind: 'im_agent', scope_id: 'a1', name: 'Scout', account_id: 'a1', can_write: true, can_delete: true },
  { scope_kind: 'chat', scope_id: 'place', name: 'team', account_id: 'a1', account_name: 'Scout', can_write: true, can_delete: true },
  { scope_kind: 'chat', scope_id: 'dm', name: 'Alice', dm: true, account_id: 'a2', account_name: 'Ops', can_write: true, can_delete: true },
];
const requests: { path: string; method: string; revision?: string; body?: unknown }[] = [];
const fetchMock = vi.fn(async (input: Request | string, init?: RequestInit) => {
  const { url, opts } = await mockRequest(input, init);
  const path = url.slice('/api/v1/memories'.length);
  requests.push({ path, revision: new Headers(opts.headers).get('Expected-Revision') ?? undefined, method: opts.method ?? 'GET', body: opts.body && JSON.parse(String(opts.body)) });
  const { searchParams } = new URL(url, 'http://localhost');
  if (opts.method === 'PUT' || opts.method === 'POST' && !path) {
    return Response.json({ error: { message: 'File changed' } }, { status: 409 });
  }
  if (opts.method) return new Response(null, { status: 204 });
  if (path === '/scopes') return Response.json(scopes);
  if (path === '/root.md') return Response.json({ ...file('root.md'), content: 'Root note' });
  if (path.startsWith('/files?')) {
    const kind = searchParams.get('scope_kind');
    const personal = kind === 'user';
    const first = personal && !searchParams.has('after');
    const files = first ? ['a', 'a/notes.md'] : personal ? ['ab/k', 'MEMORY.md'] : ['root.md'];
    return Response.json({ files: files.map(file), can_write: personal || kind === 'agent' || kind === 'chat' || kind === 'im_agent', can_delete: personal || kind === 'chat' || kind === 'im_agent', next: first ? 'a/notes.md' : '' });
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

const button = (label: string) => [...host.querySelectorAll<HTMLElement>('button, [role="treeitem"]')].find(b => (b.getAttribute('aria-label') || b.textContent) === label);
const click = async (label: string) => act(async () => { button(label)!.click(); });
const input = async (index: number, text: string) => act(async () => {
  const el = host.querySelectorAll('input')[index];
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(el, text);
  el.dispatchEvent(new Event('input', { bubbles: true }));
});

describe('MemoryPanel', () => {
  it('pairs New file with the same-size Primer menu button in the page header', async () => {
    await click('Personal');
    const create = button('New file')!;
    const menu = button('More memory actions')!;
    // An inline IconButton shifts down on the title's taller line box.
    expect(menu.dataset.component).toBe('ActionMenu.Button');
    expect(create.dataset.size).toBe('medium');
    expect(menu.dataset.size).toBe(create.dataset.size);
  });

  it('shows a standalone refresh for readers and a direct blank file for writers', async () => {
    expect(button('More memory actions')).toBeUndefined();
    expect(button('Refresh')!.closest('[role=menu]')).toBeNull();
    await click('Personal');
    expect(button('More memory actions')).toBeDefined();
    expect(button('Create MEMORY.md')).toBeUndefined();
    expect(button('Refresh')!.closest('[role=menu]')).not.toBeNull();
    requests.length = 0;
    await click('Refresh');
    expect(requests.map(r => r.path)).toContain('/scopes');
    expect(requests.map(r => r.path)).toContain('/files?scope_kind=user&scope_id=me&limit=100');
    await click('New file');
    expect(button('New file')).toBeUndefined();
    expect(button('Refresh')).toBeUndefined();
    expect(host.querySelector('.memory-layout')?.getAttribute('data-open')).toBe('true');
    expect([...host.querySelectorAll('.form-actions button')].map(b => b.textContent)).toEqual(['Cancel', 'Save']);
    expect(host.querySelector('input')!.value).toBe('');
    expect(document.activeElement).toBe(host.querySelector('input'));
  });

  it('keeps Edit direct and offers Source and Preview in its menu', async () => {
    await click('Personal');
    await click('a/notes.md');
    expect(host.querySelector('nav button')?.textContent).toBe('Personal');
    expect(host.querySelector('nav')?.textContent).toContain('a/notes.md');
    expect(button('Edit')!.closest('[role=menu]')).toBeNull();
    expect(button('Source')!.closest('[role=menu]')).not.toBeNull();
    await click('Source');
    expect(host.querySelector('pre.memory-source')?.textContent).toBe('Current note');
    await click('Preview');
    expect(host.querySelector('.markdown-body')?.textContent).toBe('Current note');
    const remove = button('Delete file…')!;
    expect(remove.closest('[role=menu]')).not.toBeNull();
    expect(remove.dataset.variant).toBe('danger');
    confirm.mockResolvedValueOnce(false);
    await click('Delete file…');
    expect(requests.some(r => r.method === 'DELETE')).toBe(false);
    await click('Delete file…');
    expect(requests.find(r => r.method === 'DELETE')).toMatchObject({ path: '/a-notes.md', revision: 'v+a/notes.md' });
    expect(host.querySelector('.memory-file-header')).toBeNull();
  });

  it('shows only the view toggle for readers and returns focus to the file row', async () => {
    await click('root.md');
    expect(button('Source')!.closest('[role=menu]')).toBeNull();
    expect(button('More file actions')).toBeUndefined();
    expect(button('Edit')).toBeUndefined();
    expect(button('Delete file…')).toBeUndefined();
    await click('Files');
    expect(document.activeElement).toBe(button('root.md'));
    expect(host.querySelector('.memory-layout')?.getAttribute('data-open')).toBe('false');
    expect(button('Global')?.getAttribute('aria-current')).toBe('true');
  });

  it('keeps a way back to the tree if a file fails to load', async () => {
    fetchMock.mockResolvedValueOnce(Response.json({ error: { message: 'Unavailable' } }, { status: 500 }));
    await click('root.md');
    expect(host.textContent).toContain('Unavailable');
    expect(button('Source')).toBeUndefined();
    await act(async () => { host.querySelector<HTMLButtonElement>('nav button')!.click(); });
    expect(host.querySelector('.memory-file-header')).toBeNull();
    expect(document.activeElement).toBe(button('root.md'));
  });

  it('confirms only the file when a tree shortcut also activates the parent directory', async () => {
    await click('Personal');
    await act(async () => {
      button('Delete memory a/notes.md')!.click();
      button('Delete memory a/')!.click();
    });
    expect(confirm).toHaveBeenCalledTimes(1);
    expect(requests.find(r => r.method === 'DELETE')).toMatchObject({ path: '/a-notes.md', revision: 'v+a/notes.md' });
    expect(requests.some(r => r.path === '/delete-directory')).toBe(false);
  });

  it('groups Slack locations by account and clears just one location by its entire versioned set', async () => {
    expect(button('#team')?.parentElement?.closest('li')?.textContent).toContain('Scout');
    expect(button('DM with Alice')?.parentElement?.closest('li')?.textContent).toContain('Ops');
    await click('#team');
    expect(requests[requests.length - 1].path).toBe('/files?scope_kind=chat&scope_id=place&limit=100');
    await click('Clear chat memory');
    expect(confirm).toHaveBeenCalledTimes(1);
    expect(requests.find(r => r.method === 'POST')?.body).toEqual({
      scope_kind: 'chat', scope_id: 'place', key: '/', expected: [{ key: 'root.md', revision: 'v+root.md' }],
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
    expect(button('Personal')!.querySelector('[role=treeitem]')?.getAttribute('aria-label')).toBe('MEMORY.md');
    expect(host.textContent).toContain('Rename the file');
    await click('a/notes.md');
    expect(requests[requests.length - 1]?.path).toBe('/a-notes.md');
    expect(host.textContent).toContain('Current note');
  });

  it('pins the rename to the opened revision, keeps metadata and does not discard a conflicting edit', async () => {
    await click('Personal');
    await click('a/notes.md');
    await click('Edit');
    expect(host.querySelector('.memory-folders')?.hasAttribute('inert')).toBe(true);
    expect(button('Delete memory a/notes.md')).toBeUndefined();
    await input(0, 'team/notes.md');
    await input(1, 'new text');
    await click('Save');
    expect(confirm).toHaveBeenCalledTimes(1);
    expect(requests[requests.length - 1]).toEqual({ method: 'PUT', path: '/a-notes.md', revision: 'v+a/notes.md', body: {
      scope_kind: 'user', scope_id: 'me', key: 'team/notes.md', content: 'new text', metadata: '{"tag":42}',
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
      body: { scope_kind: 'user', scope_id: 'me', key: 'a/', expected: [{ key: 'a/notes.md', revision: 'v+a/notes.md' }] },
    });
    await click('Delete memory a');
    expect(requests.find(r => r.method === 'DELETE')).toMatchObject({ path: '/a', revision: 'v+a' });
  });

  it('offers a missing index as a create-only new file', async () => {
    await click('Writer');
    expect(button('Create MEMORY.md')!.closest('[role=menu]')).not.toBeNull();
    await click('Create MEMORY.md');
    expect(document.activeElement).toBe(host.querySelectorAll('input')[1]);
    await input(1, 'Topics');
    await click('Save');
    expect(requests[requests.length - 1]?.body).toEqual({
      scope_kind: 'agent', scope_id: 'mine', key: 'MEMORY.md', content: 'Topics', metadata: '',
    });
    expect(confirm).not.toHaveBeenCalled();
  });
});

it('manages the shared files for one IM connection', async () => {
  await click('Scout · a1');
  expect(requests[requests.length - 1]?.path).toBe('/files?scope_kind=im_agent&scope_id=a1&limit=100');
  expect(host.textContent).toContain('All current and future channels');
  await click('Clear IM agent memory');
  expect(requests.find(r => r.method === 'DELETE' || r.method === 'POST')?.body).toMatchObject({
    scope_kind: 'im_agent', scope_id: 'a1', key: '/',
  });
});

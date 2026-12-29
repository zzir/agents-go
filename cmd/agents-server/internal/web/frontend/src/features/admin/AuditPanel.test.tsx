// @vitest-environment jsdom
import { act, type ComponentProps, type ReactNode } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { invalidate } from '@/lib/apiCache';
import { PAGE_SIZE } from '@/lib/hooks';
import { actionsColumn, ListTable } from '@/components/ListTable';
import { AuditPanel } from './AuditPanel';

const audit = vi.hoisted(() => vi.fn());
const report = vi.hoisted(() => vi.fn());
vi.mock('@/lib/api', () => ({ api: { auth: { audit } } }));
vi.mock('@/lib/toast', () => ({ toast: { error: report } }));
vi.mock('@primer/react', async () => {
  const Box = ({ children }: { children: ReactNode }) => <div>{children}</div>;
  return {
    Stack: Box, Button: 'button', Link: 'button', Flash: Box,
    PageHeader: Object.assign(Box, { TitleArea: Box, Title: Box, Description: Box }),
    TextInput: Object.assign(({ ref, value, onChange, onKeyDown, trailingAction }: ComponentProps<'input'> & { trailingAction?: ReactNode }) =>
      <><input ref={ref} value={value} onChange={onChange} onKeyDown={onKeyDown} />{trailingAction}</>, { Action: 'button' }),
    Pagination: (await import('@/components/paginationTestStub')).PaginationStub,
  };
});
vi.mock('@primer/react/experimental', () => {
  type Row = { id: string };
  type TableProps = { data: Row[]; columns: { id: string; renderCell: (row: Row) => ReactNode }[] };
  const Box = ({ children }: { children: ReactNode }) => <div>{children}</div>;
  return {
    Table: { Container: 'div', Skeleton: () => null },
    Blankslate: Object.assign(Box, { Visual: Box, Heading: Box, Description: Box }),
    DataTable: ({ data, columns }: TableProps) => data.map(r => (
      <div key={r.id} data-row={r.id}>
        {columns.map(c => <span key={c.id} data-cell={c.id}>{c.renderCell(r)}</span>)}
      </div>
    )),
  };
});

function mockTableWidth() {
  let resize!: (width: number) => void;
  vi.stubGlobal('ResizeObserver', class {
    constructor(callback: (entries: { contentRect: { width: number } }[]) => void) {
      resize = width => callback([{ contentRect: { width } }]);
    }
    observe() {}
    disconnect() {}
  });
  return (width: number) => act(() => resize(width));
}

let host: HTMLElement;
let root: Root;
const events = (n: number) => Array.from({ length: n }, (_, i) => ({ id: String(i + 1), action: 'event-' + (i + 1) }));
const rows = () => Array.from(host.querySelectorAll<HTMLElement>('[data-row]'), el => el.dataset.row);
const link = (rel: string) => host.querySelector<HTMLAnchorElement>(`[rel=${rel}][href]`);
const move = (rel: string) => act(async () => {
  const event = new MouseEvent('click', { bubbles: true, cancelable: true });
  link(rel)!.dispatchEvent(event);
  expect(event.defaultPrevented).toBe(true);
});
const search = (value: string) => act(() => {
  const field = host.querySelector('input')!;
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(field, value);
  field.dispatchEvent(new Event('input', { bubbles: true }));
});
async function openLastLoadedPage() {
  await act(async () => root.render(<AuditPanel />));
  expect(rows()).toHaveLength(50);
  expect(host.textContent).not.toMatch(/\d+ loaded/);
  for (let i = 1; i < 100 / PAGE_SIZE; i++) await move('next');
  expect(rows()[PAGE_SIZE - 1]).toBe('100');
}
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  invalidate('admin:audit');
  audit.mockReset();
  report.mockClear();
  window.history.replaceState(null, '', '#/workflows?settings=audit');
  host = document.body.appendChild(document.createElement('div'));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

it('shows one empty state in the audit table when there are no records', async () => {
  audit.mockResolvedValue([]);
  await act(async () => root.render(<AuditPanel />));
  expect(host.querySelectorAll('.list-table-empty .Box')).toHaveLength(1);
  expect(host.textContent).toContain('Nothing recorded yet');
  expect(host.textContent).toContain('The first change, approval or login writes the first line.');
});

it('keeps the table action beside search on empty, failed and filtered lists', () => {
  const add = vi.fn();
  const show = (count: number, error?: string) => act(() => root.render(
    <ListTable labelledBy="tokens" columns={[]} rows={events(count)} empty="No tokens yet" error={error}
      search={{ placeholder: 'Search tokens', match: (row, q) => row.action === q }}
      actions={<button onClick={add}>New token</button>} />,
  ));
  show(0);
  const toolbar = host.querySelector('.list-toolbar')!;
  expect(toolbar.querySelector('input')).not.toBeNull();
  expect(host.textContent).toContain('No tokens yet');
  show(0, 'offline');
  expect(host.textContent).toContain('offline');
  expect(host.textContent).not.toContain('No tokens yet');
  show(1);
  search('missing');
  expect(host.textContent).toContain('No matching results');
  show(1, 'offline');
  expect(host.textContent).not.toContain('No matching results');
  show(1);
  act(() => host.querySelector<HTMLButtonElement>('.list-table-empty button')!.click());
  expect(document.activeElement).toBe(toolbar.querySelector('input'));
  expect(rows()).toHaveLength(1);
  act(() => toolbar.querySelector<HTMLButtonElement>('.list-toolbar-actions button')!.click());
  expect(add).toHaveBeenCalledOnce();
});

it('clears search on Escape or the field action and keeps focus inside the list', () => {
  act(() => root.render(<ListTable labelledBy="tokens" columns={[]} rows={events(2)} empty={null}
    search={{ placeholder: 'Search tokens', match: (row, q) => row.action === q }} />));
  const input = host.querySelector('input')!;
  search('missing');
  const escape = (isComposing: boolean) => new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true, isComposing });
  act(() => { input.dispatchEvent(escape(true)); });
  expect(input.value).toBe('missing');
  const key = escape(false);
  act(() => { input.dispatchEvent(key); });
  expect(key.defaultPrevented).toBe(true);
  expect(input.value).toBe('');
  expect(document.activeElement).toBe(input);
  expect(rows()).toHaveLength(2);
  search('missing again');
  act(() => host.querySelector<HTMLButtonElement>('[aria-label="Clear search field"]')!.click());
  expect(input.value).toBe('');
  expect(document.activeElement).toBe(input);
  const emptyKey = escape(false);
  act(() => { input.dispatchEvent(emptyKey); });
  expect(emptyKey.defaultPrevented).toBe(false);
});

it('pages a settings list without numbers, resets on search and hides the pager on one page', async () => {
  act(() => root.render(<ListTable labelledBy="sessions" rows={events(PAGE_SIZE + 1)}
    columns={[]} search={{ placeholder: 'Search', match: (row, q) => row.action === q }} empty={null} />));
  expect(host.querySelector('nav')!.dataset.showPages).toBe('false');
  expect(link('prev')).toBeNull();
  expect(link('next')!.hash).toBe(window.location.hash);
  await move('next');
  expect(rows()).toEqual([String(PAGE_SIZE + 1)]);
  expect(link('next')).toBeNull();
  search('event-3');
  expect(host.querySelector('nav')).toBeNull();
  expect(rows()).toEqual(['3']);
  search('');
  expect(rows()[0]).toBe('1');
});

it('keeps row actions beside the compact summary and preserves paging and search across resizes', async () => {
  const resize = mockTableWidth();
  const select = vi.fn();
  const owner = (r: { id: string }) => 'owner-' + r.id;
  act(() => root.render(
    <ListTable labelledBy="workspaces" rows={events(PAGE_SIZE + 1)} empty={null}
      columns={[
        { id: 'workspace', header: 'Workspace', rowHeader: true, minWidth: 200, renderCell: r => r.action },
        { id: 'owner', header: 'Owner', minWidth: 150, renderCell: owner },
        { id: 'storage', header: 'Storage', minWidth: 320, renderCell: r => 'volume-' + r.id },
        actionsColumn<{ id: string; action: string }>(r => <button onClick={() => select(r.id)}>Actions</button>),
      ]}
      compact={owner} search={{ placeholder: 'Search', match: (r, q) => r.action === q }} />,
  ));
  await move('next');
  resize(690);
  const list = host.querySelector('ul[aria-labelledby="workspaces"]')!;
  expect(list.children).toHaveLength(1);
  const id = String(PAGE_SIZE + 1);
  const summary = list.querySelector<HTMLButtonElement>('button[aria-expanded="false"]')!;
  expect(summary.textContent).toContain('event-' + id);
  expect(summary.textContent).toContain('owner-' + id);
  expect(list.textContent).not.toContain('Storage');
  act(() => list.querySelector<HTMLButtonElement>('li > button')!.click());
  expect(select).toHaveBeenCalledWith(id);
  act(() => summary.click());
  expect(Array.from(list.querySelectorAll('dd'), el => el.textContent)).toEqual(['owner-' + id, 'volume-' + id]);
  resize(0);
  expect(list.isConnected).toBe(true);
  resize(800);
  expect(rows()).toEqual([id]);
  search('event-3');
  resize(320);
  expect(host.querySelector('li')?.textContent).toContain('event-3');
  expect(host.querySelector('nav')).toBeNull();
});

it('keeps the audit table, session links, actor and timestamp at phone widths', async () => {
  const resize = mockTableWidth();
  const created = '2026-01-01T00:00:00Z';
  audit.mockResolvedValue([{ id: '1', action: 'ws.run.create', resource: 'session-123', actor_email: 'team@example.com', created_at: created }]);
  await act(async () => root.render(<AuditPanel />));
  expect(host.querySelectorAll('[data-cell]')).toHaveLength(4);
  resize(340);
  expect(host.querySelectorAll('[data-cell]')).toHaveLength(2);
  expect(host.querySelector('[data-cell=event]')?.textContent).toContain('ws.run.create');
  expect(host.querySelector('[href="#/session/session-123"]')).not.toBeNull();
  expect(host.querySelector('[data-cell=actor-time]')?.textContent).toContain('team@example.com');
  expect(host.querySelector('time')?.dateTime).toBe(created);
});

it('continues from the last displayed event and reuses the results when paging back', async () => {
  const data = events(100 + PAGE_SIZE);
  audit.mockResolvedValueOnce(data.slice(0, 101)).mockResolvedValueOnce(data.slice(100));
  await openLastLoadedPage();
  expect(audit).toHaveBeenCalledTimes(1);
  await move('next');
  expect(audit).toHaveBeenLastCalledWith(101, '100');
  expect(rows()[0]).toBe('101');
  expect(host.textContent).not.toMatch(/\d+ loaded/);
  expect(link('next')).toBeNull();
  await move('prev');
  expect(rows()[PAGE_SIZE - 1]).toBe('100');
  await move('next');
  expect(audit).toHaveBeenCalledTimes(2);
  search('event-99');
  expect(rows()).toEqual(['99']);
});

it('does not offer an empty page after an exact batch of audit events', async () => {
  audit.mockResolvedValue(events(100));
  await openLastLoadedPage();
  expect(link('next')).toBeNull();
  expect(link('prev')).not.toBeNull();
});

it('can search another batch even when the loaded entries have no matches', async () => {
  const data = events(101);
  audit.mockResolvedValueOnce(data).mockResolvedValueOnce(data.slice(100));
  await act(async () => root.render(<AuditPanel />));
  search('EVENT-101');
  expect(host.querySelector('nav')).toBeNull();
  await act(async () => host.querySelector<HTMLButtonElement>('.list-table-status button')!.click());
  expect(rows()).toEqual(['101']);
  expect(host.querySelector('.list-table-status button')).toBeNull();
});

it('retains the page on failure and accepts one retry without interrupting a new search', async () => {
  const data = events(101);
  let finish!: (rows: typeof data) => void;
  audit.mockResolvedValueOnce(data).mockRejectedValueOnce(new Error('Offline'))
    .mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  await openLastLoadedPage();
  await move('next');
  expect(report).toHaveBeenCalledWith('Offline');
  expect(rows()[PAGE_SIZE - 1]).toBe('100');
  await move('next');
  await move('next');
  expect(audit).toHaveBeenCalledTimes(3);
  search('event-101');
  await act(async () => finish(data.slice(100)));
  expect(rows()).toEqual(['101']);
});

// @vitest-environment jsdom
import { act, type ComponentProps, type ReactNode } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { invalidate } from '@/lib/apiCache';
import { PAGE_SIZE } from '@/lib/hooks';
import { ListTable } from '@/components/ListTable';
import { AuditPanel } from './AuditPanel';

const audit = vi.hoisted(() => vi.fn());
const report = vi.hoisted(() => vi.fn());
vi.mock('@/lib/api', () => ({ api: { auth: { audit } } }));
vi.mock('@/lib/toast', () => ({ toast: { error: report } }));
vi.mock('@primer/react', async () => {
  const Box = ({ children }: { children: ReactNode }) => <div>{children}</div>;
  return {
    Stack: Box, Link: 'button',
    PageHeader: Object.assign(Box, { TitleArea: Box, Title: Box, Description: Box }),
    TextInput: ({ ref, value, onChange }: ComponentProps<'input'>) => <input ref={ref} value={value} onChange={onChange} />,
    Pagination: (await import('@/components/paginationTestStub')).PaginationStub,
  };
});
vi.mock('@primer/react/experimental', () => {
  const Box = ({ children }: { children: ReactNode }) => <div>{children}</div>;
  return {
    Table: { Container: Box, Skeleton: () => null },
    Blankslate: Object.assign(Box, { Visual: Box, Heading: Box, Description: Box }),
    DataTable: ({ data }: { data: { id: string }[] }) => data.map(r => <div key={r.id} data-row={r.id} />),
  };
});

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
  window.history.replaceState(null, '', '#/workflows/definitions?settings=audit');
  host = document.body.appendChild(document.createElement('div'));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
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

// @vitest-environment jsdom
import { act, type ComponentProps, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '@/lib/api';
import { invalidate } from '@/lib/apiCache';
import { PAGE_SIZE } from '@/lib/hooks';
import { RunsView } from './RunsView';

// Keep the request and paging state real. Primer's CSS needs a browser.
vi.mock('@primer/react', async () => {
  const Pass = ({ children }: { children?: ReactNode }) => <>{children}</>;
  const Button = ({ children, 'aria-label': label, disabled, onClick }: ComponentProps<'button'>) =>
    <button aria-label={label} disabled={disabled} onClick={onClick}>{children}</button>;
  return {
    Tooltip: ({ children, text }: { children: ReactNode; text: string }) => <span data-tip={text}>{children}</span>,
    AnchoredOverlay: ({ renderAnchor, open, onOpen, children }: {
      renderAnchor: (props: ComponentProps<'button'>) => ReactNode; open: boolean; onOpen: () => void; children: ReactNode;
    }) => <>{renderAnchor({ onClick: onOpen })}{open && <div role="dialog">{children}</div>}</>,
    Stack: ({ children, ref }: ComponentProps<'div'>) => <div ref={ref}>{children}</div>,
    RelativeTime: ({ datetime }: { datetime: string }) => <time dateTime={datetime} />,
    Flash: Pass, CounterLabel: Pass, Label: Pass, Button, IconButton: Button, Link: 'a',
    Pagination: (await import('@/components/paginationTestStub')).PaginationStub,
    PageHeader: Object.assign(Pass, { TitleArea: Pass, Title: Pass, Actions: Pass }),
  };
});
vi.mock('@primer/react/experimental', () => {
  const Pass = ({ children }: { children?: ReactNode }) => <>{children}</>;
  const Table = ({ 'aria-labelledby': label }: ComponentProps<'table'>) => <table aria-labelledby={label} />;
  type Rows = {
    'aria-labelledby': string;
    data: { id: string }[];
    columns: { header: string; renderCell: (row: unknown) => ReactNode }[];
  };
  return {
    Blankslate: Object.assign(Pass, { Heading: Pass, Description: Pass, Visual: Pass }),
    SkeletonText: Pass,
    DataTable: ({ data, columns, 'aria-labelledby': label }: Rows) => (
      <table aria-labelledby={label}><tbody>{data.map(row => (
        <tr key={row.id}>{columns.map(c => <td key={c.header}>{c.renderCell(row)}</td>)}</tr>
      ))}</tbody></table>
    ),
    Table: { Container: Pass, Skeleton: Table },
  };
});

const host = document.createElement('div');
let root: ReturnType<typeof createRoot>;
const onViewDefinitions = vi.fn();
const onOpenRun = vi.fn();
const pageLink = (rel: string) => host.querySelector<HTMLAnchorElement>(`a[rel=${rel}][href]`);
const move = (rel: string) => act(async () => pageLink(rel)!.click());
const render = (active = true) => act(async () => {
  root.render(<RunsView active={active} onViewDefinitions={onViewDefinitions} onOpenRun={onOpenRun} />);
});

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  vi.useRealTimers();
  vi.clearAllMocks();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const taskDefaults = {
  parent_session_id: '', child_session_id: 'child', session_name: '', state: undefined,
  created_at: '2026-10-04T08:00:00Z', updated_at: '2026-10-04T08:00:03Z',
};

describe('Workflow runs', () => {
  it('labels the skeleton, disables refresh during load and links to Workflow when empty', async () => {
    let finish!: (page: Awaited<ReturnType<typeof api.tasks.list>>) => void;
    vi.spyOn(api.tasks, 'list').mockReturnValue(new Promise(resolve => { finish = resolve; }));
    await render();
    const title = host.querySelector('#hub-runs-title')!;
    expect(title.textContent).toBe('Workflow runs');
    expect(host.querySelector('table')?.getAttribute('aria-labelledby')).toBe(title.id);
    const refresh = host.querySelector<HTMLButtonElement>('[aria-label="Refresh runs"]')!;
    expect(refresh.disabled).toBe(true);
    await act(async () => finish({ total: 0, items: [] }));
    expect(refresh.disabled).toBe(false);
    expect(host.textContent).toContain('No workflow runs yet');
    const workflow = host.querySelector<HTMLAnchorElement>('a[href="#/workflows"]')!;
    expect(workflow.textContent).toBe('Workflow');
    act(() => workflow.click());
    expect(onViewDefinitions).toHaveBeenCalledOnce();
  });

  it('follows live updates on page one and refreshes the selected page on demand', async () => {
    const list = vi.spyOn(api.tasks, 'list').mockResolvedValue({ total: PAGE_SIZE + 1, items: [] });
    await render();
    await act(async () => invalidate('workflow-runs'));
    expect(list).toHaveBeenCalledTimes(2);
    expect(host.querySelector('table')?.getAttribute('aria-labelledby')).toBe('hub-runs-title');
    expect(list).toHaveBeenLastCalledWith({ kind: 'workflow', limit: 50, offset: 0 });
    expect(host.querySelector('[aria-label="Runs pages"]')?.getAttribute('data-show-pages')).toBe('false');
    expect(pageLink('prev')).toBeNull();
    await move('next');
    expect(pageLink('next')).toBeNull();
    await act(async () => invalidate('workflow-runs'));
    expect(list).toHaveBeenCalledTimes(3);
    await act(async () => host.querySelector<HTMLButtonElement>('[aria-label="Refresh runs"]')!.click());
    expect(list).toHaveBeenCalledTimes(4);
    expect(list).toHaveBeenLastCalledWith({ kind: 'workflow', limit: PAGE_SIZE, offset: PAGE_SIZE });
    await move('prev');
    expect(list).toHaveBeenLastCalledWith({ kind: 'workflow', limit: 50, offset: 0 });
  });

  it('catches up once when a hidden first page becomes active', async () => {
    const list = vi.spyOn(api.tasks, 'list').mockResolvedValue({ total: 0, items: [] });
    await render();
    await render(false);
    await act(async () => { invalidate('workflow-runs'); invalidate('workflow-runs'); });
    expect(list).toHaveBeenCalledOnce();
    await render();
    expect(list).toHaveBeenCalledTimes(2);
    await render(false);
    await render();
    expect(list).toHaveBeenCalledTimes(2);
  });

  it('keeps navigation on the displayed rows after a failed request and retries the same offset', async () => {
    const list = vi.spyOn(api.tasks, 'list')
      .mockResolvedValueOnce({ total: 51, items: [{ ...taskDefaults, task_id: 'a', label: 'Latest', status: 'completed' }] })
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce({ total: 51, items: [{ ...taskDefaults, task_id: 'b', label: 'Earlier', status: 'completed' }] });
    await render();
    await move('next');
    expect(host.textContent).toContain('offline');
    expect(host.textContent).toContain('Latest');
    expect(pageLink('prev')).toBeNull();
    await move('next');
    expect(list).toHaveBeenLastCalledWith({ kind: 'workflow', limit: 50, offset: 50 });
    expect(host.textContent).toContain('Earlier');
    expect(pageLink('next')).toBeNull();
  });

  it('falls back to the last available page if the history shrinks', async () => {
    const list = vi.spyOn(api.tasks, 'list')
      .mockResolvedValueOnce({ total: 51, items: [] })
      .mockResolvedValueOnce({ total: 50, items: [] })
      .mockResolvedValueOnce({ total: 50, items: [{ ...taskDefaults, task_id: 'a', label: 'Latest', status: 'completed' }] });
    await render();
    await move('next');
    expect(list).toHaveBeenLastCalledWith({ kind: 'workflow', limit: 50, offset: 0 });
    expect(host.textContent).toContain('Latest');
    expect(host.querySelector('nav')).toBeNull();
  });

  it('keeps run details and native modified clicks when the hub narrows', async () => {
    let measure!: (width: number) => void;
    vi.stubGlobal('ResizeObserver', class {
      constructor(cb: (entries: { contentRect: { width: number } }[]) => void) {
        measure = width => cb([{ contentRect: { width } }]);
      }
      observe() { measure(900); }
      disconnect() {}
    });
    const list = vi.spyOn(api.tasks, 'list').mockResolvedValue({ total: 2, items: [
      {
        ...taskDefaults, task_id: 'run-1', kind: 'workflow', label: 'Release', status: 'failed', summary: 'Step failed',
        parent_session_id: 'session-1', session_name: 'Daily', attempt: 2,
        created_at: '2026-10-04T08:00:00Z', updated_at: '2026-10-04T08:00:03Z',
      },
      { ...taskDefaults, task_id: 'lost', created_at: '', updated_at: '', kind: 'workflow', label: 'No session', status: 'completed' },
    ] });
    await render();
    for (const pane of ['table', 'ul']) {
      if (pane === 'ul') act(() => measure(380));
      const rows = host.querySelector(pane)!;
      expect(rows.getAttribute('aria-labelledby')).toBe('hub-runs-title');
      expect(host.querySelectorAll('a')).toHaveLength(1);
      const link = rows.querySelector('a')!;
      expect(link.textContent).toBe('Release');
      expect(link.getAttribute('href')).toBe('#/session/session-1/tasks/run-1');
      expect(rows.querySelector('time')?.dateTime).toBe('2026-10-04T08:00:00.000Z');
      for (const value of ['#2', 'Daily', '3.0s', 'No session']) expect(rows.textContent).toContain(value);
      expect(rows.textContent).not.toContain('Step failed');
      const failure = rows.querySelector<HTMLButtonElement>('[data-tip="Step failed"] button')!;
      expect(failure.textContent).toBe('failed');
      act(() => failure.click());
      expect(rows.querySelector('[role="dialog"]')?.textContent).toContain('Step failed');
      const ctrlClick = new MouseEvent('click', { bubbles: true, cancelable: true, ctrlKey: true });
      link.dispatchEvent(ctrlClick);
      expect(ctrlClick.defaultPrevented).toBe(false);
      expect(onOpenRun).not.toHaveBeenCalled();
      act(() => link.click());
      expect(onOpenRun).toHaveBeenCalledWith('session-1', 'run-1');
      onOpenRun.mockClear();
    }
    act(() => measure(0));
    const [run, missing] = host.querySelectorAll('.hub-run-meta');
    expect(run.querySelector('bdi')?.textContent).toBe('Daily');
    expect(run.querySelector('time')).not.toBeNull();
    expect(run.textContent).not.toContain('·');
    expect(missing.children).toHaveLength(1);
    expect(missing.querySelector('.hub-run-badge')).not.toBeNull();
    act(() => measure(800));
    expect(host.querySelector('table')).toBeTruthy();
    expect(list).toHaveBeenCalledOnce();
  });

  it('previews only a short failure and copies the entire error on demand', async () => {
    const message = 'Timeout.\nDetailed diagnostic';
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal('navigator', { clipboard: { writeText } });
    vi.spyOn(api.tasks, 'list').mockResolvedValue({ total: 2, items: [
      { ...taskDefaults, task_id: 'a', status: 'failed', summary: message },
      { ...taskDefaults, task_id: 'b', status: 'failed' },
    ] });
    await render();
    expect(host.querySelectorAll('button.hub-run-badge')).toHaveLength(1);
    expect(host.textContent).not.toContain('Timeout');
    act(() => host.querySelector<HTMLButtonElement>('[data-tip="Timeout."] button')!.click());
    expect(host.querySelector('[role="dialog"] p')!.textContent).toBe(message);
    await act(async () => host.querySelector<HTMLButtonElement>('[role="dialog"] button')!.click());
    expect(writeText).toHaveBeenCalledWith(message);
    act(() => host.querySelector<HTMLButtonElement>('[aria-label="Close details"]')!.click());
    expect(host.querySelector('[role="dialog"]')).toBeNull();
  });

  it('retries a failed request and ticks live work only while active', async () => {
    vi.useFakeTimers();
    vi.spyOn(api.tasks, 'list').mockRejectedValueOnce(new Error('offline')).mockResolvedValue({ total: 1, items: [{
      ...taskDefaults, task_id: 'working', kind: 'workflow', status: 'working', created_at: new Date(Date.now() - 5000).toISOString(),
      state: { steps: [{ id: 'a', name: 'Plan' }], step_id: 'a' },
    }] });
    await render();
    expect(host.textContent).toContain('Could not load workflow runs: offline');
    await act(async () => [...host.querySelectorAll('button')].find(b => b.textContent === 'Retry')!.click());
    expect(host.querySelector('.hub-run-activity')?.textContent).toBe('1/1');
    expect(host.querySelector('[data-tip="step 1/1 · Plan"]')).not.toBeNull();
    expect(host.textContent).toContain('5.0s');
    act(() => { vi.advanceTimersByTime(1000); });
    expect(host.textContent).toContain('6.0s');
    await render(false);
    act(() => { vi.advanceTimersByTime(1000); });
    expect(host.textContent).toContain('6.0s');
  });
});

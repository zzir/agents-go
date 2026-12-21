import { useEffect, useLayoutEffect, useMemo, useRef, useState, type MouseEvent } from 'react';
import { CounterLabel, IconButton, Link, PageHeader, RelativeTime, Stack } from '@primer/react';
import { DataTable, Table, type Column } from '@primer/react/experimental';
import { HistoryIcon, SyncIcon } from '@primer/octicons-react';
import { HubEmpty } from '@/components/HubEmpty';
import { LoadError } from '@/components/LoadError';
import { Loading } from '@/components/Loading';
import { Paged } from '@/components/Paged';
import { api } from '@/lib/api';
import { PAGE_SIZE, useApi, useNowTicker } from '@/lib/hooks';
import { StatusLabel } from '@/lib/status';
import { isLive } from '@/lib/streamReducer';
import { TASK_KIND_WORKFLOW, type TaskRow } from '@/lib/protocol';
import { taskStateFromRow } from '@/lib/useAgentSocket';
import { itemDuration, taskItem, type BackgroundItem } from '@/lib/background';
import { viewHash } from '@/lib/route';

// A run row: the execution as the Tasks panel would show it, plus the
// conversation it belongs to — the one fact a per-session list never needs.
interface RunRow extends BackgroundItem {
  sessionId: string;
  sessionName: string;
}

interface TaskWithSession extends TaskRow { session_name?: string }
interface TaskPage { items: TaskWithSession[]; total: number }

type OpenRun = (sessionId: string, taskId: string) => void;

// Keep modified clicks native. A normal click goes through the hub's draft guard.
function navigate(e: MouseEvent, open: () => void) {
  if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
  e.preventDefault();
  open();
}

function RunName({ row, onOpen }: { row: RunRow; onOpen: OpenRun }) {
  return (
    <span className="hub-run-name">
      {row.sessionId ? (
        <Link className="hub-clip" title={row.label} href={viewHash(row.sessionId, { kind: 'task', taskId: row.id }, null)}
          onClick={e => navigate(e, () => onOpen(row.sessionId, row.id))}>{row.label}</Link>
      ) : <span className="hub-clip" title={row.label}>{row.label}</span>}
      {(row.attempt || 1) > 1 && <CounterLabel>#{row.attempt}</CounterLabel>}
    </span>
  );
}

function RunBadge({ row }: { row: RunRow }) {
  return <span className="hub-run-badge"><StatusLabel status={row.status} size="small" /></span>;
}

function RunDetail({ row }: { row: RunRow }) {
  const detail = row.error || row.activity;
  return detail && <span className={row.error ? 'hub-clip hub-run-error' : 'hub-clip hub-run-activity'} title={detail}>{detail}</span>;
}

function Started({ row }: { row: RunRow }) {
  return row.createdAt ? <RelativeTime datetime={new Date(row.createdAt).toISOString()} /> : null;
}

// A resizable sidebar can leave a narrow hub even on a desktop. Ignore the
// zero width of a hidden tab and mount only the active layout's links.
function useRunLayout() {
  const ref = useRef<HTMLDivElement>(null);
  const [compact, setCompact] = useState(false);
  useLayoutEffect(() => {
    const pane = ref.current;
    if (!pane) return;
    const measure = () => {
      if (pane.clientWidth) setCompact(pane.clientWidth < 640);
    };
    measure();
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(measure);
    observer.observe(pane);
    return () => observer.disconnect();
  }, []);
  return { ref, compact };
}

// RunsView lists workflow executions across every session, newest first, a page
// at a time; version moves when any execution does, so the page follows live
// work. active=false (hidden by the hub) stands the duration ticker down
// (invariant 51).
export function RunsView({ version, onOpenRun, onViewDefinitions, active = true }: {
  version: string;
  onOpenRun: OpenRun;
  onViewDefinitions: () => void;
  active?: boolean;
}) {
  const { ref, compact } = useRunLayout();
  const [pageIndex, setPageIndex] = useState(0);
  // useApi keeps the previous rows while loading or after a failure. Keep
  // their index with them so the pager always describes the visible rows.
  const { data, loading, error, reload } = useApi(async () => {
    const result = await api.tasks.list({ kind: TASK_KIND_WORKFLOW, limit: PAGE_SIZE, offset: pageIndex * PAGE_SIZE }) as TaskPage;
    return { ...result, index: pageIndex };
  }, [pageIndex]);
  // Only a CHANGE of version refetches (a page change refetches through
  // useApi's deps), and only the FIRST page follows live work; a later page is
  // history being read.
  const seen = useRef(version);
  useEffect(() => {
    if (seen.current === version) return;
    seen.current = version;
    if (pageIndex === 0) reload();
  }, [version, reload, pageIndex]);

  const rows = useMemo<RunRow[]>(() => (data?.items || []).map(r => ({
    ...taskItem(taskStateFromRow(r)),
    sessionId: r.parent_session_id || '',
    sessionName: r.session_name || (r.parent_session_id || '').slice(0, 8),
  })), [data]);
  const total = data?.total || 0;
  const count = Math.max(1, Math.ceil(total / PAGE_SIZE));
  // A refresh can remove the last page while someone is reading it.
  useEffect(() => {
    if (data?.index === pageIndex && pageIndex >= count) setPageIndex(count - 1);
  }, [count, data, pageIndex]);
  const page = {
    index: Math.min(data?.index ?? 0, count - 1),
    count,
    setIndex: (index: number) => index === pageIndex ? void reload() : setPageIndex(index),
  };

  // Live durations tick; a page with nothing live stands still.
  const anyLive = rows.some(r => isLive(r.status));
  const now = useNowTicker(anyLive && active);

  // Rebuilt only when what the cells read moves — not on every ticker frame.
  const columns = useMemo<Column<RunRow>[]>(() => [
    { header: 'Workflow', field: 'label', rowHeader: true, width: 'growCollapse', renderCell: r => <RunName row={r} onOpen={onOpenRun} /> },
    {
      header: 'Status', id: 'status', width: 'growCollapse', minWidth: 170,
      renderCell: r => <span className="hub-run-status"><RunBadge row={r} /><RunDetail row={r} /></span>,
    },
    {
      header: 'Session', field: 'sessionName', width: 'growCollapse',
      renderCell: r => <span className="hub-clip" title={r.sessionName}>{r.sessionName}</span>,
    },
    { header: 'Started', id: 'started', width: 'auto', renderCell: r => <Started row={r} /> },
    { header: 'Duration', id: 'duration', width: 'auto', align: 'end', renderCell: r => itemDuration(r, now) },
  ], [now, onOpenRun]);

  return (
    <Stack ref={ref} gap="normal">
      <PageHeader className="hub-page-header">
        <PageHeader.TitleArea variant="medium">
          <PageHeader.Title as="h2"><span id="hub-runs-title">Workflow runs</span></PageHeader.Title>
        </PageHeader.TitleArea>
        <PageHeader.Actions>
          <IconButton icon={SyncIcon} variant="invisible" aria-label="Refresh runs" disabled={loading} onClick={() => void reload()} />
        </PageHeader.Actions>
      </PageHeader>
      {error && <LoadError what="workflow runs" error={error} onRetry={reload} />}
      {loading && !data && (compact ? <Loading kind="list" /> : (
        <Table.Container className="hub-runs">
          <Table.Skeleton aria-labelledby="hub-runs-title" columns={columns} rows={6} />
        </Table.Container>
      ))}
      {data && !error && total === 0 && (
        <HubEmpty icon={HistoryIcon} title="No workflow runs yet">
          Run a workflow from <Link href={viewHash(null, null, 'definitions')}
            onClick={e => navigate(e, onViewDefinitions)}>Definitions</Link> to see its progress here.
        </HubEmpty>
      )}
      {total > 0 && (
        <Paged page={page} label="Runs pages" busy={loading}>
          <Table.Container className="hub-runs">
            {compact ? (
              <ul className="Box hub-run-list" aria-labelledby="hub-runs-title">
                {rows.map(r => (
                  <li key={r.id} className="Box-row">
                    <RunName row={r} onOpen={onOpenRun} />
                    <span className="hub-run-duration">{itemDuration(r, now)}</span>
                    <span className="hub-run-meta">
                      <RunBadge row={r} />
                      {r.sessionName && <span className="hub-clip" title={r.sessionName}>{r.sessionName}</span>}
                      {!!r.createdAt && r.sessionName && <span>·</span>}
                      <Started row={r} />
                    </span>
                    <RunDetail row={r} />
                  </li>
                ))}
              </ul>
            ) : <DataTable aria-labelledby="hub-runs-title" data={rows} columns={columns} />}
          </Table.Container>
        </Paged>
      )}
    </Stack>
  );
}

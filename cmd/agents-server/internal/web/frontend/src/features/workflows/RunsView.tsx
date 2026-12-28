import { useEffect, useMemo, useRef, useState, type MouseEvent } from 'react';
import { AnchoredOverlay, Button, CounterLabel, IconButton, Link, PageHeader, RelativeTime, Stack, Tooltip } from '@primer/react';
import { DataTable, Table, type Column } from '@primer/react/experimental';
import { HistoryIcon, XIcon } from '@primer/octicons-react';
import { HubEmpty } from '@/components/HubEmpty';
import { InlineMeta } from '@/components/InlineMeta';
import { RefreshButton } from '@/components/RefreshButton';
import { LoadError } from '@/components/LoadError';
import { Loading } from '@/components/Loading';
import { OverflowText, previewOverflow } from '@/components/OverflowText';
import { Paged } from '@/components/Paged';
import { useCompactTable } from '@/components/useCompactTable';
import { diagnosticTooltip } from '@/features/chat/errorSummary';
import { api } from '@/lib/api';
import { PAGE_SIZE, useApi, useCopy, useNowTicker } from '@/lib/hooks';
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
        <Link className="list-clip" onMouseEnter={previewOverflow} href={viewHash(row.sessionId, { kind: 'task', taskId: row.id }, null)}
          onClick={e => navigate(e, () => onOpen(row.sessionId, row.id))}>{row.label}</Link>
      ) : <OverflowText>{row.label}</OverflowText>}
      {row.attempt !== undefined && row.attempt > 1 && <CounterLabel>#{row.attempt}</CounterLabel>}
    </span>
  );
}

function RunStatus({ row }: { row: RunRow }) {
  const [open, setOpen] = useState(false);
  const { copy, copied } = useCopy();
  const badge = <StatusLabel status={row.status} size="small" />;
  const message = row.error || row.activity;
  if (!message) return <span className="hub-run-badge">{badge}</span>;
  const title = row.error ? 'Error details' : 'Current step';
  return (
    <AnchoredOverlay open={open} onOpen={() => setOpen(true)} onClose={() => setOpen(false)}
      width="medium" overlayProps={{ className: 'hub-run-overlay', role: 'dialog', 'aria-label': title }}
      renderAnchor={props => (
        <Tooltip {...diagnosticTooltip(open ? undefined : message)}>
          <button {...props} type="button" className="hub-run-badge" aria-haspopup="dialog"
            aria-label={row.error ? 'Failed, view error details' : undefined}>
            {badge}
            {row.stepPosition && <span className="hub-run-activity">{row.stepPosition}</span>}
          </button>
        </Tooltip>
      )}>
      <div className="hub-run-details mobile-actions">
        <div>
          <strong>{title}</strong>
          <Button size="small" onClick={() => void copy(message)}>{copied ? 'Copied' : 'Copy'}</Button>
          <IconButton icon={XIcon} size="small" variant="invisible" aria-label="Close details" onClick={() => setOpen(false)} />
        </div>
        <p tabIndex={0}>{message}</p>
      </div>
    </AnchoredOverlay>
  );
}

function Started({ row }: { row: RunRow }) {
  return row.createdAt ? <RelativeTime datetime={new Date(row.createdAt).toISOString()} /> : null;
}

// RunsView lists workflow executions across every session, newest first, a page
// at a time; version moves when any execution does, so the page follows live
// work. active=false (hidden by the hub) stands the duration ticker down
// (invariant 51).
export function RunsView({ version, onOpenRun, onViewDefinitions, active }: {
  version: string;
  onOpenRun: OpenRun;
  onViewDefinitions: () => void;
  active: boolean;
}) {
  const { container, compact } = useCompactTable();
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
      header: 'Status', id: 'status', width: '10.5rem',
      renderCell: r => <RunStatus row={r} />,
    },
    {
      header: 'Session', field: 'sessionName', width: 'growCollapse',
      renderCell: r => <OverflowText>{r.sessionName}</OverflowText>,
    },
    { header: 'Started', id: 'started', width: 'auto', renderCell: r => <Started row={r} /> },
    { header: 'Duration', id: 'duration', width: 'auto', align: 'end', renderCell: r => itemDuration(r, now) },
  ], [now, onOpenRun]);

  return (
    <Stack ref={container} gap="normal">
      <PageHeader className="hub-page-header">
        <PageHeader.TitleArea variant="medium">
          <PageHeader.Title as="h2"><span id="hub-runs-title">Workflow runs</span></PageHeader.Title>
        </PageHeader.TitleArea>
        <PageHeader.Actions>
          <RefreshButton label="Refresh runs" loading={loading} onRefresh={reload} />
        </PageHeader.Actions>
      </PageHeader>
      {error && <LoadError what="workflow runs" error={error} onRetry={reload} />}
      {loading && !error && !data && (compact ? <Loading kind="list" /> : (
        <Table.Container className="list-table">
          <Table.Skeleton aria-labelledby="hub-runs-title" columns={columns} rows={6} />
        </Table.Container>
      ))}
      {data && !error && total === 0 && (
        <HubEmpty icon={HistoryIcon} title="No workflow runs yet">
          Start a run from <Link href={viewHash(null, null, 'definitions')}
            onClick={e => navigate(e, onViewDefinitions)}>Workflow</Link> to track its progress here.
        </HubEmpty>
      )}
      {total > 0 && (
        <Paged page={page} label="Runs pages" busy={loading}>
          <Table.Container className="list-table">
            {compact ? (
              <ul className="Box hub-run-list" aria-labelledby="hub-runs-title">
                {rows.map(r => (
                  <li key={r.id} className="Box-row">
                    <RunName row={r} onOpen={onOpenRun} />
                    <span className="hub-run-duration">{itemDuration(r, now)}</span>
                    <InlineMeta className="hub-run-meta">
                      <RunStatus row={r} />
                      {r.sessionName && <bdi><OverflowText>{r.sessionName}</OverflowText></bdi>}
                      <Started row={r} />
                    </InlineMeta>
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

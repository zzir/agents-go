import { useState } from 'react';
import { Link, PageHeader, Stack } from '@primer/react';
import { Blankslate, type Column } from '@primer/react/experimental';
import { LogIcon } from '@primer/octicons-react';
import { OverflowText } from '@/components/OverflowText';
import { ListTable } from '@/components/ListTable';
import { api, type ApiSchemas } from '@/lib/api';
import { useApi } from '@/lib/hooks';
import { viewHash } from '@/lib/route';
import { formatTime } from '@/lib/time';
import { toast } from '@/lib/toast';
import './admin.css';

type AuditRow = Omit<ApiSchemas['store.AuditEvent'], 'id'> & { id: string };

// Keep the original search window of 100 entries. One extra row tells us
// whether Next can fetch another batch, even on an exact page boundary.
const CHUNK = 100;

async function fetchChunk(before?: string) {
  const events = await api.auth.audit(CHUNK + 1, before) ?? [];
  const rows: AuditRow[] = events.slice(0, CHUNK).map(e => ({ ...e, id: e.id || '' }));
  return { rows, before: events.length > CHUNK ? rows[CHUNK - 1].id : undefined };
}

function matches(e: AuditRow, query: string) {
  return `${e.action} ${e.resource || ''} ${e.detail || ''} ${e.actor_email || ''}`.toLowerCase().includes(query);
}

// The resource is a session id when the request addressed one (the REST
// route's first parameter, or a run created over the socket).
const isSessionAction = (action?: string) => !!action && (action === 'ws.run.create' || /\/sessions\/:id/.test(action));

function ResourceCell({ e }: { e: AuditRow }) {
  if (!e.resource) return null;
  const detail = e.detail ? ` (${e.detail})` : '';
  if (isSessionAction(e.action)) {
    return (
      <code className="list-code audit-cell audit-session">
        <Link title={e.resource} href={viewHash(e.resource, null, null)}>{e.resource.slice(0, 8)}</Link>
        {detail && <OverflowText>{detail.trim()}</OverflowText>}
      </code>
    );
  }
  return <code className="list-code audit-cell"><OverflowText fullText={e.resource + detail}>{e.resource.slice(0, 8) + detail}</OverflowText></code>;
}

const action = (e: AuditRow) => <code className="list-code audit-cell"><OverflowText>{e.action}</OverflowText></code>;
const actor = (e: AuditRow) => <OverflowText className="audit-cell">{e.actor_email || e.actor_id}</OverflowText>;
const when = (e: AuditRow) => e.created_at && <time className="audit-cell" dateTime={e.created_at}><OverflowText>{formatTime(e.created_at, 'long')}</OverflowText></time>;

const columns: Column<AuditRow>[] = [
  { header: 'Action', id: 'action', rowHeader: true, width: 'growCollapse', minWidth: 160, renderCell: action },
  { header: 'Resource', id: 'resource', width: 'growCollapse', minWidth: 120, renderCell: e => <ResourceCell e={e} /> },
  { header: 'Actor', id: 'actor', width: 'growCollapse', minWidth: 140, renderCell: actor },
  { header: 'When', id: 'when', width: 'auto', minWidth: 150, renderCell: when },
];

const compactColumns: Column<AuditRow>[] = [
  { header: 'Event', id: 'event', rowHeader: true, width: 'growCollapse', renderCell: e => <span>{action(e)}<ResourceCell e={e} /></span> },
  { header: 'Actor and time', id: 'actor-time', width: 'growCollapse', renderCell: e => <span>{actor(e)}{when(e)}</span> },
];

export function AuditPanel() {
  const { data, error, loading, reload, mutateData } = useApi(fetchChunk, [], 'admin:audit');
  const [busy, setBusy] = useState(false);

  const loadOlder = async () => {
    if (!data?.before || busy || loading) return false;
    setBusy(true);
    try {
      const next = await fetchChunk(data.before);
      // A refreshed first batch supersedes any older cursor in flight.
      mutateData(prev => prev === data ? { rows: [...data.rows, ...next.rows], before: next.before } : prev);
      return next.rows.length > 0;
    } catch (e) {
      toast.error(e instanceof Error ? e.message : 'Failed to load older entries.');
      return false;
    } finally {
      setBusy(false);
    }
  };

  return (
    <Stack gap="normal">
      <PageHeader>
        <PageHeader.TitleArea>
          <PageHeader.Title><span id="audit-title">Audit logs</span></PageHeader.Title>
        </PageHeader.TitleArea>
        <PageHeader.Description>
          Review configuration changes, approvals, runs, terminal activity and sign-ins.
        </PageHeader.Description>
      </PageHeader>
      <ListTable
        labelledBy="audit-title"
        rows={data?.rows ?? []}
        columns={columns}
        compact={compactColumns}
        loading={loading}
        what="the audit log"
        error={error}
        onRetry={reload}
        search={{ placeholder: 'Search loaded entries', match: matches }}
        cursor={{ loadMore: data?.before ? loadOlder : undefined, busy: busy || loading }}
        empty={(
          <Blankslate>
            <Blankslate.Visual><LogIcon size={24} /></Blankslate.Visual>
            <Blankslate.Heading>Nothing recorded yet</Blankslate.Heading>
            <Blankslate.Description>The first change, approval or login writes the first line.</Blankslate.Description>
          </Blankslate>
        )}
      />
    </Stack>
  );
}

export default AuditPanel;

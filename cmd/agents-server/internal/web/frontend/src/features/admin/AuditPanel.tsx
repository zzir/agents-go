import { useMemo, useState } from 'react';
import { Link, PageHeader, Stack } from '@primer/react';
import { Blankslate, type Column } from '@primer/react/experimental';
import { LogIcon } from '@primer/octicons-react';
import { ListTable } from '@/components/ListTable';
import { api, type ApiSchemas } from '@/lib/api';
import { useApi } from '@/lib/hooks';
import { formatTime } from '@/lib/time';
import { toast } from '@/lib/toast';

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
      <code className="list-code list-clip" title={e.resource}>
        <Link href={`#/session/${e.resource}`}>{e.resource.slice(0, 8)}</Link>{detail}
      </code>
    );
  }
  return <code className="list-code list-clip" title={e.resource}>{e.resource.slice(0, 8)}{detail}</code>;
}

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

  const columns = useMemo<Column<AuditRow>[]>(() => [
    { header: 'Action', id: 'action', rowHeader: true, width: 'auto', minWidth: 160, renderCell: e => <code className="list-code">{e.action}</code> },
    { header: 'Resource', id: 'resource', width: 'growCollapse', minWidth: 160, renderCell: e => <ResourceCell e={e} /> },
    { header: 'Actor', id: 'actor', width: 'auto', minWidth: 120, renderCell: e => <span className="list-clip" title={e.actor_email || e.actor_id}>{e.actor_email || e.actor_id}</span> },
    { header: 'When', id: 'when', width: 'auto', minWidth: 130, renderCell: e => <span className="list-nowrap">{e.created_at ? formatTime(e.created_at, 'long') : ''}</span> },
  ], []);

  return (
    <Stack gap="normal">
      <PageHeader>
        <PageHeader.TitleArea>
          <PageHeader.Title><span id="audit-title">Audit logs</span></PageHeader.Title>
        </PageHeader.TitleArea>
        <PageHeader.Description>
          <span>
            Every config change, approval, run start, terminal and login. Retention is
            <code> --audit-retention-days</code>, not a setting.
          </span>
        </PageHeader.Description>
      </PageHeader>
      <ListTable
        labelledBy="audit-title"
        rows={data?.rows ?? []}
        columns={columns}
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

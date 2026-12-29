import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { ActionList, Button, Flash, IconButton, Link, PageHeader, RelativeTime, Select, Stack, useConfirm } from '@primer/react';
import { DataTable, Table, type Column } from '@primer/react/experimental';
import { CircleSlashIcon, ClockIcon, CommentDiscussionIcon, HistoryIcon, MailIcon, PencilIcon, PlayIcon, SearchIcon, TrashIcon } from '@primer/octicons-react';
import { actionsColumn, RowMenu } from '@/components/ListTable';
import { OverflowText, previewOverflow } from '@/components/OverflowText';
import { InlineMeta } from '@/components/InlineMeta';
import { RefreshButton } from '@/components/RefreshButton';
import { ListToolbar } from '@/components/ListToolbar';
import { useCompactTable } from '@/components/useCompactTable';
import { LoadError } from '@/components/LoadError';
import { Loading } from '@/components/Loading';
import { ListPagination } from '@/components/ListPagination';
import { useServerInfo } from '@/features/settings/serverInfo';
import { api, type ApiSchemas } from '@/lib/api';
import { invalidate, PAGE_SIZE, useApi } from '@/lib/hooks';
import { formatTime } from '@/lib/time';
import { toast } from '@/lib/toast';
import { HubEmpty } from '@/components/HubEmpty';
import { HubPages } from '@/components/HubPages';
import { IMRecordHeader, IMStatusLabel } from './IMControls';
import { DeliveryActions, IMReceipt } from './IMDeliveries';
import { IMFollowUp } from './IMFollowUp';
import { IMMetadata } from './IMMetadata';
import { IMRecord } from './IMRecord';
import { IMRunStatus } from './IMRunStatus';
import { IMScheduleForm } from './IMScheduleForm';
import { useIMHistory } from './IMSession';
import { requestId, scheduleSummary, zonePrefix } from './imTiming';
import './imSchedules.css';

type Schedule = ApiSchemas['handler.IMScheduleView'];
type Run = ApiSchemas['store.IMScheduleRun'];
type Account = ApiSchemas['handler.IMAccount'];
type OpenSession = (id: string) => void;

// An unclaimed check can still be moved or cancelled.
function state(t: Schedule) {
  return t.run_at && t.last_run_status && t.last_run_status !== 'queued' ? 'history' : t.enabled ? 'enabled' : 'disabled';
}

function destination(t: Schedule | Run, compact = false) {
  const name = t.target_name && (t.dm ? t.target_name : '#' + t.target_name.replace(/^#/, ''));
  const id = t.dm ? t.user_id : t.channel_id;
  return (t.dm ? 'DM with ' : '') + (name && compact ? name : [name, id].filter(Boolean).join(' · '));
}

function RunDeliveries({ run, account }: { run: Run; account: Account }) {
  const { history, error, reload } = useIMHistory(run.session_id!, run.run_id ?? '');
  if (error) return <LoadError what="deliveries" error={error} onRetry={reload} />;
  if (!history) return <Loading kind="inline" />;
  const messages = history.deliveries?.filter(m => m.run_id === run.run_id && m.session_id === run.session_id
    && m.account_id === account.id && (!m.schedule_run_id || m.schedule_run_id === run.id)) || [];
  if (!messages.length) return <p className="im-caption">No delivery recorded.</p>;
  return messages.map(m => (
    <div key={m.id} className="im-line">
      <IMReceipt message={m} />
      <DeliveryActions key={m.version} accountId={account.id!} mayRetry={!!account.enabled && !!account.verified} message={m} />
    </div>
  ));
}

function DeliveryToggle({ compact, status, expanded, onClick }: {
  compact: boolean; status?: string; expanded: boolean; onClick: () => void;
}) {
  const attention = status === 'unknown' || status === 'failed';
  return compact && !attention
    ? <IconButton icon={MailIcon} size="small" variant="invisible" aria-label="Deliveries" aria-expanded={expanded} onClick={onClick} />
    : <Button size="small" variant={attention ? 'default' : 'invisible'} aria-expanded={expanded} onClick={onClick}>Deliveries</Button>;
}

function ScheduleHistory({ schedule, account, openSession, cursors, onPage, onBack }: {
  schedule: Schedule; onBack: () => void; account: Account; openSession: OpenSession; cursors: string[]; onPage: (cursors: string[]) => void;
}) {
  const id = schedule.id!;
  // Keep only the last displayed run ID from each preceding page.
  const index = cursors.length;
  const before = cursors[index - 1] ?? '';
  const [filter, setFilter] = useState('');
  const key = 'im:schedule-runs:' + id + (before ? ':' + before : '');
  const { data, error, reload, loading } = useApi(() => api.im.schedules.runs(id, before, PAGE_SIZE + 1), [id, before], key);
  // An older page can contain megabytes of brief snapshots. Retain only
  // the newest page in the shared cache after leaving this view.
  useEffect(() => () => { if (before) invalidate(key); }, [key, before]);
  const { container, compact } = useCompactTable();
  const [reviewing, setReviewing] = useState('');
  const top = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    // Pagination remounts this view, including the button that had focus.
    const pane = top.current?.closest<HTMLElement>('.hub-view');
    if (pane) {
      pane.scrollTop = 0;
      pane.focus({ preventScroll: true });
    }
  }, []);
  const runs = !error && data ? data.filter(r => r.schedule_id === id && r.account_id === account.id) : [];
  const next = runs.length > PAGE_SIZE ? runs[PAGE_SIZE - 1].id : undefined;
  const records = runs.slice(0, PAGE_SIZE);
  const visible = records.filter(r => !filter || r.status === filter);
  return (
    <div ref={top}>
      <Stack gap="normal">
        <IMRecordHeader parent="Back to schedules" onBack={onBack} title="Run history"
          description={<InlineMeta mode="stack">
            <span><bdi>{account.name}</bdi> / <bdi>{schedule.name}</bdi></span>
            {schedule.run_at
              ? <span>{schedule.post_to_channel ? 'One-time channel post in ' : 'One-time follow-up in '}<bdi>{destination(schedule, true)}</bdi></span>
              : 'Unpublished conversations expire seven days after resolution.'}
            {schedule.run_at && <span>{schedule.fixed_message ? 'Fixed reminder' : 'Dynamic follow-up'}</span>}
          </InlineMeta>}
          records={records} status={filter} onStatus={setFilter} loading={loading} reload={reload}>
          {schedule.run_at && schedule.session_id && <Button size="small" onClick={() => openSession(schedule.session_id!)}>{schedule.post_to_channel ? 'Open request thread' : 'Open thread'}</Button>}
          {index > 1 && <Button size="small" onClick={() => onPage([])}>Newest</Button>}
        </IMRecordHeader>
        {error && <LoadError what="run history" error={error} onRetry={reload} />}
        {loading && !data && <Loading kind="inline" />}
        {!error && !loading && !visible.length && (
          <HubEmpty icon={ClockIcon} title={filter ? 'No matching runs' : before ? 'No older runs' : 'No runs yet'}>
            {filter ? 'Try another status on this page.' : before ? 'Return to newer runs.'
              : schedule.run_at ? 'Scheduled for ' + formatTime(schedule.run_at, 'long') + ' local.' : 'Manual and scheduled runs appear here.'}
          </HubEmpty>
        )}
        {!!visible.length && <div ref={container} className="Box">
          {visible.map(r => (
            <IMRecord key={r.id} title={schedule.post_to_channel ? 'Channel post' : schedule.run_at ? 'Follow-up' : r.manual ? 'Manual run' : 'Scheduled run'} status={r.status}
              timestamp={r.due_at || r.created_at} caption={<bdi title={destination(r)}>{destination(r, true)}</bdi>}
              onOpen={r.session_id ? () => openSession(r.session_id!) : undefined} review={r.status === 'paused'}
              actions={r.run_id && r.session_id && r.status !== 'silent' &&
                <DeliveryToggle compact={compact} status={r.status} expanded={reviewing === r.id}
                  onClick={() => setReviewing(reviewing === r.id ? '' : r.id!)} />}
              notice={<>
                {r.reason && <p className={r.status === 'failed' ? 'im-error' : 'im-caption'}>{r.reason}</p>}
                {reviewing === r.id && <div className="im-run-deliveries"><RunDeliveries run={r} account={account} /></div>}
              </>}>
              <IMMetadata fields={[
                ['Execution ID', r.id, 'id'], ['Run ID', r.run_id, 'id'],
                [r.dm ? 'Member ID' : 'Channel ID', r.dm ? r.user_id : r.channel_id, 'id'],
                ['Slack thread', r.thread_ts, 'code'], ['Schedule version', r.schedule_version], ['Connection version', r.version],
                ['Due', r.due_at && formatTime(r.due_at, 'long')], ['Created', r.created_at && formatTime(r.created_at, 'long')],
                ['Deadline', r.deadline && formatTime(r.deadline, 'long')],
                ['Skip empty reports', r.silent ? 'Yes' : 'No'], ['Scheduled relays', r.allow_relay ? 'Allowed' : 'Off'],
              ]} />
              {r.brief && <div className="im-original">{r.brief}</div>}
            </IMRecord>
          ))}
        </div>}
        <ListPagination label="Scheduled run pages" index={index} count={index + (next ? 2 : 1)} busy={loading}
          onChange={page => {
            if (page < index) onPage(cursors.slice(0, page));
            else if (next) onPage([...cursors, next]);
          }} />
      </Stack>
    </div>
  );
}

interface ScheduleRow {
  id: string;
  schedule: Schedule;
  account: Account;
}

function scheduleCaption({ account, schedule: t }: ScheduleRow, compact: boolean) {
  return [
    `${account.name} → ${destination(t, compact)}`,
    t.run_at && (t.fixed_message ? 'Fixed reminder' : 'Dynamic follow-up'),
    t.post_to_channel && 'New channel post',
  ].filter(Boolean).join(' · ');
}

function Timing({ schedule: t, compact }: ScheduleRow & { compact?: boolean }) {
  if (t.run_at) return (
    <time dateTime={t.run_at} title={[t.run_at, t.time_zone].filter(Boolean).join(' · ')}>
      <OverflowText>{formatTime(t.run_at, 'long') + ' local'}</OverflowText>
    </time>
  );
  const rule = t.schedule || '';
  const zone = zonePrefix(rule).split('=')[1]?.trim();
  // The API reports the next cron tick even if the deadline will skip it.
  const afterDeadline = t.next_fire_at && t.deadline && Date.parse(t.next_fire_at) >= Date.parse(t.deadline);
  return (
    <InlineMeta className="im-timing" mode={compact ? 'gap' : 'stack'}>
      <span title={rule}><OverflowText>{scheduleSummary(rule) + (zone ? ' ' + zone : '')}</OverflowText></span>
      {t.enabled && t.next_fire_at && (afterDeadline
        ? <OverflowText className="im-caption">No scheduled run before the deadline</OverflowText>
        : <time className="im-caption" dateTime={t.next_fire_at}>
          <OverflowText>{`Next run ${formatTime(t.next_fire_at)} local`}</OverflowText>
        </time>)}
      {t.enabled && t.deadline && <time className="im-caption" dateTime={t.deadline}>
        <OverflowText>{`Deadline ${formatTime(t.deadline)} local`}</OverflowText>
      </time>}
    </InlineMeta>
  );
}

function lastRun({ schedule: t }: ScheduleRow) {
  return (
    <div className="im-last-run im-caption">
      {t.last_run_status ? <>
        <IMRunStatus status={t.last_run_status} />
        {t.last_run_at && <RelativeTime datetime={t.last_run_at} />}
      </> : 'No runs yet'}
    </div>
  );
}

interface Operation {
  busy?: boolean;
  error?: string;
  pending?: { id: string; version: number };
}

function ScheduleRows({ rows, edit, showHistory, openSession }: {
  rows: ScheduleRow[]; edit: (schedule: Schedule) => void; showHistory: (id: string) => void; openSession: OpenSession;
}) {
  const { container, compact } = useCompactTable();
  const confirm = useConfirm();
  // Filtering and changing layout can unmount a row. Keep its request ID and
  // original revision here until a retry gets a definitive response.
  const [operations, setOperations] = useState<Record<string, Operation>>({});
  const update = (id: string, operation: Operation) => setOperations(prev => ({ ...prev, [id]: operation }));
  const fire = async ({ id, schedule: t, account }: ScheduleRow) => {
    const pending = operations[id]?.pending;
    if (!pending && !await confirm({
      className: 'mobile-actions',
      title: 'Run this schedule now?',
      content: account.name + ' may post to ' + destination(t) + ' now.' + (t.allow_relay ? ' Relays are enabled.' : ''),
      confirmButtonContent: 'Run now',
    })) return;
    const request = pending || { id: requestId(), version: t.version! };
    update(id, { busy: true, pending });
    try {
      const run = await api.im.schedules.fire(id, request.version, request.id);
      update(id, {});
      showHistory(id);
      invalidate('im:schedule-runs:' + id);
      invalidate('im:schedules');
      if (run.status === 'skipped') toast.warn(run.reason || 'Run skipped');
    } catch (e) {
      const status = (e as { status?: number }).status;
      const uncertain = !status || status >= 500;
      update(id, {
        pending: uncertain ? request : undefined,
        error: (e as Error).message + (uncertain ? ' Check history or retry this request.' : ''),
      });
    }
  };
  const remove = async ({ id, schedule: t }: ScheduleRow) => {
    if (!await confirm(t.run_at ? {
      className: 'mobile-actions',
      title: 'Cancel this follow-up?', content: 'Its history stays in Scheduled.',
      confirmButtonContent: 'Cancel follow-up', confirmButtonType: 'danger', cancelButtonContent: 'Keep follow-up',
    } : {
      className: 'mobile-actions',
      title: 'Delete this schedule?',
      content: 'Resolve active runs and deliveries first. Run history disappears from this view. Conversations and Slack messages stay.',
      confirmButtonContent: 'Delete', confirmButtonType: 'danger',
    })) return;
    update(id, { ...operations[id], busy: true });
    try {
      await api.im.schedules.delete(id, t.version!);
      update(id, {});
      invalidate('im:schedules');
      if (t.run_at) invalidate('im:schedule-runs:' + id);
    } catch (e) {
      update(id, { pending: operations[id]?.pending, error: (e as Error).message });
    }
  };
  const identity = (row: ScheduleRow) => {
    const { id, schedule: t, account } = row;
    const { error, pending, busy } = operations[id] || {};
    const status = state(t);
    const State = status === 'history' ? HistoryIcon : status === 'enabled' ? ClockIcon : CircleSlashIcon;
    const skipped = t.run_at && t.last_run_status === 'skipped';
    return (
      <div className="im-identity im-schedule">
        <State className={status === 'enabled' ? 'im-enabled' : ''} aria-label={status} />
        <div className="im-main">
          <div className="im-title">
            <Link as="button" type="button" className="im-title-link list-clip" onClick={() => showHistory(id)} onMouseEnter={previewOverflow}>{t.name}</Link>
            {t.run_at && <IMStatusLabel status="once" />}
            {account.status !== 'connected' && <IMStatusLabel status={account.status}>Connection {account.status}</IMStatusLabel>}
          </div>
          <OverflowText className="im-caption" fullText={scheduleCaption(row, false)}>
            {scheduleCaption(row, true)}
          </OverflowText>
          {skipped && t.last_run_reason === 'configuration changed' && <div className="im-caption">
            Connection settings changed. {t.session_id
              ? <span>Reschedule from the <Link as="button" type="button" onClick={() => openSession(t.session_id!)}>original thread</Link>.</span>
              : 'Original thread unavailable.'}
          </div>}
          {skipped && (t.last_run_reason === 'deadline expired' || t.last_run_reason === 'deadline passed') &&
            <div className="im-caption">The agent could not start within 15 minutes.</div>}
          {error && <Flash variant="danger">
            <div className="im-actions">
              <span>{error}</span>
              {pending && <Button size="small" disabled={busy} onClick={() => void fire(row)}>Retry request</Button>}
            </div>
          </Flash>}
        </div>
      </div>
    );
  };
  const menu = (row: ScheduleRow) => {
    const { id, schedule: t } = row;
    const { pending, busy } = operations[id] || {};
    const canManage = !t.run_at || (t.enabled && state(t) !== 'history');
    return (canManage || t.session_id) && (
      <RowMenu label={`Actions for ${t.name}`} disabled={busy}>
        {t.run_at && t.session_id && <ActionList.Item onSelect={() => openSession(t.session_id!)}>
          <ActionList.LeadingVisual><CommentDiscussionIcon /></ActionList.LeadingVisual>
          {t.post_to_channel ? 'Open request thread' : 'Open thread'}
        </ActionList.Item>}
        {!t.run_at && !pending && <ActionList.Item disabled={!t.enabled} onSelect={() => void fire(row)}>
          <ActionList.LeadingVisual><PlayIcon /></ActionList.LeadingVisual>
          Run now
        </ActionList.Item>}
        {canManage && <ActionList.Item onSelect={() => edit(t)}>
          <ActionList.LeadingVisual><PencilIcon /></ActionList.LeadingVisual>
          {!t.run_at ? 'Edit' : t.last_run_status === 'queued' ? 'Reschedule follow-up' : 'Edit follow-up'}
        </ActionList.Item>}
        {canManage && <ActionList.Divider />}
        {canManage && <ActionList.Item variant="danger" onSelect={() => void remove(row)}>
          <ActionList.LeadingVisual>{t.run_at ? <CircleSlashIcon /> : <TrashIcon />}</ActionList.LeadingVisual>
          {t.run_at ? 'Cancel follow-up' : 'Delete'}
        </ActionList.Item>}
      </RowMenu>
    );
  };
  const columns: Column<ScheduleRow>[] = [
    { header: 'Schedule', id: 'name', rowHeader: true, width: 'growCollapse', renderCell: identity },
    { header: 'Timing', id: 'timing', width: '32%', renderCell: Timing },
    { header: 'Last run', id: 'lastRun', width: '10rem', renderCell: lastRun },
    actionsColumn(menu),
  ];
  if (!rows.length) return null;
  const enabled = rows.filter(row => state(row.schedule) === 'enabled').length;
  const records = rows.filter(row => state(row.schedule) === 'history').length;
  return (
    <div className="im-list" ref={container}>
      <InlineMeta as="div" className="im-caption im-schedule-counts" role="status">
        <span><ClockIcon className="im-enabled" /> {enabled} enabled</span>
        <span><CircleSlashIcon /> {rows.length - enabled - records} disabled</span>
        {!!records && <span><HistoryIcon /> {records} in history</span>}
      </InlineMeta>
      {compact ? (
        <ul className="Box im-compact" aria-labelledby="im-schedules-title">
          {rows.map(row => (
            <li className="Box-row" key={row.id}>
              {identity(row)}
              <div className="im-actions">{menu(row)}</div>
              <div className="im-schedule-meta im-caption">
                <Timing {...row} compact />
                {lastRun(row)}
              </div>
            </li>
          ))}
        </ul>
      ) : (
        <Table.Container>
          <DataTable aria-labelledby="im-schedules-title" data={rows} columns={columns} cellPadding="spacious" />
        </Table.Container>
      )}
    </div>
  );
}

export function useIMSchedules() {
  return useApi(api.im.schedules.list, [], 'im:schedules');
}

export function IMScheduled({ scheduleQuery, accounts, openSession, approvals, hidden, notice }: {
  scheduleQuery: ReturnType<typeof useIMSchedules>;
  accounts: Account[]; openSession: OpenSession; approvals: ReactNode; hidden: boolean; notice: ReactNode;
}) {
  const { data: server } = useServerInfo();
  const { data, loading, error, reload } = scheduleQuery;
  const [detail, setDetail] = useState<{ editing: Schedule } | { id: string; cursors: string[] }>();
  const editing = detail && 'editing' in detail ? detail.editing : undefined;
  useEffect(() => {
    if (hidden && editing?.run_at) setDetail(undefined);
  }, [hidden, editing?.run_at]);
  const current = editing && !error ? data?.find(t => t.id === editing.id) : null;
  const editingAccount = editing && accounts.find(a => a.id === editing.account_id);
  const history = detail && 'id' in detail ? detail : undefined;
  const selected = history && data?.find(t => t.id === history.id);
  const owner = selected && accounts.find(a => a.id === selected.account_id);
  const ready = accounts.filter(a => a.verified);
  const searchRef = useRef<HTMLInputElement>(null);
  const [search, setSearch] = useState('');
  const [status, setStatus] = useState('');
  const [connectionId, setConnectionId] = useState('');
  const byId = new Map(accounts.map(a => [a.id, a]));
  const connection = byId.has(connectionId) ? connectionId : '';
  const query = search.trim().toLowerCase();
  // Preserve the server's stable order within each group.
  const order = { enabled: 0, disabled: 1, history: 2 };
  const schedules = (data || []).filter(t => t.account_id && byId.has(t.account_id))
    .sort((a, b) => order[state(a)] - order[state(b)]);
  const visible = schedules.filter(t =>
    (!connection || connection === t.account_id) && (!status || status === state(t)) &&
    (!query || [t.name, byId.get(t.account_id)?.name, destination(t), t.schedule, t.run_at ? (t.fixed_message ? 'Once fixed reminder' : 'Once dynamic follow-up') : scheduleSummary(t.schedule || '')]
      .some(value => value?.toLowerCase().includes(query))))
    .map(schedule => ({ id: schedule.id!, schedule, account: byId.get(schedule.account_id)! }));
  return (
    <HubPages hidden={hidden} notice={notice} detail={editing && !editing.run_at ? (
      <IMScheduleForm initial={editing} current={current ?? null}
        accounts={accounts} timezone={server?.timezone} onClose={() => setDetail(undefined)} />
    ) : history && selected && owner && (
      <ScheduleHistory key={history.id + ':' + history.cursors.length} schedule={selected} account={owner} cursors={history.cursors}
        onPage={cursors => setDetail({ id: history.id, cursors })} onBack={() => setDetail(undefined)} openSession={openSession} />
    )}>
      {!hidden && editing?.run_at && editingAccount && <IMFollowUp initial={editing} account={editingAccount}
        stale={!current || current.version !== editing.version || state(current) !== 'enabled'} onClose={() => setDetail(undefined)} />}
      <PageHeader className="hub-page-header">
        <PageHeader.TitleArea variant="medium">
          <PageHeader.Title as="h2"><span id="im-schedules-title">Scheduled messages</span></PageHeader.Title>
        </PageHeader.TitleArea>
        <PageHeader.Actions>
          <RefreshButton label="Refresh schedules" loading={loading}
            onRefresh={() => { invalidate('im:approvals'); invalidate('settings'); void reload(); }} />
        </PageHeader.Actions>
        {server?.timezone && <PageHeader.Description>
          <span className="im-zone">Default time zone · {server.timezone}</span>
        </PageHeader.Description>}
      </PageHeader>
      {!editing && !selected && approvals}
      <ListToolbar inputRef={searchRef} search={{ placeholder: 'Search schedules', value: search, onChange: setSearch }}>
        <div className="im-schedule-filters">
          <Select size="small" block aria-label="Filter schedules by status" value={status} onChange={e => setStatus(e.target.value)}>
            <Select.Option value="">All statuses</Select.Option>
            <Select.Option value="enabled">Enabled</Select.Option>
            <Select.Option value="disabled">Disabled</Select.Option>
            <Select.Option value="history">Follow-up history</Select.Option>
          </Select>
          <Select size="small" block aria-label="Filter schedules by connection" value={connection} onChange={e => setConnectionId(e.target.value)}>
            <Select.Option value="">All connections</Select.Option>
            {accounts.map(a => <Select.Option key={a.id} value={a.id!}>{a.name}</Select.Option>)}
          </Select>
        </div>
        <Button size="small" variant="primary" disabled={!ready.length}
          onClick={() => setDetail({ editing: { account_id: ready.length === 1 ? ready[0].id : undefined } })}>New schedule</Button>
      </ListToolbar>
      {error && <LoadError what="schedules" error={error} onRetry={reload} />}
      {loading && !data && !error && <Loading kind="list" />}
      {!!schedules.length && <>
        {/* A slow Run now must not replace a different detail opened while it was in flight. */}
        <ScheduleRows rows={visible} openSession={openSession} edit={editing => setDetail({ editing })}
          showHistory={id => setDetail(current => current ?? { id, cursors: [] })} />
        {!visible.length && !error && <HubEmpty icon={SearchIcon} title="No matching schedules" actions={
          <Button size="small" onClick={() => { setSearch(''); setStatus(''); setConnectionId(''); searchRef.current?.focus(); }}>Clear filters</Button>
        }>Try another search or filter.</HubEmpty>}
      </>}
      {data && !error && !schedules.length && (
        <HubEmpty icon={ClockIcon} title="No scheduled messages yet">
          {ready.length ? 'Create a schedule or add a follow-up from a Slack thread.' : 'Verify a Slack app in Agents first.'}
        </HubEmpty>
      )}
    </HubPages>
  );
}

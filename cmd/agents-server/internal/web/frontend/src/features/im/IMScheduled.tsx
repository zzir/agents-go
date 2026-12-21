import { useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { ActionList, Button, Flash, IconButton, Link, PageHeader, RelativeTime, Select, Stack, TextInput, useConfirm } from '@primer/react';
import { CircleSlashIcon, ClockIcon, CommentDiscussionIcon, GearIcon, HistoryIcon, PencilIcon, PlayIcon, PlusIcon, SearchIcon, SyncIcon, TrashIcon } from '@primer/octicons-react';
import { LoadError } from '@/components/LoadError';
import { Loading } from '@/components/Loading';
import { ListPagination } from '@/components/ListPagination';
import { SettingsPanel } from '@/features/settings/SettingsPanel';
import { useServerInfo } from '@/features/settings/serverInfo';
import { api, type ApiSchemas } from '@/lib/api';
import { invalidate, PAGE_SIZE, useApi } from '@/lib/hooks';
import { formatTime } from '@/lib/time';
import { toast } from '@/lib/toast';
import { HubEmpty } from '@/components/HubEmpty';
import { HubPages } from '@/components/HubPages';
import { IMMenu, IMRecordHeader, IMStatusLabel } from './IMControls';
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
  const { history, error, reload } = useIMHistory(run.session_id!);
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
          description={<>{account.name} / {schedule.name} · {schedule.run_at
            ? 'One-time follow-up in ' + destination(schedule, true)
            : 'Unpublished conversations expire seven days after resolution.'}</>}
          records={records} status={filter} onStatus={setFilter} loading={loading} reload={reload}>
          {schedule.run_at && schedule.session_id && <Button size="small" onClick={() => openSession(schedule.session_id!)}>Open thread</Button>}
          {index > 1 && <Button size="small" onClick={() => onPage([])}>Newest</Button>}
        </IMRecordHeader>
        {error && <LoadError what="run history" error={error} onRetry={reload} />}
        {loading && !data && <Loading kind="inline" />}
        {!error && !loading && !visible.length && (
          <HubEmpty icon={ClockIcon} title={filter ? 'No matching runs' : before ? 'No older runs' : 'No runs yet'}>
            {filter ? 'Choose a different status to see other runs on this page.' : before ? 'Return to the newest runs.'
              : schedule.run_at ? 'Scheduled for ' + formatTime(schedule.run_at) + ' local.' : 'Manual and scheduled runs will appear here.'}
          </HubEmpty>
        )}
        {!!visible.length && <div className="Box">
          {visible.map(r => (
            <IMRecord key={r.id} title={schedule.run_at ? 'Follow-up' : r.manual ? 'Manual run' : 'Scheduled run'} status={r.status}
              timestamp={r.due_at || r.created_at} caption={<bdi title={destination(r)}>{destination(r, true)}</bdi>}
              onOpen={r.session_id ? () => openSession(r.session_id!) : undefined} review={r.status === 'paused'}
              actions={r.run_id && r.session_id && r.status !== 'silent' && <Button size="small"
                variant={r.status === 'unknown' || r.status === 'failed' ? 'default' : 'invisible'}
                aria-expanded={reviewing === r.id} onClick={() => setReviewing(reviewing === r.id ? '' : r.id!)}>
                Deliveries
              </Button>}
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

function ScheduleRow({ schedule: t, account, visible, edit, showHistory, openSession }: {
  schedule: Schedule; account: Account; visible: boolean; edit: () => void; showHistory: () => void; openSession: OpenSession;
}) {
  const confirm = useConfirm();
  // The API reports the next cron tick even if the deadline will skip it.
  const afterDeadline = t.next_fire_at && t.deadline && Date.parse(t.next_fire_at) >= Date.parse(t.deadline);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  // An interrupted reply may hide a committed fire. Replay the same request
  // against its original revision until the server acknowledges it.
  const [pending, setPending] = useState<{ id: string; version: number }>();
  const fire = async () => {
    if (!pending && !await confirm({
      title: 'Run this schedule now?',
      content: account.name + ' may post a new Slack message to ' + destination(t) + '.' + (t.allow_relay ? ' Scheduled relays are allowed.' : ''),
      confirmButtonContent: 'Run now',
    })) return;
    const request = pending || { id: requestId(), version: t.version! };
    setBusy(true);
    setError('');
    try {
      const run = await api.im.schedules.fire(t.id!, request.version, request.id);
      setPending(undefined);
      showHistory();
      invalidate('im:schedule-runs:' + t.id);
      invalidate('im:schedules');
      if (run.status === 'skipped') toast.warn(run.reason || 'Run skipped');
    } catch (e) {
      const status = (e as { status?: number }).status;
      const uncertain = !status || status >= 500;
      setPending(uncertain ? request : undefined);
      setError((e as Error).message + (uncertain ? ' Check run history or retry the same request.' : ''));
    } finally {
      setBusy(false);
    }
  };
  const remove = async () => {
    if (!await confirm(t.run_at ? {
      title: 'Cancel this follow-up?', content: 'The agent will skip this check. Its history will stay in Scheduled.',
      confirmButtonContent: 'Cancel follow-up', confirmButtonType: 'danger', cancelButtonContent: 'Keep follow-up',
    } : {
      title: 'Delete this schedule?',
      content: 'Resolve active runs and deliveries first. Its run history will no longer be available here. Existing conversations and Slack messages remain.',
      confirmButtonContent: 'Delete', confirmButtonType: 'danger',
    })) return;
    setBusy(true);
    try {
      await api.im.schedules.delete(t.id!, t.version!);
      invalidate('im:schedules');
      if (t.run_at) invalidate('im:schedule-runs:' + t.id);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  // Keep the component mounted while filtered so an uncertain request keeps
  // its original idempotency key, even if the search temporarily matches none.
  if (!visible) return null;
  const rule = t.schedule || '';
  const zone = zonePrefix(rule).split('=')[1]?.trim();
  const history = state(t) === 'history';
  const State = history ? HistoryIcon : t.enabled ? ClockIcon : CircleSlashIcon;
  const canManage = !t.run_at || (t.enabled && !history);
  const skipped = t.run_at && t.last_run_status === 'skipped';
  return (
    <div className="Box-row im-account" role="group" aria-label={t.name}>
      <div className="im-schedule">
        <State className={state(t) === 'enabled' ? 'im-enabled' : ''} aria-label={state(t)} />
        <div className="im-main">
          <div className="im-title">
            <Link as="button" type="button" className="im-title-link" onClick={showHistory} title="View run history">{t.name}</Link>
            {t.run_at && <IMStatusLabel status="once" />}
            {account.status !== 'connected' && <IMStatusLabel status={account.status}>Agent {account.status}</IMStatusLabel>}
          </div>
          <div className="im-caption">
            <span><bdi>{account.name}</bdi> · <bdi title={destination(t)}>{destination(t, true)}</bdi></span>
            {t.run_at ? <time dateTime={t.run_at} title={t.run_at + ' · ' + t.time_zone}>· {formatTime(t.run_at)} local</time>
              : <span title={rule}>· {scheduleSummary(rule)}{zone && ' ' + zone}</span>}
          </div>
          {skipped && t.last_run_reason === 'configuration changed' && <div className="im-caption">
            Connection settings changed. {t.session_id
              ? <span>Schedule a new follow-up from the <Link as="button" type="button" onClick={() => openSession(t.session_id!)}>original thread</Link>.</span>
              : 'The original thread is unavailable.'}
          </div>}
          {skipped && (t.last_run_reason === 'deadline expired' || t.last_run_reason === 'deadline passed') &&
            <div className="im-caption">The agent could not start within 15 minutes.</div>}
          {!t.run_at && t.enabled && (t.next_fire_at || t.deadline) && <div className="im-caption">
            {t.next_fire_at && (afterDeadline
              ? <span>No scheduled run before the deadline</span>
              : <time dateTime={t.next_fire_at}>Next run {formatTime(t.next_fire_at)} local</time>)}
            {t.deadline && <time dateTime={t.deadline}>Deadline {formatTime(t.deadline)} local</time>}
          </div>}
        </div>
        <div className="im-last-run im-caption">
          {t.last_run_status ? <>
            <IMRunStatus status={t.last_run_status} />
            {t.last_run_at && <RelativeTime datetime={t.last_run_at} />}
          </> : 'No runs yet'}
        </div>
        <div className="im-actions">
          {(canManage || t.session_id) && <IMMenu name={t.name!} disabled={busy}>
            {t.run_at && t.session_id && <ActionList.Item onSelect={() => openSession(t.session_id!)}>
              <ActionList.LeadingVisual><CommentDiscussionIcon /></ActionList.LeadingVisual>
              Open thread
            </ActionList.Item>}
            {!t.run_at && !pending && <ActionList.Item disabled={!t.enabled} onSelect={() => void fire()}>
              <ActionList.LeadingVisual><PlayIcon /></ActionList.LeadingVisual>
              Run now
            </ActionList.Item>}
            {canManage && <ActionList.Item onSelect={edit}>
              <ActionList.LeadingVisual><PencilIcon /></ActionList.LeadingVisual>
              {!t.run_at ? 'Edit' : t.last_run_status === 'queued' ? 'Reschedule follow-up' : 'Edit follow-up'}
            </ActionList.Item>}
            {canManage && <ActionList.Divider />}
            {canManage && <ActionList.Item variant="danger" onSelect={() => void remove()}>
              <ActionList.LeadingVisual>{t.run_at ? <CircleSlashIcon /> : <TrashIcon />}</ActionList.LeadingVisual>
              {t.run_at ? 'Cancel follow-up' : 'Delete'}
            </ActionList.Item>}
          </IMMenu>}
        </div>
      </div>
      {error && <Flash variant="danger">
        <div className="im-line">
          <span className="im-main">{error}</span>
          {pending && <Button size="small" disabled={busy} onClick={() => void fire()}>Retry request</Button>}
        </div>
      </Flash>}
    </div>
  );
}

export function useIMSchedules() {
  return useApi(api.im.schedules.list, [], 'im:schedules');
}

export function IMScheduled({ scheduleQuery, accounts, openSession, approvals, hidden, notice }: {
  scheduleQuery: ReturnType<typeof useIMSchedules>;
  accounts: Account[]; openSession: OpenSession; approvals?: ReactNode; hidden?: boolean; notice?: ReactNode;
}) {
  const { data: server } = useServerInfo();
  const { data, loading, error, reload } = scheduleQuery;
  const [detail, setDetail] = useState<{ editing: Schedule } | { id: string; cursors: string[] }>();
  const editing = detail && 'editing' in detail ? detail.editing : undefined;
  const current = editing && !error ? data?.find(t => t.id === editing.id) : null;
  const editingAccount = editing && accounts.find(a => a.id === editing.account_id);
  const history = detail && 'id' in detail ? detail : undefined;
  const selected = history && data?.find(t => t.id === history.id);
  const owner = selected && accounts.find(a => a.id === selected.account_id);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const settingsId = useId();
  const ready = accounts.filter(a => a.verified);
  const [search, setSearch] = useState('');
  const [status, setStatus] = useState('');
  const [agentId, setAgentId] = useState('');
  const byId = new Map(accounts.map(a => [a.id, a]));
  const agent = byId.has(agentId) ? agentId : '';
  const query = search.trim().toLowerCase();
  // Preserve the server's stable order within each group.
  const order = { enabled: 0, disabled: 1, history: 2 };
  const schedules = (data || []).filter(t => t.account_id && byId.has(t.account_id))
    .sort((a, b) => order[state(a)] - order[state(b)]);
  const visible = new Set(schedules.filter(t =>
    (!agent || agent === t.account_id) && (!status || status === state(t)) &&
    (!query || [t.name, byId.get(t.account_id)?.name, destination(t), t.schedule, t.run_at ? 'Once follow-up' : scheduleSummary(t.schedule || '')]
      .some(value => value?.toLowerCase().includes(query)))));
  const enabled = [...visible].filter(t => state(t) === 'enabled').length;
  const records = [...visible].filter(t => state(t) === 'history').length;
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
      <PageHeader className="im-page-header">
        <PageHeader.TitleArea variant="medium">
          <PageHeader.Title as="h2">Scheduled<span className="im-wide"> messages</span></PageHeader.Title>
        </PageHeader.TitleArea>
        <PageHeader.Actions>
          <IconButton variant="invisible" icon={GearIcon} aria-label="Site-wide pause settings"
            aria-expanded={settingsOpen} aria-controls={settingsId} onClick={() => setSettingsOpen(!settingsOpen)} />
          <IconButton variant="invisible" icon={SyncIcon} aria-label="Refresh schedules" disabled={loading}
            onClick={() => { invalidate('im:approvals'); invalidate('settings'); void reload(); }} />
          <Button leadingVisual={PlusIcon} variant="primary" disabled={!ready.length}
            onClick={() => setDetail({ editing: { account_id: ready.length === 1 ? ready[0].id : undefined } })}>New schedule</Button>
        </PageHeader.Actions>
        <PageHeader.Description>
          Select a schedule to view run history.{server?.timezone && ' Default time zone · ' + server.timezone}
        </PageHeader.Description>
      </PageHeader>
      <div id={settingsId} hidden={!settingsOpen}><SettingsPanel imOnly="scheduled" /></div>
      {!editing && !selected && approvals}
      {error && <LoadError what="schedules" error={error} onRetry={reload} />}
      {loading && !data && <Loading kind="list" />}
      {!!schedules.length && <>
        <div className="im-schedule-filters">
          <TextInput leadingVisual={SearchIcon} type="search" block aria-label="Search schedules" placeholder="Search schedules"
            value={search} onChange={e => setSearch(e.target.value)} />
          <Select block aria-label="Filter schedules by status" value={status} onChange={e => setStatus(e.target.value)}>
            <Select.Option value="">All statuses</Select.Option>
            <Select.Option value="enabled">Enabled</Select.Option>
            <Select.Option value="disabled">Disabled</Select.Option>
            <Select.Option value="history">Follow-up history</Select.Option>
          </Select>
          <Select block aria-label="Filter schedules by agent" value={agent} onChange={e => setAgentId(e.target.value)}>
            <Select.Option value="">All agents</Select.Option>
            {accounts.map(a => <Select.Option key={a.id} value={a.id!}>{a.name}</Select.Option>)}
          </Select>
        </div>
        <section className="Box" hidden={!visible.size}>
          <div className="Box-header im-schedule">
            <div className="im-title" role="status">
              <ClockIcon className="im-enabled" />{enabled} enabled
              <CircleSlashIcon />{visible.size - enabled - records} disabled
              {!!records && <><HistoryIcon />{records} in history</>}
            </div>
            <div className="im-wide">Last run</div>
          </div>
          {/* A slow Run now must not replace a different detail opened while it was in flight. */}
          {schedules.map(t => <ScheduleRow key={t.id} schedule={t} account={byId.get(t.account_id)!} visible={visible.has(t)} openSession={openSession}
            edit={() => setDetail({ editing: t })} showHistory={() => setDetail(current => current ?? { id: t.id!, cursors: [] })} />)}
        </section>
        {!visible.size && !error && <HubEmpty icon={SearchIcon} title="No matching schedules">
          <Button size="small" onClick={() => { setSearch(''); setStatus(''); setAgentId(''); }}>Clear filters</Button>
        </HubEmpty>}
      </>}
      {data && !error && !schedules.length && (
        <HubEmpty icon={ClockIcon} title="No scheduled messages yet">
          {ready.length ? 'Create a recurring schedule here or schedule a follow-up from a Slack conversation.' : 'Verify your first Slack connection on the Agents tab to schedule messages.'}
        </HubEmpty>
      )}
    </HubPages>
  );
}

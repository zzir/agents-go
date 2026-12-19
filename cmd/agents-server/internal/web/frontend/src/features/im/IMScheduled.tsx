import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { ActionList, Button, CounterLabel, Flash, IconButton, Label, Link, PageHeader, Stack, useConfirm } from '@primer/react';
import { Blankslate } from '@primer/react/experimental';
import { ClockIcon, GearIcon, PencilIcon, PlayIcon, PlusIcon, SyncIcon, TrashIcon } from '@primer/octicons-react';
import { AgentAvatar } from '@/components/AgentAvatar';
import { LoadError } from '@/components/LoadError';
import { Loading } from '@/components/Loading';
import { SettingsPanel } from '@/features/settings/SettingsPanel';
import { useServerInfo } from '@/features/settings/serverInfo';
import { api, type ApiSchemas } from '@/lib/api';
import { invalidate, useApi } from '@/lib/hooks';
import { formatTime } from '@/lib/time';
import { toast } from '@/lib/toast';
import { IMMenu, IMStatusLabel } from './IMControls';
import { DeliveryActions, IMReceipt } from './IMDeliveries';
import { IMScheduleForm } from './IMScheduleForm';
import { useIMHistory } from './IMSession';

type Schedule = ApiSchemas['handler.IMScheduleView'];
type Run = ApiSchemas['store.IMScheduleRun'];
type Account = ApiSchemas['handler.IMAccount'];
type OpenSession = (id: string) => void;
const RUNS_PER_PAGE = 50;

function destination(t: Schedule | Run, compact = false) {
  const name = t.target_name && (t.dm ? t.target_name : '#' + t.target_name.replace(/^#/, ''));
  const id = t.dm ? t.user_id : t.channel_id;
  return (t.dm ? 'DM with ' : '') + (name && compact ? name : [name, id].filter(Boolean).join(' · '));
}

function requestId() {
  if (crypto.randomUUID) return crypto.randomUUID();
  // randomUUID is unavailable when the workbench is served over plain HTTP.
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  bytes[6] = (bytes[6] & 15) | 64;
  bytes[8] = (bytes[8] & 63) | 128;
  return Array.from(bytes, (b, i) => ([4, 6, 8, 10].includes(i) ? '-' : '') + b.toString(16).padStart(2, '0')).join('');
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

function ScheduleHistory({ id, account, openSession, before, onPage }: {
  id: string; account: Account; openSession: OpenSession; before: string; onPage: (cursor: string) => void;
}) {
  const key = 'im:schedule-runs:' + id + (before ? ':' + before : '');
  const { data, error, reload, loading } = useApi(() => api.im.schedules.runs(id, before, RUNS_PER_PAGE + 1), [id, before], key);
  // An older page can contain megabytes of brief snapshots. Retain only
  // the newest page in the shared cache after leaving this view.
  useEffect(() => () => { if (before) invalidate(key); }, [key, before]);
  const [reviewing, setReviewing] = useState('');
  const top = useRef<HTMLDivElement>(null);
  const page = (cursor: string) => {
    top.current?.scrollIntoView?.({ block: 'start' });
    onPage(cursor);
  };
  const runs = !error && data ? data.filter(r => r.schedule_id === id && r.account_id === account.id) : [];
  const next = runs.length > RUNS_PER_PAGE ? runs[RUNS_PER_PAGE - 1].id : undefined;
  return (
    <div className="im-deliveries" ref={top}>
      <div className="im-line">
        <strong>Run history</strong>
        <div className="im-actions">
          {before && <Button size="small" onClick={() => page('')}>Newest</Button>}
          <Button size="small" disabled={loading} onClick={() => void reload()}>Refresh runs</Button>
        </div>
      </div>
      <p className="im-caption">Only posted messages appear in Slack. Silent and other unpublished conversations expire seven days after resolution.</p>
      {error && <LoadError what="run history" error={error} onRetry={reload} />}
      {loading && !data && <Loading kind="inline" />}
      {!error && !loading && !runs.length && <p className="im-caption">{before ? 'No older runs.' : 'No runs yet.'}</p>}
      {runs.slice(0, RUNS_PER_PAGE).map(r => (
        <div key={r.id} className="im-line">
          <div className="im-main">
            <div className="im-title">
              <Label variant={r.status === 'posted' ? 'success' : r.status === 'failed' ? 'danger' : r.status === 'unknown' || r.status === 'paused' ? 'attention' : 'secondary'}>
                {r.status === 'paused' ? 'Awaiting approval' : r.status === 'unknown' ? 'Verify delivery' : r.status}
              </Label>
              {r.manual ? 'Manual' : 'Scheduled'} · {r.due_at && new Date(r.due_at).toLocaleString()}
            </div>
            <div className="im-caption">{destination(r)}{r.thread_ts && ' · Slack thread ' + r.thread_ts}</div>
            {r.reason && <p className="im-caption">{r.reason}</p>}
            <details className="im-run-detail">
              <summary>Execution details</summary>
              <div>Execution {r.id}{r.run_id && ' · Run ' + r.run_id}</div>
              <div>Schedule v{r.schedule_version} · Connection v{r.version}{r.silent && ' · Skip empty reports'}{r.allow_relay && ' · Relays allowed'}</div>
              {r.deadline && <div>Deadline {new Date(r.deadline).toLocaleString()}</div>}
              <div className="im-original">{r.brief}</div>
            </details>
          </div>
          <div className="im-actions">
            {r.session_id && <Link as="button" type="button" onClick={() => openSession(r.session_id!)}>
              {r.status === 'paused' ? 'Review approval' : 'Open conversation'}
            </Link>}
            {r.run_id && r.session_id && r.status !== 'silent' && <Button size="small" aria-expanded={reviewing === r.id}
              onClick={() => setReviewing(reviewing === r.id ? '' : r.id!)}>Deliveries</Button>}
          </div>
          {reviewing === r.id && <div className="im-run-deliveries"><RunDeliveries run={r} account={account} /></div>}
        </div>
      ))}
      {next && <div className="im-line"><Button size="small" disabled={loading} onClick={() => page(next)}>Older runs</Button></div>}
    </div>
  );
}

function ScheduleRow({ schedule: t, account, timezone, edit, openSession }: {
  schedule: Schedule; account: Account; timezone?: string; edit: () => void; openSession: OpenSession;
}) {
  const confirm = useConfirm();
  const zone = /^(?:CRON_)?TZ=(\S+)/.exec(t.schedule || '')?.[1] || timezone;
  // Closed is null. The empty cursor names the newest page, including after Run now.
  const [before, setBefore] = useState<string | null>(null);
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
      setBefore('');
      invalidate('im:schedule-runs:' + t.id);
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
    if (!await confirm({
      title: 'Delete this schedule?',
      content: 'Resolve active runs and deliveries first. Its run history will no longer be available here. Existing conversations and Slack messages remain.',
      confirmButtonContent: 'Delete', confirmButtonType: 'danger',
    })) return;
    setBusy(true);
    try {
      await api.im.schedules.delete(t.id!, t.version!);
      invalidate('im:schedules');
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="Box-row im-account">
      <div className="im-line">
        <div className="im-main">
          <div className="im-title"><strong>{t.name}</strong><IMStatusLabel status={t.enabled ? 'enabled' : 'disabled'} /></div>
          <div className="im-caption">
            <bdi title={destination(t)}>{destination(t, true)}</bdi>
            {t.enabled && t.next_fire_at && <time dateTime={t.next_fire_at}>· Next run {formatTime(t.next_fire_at)} local</time>}
            {t.enabled && t.deadline && <time dateTime={t.deadline}>· Deadline {formatTime(t.deadline)} local</time>}
            {t.enabled && zone && <span>· Schedule zone {zone}</span>}
          </div>
        </div>
        <div className="im-actions">
          <Button size="small" aria-expanded={before !== null} onClick={() => setBefore(before === null ? '' : null)}>History</Button>
          <IMMenu name={t.name!} disabled={busy}>
            {!pending && <ActionList.Item disabled={!t.enabled} onSelect={() => void fire()}>
              <ActionList.LeadingVisual><PlayIcon /></ActionList.LeadingVisual>
              Run now
            </ActionList.Item>}
            <ActionList.Item onSelect={edit}>
              <ActionList.LeadingVisual><PencilIcon /></ActionList.LeadingVisual>
              Edit
            </ActionList.Item>
            <ActionList.Divider />
            <ActionList.Item variant="danger" onSelect={() => void remove()}>
              <ActionList.LeadingVisual><TrashIcon /></ActionList.LeadingVisual>
              Delete
            </ActionList.Item>
          </IMMenu>
        </div>
      </div>
      {error && <Flash variant="danger">
        <div className="im-line">
          <span className="im-main">{error}</span>
          {pending && <Button size="small" disabled={busy} onClick={() => void fire()}>Retry request</Button>}
        </div>
      </Flash>}
      {before !== null && <ScheduleHistory key={before} id={t.id!} before={before} onPage={setBefore} account={account} openSession={openSession} />}
    </div>
  );
}

export function IMScheduled({ accounts, openSession, approvals }: {
  accounts: Account[]; openSession: OpenSession; approvals?: ReactNode;
}) {
  const { data: server } = useServerInfo();
  const { data, loading, error, reload } = useApi(api.im.schedules.list, [], 'im:schedules');
  const [editing, setEditing] = useState<Schedule | null>(null);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const settingsId = useId();
  const ready = accounts.filter(a => a.verified);
  const grouped = new Map<string, Schedule[]>();
  for (const t of data || []) {
    if (!t.account_id) continue;
    const list = grouped.get(t.account_id) || [];
    list.push(t);
    grouped.set(t.account_id, list);
  }
  return (
    <Stack gap="normal">
      {editing && <IMScheduleForm initial={editing} accounts={accounts} timezone={server?.timezone} onClose={() => setEditing(null)} />}
      <div hidden={!!editing}>
        <Stack gap="normal">
          <PageHeader className="im-page-header">
            <PageHeader.TitleArea>
              <PageHeader.Title as="h2">Scheduled<span className="im-wide"> messages</span></PageHeader.Title>
            </PageHeader.TitleArea>
            <PageHeader.Actions>
              <IconButton variant="invisible" icon={GearIcon} aria-label="Site-wide pause settings"
                aria-expanded={settingsOpen} aria-controls={settingsId} onClick={() => setSettingsOpen(!settingsOpen)} />
              <IconButton variant="invisible" icon={SyncIcon} aria-label="Refresh schedules" disabled={loading}
                onClick={() => { invalidate('im:approvals'); invalidate('settings'); void reload(); }} />
              <Button leadingVisual={PlusIcon} variant="primary" disabled={!ready.length}
                onClick={() => setEditing({ account_id: ready.length === 1 ? ready[0].id : undefined })}>New schedule</Button>
            </PageHeader.Actions>
            <PageHeader.Description>Send recurring Slack messages to channels or individual members.</PageHeader.Description>
          </PageHeader>
          <div id={settingsId} hidden={!settingsOpen}><SettingsPanel imOnly="scheduled" /></div>
          {approvals}
          {error && <LoadError what="schedules" error={error} onRetry={reload} />}
          {loading && !data && <Loading kind="list" />}
          {accounts.map(account => {
            const list = grouped.get(account.id!);
            return list && <section key={account.id} className="Box">
              <h3 className="Box-header im-title">
                <AgentAvatar name={account.name} />
                {account.name}
                <CounterLabel>{list.length}</CounterLabel>
                {account.status !== 'connected' && <IMStatusLabel status={account.status} />}
              </h3>
              {list.map(t => <ScheduleRow key={t.id} schedule={t} account={account} timezone={server?.timezone} edit={() => setEditing(t)} openSession={openSession} />)}
            </section>;
          })}
          {data && !error && !accounts.some(a => grouped.has(a.id!)) && <div className="Box">
            <Blankslate>
              <Blankslate.Visual><ClockIcon size={24} /></Blankslate.Visual>
              <Blankslate.Heading>No scheduled messages yet</Blankslate.Heading>
              <Blankslate.Description>{ready.length ? 'Create a schedule to send a recurring Slack message.' : 'Verify your first Slack connection on the Agents tab to schedule messages.'}</Blankslate.Description>
            </Blankslate>
          </div>}
        </Stack>
      </div>
    </Stack>
  );
}

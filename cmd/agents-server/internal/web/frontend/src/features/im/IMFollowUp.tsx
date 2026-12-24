import { useMemo, useState } from 'react';
import { Dialog, Flash, Link, Select, Stack, Textarea, TextInput } from '@primer/react';
import { ClockIcon, LinkExternalIcon } from '@primer/octicons-react';
import { CheckboxRow } from '@/components/CheckboxRow';
import { InlineMeta } from '@/components/InlineMeta';
import { UnsavedForm } from '@/components/UnsavedForm';
import { api, type ApiSchemas } from '@/lib/api';
import { fc } from '@/lib/form';
import { invalidate, useApi, useNowTicker } from '@/lib/hooks';
import { toast } from '@/lib/toast';
import { slackPlace } from '@/lib/im';
import { UnsavedContext } from '@/lib/unsaved';
import { useUnsavedRegistry } from '@/lib/useUnsavedRegistry';
import { requestId, wallTime, wallTimeChoices } from './imTiming';

type Schedule = ApiSchemas['handler.IMScheduleView'];
type Account = ApiSchemas['handler.IMAccount'];

function initialTiming(initial: Schedule) {
  const zone = initial.time_zone || Intl.DateTimeFormat().resolvedOptions().timeZone;
  const at = initial.run_at && initial.last_run_status !== 'queued'
    ? Date.parse(initial.run_at) : Math.floor(Date.now() / 60000) * 60000 + 3600000;
  // The server's time zone database can be newer than the browser's.
  try {
    return { zone, time: wallTime(at, zone), choice: String(at) };
  } catch {
    return { zone: 'UTC', time: wallTime(at, 'UTC'), choice: String(at) };
  }
}

function TimeZones({ zone, onChange }: { zone: string; onChange: (value: string) => void }) {
  const zones = useMemo(() => {
    const { supportedValuesOf } = Intl as typeof Intl & { supportedValuesOf?: (key: 'timeZone') => string[] };
    const supported = supportedValuesOf?.('timeZone') || [];
    const names = new Set([Intl.DateTimeFormat().resolvedOptions().timeZone, 'UTC', ...supported, zone]);
    return [...names].map(z => <Select.Option key={z} value={z}>{z}</Select.Option>);
  }, [zone]);
  return fc('Time zone', <Select block value={zone} onChange={e => onChange(e.target.value)}>{zones}</Select>);
}

// This dialog is shared by the connected thread and Scheduled. The server
// derives the actual destination from the session and its generation.
export function IMFollowUp({ initial, account, onClose, stale }: {
  initial: Schedule; account: Account; onClose: () => void; stale?: boolean;
}) {
  const [name, setName] = useState(initial.name || '');
  const queued = initial.last_run_status === 'queued';
  const [brief, setBrief] = useState(initial.brief || '');
  const [silent, setSilent] = useState(!!initial.silent);
  const { data: settings } = useApi(api.settings.list, [], 'settings');
  const paused = settings?.some(s => s.key === 'im_pause_proactive' && s.value === 'true');
  const [baseline] = useState(() => initialTiming(initial));
  const [{ zone, time, choice }, setTiming] = useState(baseline);
  const options = useMemo(() => wallTimeChoices(time, zone), [time, zone]);
  const selected = options.length === 1 ? options[0] : options.find(o => String(o.at) === choice);
  const now = useNowTicker(true);
  const timeError = !time ? 'Choose a date and time.'
    : !options.length ? 'This time does not exist in the selected time zone.'
    : selected && (selected.at <= now || selected.at > now + 30 * 86400000) ? 'Choose a future time within 30 days.' : '';
  const [key] = useState(requestId);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [pending, setPending] = useState<Schedule>();
  const { registry, guardedClose } = useUnsavedRegistry('dialog');
  const dirty = !!pending || name !== (initial.name || '') || brief !== (initial.brief || '') || silent !== !!initial.silent
    || time !== baseline.time || zone !== baseline.zone || (options.length > 1 && choice !== baseline.choice);
  const close = () => { if (!saving) void guardedClose(onClose); };
  // A queued run already has a new proposed time when the dialog opens.
  const saveDisabled = saving || stale || (!queued && !dirty) || !name.trim() || !brief.trim() || !selected || (!pending && !!timeError);
  const save = async () => {
    if (saveDisabled || !selected) return;
    const data: Schedule = pending || {
      account_id: account.id, session_id: initial.session_id, session_gen: initial.session_gen,
      name: name.trim(), brief: brief.trim(), silent, enabled: true,
      run_at: new Date(selected.at).toISOString(), time_zone: zone,
      ...(initial.id ? { version: initial.version } : { request_id: key }),
    };
    setSaving(true);
    setError('');
    try {
      if (initial.id) await api.im.schedules.update(initial.id, data);
      else await api.im.schedules.create(data);
      invalidate('im:schedules');
      if (initial.id) invalidate('im:schedule-runs:' + initial.id);
      toast.success(initial.id ? 'Follow-up updated.' : 'Follow-up added to Scheduled.');
      onClose();
    } catch (e) {
      const status = (e as { status?: number }).status;
      if (initial.id && status === 409) invalidate('im:schedules');
      // An interrupted create may have committed. Only replay that exact request.
      const uncertain = !initial.id && (!status || status >= 500);
      setPending(uncertain ? data : undefined);
      setError((e as Error).message + (uncertain ? ' Check Scheduled or retry this same request.' : ''));
    } finally {
      setSaving(false);
    }
  };
  const place = slackPlace({ channel_id: initial.channel_id, user_id: initial.user_id, name: initial.target_name, dm: initial.dm });
  const thread = 'https://app.slack.com/client/' + [account.team_id, initial.channel_id, 'thread', initial.channel_id + '-' + initial.thread_ts]
    .map(v => encodeURIComponent(v!)).join('/');
  return (
    <Dialog title={queued ? 'Reschedule follow-up' : initial.id ? 'Edit follow-up' : 'Schedule follow-up'} onClose={close}
      className="mobile-actions" width="large" position={{ narrow: 'fullscreen', regular: 'center' }}
      footerButtons={[
        { content: 'Cancel', onClick: close, disabled: saving },
        {
          content: saving ? 'Saving…' : pending ? 'Retry request' : initial.id ? 'Save changes' : 'Schedule',
          buttonType: 'primary', onClick: () => void save(),
          disabled: saveDisabled,
        },
      ]}>
      <Stack gap="normal">
        <div className="im-followup-target">
          <div className="im-title">
            <strong><bdi>{account.name}</bdi></strong>
            <span>→&nbsp;<bdi>{place}</bdi></span>
            <Link href={thread} target="_blank" rel="noreferrer">Slack thread <LinkExternalIcon size={12} /></Link>
          </div>
          <InlineMeta className="im-caption">
            {account.team_id && <span>Workspace {account.team_id}</span>}
            {initial.dm ? 'Replies stay in this direct message thread.' : 'Everyone in the channel can see the reply.'}
          </InlineMeta>
        </div>
        {queued && !stale && <Flash variant="warning">This check is queued and may start before you save. Once it starts, you can no longer reschedule it.</Flash>}
        {paused && <Flash variant="warning">Proactive messages are paused site-wide. This check will be skipped if the pause is still on when it is due.</Flash>}
        <UnsavedContext value={registry}>
          <UnsavedForm dirty={dirty} className="im-form im-followup">
            <fieldset className="im-followup-fields" disabled={saving || !!pending || stale}>
              {fc('Name', <TextInput block maxLength={256} value={name} placeholder="Check CI status" onChange={e => setName(e.target.value)} />)}
              <div>
                <div className="hub-field-pair">
                  {fc('Date and time', <TextInput block type="datetime-local" value={time}
                    onChange={e => setTiming({ zone, time: e.target.value, choice: '' })} />)}
                  <TimeZones zone={zone} onChange={zone => setTiming({ zone, time, choice: '' })} />
                </div>
                {options.length > 1 && fc('UTC offset', <Select block value={choice}
                  onChange={e => setTiming({ zone, time, choice: e.target.value })}>
                  <Select.Option value="">This time occurs twice. Choose an offset…</Select.Option>
                  {options.map(o => <Select.Option key={o.at} value={String(o.at)}>{o.label}</Select.Option>)}
                </Select>)}
                <p className="im-caption im-followup-time" role="status">
                  {timeError ? <span className="im-error">{timeError}</span> : selected && <>
                    <ClockIcon />
                    <InlineMeta mode="stack">
                      <time dateTime={new Date(selected.at).toISOString()}>Once on {time.replace('T', ' ')} ({selected.label})</time>
                      <span>Skips if over 15 minutes late.</span>
                    </InlineMeta>
                  </>}
                </p>
              </div>
              {fc('Brief', <Textarea block value={brief} rows={4} placeholder="What should the agent check in this thread?"
                onChange={e => setBrief(e.target.value)} />, 'The agent runs once using this conversation. Review approvals in the workbench.')}
              <CheckboxRow label="Skip empty reports" description={<>Only an exact <code>NOTHING_TO_REPORT</code> reply skips posting.</>}
                checked={silent} onChange={setSilent} disabled={saving || !!pending || stale} />
            </fieldset>
          </UnsavedForm>
        </UnsavedContext>
        {(stale || error) && <Flash variant="danger" role="alert">{stale
          ? (initial.id ? 'This follow-up has changed. Reopen it from Scheduled.' : 'This conversation has changed. Reopen the original Slack thread.') : error}</Flash>}
      </Stack>
    </Dialog>
  );
}

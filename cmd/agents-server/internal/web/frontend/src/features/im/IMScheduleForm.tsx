import type { HandlerImAccount, HandlerImScheduleInput, HandlerImScheduleView } from '@/lib/api/types';
import { useState } from 'react';
import { Flash, Heading, Select, Stack, Textarea, TextInput, useConfirm } from '@primer/react';
import { CheckboxRow } from '@/components/CheckboxRow';
import { HubEditor } from '@/components/HubEditor';
import { api } from '@/lib/api';
import { fc, seg } from '@/lib/form';
import { invalidate } from '@/lib/hooks';
import { IMStatusLabel } from './IMControls';
import { IMFrequency } from './IMFrequency';

type Schedule = Partial<HandlerImScheduleView>;

function localTime(instant?: string) {
  if (!instant) return '';
  const date = new Date(instant);
  return new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16);
}

function draft(t: Schedule) {
  return {
    name: t.name || '', account_id: t.account_id || '', schedule: t.schedule ?? '0 9 * * *', brief: t.brief || '',
    dm: !!t.dm, target: (t.dm ? t.user_id : t.channel_id) || '', deadline: localTime(t.deadline),
    enabled: !!t.enabled, allow_relay: !t.dm && !!t.allow_relay, silent: !!t.silent,
  };
}

export function IMScheduleForm({ accounts, initial, current = initial, timezone, onClose }: {
  accounts: HandlerImAccount[]; initial: Schedule; current?: Schedule | null; timezone?: string; onClose: () => void;
}) {
  const [form, setForm] = useState(() => draft(initial));
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const confirm = useConfirm();
  const dirty = JSON.stringify(draft(initial)) !== JSON.stringify(form);
  const set = (patch: Partial<typeof form>) => setForm(old => ({ ...old, ...patch }));
  const selected = accounts.find(a => a.id === form.account_id);
  const destination = form.target.trim();
  const saveIssue = !form.name.trim() ? 'Enter a name' : !selected ? 'Choose a connection'
    : !destination ? (form.dm ? 'Enter a member ID' : 'Enter a channel ID')
    : !form.schedule.trim() ? 'Enter a schedule' : !form.brief.trim() ? 'Enter a brief' : undefined;
  // The draft is a snapshot. Only show live clock data for this same saved
  // version, while the user hasn't changed any timing fields.
  const nextFireAt = current?.enabled && form.enabled && current.id === initial.id && current.revision === initial.revision
    && current.schedule === form.schedule && localTime(current.deadline) === form.deadline ? current.next_fire_at : undefined;
  const save = async () => {
    if (initial.enabled && !form.enabled && !await confirm({
      title: 'Disable this schedule?', content: 'This cancels queued runs. Active runs may still post to Slack.',
      confirmButtonContent: 'Disable', confirmButtonType: 'danger',
    })) return;
    setSaving(true);
    setError('');
    try {
      const { deadline, schedule, name, brief, silent, enabled, account_id, dm } = form;
      const data: HandlerImScheduleInput = {
        name: name.trim(), schedule: schedule.trim(), brief, silent, enabled, account_id,
        dm, allow_relay: !dm && form.allow_relay,
        ...(dm ? { user_id: destination } : { channel_id: destination }),
        // Keep the original instant, including seconds and DST offset, on unrelated edits.
        deadline: deadline === localTime(initial.deadline) ? initial.deadline : deadline ? new Date(deadline).toISOString() : undefined,
      };
      if (initial.id) await api.im.schedules.update(initial.id, data, initial);
      else await api.im.schedules.create(data);
      invalidate('im:schedules');
      if (initial.id) invalidate('im:schedule-runs:' + initial.id);
      onClose();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setSaving(false);
    }
  };
  return (
    <HubEditor parent="Scheduled" title={initial.id ? 'Edit schedule' : 'New schedule'} className="im-form"
      trailing={initial.id && current && <IMStatusLabel status={current.enabled ? 'enabled' : 'disabled'} />}
      dirty={dirty} error={error} saving={saving} onCancel={onClose} onSave={() => void save()}
      saveLabel={initial.id ? 'Save changes' : 'Create schedule'}
      saveDisabled={!dirty} saveIssue={saveIssue}>
      <Stack as="section" className="hub-editor-section" gap="normal">
        <Heading as="h3" variant="small">General</Heading>
        <div className="hub-field-pair">
          {fc('Name', <TextInput block maxLength={256} value={form.name} placeholder="Morning update" onChange={e => set({ name: e.target.value })} />, null, { missing: !form.name.trim() })}
          {fc('Connection', <Select block value={form.account_id} disabled={!!initial.id}
            onChange={e => set({ account_id: e.target.value, target: '', allow_relay: false })}>
            <Select.Option value="">Choose a connection…</Select.Option>
            {accounts.map(a => <Select.Option key={a.id} value={a.id!} disabled={!a.verified}>{a.name} · {a.status}</Select.Option>)}
          </Select>, null, { missing: !selected })}
        </div>
        {selected && !selected.enabled && <Flash variant="warning">Runs are skipped while this connection is disabled.</Flash>}
        <div className="hub-field-pair">
          {seg('Destination', form.dm ? 'dm' : 'channel', [['channel', 'Channel'], ['dm', 'Direct message']], v => {
            if (form.dm !== (v === 'dm')) set({ dm: v === 'dm', target: '', allow_relay: false });
          }, form.dm ? null : 'Use an allowed internal channel the bot has joined.')}
          {fc(form.dm ? 'Slack member ID' : 'Slack channel ID',
            <TextInput block value={form.target} placeholder={form.dm ? 'U123' : 'C123'} onChange={e => set({ target: e.target.value })} />,
            form.dm ? 'Saving opens a Slack DM with an allowed member.' : 'All channel members can see the post.', { missing: !destination })}
        </div>
      </Stack>
      <Stack as="section" className="hub-editor-section" gap="normal">
        <Heading as="h3" variant="small">Timing</Heading>
        <IMFrequency timezone={timezone} value={form.schedule}
          nextFireAt={nextFireAt} deadline={current?.deadline} onChange={schedule => set({ schedule })}>
          {fc('Deadline (optional)', <TextInput block type="datetime-local" value={form.deadline} onChange={e => set({ deadline: e.target.value })} />,
            'No new runs at or after this time (' + Intl.DateTimeFormat().resolvedOptions().timeZone + ').')}
        </IMFrequency>
      </Stack>
      <Stack as="section" className="hub-editor-section" gap="normal">
        <Heading as="h3" variant="small">Instructions</Heading>
        {fc('Brief', <Textarea block rows={6} value={form.brief} placeholder="What should the agent check and report?" onChange={e => set({ brief: e.target.value })} />,
          'Each post starts a new thread. Review approvals in the workbench.', { missing: !form.brief.trim() })}
        <CheckboxRow label="Skip empty reports" description={<>Skip only if the entire reply is <code>NOTHING_TO_REPORT</code>.</>}
          checked={form.silent} onChange={silent => set({ silent })} />
        {!form.dm && <CheckboxRow label="Allow scheduled relays" description="Only bots that allow relays can respond."
          checked={form.allow_relay} onChange={allow_relay => set({ allow_relay })} />}
        <CheckboxRow label="Enable schedule" description={<>Manual and scheduled runs can post to Slack.{initial.id && ' Active runs keep their destination.'}</>}
          checked={form.enabled} onChange={enabled => set({ enabled })} />
      </Stack>
    </HubEditor>
  );
}

import { useState } from 'react';
import { Flash, Heading, Select, Stack, Textarea, TextInput, useConfirm } from '@primer/react';
import { CheckboxRow } from '@/components/CheckboxRow';
import { HubEditor } from '@/components/HubEditor';
import { api, type ApiSchemas } from '@/lib/api';
import { fc, seg } from '@/lib/form';
import { invalidate } from '@/lib/hooks';
import { IMStatusLabel } from './IMControls';
import { IMFrequency } from './IMFrequency';

type Schedule = ApiSchemas['handler.IMScheduleView'];
const digestBrief = 'Summarize new Slack messages that need my attention. Group by conversation, include links, and highlight unanswered questions, action items and deadlines.';

function localTime(instant?: string) {
  if (!instant) return '';
  const date = new Date(instant);
  return new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16);
}

function draft(t: Schedule) {
  return {
    name: t.name || '', account_id: t.account_id || '', schedule: t.schedule ?? '0 9 * * *', brief: t.brief || '',
    dm: !!t.dm, target: (t.dm ? t.user_id : t.channel_id) || '', deadline: localTime(t.deadline),
    enabled: !!t.enabled, allow_relay: !t.dm && !!t.allow_relay, silent: !!t.silent, digest: !!t.digest,
  };
}

export function IMScheduleForm({ accounts, initial, current = initial, timezone, onClose }: {
  accounts: ApiSchemas['handler.IMAccount'][]; initial: Schedule; current?: Schedule | null; timezone?: string; onClose: () => void;
}) {
  const [form, setForm] = useState(() => draft(initial));
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const confirm = useConfirm();
  const dirty = JSON.stringify(draft(initial)) !== JSON.stringify(form);
  const set = (patch: Partial<typeof form>) => setForm(old => ({ ...old, ...patch }));
  const selected = accounts.find(a => a.id === form.account_id);
  const personal = selected?.access === 'personal';
  const member = personal && selected.members?.length === 1 ? selected.members[0] : '';
  const destination = personal ? member : form.target.trim();
  const toggleDigest = (digest: boolean) => {
    if (!digest || initial.id) return set({ digest });
    set({
      digest, silent: true, name: form.name || 'Slack digest', brief: form.brief || digestBrief,
      schedule: form.schedule === '0 9 * * *' ? '0 9 * * 1-5' : form.schedule,
    });
  };
  // The draft is a snapshot. Only show live clock data for this same saved
  // version, while the user hasn't changed any timing fields.
  const nextFireAt = current?.enabled && form.enabled && current.id === initial.id && current.version === initial.version
    && current.schedule === form.schedule && localTime(current.deadline) === form.deadline ? current.next_fire_at : undefined;
  const save = async () => {
    if (initial.enabled && !form.enabled && !await confirm({
      className: 'mobile-actions',
      title: 'Disable this schedule?', content: 'Queued runs will be cancelled. Runs already in progress may still post to Slack.',
      confirmButtonContent: 'Disable', confirmButtonType: 'danger',
    })) return;
    setSaving(true);
    setError('');
    try {
      const { deadline, schedule, name, brief, silent, enabled, account_id } = form;
      const dm = personal || form.dm;
      const data: Schedule = {
        name: name.trim(), schedule: schedule.trim(), version: initial.version, brief, silent, enabled, account_id,
        dm, allow_relay: !dm && form.allow_relay, ...(personal && { digest: form.digest }),
        ...(dm ? { user_id: destination } : { channel_id: destination }),
        // Keep the original instant, including seconds and DST offset, on unrelated edits.
        deadline: deadline === localTime(initial.deadline) ? initial.deadline : deadline ? new Date(deadline).toISOString() : undefined,
      };
      if (initial.id) await api.im.schedules.update(initial.id, data);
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
      saveDisabled={!dirty || !selected || !form.name.trim() || !destination || !form.schedule.trim() || !form.brief.trim()}>
      <Stack as="section" className="hub-editor-section" gap="normal">
        <Heading as="h3" variant="small">General</Heading>
        <div className="hub-field-pair">
          {fc('Name', <TextInput block maxLength={256} value={form.name} placeholder="Morning update" onChange={e => set({ name: e.target.value })} />)}
          {fc('IM agent', <Select block value={form.account_id} disabled={!!initial.id}
            onChange={e => set({ account_id: e.target.value, target: '', allow_relay: false, digest: false,
              ...(personal && { brief: '', name: '', silent: false }) })}>
            <Select.Option value="">Choose an IM agent…</Select.Option>
            {accounts.map(a => <Select.Option key={a.id} value={a.id!} disabled={!a.verified}>{a.name} · {a.status}</Select.Option>)}
          </Select>, 'Each run starts a new conversation.')}
        </div>
        {selected && !selected.enabled && <Flash variant="warning">This connection is disabled. Scheduled runs will be skipped.</Flash>}
        {personal ? <>
          <p className="im-caption">Destination · Your direct message <code>{member}</code></p>
          <CheckboxRow label="Slack digest" checked={form.digest} onChange={toggleDigest}
            description="Summarize messages since the last successful report. Connect your private Slack MCP server and enable message search." />
          {form.digest && <p className="im-caption">For automatic runs, trust the required read tools and choose “Ask before changes” on the agent. Review other calls in the workbench.</p>}
        </> : <div className="hub-field-pair">
          {seg('Destination', form.dm ? 'dm' : 'channel', [['channel', 'Channel'], ['dm', 'Direct message']], v => {
            if (form.dm !== (v === 'dm')) set({ dm: v === 'dm', target: '', allow_relay: false });
          })}
          {fc(form.dm ? 'Slack member ID' : 'Slack channel ID',
            <TextInput block value={form.target} placeholder={form.dm ? 'U123' : 'C123'} onChange={e => set({ target: e.target.value })} />,
            form.dm ? 'The member needs agent access. Saving opens the DM in Slack.' : 'Use an allowed internal channel the bot has joined. Everyone in it can see the post.')}
        </div>}
      </Stack>
      <Stack as="section" className="hub-editor-section" gap="normal">
        <Heading as="h3" variant="small">Timing</Heading>
        <IMFrequency key={String(form.digest)} weekdayPreset={form.digest} timezone={timezone} value={form.schedule}
          nextFireAt={nextFireAt} deadline={current?.deadline} onChange={schedule => set({ schedule })}>
          {fc('Deadline (optional)', <TextInput block type="datetime-local" value={form.deadline} onChange={e => set({ deadline: e.target.value })} />,
            'Your local time (' + Intl.DateTimeFormat().resolvedOptions().timeZone + '). Runs at or after this time are skipped.')}
        </IMFrequency>
      </Stack>
      <Stack as="section" className="hub-editor-section" gap="normal">
        <Heading as="h3" variant="small">Instructions</Heading>
        {fc('Brief', <Textarea block rows={6} value={form.brief} placeholder="What should the agent check and report?" onChange={e => set({ brief: e.target.value })} />,
          'The reply starts a Slack thread. Review approval requests in the workbench.')}
        <CheckboxRow label="Skip empty reports" description={<>Only an exact <code>NOTHING_TO_REPORT</code> reply skips posting.</>}
          checked={form.silent} onChange={silent => set({ silent })} />
        {!personal && !form.dm && <CheckboxRow label="Allow scheduled relays" description="Runs can ask other apps for help without a member present. Each recipient must allow this."
          checked={form.allow_relay} onChange={allow_relay => set({ allow_relay })} />}
        <CheckboxRow label="Enable schedule" description="Manual and scheduled runs can post to Slack. Existing runs keep their original destination."
          checked={form.enabled} onChange={enabled => set({ enabled })} />
      </Stack>
    </HubEditor>
  );
}

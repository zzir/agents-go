import { useState } from 'react';
import { Flash, Heading, PageHeader, Select, Stack, Textarea, TextInput, useConfirm } from '@primer/react';
import { ToggleRow } from '@/components/ToggleRow';
import { UnsavedForm } from '@/components/UnsavedForm';
import { api, type ApiSchemas } from '@/lib/api';
import { fc, seg } from '@/lib/form';
import { invalidate } from '@/lib/hooks';
import { IMSaveBar, IMStatusLabel } from './IMControls';
import { IMFrequency } from './IMFrequency';

type Schedule = ApiSchemas['handler.IMScheduleView'];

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
  accounts: ApiSchemas['handler.IMAccount'][]; initial: Schedule; current?: Schedule | null; timezone?: string; onClose: () => void;
}) {
  const [form, setForm] = useState(() => draft(initial));
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const confirm = useConfirm();
  const dirty = JSON.stringify(draft(initial)) !== JSON.stringify(form);
  const set = (patch: Partial<typeof form>) => setForm(old => ({ ...old, ...patch }));
  const selected = accounts.find(a => a.id === form.account_id);
  // The draft is a snapshot. Only show live clock data for this same saved
  // version, while the user hasn't changed any timing fields.
  const nextFireAt = current?.enabled && form.enabled && current.id === initial.id && current.version === initial.version
    && current.schedule === form.schedule && localTime(current.deadline) === form.deadline ? current.next_fire_at : undefined;
  const save = async () => {
    if (initial.enabled && !form.enabled && !await confirm({
      title: 'Disable this schedule?', content: 'Queued runs will be cancelled. Runs already in progress may still post to Slack.',
      confirmButtonContent: 'Disable', confirmButtonType: 'danger',
    })) return;
    setSaving(true);
    setError('');
    try {
      const { target, deadline, ...fields } = form;
      const data: Schedule = {
        ...fields, name: form.name.trim(), schedule: form.schedule.trim(), version: initial.version,
        ...(form.dm ? { user_id: target.trim() } : { channel_id: target.trim() }),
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
    <UnsavedForm dirty={dirty} className="im-form">
      <Stack gap="normal">
        <PageHeader className="im-page-header">
          <PageHeader.TitleArea variant="medium">
            <PageHeader.Title as="h2">{initial.id
              ? <><span className="im-parent">Scheduled / </span><bdi>{initial.name}</bdi></>
              : 'New schedule'}</PageHeader.Title>
          </PageHeader.TitleArea>
          {initial.id && current && <PageHeader.Actions><IMStatusLabel status={current.enabled ? 'enabled' : 'disabled'} /></PageHeader.Actions>}
        </PageHeader>
        <Stack as="section" className="im-form-section" gap="normal">
          <Heading as="h3" variant="small">General</Heading>
          <div className="im-field-name">
            {fc('Name', <TextInput block maxLength={256} value={form.name} placeholder="Morning update" onChange={e => set({ name: e.target.value })} />)}
          </div>
          <div className="im-field-agent">
            {fc('IM agent', <Select block value={form.account_id} disabled={!!initial.id}
              onChange={e => set({ account_id: e.target.value, target: '', allow_relay: false })}>
              <Select.Option value="">Choose an IM agent…</Select.Option>
              {accounts.map(a => <Select.Option key={a.id} value={a.id!} disabled={!a.verified}>{a.name} · {a.status}</Select.Option>)}
            </Select>, 'Each run starts a new conversation.')}
          </div>
          {selected && !selected.enabled && <Flash variant="warning">This connection is disabled. Scheduled runs will be skipped.</Flash>}
          {seg('Destination', form.dm ? 'dm' : 'channel', [['channel', 'Channel'], ['dm', 'Direct message']], v => {
            if (form.dm !== (v === 'dm')) set({ dm: v === 'dm', target: '', allow_relay: false });
          })}
          <div className="im-field-id">
            {fc(form.dm ? 'Slack member ID' : 'Slack channel ID',
              <TextInput block value={form.target} placeholder={form.dm ? 'U123' : 'C123'} onChange={e => set({ target: e.target.value })} />,
              form.dm ? 'The member needs agent access. Saving opens the DM in Slack.' : 'Use an allowed internal channel the bot has joined. Everyone in it can see the post.')}
          </div>
        </Stack>
        <Stack as="section" className="im-form-section" gap="normal">
          <Heading as="h3" variant="small">Timing</Heading>
          <IMFrequency timezone={timezone} value={form.schedule} nextFireAt={nextFireAt} deadline={current?.deadline} onChange={schedule => set({ schedule })} />
          <div className="im-field-date">
            {fc('Deadline (optional)', <TextInput block type="datetime-local" value={form.deadline} onChange={e => set({ deadline: e.target.value })} />,
              'Your local time (' + Intl.DateTimeFormat().resolvedOptions().timeZone + '). Runs at or after this time are skipped.')}
          </div>
        </Stack>
        <Stack as="section" className="im-form-section" gap="normal">
          <Heading as="h3" variant="small">Instructions</Heading>
          {fc('Brief', <Textarea block rows={6} value={form.brief} placeholder="What should the agent check and report?" onChange={e => set({ brief: e.target.value })} />,
            'The reply starts a Slack thread. Review approval requests in the workbench.')}
          <div className="im-toggle-group">
            <ToggleRow label="Skip empty reports" description={<>Only an exact <code>NOTHING_TO_REPORT</code> reply skips posting.</>}
              checked={form.silent} onChange={silent => set({ silent })} />
            {!form.dm && <ToggleRow label="Allow scheduled relays" description="Runs can ask other apps for help without a member present. Each recipient must allow this."
              checked={form.allow_relay} onChange={allow_relay => set({ allow_relay })} />}
            <ToggleRow label="Enable schedule" description="Manual and scheduled runs can post to Slack. Existing runs keep their original destination."
              checked={form.enabled} onChange={enabled => set({ enabled })} />
          </div>
        </Stack>
        <IMSaveBar error={error} saving={saving} onCancel={saving ? null : onClose} onSave={() => void save()}
          saveDisabled={!dirty || !selected || !form.name.trim() || !form.target.trim() || !form.schedule.trim() || !form.brief.trim()} />
      </Stack>
    </UnsavedForm>
  );
}

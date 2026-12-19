import { useState } from 'react';
import { Flash, Heading, PageHeader, Select, Stack, Textarea, TextInput, useConfirm } from '@primer/react';
import { FormActions } from '@/components/FormActions';
import { ToggleRow } from '@/components/ToggleRow';
import { UnsavedForm } from '@/components/UnsavedForm';
import { api, type ApiSchemas } from '@/lib/api';
import { fc, seg } from '@/lib/form';
import { invalidate } from '@/lib/hooks';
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

export function IMScheduleForm({ accounts, initial, timezone, onClose }: {
  accounts: ApiSchemas['handler.IMAccount'][]; initial: Schedule; timezone?: string; onClose: () => void;
}) {
  const [form, setForm] = useState(() => draft(initial));
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const confirm = useConfirm();
  const dirty = JSON.stringify(draft(initial)) !== JSON.stringify(form);
  const set = (patch: Partial<typeof form>) => setForm(old => ({ ...old, ...patch }));
  const selected = accounts.find(a => a.id === form.account_id);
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
        <PageHeader>
          <PageHeader.TitleArea variant="medium">
            <PageHeader.Title as="h2">{initial.id ? 'Edit schedule' : 'New schedule'}</PageHeader.Title>
          </PageHeader.TitleArea>
        </PageHeader>
        <Stack as="section" className="im-form-section" gap="normal">
          <Heading as="h3" variant="small">General</Heading>
          {fc('Name', <TextInput block maxLength={256} value={form.name} placeholder="Morning update" onChange={e => set({ name: e.target.value })} />)}
          {fc('IM agent', <Select block value={form.account_id} disabled={!!initial.id}
            onChange={e => set({ account_id: e.target.value, target: '', allow_relay: false })}>
            <Select.Option value="">Choose an IM agent…</Select.Option>
            {accounts.map(a => <Select.Option key={a.id} value={a.id!} disabled={!a.verified}>{a.name} · {a.status}</Select.Option>)}
          </Select>, 'Each run starts a new conversation with the agent bound to this connection.')}
          {selected && !selected.enabled && <Flash variant="warning">This connection is disabled. Scheduled runs will be skipped.</Flash>}
          {seg('Destination', form.dm ? 'dm' : 'channel', [['channel', 'Channel'], ['dm', 'Direct message']], v => {
            if (form.dm !== (v === 'dm')) set({ dm: v === 'dm', target: '', allow_relay: false });
          })}
          {fc(form.dm ? 'Slack member ID' : 'Slack channel ID',
            <TextInput block value={form.target} placeholder={form.dm ? 'U123' : 'C123'} onChange={e => set({ target: e.target.value })} />,
            form.dm ? 'The member must have access to this agent. Saving opens the DM in Slack.' : 'Choose an allowed internal channel the bot has joined. Anyone in that channel can see the message.')}
        </Stack>
        <Stack as="section" className="im-form-section" gap="normal">
          <Heading as="h3" variant="small">Timing</Heading>
          <IMFrequency timezone={timezone} value={form.schedule} onChange={schedule => set({ schedule })} />
          {fc('Deadline (optional)', <TextInput block type="datetime-local" value={form.deadline} onChange={e => set({ deadline: e.target.value })} />,
            'In your local time (' + Intl.DateTimeFormat().resolvedOptions().timeZone + '). Runs after the deadline are skipped.')}
        </Stack>
        <Stack as="section" className="im-form-section" gap="normal">
          <Heading as="h3" variant="small">Instructions</Heading>
          {fc('Brief', <Textarea block rows={6} value={form.brief} placeholder="What should the agent check and report?" onChange={e => set({ brief: e.target.value })} />,
            'The final reply starts a new Slack thread. Review any approval requests here in the workbench.')}
          <ToggleRow label="Skip empty reports" description="The agent can return exactly NOTHING_TO_REPORT to skip posting. Any other final reply goes to Slack."
            checked={form.silent} onChange={silent => set({ silent })} />
          {!form.dm && <ToggleRow label="Allow scheduled relays" description="This run may ask other apps for help without a member starting the conversation. Each receiving app must allow this."
            checked={form.allow_relay} onChange={allow_relay => set({ allow_relay })} />}
          <ToggleRow label="Enable schedule" description="Scheduled and manual runs can post to Slack. Existing runs keep their original destination."
            checked={form.enabled} onChange={enabled => set({ enabled })} />
        </Stack>
        {error && <Flash variant="danger">{error}</Flash>}
        <FormActions saving={saving} onCancel={saving ? null : onClose} onSave={() => void save()}
          saveDisabled={!dirty || !selected || !form.name.trim() || !form.target.trim() || !form.schedule.trim() || !form.brief.trim()} />
      </Stack>
    </UnsavedForm>
  );
}

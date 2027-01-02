import type { StoreAgentConfig } from '@/lib/api/types';
import { useState } from 'react';
import { Flash, Heading, Link, Stack, Textarea, TextInput } from '@primer/react';
import { AgentPicker } from '@/components/AgentPicker';
import { HubEditor } from '@/components/HubEditor';
import { api, type IMDefinition, type IMDefinitionFields } from '@/lib/api';
import { fc, seg, useFormDraft } from '@/lib/form';
import { useMe } from '@/lib/me';
import { settingsHash, viewHash } from '@/lib/route';
import { toast } from '@/lib/toast';
import { eligibleAgent, responseModeHint } from './imAgent';

type Agent = StoreAgentConfig;

export function AgentSetup({ global = false, installed = false }: { global?: boolean; installed?: boolean }) {
  return (
    <Flash variant="warning">
      {installed ? 'This connection needs its original agent. '
        : global ? 'A global agent is required. ' : 'No eligible agent. '}
      <Link href={settingsHash(viewHash(null, null, 'im'), 'agents')}>Open Settings → Agents</Link>
      {' '}and enable Memory tools under Tools &amp; access → Memory &amp; sessions.
    </Flash>
  );
}

function draft(initial?: IMDefinition, duplicate?: boolean): IMDefinitionFields {
  const name = initial?.name || '';
  return {
    name: duplicate ? [...name].slice(0, 28).join('') + ' (copy)' : name,
    description: initial?.description || '',
    agent_config_id: initial?.agent_config_id || '',
    response_mode: initial?.response_mode || 'passive',
  };
}

export function useBehavior(agents: Agent[], initial?: IMDefinition, duplicate = false) {
  const { me } = useMe();
  const { form, set } = useFormDraft(() => draft(initial, duplicate));
  const editing = duplicate ? undefined : initial;
  const global = editing?.scope === 'global';
  const holder = editing || { scope: 'private', owner_id: me?.id };
  const choices = agents.filter(a => eligibleAgent(holder, a));
  const agent = choices.find(a => a.id === form.agent_config_id);
  const values = { ...form, name: form.name.trim(), description: form.description.trim() };
  const dirty = JSON.stringify(values) !== JSON.stringify(draft(initial, duplicate));
  const nameTooLong = [...values.name].length > 35;
  const descriptionTooLong = [...values.description].length > 300;
  const active = form.response_mode === 'active';
  const saveIssue = !values.name ? 'Enter a name' : nameTooLong ? 'Shorten the name'
    : !agent ? 'Choose a workbench agent' : descriptionTooLong ? 'Shorten the description'
    : active && !values.description ? 'Enter a description' : undefined;
  return { form, set, editing, global, choices, agent, values, dirty, nameTooLong, descriptionTooLong, active, saveIssue };
}

export function BehaviorFields({ behavior, nameTaken = false }: { behavior: ReturnType<typeof useBehavior>; nameTaken?: boolean }) {
  const { form, set, editing, global, choices, agent, nameTooLong, descriptionTooLong, active } = behavior;
  return (
    <>
      <div className="hub-field-pair">
        {fc('Name', <TextInput block aria-label="Name" value={form.name} aria-invalid={nameTooLong || nameTaken}
          onChange={e => set('name', e.target.value)} />,
          'Up to 35 characters.', { missing: !behavior.values.name, error: nameTaken ? 'You already have a connection with this name.'
            : nameTooLong ? 'Shorten the name to 35 characters.' : undefined })}
        {!!choices.length && fc('Workbench agent', <AgentPicker block ariaLabel="Workbench agent" className="im-agent-picker" agents={choices} value={form.agent_config_id}
          onChange={id => set('agent_config_id', id)} />,
          global ? 'Requires a global agent with memory tools.' : 'Supplies the model and tools. Memory tools required.', { missing: !agent })}
      </div>
      {!choices.length ? <AgentSetup global={global} />
        : !agent && (editing || form.agent_config_id) && <Flash variant="warning">Agent unavailable. Select a new agent.</Flash>}
      {seg('Response mode', form.response_mode, [['passive', 'Mentions and follow-ups'], ['active', 'Also relevant posts']],
        value => set('response_mode', value === 'active' ? 'active' : 'passive'), responseModeHint(form.response_mode), { narrow: 'dropdown' })}
      {fc('Description', <Textarea block rows={2} aria-label="Description" placeholder="When should this agent reply?"
        aria-invalid={descriptionTooLong} value={form.description} onChange={e => set('description', e.target.value)} />,
        'Public · 300 characters max', { required: active, missing: active && !behavior.values.description,
          error: descriptionTooLong ? 'Shorten the description to 300 characters.' : undefined })}
    </>
  );
}

export function IMDefinitionForm({ initial, duplicate, stale, agents, onSaved, onChanged, onCancel }: {
  initial?: IMDefinition; duplicate: boolean; stale: boolean; agents: Agent[];
  onSaved: () => void; onChanged: () => void; onCancel: () => void;
}) {
  const behavior = useBehavior(agents, initial, duplicate);
  const { editing, dirty, global, saveIssue, values } = behavior;
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const save = async () => {
    if (saveIssue || stale || saving) return;
    setSaving(true);
    setError('');
    try {
      if (editing) await api.im.updateDefinition(editing.id, { ...values, version: editing.version });
      else await api.im.createDefinition(values);
      toast.success(editing ? 'Saved. Review changes before applying them to Slack.' : duplicate ? 'Private copy created.' : 'Agent created.');
      onSaved();
    } catch (e) {
      setError((e as Error).message);
      if ([403, 404, 409].includes((e as { status?: number }).status ?? 0)) onChanged();
    } finally {
      setSaving(false);
    }
  };

  return (
    <HubEditor parent="Agents" className="im-form" title={editing ? 'Edit behavior' : duplicate ? 'Duplicate agent' : 'New agent'}
      dirty={dirty} saving={saving} saveIssue={saveIssue} saveDisabled={stale || (!!editing && !dirty)}
      saveLabel={editing ? 'Save changes' : 'Create agent'} onSave={() => void save()} onCancel={onCancel}
      error={stale ? 'This agent changed. Copy your edits and reopen it.' : error}>
      <Stack as="section" className="hub-editor-section" gap="normal">
        <Heading as="h3" variant="small">Slack behavior</Heading>
        <BehaviorFields behavior={behavior} />
      </Stack>
      <Stack as="section" className="hub-editor-section" gap="condensed">
        <Heading as="h3" variant="small">Visibility</Heading>
        <p className="im-caption">{global
          ? 'Global · Members see edits immediately. Owners update their connections separately.'
          : duplicate ? 'Private · This independent copy has no connections or permissions.'
          : 'Private · Admins can review and publish this agent.'}</p>
      </Stack>
    </HubEditor>
  );
}

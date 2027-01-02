import { useState, type ChangeEvent } from 'react';
import { Textarea, Select, TextInput, Label, SegmentedControl, Stack, Checkbox, FormControl } from '@primer/react';
import { listEmpty } from '@/features/settings/listEmpty';
import { useReadOnly } from '@/lib/access';
import { searchRows } from '@/lib/listFilter';
import { FormActions } from '@/components/FormActions';
import { SettingsForm } from '@/components/SettingsForm';
import { DetailList } from '@/components/DetailList';
import { CrudPanel, RowActionsMenu } from '@/components/CrudPanel';
import { ResourceName } from '@/components/ResourceRow';
import { api } from '@/lib/api';
import { useApi, useCrud } from '@/lib/hooks';
import { SystemAgentsLink } from '@/features/settings/AgentSetup';
import { LoadError } from '@/components/LoadError';
import { fc } from '@/lib/form';
import { BADGE } from '@/lib/badges';
import { toast } from '@/lib/toast';
import { numberDraft, parseOptionalPositive } from '@/lib/numericField';

// config travels as a JSON object in both directions (the API-wide contract
// for config blobs) — never as a stringified JSON payload.
type GuardrailConfig = {
  policy?: string;
  input_scope?: string;
  pattern?: string;
  max_length?: number;
}

interface Guardrail {
  revision?: string;
  id: string;
  name: string;
  description: string;
  // stages are the run stages this guardrail inspects. One definition covering
  // several is the SDK's model — a content scanner that should see the input,
  // the tool arguments and the final output is one guardrail, not three.
  stages: string[];
  mode: string;
  config?: GuardrailConfig;
}

interface GuardrailFormData {
  name: string;
  description: string;
  stages: string[];
  mode: string;
  config?: GuardrailConfig;
}

interface GuardrailFormProps {
  initial?: Guardrail | null;
  onSave: (form: GuardrailFormData) => void;
  onCancel?: (() => void) | null;
  onDelete?: (() => void) | null;
  saving?: boolean;
}

// Mirrors agents/guardrail.go — keep in sync.
const STAGES = ['input', 'output', 'tool_input', 'tool_output'] as const;
const STAGE_LABELS: Record<string, string> = {
  input: 'Run input',
  output: 'Final output',
  tool_input: 'Tool arguments',
  tool_output: 'Tool result',
};
const MODES = ['regex', 'max_length', 'model'] as const;
const MODE_LABELS: Record<string, string> = { regex: 'Regex pattern', max_length: 'Max length', model: 'Model' };

function ReviewerStatus() {
  const { data, error, reload } = useApi(api.settings.list, [], 'settings');
  const id = data?.find(row => row.key === 'system_guardrail_agent')?.value;
  if (error) return <LoadError what="reviewer settings" error={error} onRetry={reload} />;
  if (!data || (id && id !== 'off')) return null;
  return <div role="status" className="settings-field-warning">
    Guarded runs will stop until you choose a guardrail reviewer in <SystemAgentsLink setting="system_guardrail_agent" />.
  </div>;
}

function GuardrailForm({ initial, onSave, onCancel, onDelete, saving }: GuardrailFormProps) {
  const [form, setForm] = useState<GuardrailFormData>(initial || {
    name: '', description: '', stages: ['input'], mode: 'regex',
  });
  const [policy, setPolicy] = useState(initial?.config?.policy ?? '');
  const [inputScope, setInputScope] = useState(initial?.config?.input_scope ?? 'new');
  const [pattern, setPattern] = useState<string>(initial?.config?.pattern || '');
  const [maxLength, setMaxLength] = useState(numberDraft(initial?.config?.max_length));
  const set = (k: keyof GuardrailFormData, v: string | boolean | string[]) => setForm(prev => ({ ...prev, [k]: v }));
  const stages = form.stages || [];
  const policyTooLong = form.mode === 'model' && new TextEncoder().encode(policy).length > 4096;
  const saveIssue = !form.name.trim() ? 'Enter a name'
    : !stages.length ? 'Select a stage'
    : form.mode === 'regex' && !pattern ? 'Enter a pattern'
    : form.mode === 'model' && !policy.trim() ? 'Enter a policy'
    : policyTooLong ? 'Shorten the policy' : undefined;
  const toggleStage = (st: string) => set('stages', stages.includes(st) ? stages.filter(s => s !== st) : [...stages, st]);

  const handleSave = () => {
    let config: GuardrailConfig;
    if (form.mode === 'regex') config = { pattern };
    else if (form.mode === 'model') config = { policy, input_scope: inputScope };
    else {
      try { config = { max_length: parseOptionalPositive(maxLength, 'Max length') }; }
      catch (e) { toast.error((e as Error).message); return; }
    }
    onSave({ ...form, config });
  };

  const fields = (
    <Stack gap="normal" className="settings-editor-fields">
      {fc('Name',
        <TextInput
          value={form.name}
          onChange={(e: ChangeEvent<HTMLInputElement>) => set('name', e.target.value)}
          placeholder="e.g. block_profanity"
        />, null, { missing: !form.name.trim() },
      )}
      {fc('Description',
        <TextInput block
          value={form.description || ''}
          onChange={(e: ChangeEvent<HTMLInputElement>) => set('description', e.target.value)}
          placeholder="What this guardrail does"
        />,
      )}
      {fc('Stages',
        <Stack gap="condensed">
          {STAGES.map(v => (
            <FormControl key={v}>
              <Checkbox checked={stages.includes(v)} onChange={() => toggleStage(v)} />
              <FormControl.Label>{STAGE_LABELS[v]}</FormControl.Label>
            </FormControl>
          ))}
        </Stack>,
        'Choose one or more stages to check.', { missing: !stages.length },
      )}
      {fc('Mode',
        <SegmentedControl aria-label="Guardrail mode">
          {MODES.map(v => (
            <SegmentedControl.Button
              key={v}
              selected={form.mode === v}
              onClick={() => set('mode', v)}
            >
              {MODE_LABELS[v]}
            </SegmentedControl.Button>
          ))}
        </SegmentedControl>,
      )}
      {form.mode === 'model' && <ReviewerStatus />}
      {form.mode === 'model' && fc('Policy',
        <Textarea block rows={4} value={policy} onChange={e => setPolicy(e.target.value)} />,
        'Only an explicit allow decision passes this check.',
        { missing: !policy.trim(), error: policyTooLong ? 'Use at most 4,096 UTF-8 bytes.' : undefined },
      )}
      {form.mode === 'model' && stages.includes('input') && fc('Review input',
        <Select value={inputScope} onChange={e => setInputScope(e.target.value)}>
          <Select.Option value="new">New input only</Select.Option>
          <Select.Option value="context">Include conversation history</Select.Option>
        </Select>,
        inputScope === 'context' ? 'Also sends conversation history to the reviewer.' : 'Reviews new input. Handoffs use the filtered request sent to the next agent.',
      )}
      {form.mode === 'regex' && fc('Pattern',
        <TextInput block
          value={pattern}
          onChange={(e: ChangeEvent<HTMLInputElement>) => setPattern(e.target.value)}
          placeholder="(?i)\bbadword\b"
          style={{ fontFamily: 'var(--fontStack-monospace)' }}
        />,
        'Go regexp syntax. Triggers when matched.', { missing: !pattern },
      )}
      {form.mode === 'max_length' && fc('Max length',
        <TextInput
          block
          type="text"
          inputMode="numeric"
          value={maxLength}
          onChange={(e: ChangeEvent<HTMLInputElement>) => setMaxLength(e.target.value)}
          placeholder="4096"
        />,
        'Maximum size in UTF-8 bytes',
      )}
    </Stack>
  );
  return (
    <SettingsForm draft={{ ...form, stages: [...stages].sort(), pattern, maxLength, policy, inputScope }}>
      {fields}
      <FormActions saveLabel={initial ? 'Save changes' : 'Create guardrail'} saving={saving}
        saveIssue={saveIssue} onSave={handleSave} onCancel={onCancel} onDelete={onDelete} />
    </SettingsForm>
  );
}

function stageNames(g: Guardrail) {
  return (g.stages || []).map(stage => STAGE_LABELS[stage] || stage).join(', ');
}

export function GuardrailPanel() {
  const readOnly = useReadOnly();
  const { items: guardrails, loading, error, reload, adding, editing, startAdd, startEdit, cancel, save, saving, remove } =
    useCrud<Guardrail, GuardrailFormData>({
      ...api.guardrails,
      // Built-ins have no server ID. The table uses their names for row keys.
      list: async () => (await api.guardrails.list()).map(row => ({ ...row, id: row.id ?? '' })),
    }, 'guardrails');

  const [query, setQuery] = useState('');
  const rows = searchRows(guardrails, query, g =>
    [g.name, g.description, stageNames(g), MODE_LABELS[g.mode] || g.mode, !g.id ? 'built-in' : ''].join(' '));

  const form = readOnly && editing ? (
    <DetailList values={{
      Name: editing.name,
      Description: editing.description,
      Stages: stageNames(editing),
      Mode: MODE_LABELS[editing.mode] || editing.mode,
      Policy: editing.mode === 'model' ? editing.config?.policy : null,
      'Review input': editing.mode === 'model' && editing.stages.includes('input')
        ? (editing.config?.input_scope === 'context' ? 'Include conversation history' : 'New input only') : null,
      Pattern: editing.mode === 'regex' ? editing.config?.pattern : null,
      'Max length': editing.mode === 'max_length' ? editing.config?.max_length : null,
    }} />
  ) : adding ? <GuardrailForm saving={saving} onSave={save} onCancel={cancel} />
    : editing ? <GuardrailForm saving={saving} initial={editing} onSave={save} onCancel={cancel} onDelete={async () => { if (await remove(editing.id, editing.name)) cancel(); }} />
    : null;

  const title = adding ? 'New guardrail' : !editing ? 'Guardrails' : readOnly ? 'Guardrail details' : 'Edit guardrail';
  return (
    <CrudPanel title={title} onAdd={startAdd} onCancel={cancel} form={form} loading={loading} error={error} onRetry={reload} isEmpty={rows.length === 0}
      search={{ value: query, onChange: setQuery, placeholder: 'Search guardrails' }}
      {...listEmpty({ noun: 'guardrails', addLabel: 'New guardrail', total: guardrails.length, query, mine: false, addHint: readOnly ? '' : undefined,
        hint: 'content_filter, max_input_length and max_output_length are always available.' })}
      table={{
        rows,
        getRowId: g => g.id || `builtin-${g.name}`,
        nameHeader: 'Guardrail',
        name: g => <ResourceName title={g.name} onOpen={g.id ? () => startEdit(g) : undefined}
          badges={!g.id && <Label variant={BADGE.builtin}>built-in</Label>} />,
        details: [
          { header: 'Stages', width: '28%', renderCell: stageNames },
          { header: 'Mode', width: '140px', renderCell: g => MODE_LABELS[g.mode] || g.mode },
        ],
        actions: g => g.id && <RowActionsMenu name={g.name} onEdit={() => startEdit(g)} />,
      }} />
  );
}

export default GuardrailPanel;

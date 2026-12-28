import { useEffect, useRef, useState } from 'react';
import { Button, Checkbox, CounterLabel, FormControl, Heading, IconButton, Select, Stack, Textarea, TextInput } from '@primer/react';
import { ChevronDownIcon, ChevronUpIcon, PlusIcon, TrashIcon } from '@primer/octicons-react';
import { AgentPicker } from '@/components/AgentPicker';
import { DetailList } from '@/components/DetailList';
import { Disclosure } from '@/components/Disclosure';
import { HubEditor } from '@/components/HubEditor';
import { InlineMeta } from '@/components/InlineMeta';
import { SettingsGroup } from '@/features/settings/SettingsGroup';
import { useReadOnly } from '@/lib/access';
import { fc, focusField } from '@/lib/form';
import { nameOf } from '@/lib/named';
import { numberDraft, parseOptionalPositive } from '@/lib/numericField';
import { branches, EdgeGraph, END, stepLabel, type WorkflowBudget, type WorkflowStep } from './graph';

export interface AgentRef {
  id: string;
  name: string;
  avatar?: string;
}

export interface WorkflowFormData {
  name: string;
  description: string;
  steps: WorkflowStep[];
  budget: WorkflowBudget;
}

// The budget fields: key, unit, hint, and what the blank box means.
const BUDGET_FIELDS = [
  ['max_steps', 'steps', 'Step launches, retries included (at most 50)', '50'],
  ['max_tokens', 'tokens', 'Total input and output across model calls', '∞'],
  ['max_minutes', 'minutes', 'Running time, excluding waits for approval', '∞'],
  ['max_laps', 'laps', 'Times a run can return along the same loop (at most 50)', '3'],
] as const;
type BudgetKey = typeof BUDGET_FIELDS[number][0];

// Compare what the fields show. The server omits false, empty and null values,
// but clearing a field writes them back into the draft.
function workflowDraft(form: WorkflowFormData, budget: Record<BudgetKey, string>) {
  const steps = form.steps.map(s => [
    s.id, s.name || '', s.agent_config_id, s.prompt, !!s.compact_before, !!s.pause_before,
    s.gate ? [s.gate.pass || '', s.gate.fail || ''] : null, s.on_success || '', s.on_failure || '',
  ]);
  return JSON.stringify([form.name, form.description, steps, budget]);
}

// A step carries an id from the moment it is added: the edge pickers name steps
// by id, and a step with none cannot be pointed at until after a save.
const newStepId = () =>
  (globalThis.crypto?.randomUUID?.() ?? Math.random().toString(36).slice(2) + Date.now().toString(36));

const emptyStep = (over: Partial<WorkflowStep> = {}): WorkflowStep => ({ id: newStepId(), name: '', agent_config_id: '', prompt: '', ...over });

// Starting points for the two shapes a sequence usually takes. Agents are left
// for the author to pick — a template cannot know which exist.
export const TEMPLATES: { key: string; label: string; form: () => WorkflowFormData }[] = [
  {
    key: 'plan-exec-verify', label: 'plan → exec → verify',
    form: () => {
      const plan = emptyStep({ name: 'plan', prompt: 'Read the brief and the codebase. Write a short plan: the files to change and how, the tests to add. Do not change anything yet.' });
      const exec = emptyStep({ name: 'exec', prompt: 'Carry out the plan above. Make the changes and add the tests.' });
      const verify = emptyStep({ name: 'verify', prompt: 'Run the tests and review the diff against the plan. Report what passes and what does not.', gate: {}, on_success: END, on_failure: exec.id });
      return { name: 'build', description: 'Implement a feature end to end, with tests', steps: [plan, exec, verify], budget: {} };
    },
  },
  {
    key: 'review-fix', label: 'review → fix loop',
    form: () => {
      const review = emptyStep({ name: 'review', prompt: 'Review the changes in the working directory for correctness and style. List concrete problems, or say there are none.', gate: {} });
      const fix = emptyStep({ name: 'fix', prompt: 'Fix every problem the review listed.', on_success: review.id });
      review.on_success = END;
      review.on_failure = fix.id;
      return { name: 'review', description: 'Review the current changes and fix what the review finds', steps: [review, fix], budget: {} };
    },
  },
];

// The step ID is also the React key. Reordering carries an open disclosure
// and its fields along with the step whose outgoing edges they describe.
function StepEditor({ steps, index, agents, update, move, remove }: {
  steps: WorkflowStep[];
  index: number;
  agents: AgentRef[];
  update: (patch: Partial<WorkflowStep>) => void;
  move: (delta: number) => void;
  remove: () => void;
}) {
  const step = steps[index];
  const gateDraft = useRef(step.gate);
  const advanced = !!(step.gate || step.on_success || step.on_failure || step.pause_before || step.compact_before);
  const destinations = steps.map((other, j) => j !== index && other.id && (
    <Select.Option key={other.id} value={other.id}>{stepLabel(other, j)}</Select.Option>
  ));
  return (
    <section className="wf-step" aria-label={`Step ${index + 1}`}>
      <div className="wf-step-head">
        <Heading as="h4" variant="small">Step {index + 1}</Heading>
        <div className="wf-step-actions">
          <IconButton icon={ChevronUpIcon} aria-label="Move up" size="small" variant="invisible"
            disabled={index === 0} onClick={() => move(-1)} />
          <IconButton icon={ChevronDownIcon} aria-label="Move down" size="small" variant="invisible"
            disabled={index === steps.length - 1} onClick={() => move(1)} />
          <IconButton icon={TrashIcon} aria-label="Remove step" size="small" variant="invisible"
            disabled={steps.length === 1} onClick={remove} />
        </div>
      </div>
      <div className="hub-field-pair">
        {fc('Step name', <TextInput block aria-label={`Step ${index + 1} name`} value={step.name || ''}
          placeholder="Optional" onChange={e => update({ name: e.target.value })} />)}
        {fc('Agent', <AgentPicker block className="wf-step-agent" ariaLabel={`Step ${index + 1} agent`} agents={agents}
          value={step.agent_config_id} onChange={agent_config_id => update({ agent_config_id })} />, null, { missing: !step.agent_config_id })}
      </div>
      {fc('Instructions', <Textarea block rows={4} value={step.prompt} onChange={e => update({ prompt: e.target.value })}
        placeholder="What should this agent do?" />, null, { missing: !step.prompt.trim() })}
      <Disclosure variant="plain" label="Advanced options" defaultOpen={advanced}>
        <Stack gap="condensed">
          <FormControl>
            <Checkbox checked={!!step.compact_before} onChange={e => update({ compact_before: e.target.checked })} />
            <FormControl.Label>Compact the session before this step</FormControl.Label>
          </FormControl>
          <FormControl>
            <Checkbox checked={!!step.pause_before} onChange={e => update({ pause_before: e.target.checked })} />
            <FormControl.Label>Ask for approval before running this step</FormControl.Label>
          </FormControl>
          <FormControl>
            <Checkbox checked={!!step.gate} onChange={e => {
              if (!e.target.checked) gateDraft.current = step.gate;
              update({ gate: e.target.checked ? gateDraft.current || {} : null });
            }} />
            <FormControl.Label>Use the last line of the response to choose the next step</FormControl.Label>
          </FormControl>
          {step.gate && <div className="hub-field-pair">
            {fc('Pass word', <TextInput block value={step.gate.pass || ''} placeholder="PASS"
              onChange={e => update({ gate: { ...step.gate, pass: e.target.value } })} />)}
            {fc('Fail word', <TextInput block value={step.gate.fail || ''} placeholder="FAIL"
              onChange={e => update({ gate: { ...step.gate, fail: e.target.value } })} />)}
          </div>}
          <div className="hub-field-pair">
            {fc(step.gate ? 'On pass' : 'On success', <Select block value={step.on_success || ''}
              onChange={e => update({ on_success: e.target.value })}>
              <Select.Option value="">{index === steps.length - 1 ? 'Finish' : 'Next step'}</Select.Option>
              <Select.Option value={END}>Finish here</Select.Option>
              {destinations}
            </Select>)}
            {fc(step.gate ? 'On fail' : 'On failure', <Select block value={step.on_failure || ''}
              onChange={e => update({ on_failure: e.target.value })}>
              <Select.Option value="">Fail the workflow</Select.Option>
              {destinations}
            </Select>)}
          </div>
        </Stack>
      </Disclosure>
    </section>
  );
}

function WorkflowDetails({ form, agents }: { form: WorkflowFormData; agents: AgentRef[] | null }) {
  const { steps, budget } = form;
  const target = (id: string | undefined, fallback: string) => {
    if (!id) return fallback;
    if (id === END) return 'Finish';
    const index = steps.findIndex(s => s.id === id);
    return index < 0 ? id : stepLabel(steps[index], index);
  };
  const limits = BUDGET_FIELDS.filter(([key]) => budget[key]).map(([key, unit]) => `${budget[key]} ${unit}`);
  return (
    <div className="settings-details wf-details">
      <DetailList values={{ Description: form.description, Steps: steps.length }} />
      <div className="settings-groups">
        {steps.map((step, i) => {
          const title = `Step ${i + 1}` + (step.name ? ` — ${step.name}` : '');
          const agent = nameOf(agents, step.agent_config_id);
          const before = [step.compact_before && 'Compact the session', step.pause_before && 'Ask for approval'].filter(Boolean);
          return (
            <SettingsGroup key={step.id} title={title} summary={agent}>
              <DetailList values={{
                Agent: agent,
                Instructions: step.prompt,
                'Before running': before.length ? <InlineMeta mode="stack">{before}</InlineMeta> : null,
                'Pass word': step.gate ? step.gate.pass || 'PASS' : null,
                'Fail word': step.gate ? step.gate.fail || 'FAIL' : null,
                [step.gate ? 'On pass' : 'On success']: target(step.on_success, i + 1 < steps.length ? 'Next step' : 'Finish'),
                [step.gate ? 'On fail' : 'On failure']: target(step.on_failure, 'Fail the workflow'),
              }} />
            </SettingsGroup>
          );
        })}
        <SettingsGroup title="Budget per run" summary={limits.length ? limits : 'Default limits'}>
          <DetailList values={Object.fromEntries(BUDGET_FIELDS.map(([key, unit, , blank]) =>
            [`Max ${unit}`, budget[key] || (blank === '∞' ? 'Unlimited' : blank)]))} />
        </SettingsGroup>
      </div>
    </div>
  );
}

interface WorkflowFormProps {
  compact: boolean;
  editing?: boolean;
  initial?: WorkflowFormData | null;
  onSave: (form: WorkflowFormData) => void;
  onCancel: () => void;
  onDelete?: (() => void) | null;
  saving?: boolean;
  agents: AgentRef[] | null;
}

export function WorkflowForm({ editing = false, initial, onSave, onCancel, onDelete, saving, agents, compact }: WorkflowFormProps) {
  const readOnly = useReadOnly();
  const [form, setForm] = useState<WorkflowFormData>(() => initial
    ? { ...initial, steps: initial.steps.map(step => step.id ? step : { ...step, id: newStepId() }) }
    : { name: '', description: '', steps: [emptyStep()], budget: {} });
  // The budget boxes hold strings while editing (invariant 80).
  const [budgetDraft, setBudgetDraft] = useState<Record<BudgetKey, string>>(() =>
    Object.fromEntries(BUDGET_FIELDS.map(([key]) => [key, numberDraft(initial?.budget?.[key])])) as Record<BudgetKey, string>);
  const [budgetOpen, setBudgetOpen] = useState(() => Object.values(budgetDraft).some(Boolean));
  const [budgetError, setBudgetError] = useState<{ key: BudgetKey; message: string } | null>(null);
  const invalidField = useRef<HTMLInputElement>(null);
  useEffect(() => { if (budgetError) focusField(invalidField.current); }, [budgetError]);

  // Button picks, reordering and removing a step may produce no DOM input event.
  const [baseline] = useState(() => workflowDraft(form, budgetDraft));
  const save = () => {
    const budget: WorkflowBudget = {};
    for (const [key, unit] of BUDGET_FIELDS) {
      try { budget[key] = parseOptionalPositive(budgetDraft[key], 'Max ' + unit); }
      catch (e) {
        setBudgetOpen(true);
        setBudgetError({ key, message: (e as Error).message });
        return;
      }
    }
    onSave({ ...form, budget });
  };

  const setStep = (i: number, patch: Partial<WorkflowStep>) =>
    setForm(prev => ({ ...prev, steps: prev.steps.map((s, j) => (j === i ? { ...s, ...patch } : s)) }));

  // Reordering is up/down, not drag: exact, keyboard-reachable, no dependency.
  // A step keeps its id as it moves, so a run in flight is unaffected.
  const move = (i: number, delta: number) =>
    setForm(prev => {
      const j = i + delta;
      if (j < 0 || j >= prev.steps.length) return prev;
      const steps = [...prev.steps];
      [steps[i], steps[j]] = [steps[j], steps[i]];
      return { ...prev, steps };
    });

  // Removing a step also resets edges that pointed at it (back to '' = default):
  // a kept value would still be saved, and the server rejects a dangling target.
  const removeStep = (i: number) =>
    setForm(prev => {
      const gone = prev.steps[i]?.id;
      const steps = prev.steps.filter((_, j) => j !== i).map(s =>
        gone && (s.on_success === gone || s.on_failure === gone)
          ? {
              ...s,
              on_success: s.on_success === gone ? '' : s.on_success,
              on_failure: s.on_failure === gone ? '' : s.on_failure,
            }
          : s);
      return { ...prev, steps };
    });

  const graph = branches(form.steps) && <EdgeGraph steps={form.steps} compact={compact} />;
  if (readOnly) {
    return (
      <HubEditor parent="Workflow" title={form.name} dirty={false} onSave={save} onCancel={onCancel}>
        <WorkflowDetails form={form} agents={agents} />
        {graph}
      </HubEditor>
    );
  }

  const dirty = baseline !== workflowDraft(form, budgetDraft);
  const incomplete = form.steps.findIndex(step => !step.agent_config_id || !step.prompt.trim());
  const saveIssue = !form.name.trim() ? 'Enter a name'
    : !form.description.trim() ? 'Enter a description'
    : incomplete < 0 ? undefined
    : 'Step ' + (incomplete + 1) + (form.steps[incomplete].agent_config_id ? ' · Add instructions' : ' · Select agent');

  return (
    <HubEditor parent="Workflow" title={editing ? 'Edit workflow' : 'New workflow'}
      dirty={dirty} onSave={save} onCancel={onCancel} onDelete={onDelete} saving={saving}
      saveLabel={editing ? 'Save changes' : 'Create workflow'} saveIssue={saveIssue} saveDisabled={!!saveIssue || !form.steps.length || (editing && !dirty)}>
      <Stack as="section" className="hub-editor-section" gap="normal">
        <Heading as="h3" variant="small">General</Heading>
        {fc('Name', <TextInput block value={form.name} placeholder="e.g. codegen"
          onChange={e => setForm(prev => ({ ...prev, name: e.target.value }))} />, null, { missing: !form.name.trim() })}
        {fc('Description', <TextInput block value={form.description} placeholder="Implement a feature end to end, with tests"
          onChange={e => setForm(prev => ({ ...prev, description: e.target.value }))} />,
          'Agents use this description to match requests to the workflow.', { missing: !form.description.trim() })}
      </Stack>

      <Stack as="section" className="hub-editor-section" gap="normal">
        <Heading as="h3" variant="small">Steps <CounterLabel>{form.steps.length}</CounterLabel></Heading>
        {form.steps.map((step, i) => (
          <StepEditor key={step.id} index={i} steps={form.steps} agents={agents || []}
            update={patch => setStep(i, patch)} move={delta => move(i, delta)} remove={() => removeStep(i)} />
        ))}
        <div>
          <Button size="small" leadingVisual={PlusIcon} onClick={() => {
            const step = emptyStep();
            setForm(prev => ({ ...prev, steps: [...prev.steps, step] }));
          }}>Add step</Button>
        </div>
        {graph}
      </Stack>

      <Disclosure className="hub-editor-section wf-budget" variant="plain" label="Budget per run"
        open={budgetOpen} onToggle={() => setBudgetOpen(!budgetOpen)}>
        <div className="hub-field-pair">
          {BUDGET_FIELDS.map(([key, unit, hint, blank]) => {
            const error = budgetError?.key === key ? budgetError.message : '';
            return (
              <FormControl key={key}>
                <FormControl.Label>Max {unit}</FormControl.Label>
                <TextInput block type="text" inputMode="numeric" placeholder={blank} value={budgetDraft[key]}
                  ref={error ? invalidField : undefined} validationStatus={error ? 'error' : undefined}
                  onChange={e => {
                    if (error) setBudgetError(null);
                    setBudgetDraft(prev => ({ ...prev, [key]: e.target.value }));
                  }} />
                {error ? <FormControl.Validation variant="error">{error}</FormControl.Validation>
                  : <FormControl.Caption>{hint}</FormControl.Caption>}
              </FormControl>
            );
          })}
        </div>
      </Disclosure>
    </HubEditor>
  );
}

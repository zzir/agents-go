import { useEffect, useRef, useState } from 'react';
import { Button, Checkbox, CounterLabel, FormControl, Heading, IconButton, Select, Stack, Textarea, TextInput } from '@primer/react';
import { ChevronDownIcon, ChevronUpIcon, PlusIcon, TrashIcon } from '@primer/octicons-react';
import { AgentPicker } from '@/components/AgentPicker';
import { Disclosure } from '@/components/Disclosure';
import { HubEditor } from '@/components/HubEditor';
import { useReadOnly } from '@/lib/access';
import { fc } from '@/lib/form';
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
  const readOnly = useReadOnly();
  const advanced = !!(step.gate || step.on_success || step.on_failure || step.pause_before || step.compact_before);
  const destinations = steps.map((other, j) => j !== index && other.id && (
    <Select.Option key={other.id} value={other.id}>{stepLabel(other, j)}</Select.Option>
  ));
  return (
    <div className="wf-step">
      <div className="wf-step-head">
        <CounterLabel>{index + 1}</CounterLabel>
        <TextInput block size="small" aria-label={`Step ${index + 1} name`} value={step.name || ''}
          placeholder="Step name (optional)" onChange={e => update({ name: e.target.value })} />
        {!readOnly && <div className="wf-step-actions">
          <IconButton icon={ChevronUpIcon} aria-label="Move up" size="small" variant="invisible"
            disabled={index === 0} onClick={() => move(-1)} />
          <IconButton icon={ChevronDownIcon} aria-label="Move down" size="small" variant="invisible"
            disabled={index === steps.length - 1} onClick={() => move(1)} />
          <IconButton icon={TrashIcon} aria-label="Remove step" size="small" variant="invisible"
            disabled={steps.length === 1} onClick={remove} />
        </div>}
      </div>
      <div className="wf-step-agent">
        {fc('Agent', <AgentPicker block ariaLabel={`Step ${index + 1} agent`} agents={agents}
          value={step.agent_config_id} onChange={agent_config_id => update({ agent_config_id })} />)}
      </div>
      {fc('Instructions', <Textarea block rows={4} value={step.prompt} onChange={e => update({ prompt: e.target.value })}
        placeholder="What should this agent do?" />)}
      <Disclosure variant="plain" label="Advanced options" defaultOpen={readOnly || advanced}>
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
            <Checkbox checked={!!step.gate} onChange={e => update({ gate: e.target.checked ? {} : null })} />
            <FormControl.Label>Use the last line of the response to choose the next step</FormControl.Label>
          </FormControl>
          {step.gate && <div className="wf-field-pair">
            {fc('Pass word', <TextInput block value={step.gate.pass || ''} placeholder="PASS"
              onChange={e => update({ gate: { ...step.gate, pass: e.target.value } })} />)}
            {fc('Fail word', <TextInput block value={step.gate.fail || ''} placeholder="FAIL"
              onChange={e => update({ gate: { ...step.gate, fail: e.target.value } })} />)}
          </div>}
          <div className="wf-field-pair">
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
    </div>
  );
}

interface WorkflowFormProps {
  editing?: boolean;
  initial?: WorkflowFormData | null;
  onSave: (form: WorkflowFormData) => void;
  onCancel: () => void;
  onDelete?: (() => void) | null;
  saving?: boolean;
  agents: AgentRef[] | null;
}

export function WorkflowForm({ editing = false, initial, onSave, onCancel, onDelete, saving, agents }: WorkflowFormProps) {
  const readOnly = useReadOnly();
  const [form, setForm] = useState<WorkflowFormData>(() => initial
    ? { ...initial, steps: initial.steps.map(step => step.id ? step : { ...step, id: newStepId() }) }
    : { name: '', description: '', steps: [emptyStep()], budget: {} });
  // The budget boxes hold strings while editing (invariant 80).
  const [budgetDraft, setBudgetDraft] = useState<Record<BudgetKey, string>>(() =>
    Object.fromEntries(BUDGET_FIELDS.map(([key]) => [key, numberDraft(initial?.budget?.[key])])) as Record<BudgetKey, string>);
  const [budgetOpen, setBudgetOpen] = useState(() => readOnly || Object.values(budgetDraft).some(Boolean));
  const [budgetError, setBudgetError] = useState<{ key: BudgetKey; message: string } | null>(null);
  const invalidField = useRef<HTMLInputElement>(null);
  useEffect(() => { if (budgetError) invalidField.current?.focus(); }, [budgetError]);

  // Button picks, reordering and removing a step may produce no DOM input event.
  const [baseline] = useState(() => JSON.stringify([form, budgetDraft]));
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

  const dirty = baseline !== JSON.stringify([form, budgetDraft]);
  const complete = form.name.trim() && form.description.trim() && form.steps.length &&
    form.steps.every(step => step.agent_config_id && step.prompt.trim());

  return (
    <HubEditor parent="Definitions" title={readOnly ? form.name : editing ? 'Edit workflow' : 'New workflow'}
      dirty={dirty} onSave={save} onCancel={onCancel} onDelete={onDelete} saving={saving}
      saveLabel={editing ? 'Save changes' : 'Create workflow'} saveDisabled={!complete || (editing && !dirty)}>
      <Stack as="section" className="hub-editor-section" gap="normal">
        <Heading as="h3" variant="small">General</Heading>
        <div className="wf-field-name">
          {fc('Name', <TextInput block value={form.name} placeholder="e.g. codegen"
            onChange={e => setForm(prev => ({ ...prev, name: e.target.value }))} />)}
        </div>
        {fc('Description', <TextInput block value={form.description} placeholder="Implement a feature end to end, with tests"
          onChange={e => setForm(prev => ({ ...prev, description: e.target.value }))} />,
          'Agents use this description to match requests to the workflow.')}
      </Stack>

      <Stack as="section" className="hub-editor-section" gap="normal">
        <Heading as="h3" variant="small">Steps <CounterLabel>{form.steps.length}</CounterLabel></Heading>
        {form.steps.map((step, i) => (
          <StepEditor key={step.id} index={i} steps={form.steps} agents={agents || []}
            update={patch => setStep(i, patch)} move={delta => move(i, delta)} remove={() => removeStep(i)} />
        ))}
        {!readOnly && <div>
          <Button size="small" leadingVisual={PlusIcon} onClick={() => {
            const step = emptyStep();
            setForm(prev => ({ ...prev, steps: [...prev.steps, step] }));
          }}>Add step</Button>
        </div>}
        {branches(form.steps) && <EdgeGraph steps={form.steps} />}
      </Stack>

      <Disclosure className="hub-editor-section wf-budget" variant="plain" label="Budget per run"
        open={budgetOpen} onToggle={() => setBudgetOpen(!budgetOpen)}>
        <div className="wf-field-pair">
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

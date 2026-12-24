import React, { useState } from 'react';
import { ActionList, TextInput, Textarea, FormControl, Checkbox, Select, Stack, Link, Button, IconButton } from '@primer/react';
import { ChevronRightIcon, PlusIcon, XIcon } from '@primer/octicons-react';
import { openSettingsTab } from '@/features/settings/settingsLink';
import { useAgentSetup } from '@/features/settings/AgentSetup';
import { listEmpty } from '@/features/settings/listEmpty';
import { TokenListInput } from '@/components/TokenListInput';
import { FormActions } from '@/components/FormActions';
import { InlineMeta } from '@/components/InlineMeta';
import { SettingsForm } from '@/components/SettingsForm';
import { DetailList } from '@/components/DetailList';
import { CrudPanel, RowActionsMenu, ScopeBadge } from '@/components/CrudPanel';
import { useScopeFilter } from '@/components/ScopeFilter';
import { useTransfer } from '@/components/TransferDialog';
import { filterRows } from '@/lib/listFilter';
import { ReadOnlyContext, canDeleteRow, canDemoteRow, canEditRow, canReference, useReadOnly } from '@/lib/access';
import { useMe } from '@/lib/me';
import { ResourceName } from '@/components/ResourceRow';
import { api } from '@/lib/api';
import { useApi, useCrud } from '@/lib/hooks';
import { fc, seg } from '@/lib/form';
import { JsonField } from '@/lib/JsonField';
import { numberDraft, parseWholeNumber } from '@/lib/numericField';
import { toast } from '@/lib/toast';
import { Disclosure } from '@/components/Disclosure';
import { CheckboxRow } from '@/components/CheckboxRow';
import { AgentAvatar } from '@/components/AgentAvatar';
import { ScopeHint, collidingNames } from '@/components/AgentPicker';
import { AvatarPicker } from './AvatarPicker';
import { GuardrailChoices } from './GuardrailChoices';
import { ModelPicker } from './ModelPicker';
import { SettingsGroup } from '@/features/settings/SettingsGroup';
import './agent-form.css';
import './agent-options.css';
import { type Skill, type SkillGroup, groupSkills, qualifiedName } from '@/lib/skills';
import { providerMeta, providerFacts, type ProviderTypeInfo } from '@/lib/providers';

// The agent-config REST payload nests these scalar settings under JSON group
// objects. The form state stays flat, so flattenConfig lifts a loaded config's
// group keys to the top level and nestConfig folds them back before saving.
export const CONFIG_GROUPS: Record<string, string[]> = {
  behavior: ['max_turns', 'handoff_description', 'tool_choice_reset', 'stop_at_tools', 'handoff_input_filter', 'max_tool_concurrency', 'tool_not_found_behavior', 'tool_loop', 'reasoning_item_id_policy', 'workflow_authoring', 'checklist', 'background_commands', 'subagents', 'vision', 'override_system_prompt', 'thinking_mode', 'thinking_binding'],
  resilience: ['retry_enabled', 'retry_policy', 'fallback_models'],
  guardrails: ['guardrails', 'output_schema'],
  session: ['history_limit', 'session_tools'],
  approval: ['approval_mode', 'approve_tools'],
  compaction: ['compaction_enabled', 'compaction_threshold_tokens', 'compaction_window', 'compaction_model', 'compaction_prompt', 'compaction_mode'],
  memory: ['memory_tools', 'memory_agent_write', 'memory_user_write', 'history_tools'],
};

// The spellings the server reads as "feed the bad tool name back to the
// model" — which is what an unset tool_not_found_behavior now means.
const RETURN_TO_MODEL = new Set(['return_to_model', 'return_error_to_model']);

const SERVICE_TIERS = [
  ['', 'Not set'], ['auto', 'Auto'], ['default', 'Default'], ['flex', 'Flex'], ['priority', 'Priority'],
] as const;

const HANDOFF_FILTERS = [['', 'None (default)'], ['nest_history', 'Nest handoff history']] as const;
const THINKING_MODES = [['', 'Adaptive (default)'], ['budget', 'Token budget']] as const;
const MISSING_TOOL_MODES = [['', 'Return to model (default)'], ['error', 'End the run']] as const;
const TOOL_LOOP_MODES = [['', 'Wrap up (default)'], ['abort', 'End the run'], ['off', 'Off']] as const;
const REASONING_ID_POLICIES = [['', 'Preserve (default)'], ['omit', 'Omit']] as const;

function optionLabel(options: readonly (readonly [string, string])[], value: string) {
  return options.find(([v]) => v === value)?.[1] ?? value;
}

// Provider changes must not hide a saved value or silently replace it.
function modelOptions(options: readonly (readonly [string, string])[], value: string) {
  const choices = options.some(([v]) => v === value) ? options : [...options, [value, value] as const];
  return choices.map(([v, label]) => <Select.Option key={v} value={v}>{label}</Select.Option>);
}

export function flattenConfig(c: Record<string, unknown> | undefined): Record<string, unknown> {
  if (!c) return {};
  const out: Record<string, unknown> = { ...c };
  for (const [group, keys] of Object.entries(CONFIG_GROUPS)) {
    const g = c[group] as Record<string, unknown> | undefined;
    delete out[group];
    if (g && typeof g === 'object') for (const k of keys) if (g[k] !== undefined) out[k] = g[k];
  }
  return out;
}

export function nestConfig(flat: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = { ...flat };
  for (const [group, keys] of Object.entries(CONFIG_GROUPS)) {
    const g: Record<string, unknown> = {};
    for (const k of keys) if (flat[k] !== undefined) { g[k] = flat[k]; delete out[k]; }
    out[group] = g;
  }
  return out;
}

// toggleListEntry adds or removes one name, keeping the rest in place.
export function toggleListEntry(list: string[], name: string, on: boolean): string[] {
  return on ? (list.includes(name) ? list : [...list, name]) : list.filter(t => t !== name);
}

// The approval modes, as the segmented control shows them, and what each
// one does in a line.
export const APPROVAL_MODES = [['never', 'Never ask'], ['on_change', 'Ask before changes'], ['always', 'Always ask']] as const;
const APPROVAL_MODE_HINTS: Record<string, string> = {
  never: 'Tools run automatically unless you require approval for a specific tool.',
  on_change: 'Ask before running tools that can make changes or that you list below.',
  always: 'Ask before every tool call, including MCP tools.',
};

// One tool of the agent's surface (GET /agents/:id/tools).
export interface AgentToolInfo { name: string; description?: string; read_only?: boolean; source?: string }

// initialApproval reads a stored agent's approval settings into the form. A
// row from before the mode field reads as never, or as always when its list
// said "*", which the mode replaces.
export function initialApproval(stored: { approval_mode?: string; approve_tools?: string[] } | undefined): { approval_mode: string; approve_tools: string[] } {
  const list = stored?.approve_tools ?? [];
  const approval_mode = stored?.approval_mode || (list.includes('*') ? 'always' : 'never');
  return { approval_mode, approve_tools: list.filter(t => t !== '*') };
}

// approvalSuggestions is what "Also ask for these tools" can still add under
// a mode: the tools the mode does not ask about on its own. submit_plan asks
// by itself and is never offered.
export function approvalSuggestions(tools: AgentToolInfo[] | null | undefined, mode: string, listed: string[]): string[] {
  return (tools ?? [])
    .filter(t => t.source !== 'plan' && !listed.includes(t.name))
    .filter(t => mode === 'never' || (mode === 'on_change' && !!t.read_only))
    .map(t => t.name);
}

// approvalListHint is the list's caption: the mode it adds to, by its label.
export function approvalListHint(mode: string): string {
  const label = APPROVAL_MODES.find(([v]) => v === mode)?.[1] ?? 'Never ask';
  return `Asked in every mode, on top of it (now: ${label}).`;
}

// A model as the provider lists it (GET /providers/:id/models).
export interface ProviderModel { id: string; display_name?: string; context_window?: number; thinking_types?: string[] }

// modelPrefill is what picking a listed model fills in beside the name: the
// context window when the box is empty, and — on an Anthropic backend — the
// thinking mode, a budget only for a model that takes no adaptive thinking.
export function modelPrefill(model: ProviderModel | undefined, form: { context_window: string; thinking_mode: string }, backend: string): Partial<{ context_window: string; thinking_mode: string }> {
  const out: Partial<{ context_window: string; thinking_mode: string }> = {};
  if (!model) return out;
  if (!form.context_window.trim() && model.context_window) out.context_window = String(model.context_window);
  if (backend === 'anthropic' && model.thinking_types?.length) {
    const budgetOnly = model.thinking_types.includes('enabled') && !model.thinking_types.includes('adaptive');
    out.thinking_mode = budgetOnly ? 'budget' : '';
  }
  return out;
}

// danglingRefs returns the selected ids no listed row carries: rows deleted,
// or no longer referenceable from this agent's scope (invariant 13).
export function danglingRefs(selected: string[], visibleIds: string[]): string[] {
  const known = new Set(visibleIds);
  return selected.filter(id => !known.has(id));
}

// danglingNote is the one line the editor shows for them.
export function danglingNote(count: number, noun: string): string {
  return `${count} selected ${noun}${count === 1 ? '' : 's'} no longer exist${count === 1 ? 's' : ''} or cannot be referenced here — saving removes ${count === 1 ? 'it' : 'them'}.`;
}

// A fallback entry as the API carries it: a provider by id, or — read-only,
// from before provider_id — the endpoint the entry named.
export interface FallbackEntry { provider_id?: string; model?: string; provider_type?: string; base_url?: string }

// resolveFallbackEntry is what the fallback row renders: a fresh entry stays
// editable; an endpoint-form entry is unreachable when no visible provider matches.
export function resolveFallbackEntry(e: FallbackEntry, providers: { id: string; type?: string; base_url?: string }[]): { providerId: string; unreachable: boolean } {
  if (e.provider_id) return { providerId: e.provider_id, unreachable: false };
  const legacy = e.provider_type !== undefined || e.base_url !== undefined;
  if (!legacy) return { providerId: '', unreachable: false };
  const match = legacyFallbackProvider(e, providers);
  return { providerId: match || '', unreachable: !match };
}

// legacyFallbackProvider resolves an endpoint-form entry the way the server
// does: "" and "openai" are one backend, a trailing slash the same host.
export function legacyFallbackProvider(e: FallbackEntry, providers: { id: string; type?: string; base_url?: string }[]): string | undefined {
  const host = (u?: string) => (u || '').trim().replace(/\/+$/, '');
  const type = (t?: string) => t || 'openai';
  return providers.find(p => type(p.type) === type(e.provider_type) && host(p.base_url) === host(e.base_url))?.id;
}

const MCP_STATUS_NOTE: Record<string, string> = {
  connected: 'connected', connecting: 'connecting', authorizing: 'authorizing',
  needs_auth: 'needs authorization', disconnected: 'not connected', disabled: 'disabled',
};

// The whole-number settings, held as strings while editing (invariant 80) and
// parsed on save under these labels.
const NUMERIC_FIELDS = {
  context_window: 'Context window',
  max_turns: 'Max turns',
  max_tool_concurrency: 'Max tool concurrency',
  history_limit: 'History limit',
  compaction_threshold_tokens: 'Threshold',
  compaction_window: 'Window size',
} as const;
type NumericField = keyof typeof NUMERIC_FIELDS;

interface AgentFormData {
  name: string;
  avatar: string;
  description: string;
  instructions: string;
  model: string;
  provider_id: string;
  context_window: string;
  max_turns: string;
  handoff_description: string;
  tool_choice_reset: boolean;
  stop_at_tools: string;
  retry_enabled: boolean;
  retry_policy: string;
  fallback_models: FallbackEntry[];
  guardrails: string;
  output_schema: string;
  error_handlers: string;
  history_limit: string;
  session_tools: boolean;
  handoff_input_filter: string;
  max_tool_concurrency: string;
  tool_not_found_behavior: string;
  tool_loop: string;
  reasoning_item_id_policy: string;
  thinking_mode: string;
  thinking_binding: boolean;
  workflow_authoring: boolean;
  checklist: boolean;
  background_commands: boolean;
  subagents: boolean;
  vision: boolean;
  override_system_prompt: boolean;
  approval_mode: string;
  approve_tools: string[];
  compaction_enabled: boolean;
  compaction_threshold_tokens: string;
  compaction_window: string;
  compaction_model: string;
  compaction_prompt: string;
  compaction_mode: string;
  memory_tools: boolean;
  memory_agent_write: boolean;
  memory_user_write: boolean;
  history_tools: boolean;
  handoffs?: string[];
  tools?: string[];
  // null (or absent) is "not customized": the agent gets every skill it can see.
  skills?: string[] | null;
  model_settings?: string;
}

// The list fields as the form hands them back.
type AgentLists = { handoffs: string[]; tools: string[]; skills: string[]; model_settings: string };

interface McpServer {
  id: string | number;
  name: string;
  status?: string;
  scope?: string;
  owner_id?: string;
}

interface Agent {
  id: string | number;
  name: string;
  avatar?: string;
  description?: string;
  model: string;
  provider_id?: string;
  instructions: string;
  handoffs?: string[];
  tools?: string[];
  // null/absent means "not customized" -> the agent gets every installed skill.
  skills?: string[] | null;
  scope?: string;
  owner_id?: string;
}

// The referenced endpoints, for the pickers and the list. Name, type and
// endpoint are all this panel needs — credentials never reach it.
interface ProviderRef {
  id: string;
  name: string;
  type?: string;
  base_url?: string;
  scope?: string;
  owner_id?: string;
}

interface AgentFormProps {
  initial?: Partial<AgentFormData> & { id?: string | number; scope?: string; owner_id?: string };
  onSave: (form: AgentFormData & AgentLists) => void;
  onCancel?: () => void;
  onDelete?: () => void;
  saving?: boolean;
  mcpServers?: McpServer[];
  skills?: Skill[];
  allAgents?: Agent[];
  providerTypes?: ProviderTypeInfo[];
  providers?: ProviderRef[];
}

// Keep summaries tied to the current draft, including when groups are closed.
function summary(...items: (string | string[] | false | undefined)[]) {
  const fields = items.flat().filter((s): s is string => !!s);
  return fields.length ? fields : undefined;
}

function countLabel(n: number, noun: string) {
  return n > 0 && `${n} ${noun}${n === 1 ? '' : 's'}`;
}

// A short, optional field stays in place once added, even while being cleared.
function OptionalAgentField({ label, hasValue, children }: {
  label: string;
  hasValue: boolean;
  children: React.ReactNode;
}) {
  const [existing] = useState(hasValue);
  const [adding, setAdding] = useState(false);
  const field = React.useRef<HTMLDivElement>(null);
  React.useLayoutEffect(() => {
    if (adding) field.current?.querySelector('input')?.focus();
  }, [adding]);
  if (existing || adding) return <div ref={field}>{children}</div>;
  return (
    <div className="agent-add-field">
      <Link as="button" type="button" onClick={() => setAdding(true)}>
        <PlusIcon size={12} /> {label}
      </Link>
    </div>
  );
}

// A flat disclosure within one of the two main groups. Closed sections stay
// mounted so the form can reveal a validation error without losing a draft.
function AgentOptionSection({ title, summary, onExpand, children }: {
  title: string;
  summary?: React.ReactNode;
  onExpand?: () => void;
  children: React.ReactNode;
}) {
  return (
    <details className="agent-option-section" onToggle={e => { if (e.currentTarget.open) onExpand?.(); }}>
      <summary>
        <ChevronRightIcon size={14} />
        <span>{title}</span>
        <InlineMeta className="agent-option-summary">{summary}</InlineMeta>
      </summary>
      <div className="form-group">{children}</div>
    </details>
  );
}

function AgentForm({ initial, onSave, onCancel, onDelete, saving, mcpServers, skills, allAgents, providerTypes, providers }: AgentFormProps) {
  const readOnly = useReadOnly();
  const { me } = useMe();
  const meId = me?.id;
  // A new agent starts with NO skills (opt-in); only an EXISTING agent whose
  // `skills` is null (never customized) means every installed skill, so an edit
  // never strips them.
  const initSkills = (): string[] | null => {
    if (!initial) return [];
    return Array.isArray(initial.skills) ? initial.skills : null;
  };
  const parseModelSettings = (): Record<string, unknown> => {
    try { return JSON.parse((initial && initial.model_settings) || '{}'); } catch { return {}; }
  };
  const initMs = parseModelSettings() as { reasoning?: { effort?: string }; service_tier?: string; extra_body?: Record<string, unknown>; temperature?: number; top_p?: number; max_tokens?: number };
  const [requestedProvider, setRequestedProvider] = useAgentSetup();
  const [form, setForm] = useState<AgentFormData>(() => {
    const stored = flattenConfig(initial as Record<string, unknown> | undefined);
    for (const k of Object.keys(NUMERIC_FIELDS) as NumericField[]) if (k in stored) stored[k] = numberDraft(stored[k] as number);
    return {
      name: '', avatar: '', description: '', instructions: '', model: '',
      provider_id: initial ? '' : (requestedProvider ?? ''), context_window: '',
      max_turns: '', handoff_description: '',
      tool_choice_reset: true, stop_at_tools: '',
      retry_enabled: false, retry_policy: '',
      fallback_models: [],
      guardrails: '', output_schema: '', error_handlers: '',
      history_limit: '',
      session_tools: false,
      // New agents default to a bounded fan-out; an existing agent keeps its
      // stored value (0 = unlimited) via the spread below.
      handoff_input_filter: '', max_tool_concurrency: initial ? '' : '8',
      tool_not_found_behavior: '', tool_loop: '', reasoning_item_id_policy: '', thinking_mode: '', thinking_binding: true, workflow_authoring: false, checklist: false, background_commands: false, subagents: true, vision: false, override_system_prompt: false,
      compaction_enabled: false, compaction_threshold_tokens: '',
      compaction_window: '', compaction_model: '', compaction_prompt: '', compaction_mode: '',
      memory_tools: false, memory_agent_write: false, memory_user_write: false, history_tools: false,
      ...stored,
      ...initialApproval(stored as { approval_mode?: string; approve_tools?: string[] }),
    };
  });
  // Returning from Providers can also resume a new draft whose endpoint was
  // empty. Never replace a selection, fork or edit, even on a hidden tab.
  React.useEffect(() => {
    if (!requestedProvider) return;
    setRequestedProvider(null);
    if (initial || (form.provider_id && form.provider_id !== requestedProvider)) {
      toast.info('Finish or cancel the open agent form before creating another agent.');
    } else if (!form.provider_id) {
      setForm(prev => ({ ...prev, provider_id: requestedProvider }));
    }
  }, [requestedProvider, setRequestedProvider, initial, form.provider_id]);
  const [reasoningEffort, setReasoningEffort] = useState(initMs.reasoning?.effort || '');
  const [serviceTier, setServiceTier] = useState(initMs.service_tier || '');
  const [extraBody, setExtraBody] = useState(initMs.extra_body ? JSON.stringify(initMs.extra_body) : '');
  const [temperature, setTemperature] = useState(initMs.temperature !== undefined ? String(initMs.temperature) : '');
  const [topP, setTopP] = useState(initMs.top_p !== undefined ? String(initMs.top_p) : '');
  const [maxTokens, setMaxTokens] = useState(initMs.max_tokens !== undefined ? String(initMs.max_tokens) : '');
  // model_settings keys the form has no controls for (set through the API) are
  // carried over, or the rebuild on save would silently drop them.
  const msFormKeys = ['reasoning', 'service_tier', 'extra_body', 'temperature', 'top_p', 'max_tokens'];
  const preservedMs = Object.fromEntries(Object.entries(parseModelSettings()).filter(([k]) => !msFormKeys.includes(k)));
  const [selectedHandoffs, setSelectedHandoffs] = useState<string[]>(initial?.handoffs ?? []);
  const [selectedMcp, setSelectedMcp] = useState<string[]>(initial?.tools ?? []);
  const [selectedSkills, setSelectedSkills] = useState<string[] | null>(initSkills);
  const set = <K extends keyof AgentFormData>(k: K, v: AgentFormData[K]) => setForm(prev => ({ ...prev, [k]: v }));
  // Summary is the default mode and the only one with a kept window and a
  // summary prompt.
  const summaryMode = !form.compaction_mode || form.compaction_mode === 'summary';
  const resetImplied = !!form.compaction_enabled && (form.compaction_mode === 'reset' || form.compaction_mode === 'hybrid');
  const approveList = form.approve_tools || [];
  // The saved agent's tool surface, for the list's suggestions; a new agent
  // has none yet, and the field takes any name.
  const { data: agentTools } = useApi<AgentToolInfo[]>(
    () => initial?.id && !readOnly ? (api.agents.tools(initial.id) as Promise<AgentToolInfo[]>).catch(() => [] as AgentToolInfo[]) : Promise.resolve([] as AgentToolInfo[]),
    [initial?.id, readOnly], initial?.id && !readOnly ? 'agent-tools:' + initial.id : undefined);
  // The backend's facts follow the REFERENCED provider (wording from the static
  // table, unsupported features from the server's registry); none = the
  // built-in openai default.
  const selectedProvider = (providers || []).find(p => p.id === form.provider_id);
  const meta = providerMeta(selectedProvider?.type ?? '');
  const unsupported = providerFacts(providerTypes, selectedProvider?.type)?.unsupported ?? [];
  const supportsTier = !unsupported.includes('service_tier');
  // Every picker offers only what this agent may reference (decisions §5.29); a
  // create (blank or fork seed) lands private and the caller's, an edit keeps
  // the stored pair.
  const holder = initial?.scope
    ? { scope: initial.scope, owner_id: initial.owner_id }
    : { scope: 'private', owner_id: meId };
  const refOK = (row: { scope?: string; owner_id?: string }) => canReference(holder, row);
  const visibleProviders = (providers || []).filter(refOK);
  // An endpoint-form fallback entry shows and saves as the provider it resolves
  // to; one no provider reaches is read-only and dropped on save.
  const fallbacks = form.fallback_models || [];
  const fallbackProviderId = (e: FallbackEntry) => resolveFallbackEntry(e, visibleProviders).providerId;
  const setFallback = (i: number, patch: Partial<FallbackEntry>) =>
    set('fallback_models', fallbacks.map((e, j) => j === i ? { provider_id: fallbackProviderId(e), model: e.model, ...patch } : e));
  const visibleMcp = (mcpServers || []).filter(refOK);
  const visibleSkills = (skills || []).filter(refOK);
  // A selected id the loaded list lacks is dangling; before the list loads
  // nothing is counted or dropped.
  const danglingMcp = mcpServers ? danglingRefs(selectedMcp, visibleMcp.map(s => String(s.id))) : [];
  const handoffTargets = (allAgents || []).filter(a => a.id !== initial?.id && refOK(a));
  const handoffCollisions = collidingNames(handoffTargets);
  const toggleHandoff = (id: string | number) => {
    setSelectedHandoffs(prev => toggleListEntry(prev, String(id), !prev.includes(String(id))));
  };
  const toggleMcp = (id: string | number) => {
    setSelectedMcp(prev => toggleListEntry(prev, String(id), !prev.includes(String(id))));
  };
  // null selectedSkills = not customized = every installed skill, computed from
  // the live `skills` prop. The selection stores skill ids.
  const allSkillIds = visibleSkills.map(sk => sk.id);
  const effectiveSkills = selectedSkills ?? allSkillIds;
  // A legacy all-skills agent can return to its original selection even
  // when the list arrives after the editor mounted.
  const defaultSkills = initial && initial.skills == null && selectedSkills?.length === allSkillIds.length &&
    allSkillIds.every(id => selectedSkills.includes(id));
  const danglingSkills = skills && selectedSkills ? danglingRefs(selectedSkills, allSkillIds) : [];
  const toggleSkill = (id: string) => {
    setSelectedSkills(prev => {
      const base = prev ?? allSkillIds;
      return base.includes(id) ? base.filter(x => x !== id) : [...base, id];
    });
  };
  // Skills group by import source (a repo can bundle dozens), collapsed by
  // default, with a group-level checkbox for the whole source.
  const skillGroups = groupSkills(visibleSkills);
  const [expandedSkillRepos, setExpandedSkillRepos] = useState<Set<string>>(new Set());
  const toggleSkillRepoExpanded = (repo: string) => {
    setExpandedSkillRepos(prev => {
      const next = new Set(prev);
      if (next.has(repo)) next.delete(repo); else next.add(repo);
      return next;
    });
  };
  const toggleSkillGroup = (group: SkillGroup) => {
    const ids = group.skills.map(sk => sk.id);
    const allSelected = ids.every(id => effectiveSkills.includes(id));
    setSelectedSkills(prev => {
      const base = prev ?? allSkillIds;
      return allSelected ? base.filter(id => !ids.includes(id)) : Array.from(new Set([...base, ...ids]));
    });
  };

  const groups = React.useRef<HTMLDivElement>(null);
  const [showGuardrails, setShowGuardrails] = useState(false);
  // Also reveal invalid drafts under a checkbox the user cleared. A new
  // request focuses the field again even after a second failed save.
  const [failed, setFailed] = useState<{ key: string } | null>(null);
  const invalid = (key: string, message: string) => {
    toast.error(message);
    setFailed({ key });
  };
  React.useLayoutEffect(() => {
    if (!failed) return;
    const { key } = failed;
    const input = groups.current?.querySelector<HTMLElement>(`[name="${key}"], [data-field="${key}"] :is(input, textarea, select)`);
    for (let group = input?.closest('details'); group; group = group.parentElement?.closest('details')) {
      group.open = true;
    }
    input?.focus({ preventScroll: true });
    input?.scrollIntoView?.({ block: 'center' });
  }, [failed]);

  const advancedModelOptions = [
    temperature, topP, maxTokens, extraBody, form.thinking_mode,
    form.thinking_binding === false, ...Object.keys(preservedMs),
  ].filter(Boolean).length;
  const modelSummary = summary(
    form.context_window && `${form.context_window} tokens`,
    countLabel(advancedModelOptions, 'custom option'),
  );
  // Session tools include history in ordinary chats. Display the effective
  // state, but save the user's independent choice when session access changes.
  const historyImplied = resetImplied || !!form.session_tools;
  const historyHint = resetImplied ? 'Included in reset and hybrid modes.'
    : form.session_tools ? 'Included with session tools in chat.'
      : 'Find earlier messages, including those folded away by compaction.';
  const memorySummary = summary(
    (resetImplied || form.memory_tools) && (form.memory_agent_write || form.memory_user_write ? 'Memory proposals' : 'Memory'),
    form.session_tools && 'Session access',
    !form.session_tools && (historyImplied || form.history_tools) && 'History',
  );
  const handoffSummary = summary(
    countLabel(selectedHandoffs.length, 'handoff'),
    form.handoff_input_filter && 'Input filter', form.handoff_description && 'Description set',
  );
  const unavailableTools = danglingMcp.length + danglingSkills.length;
  const toolSummary = summary(
    form.subagents === false ? 'Subagents off' : 'Subagents on',
    memorySummary, handoffSummary,
    countLabel(selectedMcp.length, 'MCP server'), countLabel(effectiveSkills.length, 'skill'),
    form.vision && 'Images', form.workflow_authoring && 'Workflow editing',
    form.checklist && 'Checklist', form.background_commands && 'Background commands',
  );
  const compactionMode = summaryMode ? 'Summary' : form.compaction_mode === 'reset' ? 'Reset' : 'Hybrid';
  const missingToolMode = RETURN_TO_MODEL.has(form.tool_not_found_behavior) ? '' : form.tool_not_found_behavior || '';
  const historySummary = summary(
    form.history_limit && `History limit ${form.history_limit}`,
    form.compaction_enabled && compactionMode,
  );
  const missingFallback = !!providers && fallbacks.some(e => resolveFallbackEntry(e, visibleProviders).unreachable);
  const turnLimit = countLabel(Number(form.max_turns), 'turn');
  const customBehavior = form.stop_at_tools || form.tool_choice_reset === false
    || form.max_tool_concurrency !== '8' || form.tool_loop || form.reasoning_item_id_policy
    || (form.tool_not_found_behavior && !RETURN_TO_MODEL.has(form.tool_not_found_behavior));
  const retrySummary = summary(form.retry_enabled && 'Retries on', countLabel(fallbacks.length, 'fallback'));
  const outputSummary = summary(
    form.guardrails && 'Guardrails', form.output_schema && 'Output schema', form.error_handlers && 'Error handlers',
  );
  const advancedSummary = summary(
    form.override_system_prompt && 'Global prompt overridden',
    modelSummary, historySummary, turnLimit, customBehavior && 'Custom behavior', retrySummary, outputSummary,
  ) || 'Model, history and run settings';
  const advancedWarning = summary(
    !form.compaction_enabled && !summaryMode && 'Reset and hybrid require compaction',
    missingFallback && 'Saving removes an unavailable fallback',
  );

  if (readOnly) {
    const providerName = (id: string) => visibleProviders.find(p => p.id === id)?.name || 'Unavailable';
    const skillsById = new Map(visibleSkills.map(s => [s.id, qualifiedName(s)]));
    return <>
      <DetailList values={{
        Name: <span className="agent-detail-name"><AgentAvatar name={form.name} avatar={form.avatar} />{form.name}</span>,
        Description: form.description,
        Provider: form.provider_id ? providerName(form.provider_id) : 'No provider',
        Model: form.model || 'No model',
        'Reasoning effort': reasoningEffort && optionLabel(meta.effortOptions, reasoningEffort),
        'Service tier': serviceTier && optionLabel(SERVICE_TIERS, serviceTier),
        Instructions: form.instructions,
        'Approval mode': optionLabel(APPROVAL_MODES, form.approval_mode),
        'Also ask for these tools': approveList.join(', '),
      }} />
      <div className="settings-groups">
        <SettingsGroup title="Tools & access" summary={toolSummary}>
          <DetailList values={{
            'Image input': form.vision,
            'Workflow editing': form.workflow_authoring,
            Checklist: form.checklist,
            'Background commands': form.background_commands,
            'Subagents & background tasks': form.subagents !== false,
            'Memory tools': resetImplied || form.memory_tools,
            'Agent memory proposals': form.memory_agent_write,
            'Personal memory proposals': form.memory_user_write,
            'Session tools': form.session_tools,
            'History tools': historyImplied || form.history_tools,
            Handoffs: selectedHandoffs.map(id => handoffTargets.find(a => String(a.id) === id)?.name || 'Unavailable').join(', ') || 'None',
            'Handoff input filter': form.handoff_input_filter && optionLabel(HANDOFF_FILTERS, form.handoff_input_filter),
            'Handoff description': form.handoff_description,
            'MCP servers': selectedMcp.map(id => visibleMcp.find(s => String(s.id) === id)?.name || 'Unavailable').join(', ') || 'None',
            Skills: effectiveSkills.map(id => skillsById.get(id) || 'Unavailable').join(', ') || 'None',
          }} />
        </SettingsGroup>
        <SettingsGroup title="Advanced" summary={advancedSummary}>
          <DetailList values={{
            'Override the system prompt': form.override_system_prompt,
            'Context window': form.context_window || 'Unknown',
            Temperature: temperature,
            'Top-p': topP,
            'Max tokens': maxTokens,
            'Thinking mode': form.thinking_mode && optionLabel(THINKING_MODES, form.thinking_mode),
            'Drop unverifiable thinking': meta.type === 'anthropic' || !form.thinking_binding ? form.thinking_binding : null,
            'Extra body': extraBody,
            'Other model options': Object.keys(preservedMs).sort().join(', '),
            'History limit': form.history_limit || 'Full history',
            Compaction: form.compaction_enabled ? compactionMode : 'Disabled',
            'Threshold (tokens)': form.compaction_threshold_tokens,
            'Window size': form.compaction_window,
            'Summary model': form.compaction_model,
            'Summary prompt': form.compaction_prompt,
            'Max turns': form.max_turns || 'Unlimited',
            'Max tool concurrency': form.max_tool_concurrency || 'Unlimited',
            'Stop at tools': form.stop_at_tools,
            'Tool not found behavior': optionLabel(MISSING_TOOL_MODES, missingToolMode),
            'Tool loop': optionLabel(TOOL_LOOP_MODES, form.tool_loop || ''),
            'Reasoning item ID policy': optionLabel(REASONING_ID_POLICIES, form.reasoning_item_id_policy || ''),
            'Reset tool choice after use': form.tool_choice_reset !== false,
            Retry: form.retry_enabled,
            'Retry policy': form.retry_policy,
            'Fallback models': fallbacks.length ? <InlineMeta mode="stack">
              {fallbacks.map((e, i) => <InlineMeta key={i}>{providerName(fallbackProviderId(e))}{e.model || form.model}</InlineMeta>)}
            </InlineMeta> : null,
            Guardrails: form.guardrails,
            'Output schema': form.output_schema,
            'Error handlers': form.error_handlers,
          }} />
        </SettingsGroup>
      </div>
    </>;
  }

  const fields = (
    <Stack gap="normal" className="agent-form settings-editor-fields">
      <div className="form-identity">
        <Stack gap="normal">
          {fc('Name', <TextInput value={form.name} onChange={(e: React.ChangeEvent<HTMLInputElement>) => set('name', e.target.value)} placeholder="e.g. Code Assistant" block />)}
          <OptionalAgentField label="Add description" hasValue={!!form.description}>
            {fc('Description', <TextInput name="description" value={form.description} onChange={e => set('description', e.target.value)}
              placeholder="What this agent is for" block />, 'A short description for the agent list. It stays out of the prompt.')}
          </OptionalAgentField>
        </Stack>
        <AvatarPicker name={form.name} value={form.avatar || ''} onChange={v => set('avatar', v)} />
      </div>

      <div className="settings-field-pair">
        <FormControl required>
          <FormControl.Label>Provider</FormControl.Label>
          <Select name="provider_id" value={form.provider_id} onChange={e => set('provider_id', e.target.value)} block>
            {/* An empty provider_id reaches no credential and the run fails
                its pre-flight, so the empty value is a placeholder, not an
                option that works. */}
            <Select.Option value="">Select a provider…</Select.Option>
            {visibleProviders.map(p => (
              <Select.Option key={p.id} value={p.id}>{p.name}</Select.Option>
            ))}
          </Select>
          {initial && !form.provider_id && <FormControl.Validation variant="error">This agent needs a provider to run.</FormControl.Validation>}
          {providers && !!form.provider_id && !visibleProviders.some(p => p.id === form.provider_id) && (
            <FormControl.Validation variant="error">This provider is unavailable.</FormControl.Validation>
          )}
          <FormControl.Caption>
            <Link as="button" type="button" onClick={() => openSettingsTab('providers')}>
              {providers && visibleProviders.length === 0 ? 'Add a provider' : 'Manage providers'}
            </Link>
          </FormControl.Caption>
        </FormControl>
        {/* Reset stale suggestions on a provider switch, keeping the draft model. */}
        <ModelPicker key={form.provider_id} providerId={form.provider_id} value={form.model}
          onChange={(model, picked) => setForm(prev => ({ ...prev, model, ...modelPrefill(picked, prev, meta.type) }))} />
      </div>

      <div className="settings-field-pair">
        {fc('Reasoning effort',
          <Select name="reasoning_effort" block value={reasoningEffort} onChange={e => setReasoningEffort(e.target.value)}>
            {modelOptions(meta.effortOptions, reasoningEffort)}
          </Select>, meta.effortHint)}
        {(supportsTier || serviceTier) && (
          <FormControl>
            <FormControl.Label>Service tier</FormControl.Label>
            <Select name="service_tier" block value={serviceTier} onChange={e => setServiceTier(e.target.value)}>
              {modelOptions(SERVICE_TIERS, serviceTier)}
            </Select>
            {!supportsTier && <FormControl.Validation variant="error">
              This provider does not support service tiers. Choose Not set to run this agent.
            </FormControl.Validation>}
          </FormControl>
        )}
      </div>

      {fc('Instructions (optional)', <Textarea value={form.instructions} onChange={e => set('instructions', e.target.value)}
        rows={3} placeholder="What should this agent do?" block className="textarea-grow" />,
        form.override_system_prompt ? 'These instructions replace the global system prompt.' : null)}
      {seg('Approval mode', form.approval_mode, APPROVAL_MODES, v => set('approval_mode', v),
        APPROVAL_MODE_HINTS[form.approval_mode], { narrow: 'dropdown' })}
      <OptionalAgentField label="Require approval for specific tools" hasValue={approveList.length > 0}>
        {fc('Also ask for these tools', <TokenListInput ariaLabel="Also ask for these tools" placeholder="tool name, or server__tool"
          values={approveList} onChange={v => set('approve_tools', v)}
          suggestions={approvalSuggestions(agentTools, form.approval_mode, approveList)} />, approvalListHint(form.approval_mode))}
      </OptionalAgentField>

      <div className="settings-groups" ref={groups}>
        <SettingsGroup title="Tools & access" summary={unavailableTools
          ? <span className="agent-setting-warning">Saving removes {countLabel(unavailableTools, 'unavailable item')}</span> : toolSummary}>
          <div className="agent-capabilities">
            <CheckboxRow label="Accept image input" checked={form.vision || false} onChange={v => set('vision', v)}
              description="Requires a model that supports images and storage configured under Server settings → Image uploads." />
            <CheckboxRow label="Author workflows from a session" checked={form.workflow_authoring || false} onChange={v => set('workflow_authoring', v)}
              description="Let the agent read and edit workflows. Each save needs your approval." />
            <CheckboxRow label="Keep a checklist" checked={form.checklist || false} onChange={v => set('checklist', v)}
              description="Let the agent list steps and mark them complete outside planning mode." />
            <CheckboxRow label="Run long commands in the background" checked={form.background_commands || false} onChange={v => set('background_commands', v)}
              description="The agent can keep working while a command runs and receive its result later." />
            <CheckboxRow label="Spawn subagents & background tasks" checked={form.subagents !== false} onChange={v => set('subagents', v)}
              description="Let the agent delegate tasks. You can still run /workflow when this is off." />
          </div>

          <AgentOptionSection title="Memory & sessions" summary={memorySummary || 'Off'}>
            <CheckboxRow label="Memory tools" checked={resetImplied || form.memory_tools || false} disabled={resetImplied} onChange={v => set('memory_tools', v)}
              description={(resetImplied ? 'On in reset or hybrid mode. ' : '') + 'Read memory files on demand and keep session notes in Context. Only MEMORY.md and a file list are sent up front.'} />
            {(resetImplied || form.memory_tools) && (
              <div className="agent-dependent-options">
                <CheckboxRow label="Model may propose agent memory" checked={form.memory_agent_write || false} onChange={v => set('memory_agent_write', v)}
                  description="Editors approve each change. All sessions using this agent can read its files." />
                <CheckboxRow label="Model may propose personal memory" checked={form.memory_user_write || false} onChange={v => set('memory_user_write', v)}
                  description="Each change needs the person’s approval. Their agents can read these files in personal conversations. Slack conversations never use personal memory." />
              </div>
            )}
            <CheckboxRow label="Session tools" checked={!!form.session_tools} onChange={v => set('session_tools', v)}
              description="List and read your other conversations. Start new conversations and send or stop work in those it starts. Slack agents can only access conversations from the same connection and channel or DM." />
            <CheckboxRow label="History tools" checked={historyImplied || !!form.history_tools} disabled={historyImplied}
              onChange={v => set('history_tools', v)} description={historyHint} />
          </AgentOptionSection>

          <AgentOptionSection title="Handoffs" summary={handoffSummary || (handoffTargets.length ? 'None selected' : 'Optional description')}>
            {handoffTargets.length > 0 && <>
              <div className="form-checkbox-group">
                {handoffTargets.map(a => (
                  <FormControl key={a.id}>
                    <Checkbox checked={selectedHandoffs.includes(String(a.id))} onChange={() => toggleHandoff(a.id)} />
                    <FormControl.Label>
                      <span className="agent-inline">
                        <AgentAvatar name={a.name} avatar={a.avatar} size={20} />
                        {a.name}
                        <ScopeHint agent={a} colliding={handoffCollisions} />
                      </span>
                    </FormControl.Label>
                    <FormControl.Caption>{a.model || 'no model'}</FormControl.Caption>
                  </FormControl>
                ))}
              </div>
              <div className="FormControl-caption">Select which agents this agent can hand off to</div>
            </>}
            {(handoffTargets.length > 0 || form.handoff_input_filter) &&
              seg('Handoff input filter', form.handoff_input_filter || '', HANDOFF_FILTERS,
                v => set('handoff_input_filter', v), null, { narrow: 'dropdown' })}
            {fc('Handoff description', <TextInput name="handoff_description" value={form.handoff_description || ''} block
              onChange={e => set('handoff_description', e.target.value)} placeholder="When another agent should hand work to this one" />)}
          </AgentOptionSection>

          {(visibleMcp.length > 0 || danglingMcp.length > 0) && (
            <AgentOptionSection title="MCP servers" summary={danglingMcp.length
              ? <span className="agent-setting-warning">{danglingMcp.length} unavailable</span>
              : `${selectedMcp.length} of ${visibleMcp.length} selected`}>
              {danglingMcp.length > 0 && <div className="FormControl-caption form-dangling-note">{danglingNote(danglingMcp.length, 'MCP server')}</div>}
              <div className="form-checkbox-group">
                {visibleMcp.map(s => {
                  // A disabled server cannot be picked; one that is picked can
                  // always be dropped, whatever its status.
                  const selected = selectedMcp.includes(String(s.id));
                  const locked = s.status === 'disabled' && !selected;
                  return (
                    <FormControl key={s.id} disabled={locked}>
                      <Checkbox checked={selected} onChange={() => toggleMcp(s.id)} />
                      <FormControl.Label>
                        {s.name}
                        {s.status === 'connected'
                          ? <span className="form-status-dot form-status-dot--success form-status-dot--inline" role="img" title="connected" aria-label="connected" />
                          : <span className="resource-row-sub form-label-note">({MCP_STATUS_NOTE[s.status || ''] || 'status unknown'})</span>}
                      </FormControl.Label>
                    </FormControl>
                  );
                })}
              </div>
              <div className="FormControl-caption">MCP servers this agent can use — a disconnected one is still selectable, a disabled one is not.</div>
            </AgentOptionSection>
          )}

          {(visibleSkills.length > 0 || danglingSkills.length > 0) && <div className="form-group">
            <div className="form-group-title">Skills</div>
            {danglingSkills.length > 0 && <div className="FormControl-caption form-dangling-note">{danglingNote(danglingSkills.length, 'skill')}</div>}
            <div className="form-checkbox-group">
              {skillGroups.map(group => {
                const ids = group.skills.map(sk => sk.id);
                const selectedCount = ids.filter(id => effectiveSkills.includes(id)).length;
                const allSelected = selectedCount === ids.length;
                const expanded = expandedSkillRepos.has(group.key);
                return (
                  <div key={group.key} className="checkbox-group-header">
                    <Checkbox
                      checked={allSelected}
                      indeterminate={!allSelected && selectedCount > 0}
                      aria-label={`Select all skills in ${group.label}`}
                      onChange={() => toggleSkillGroup(group)}
                    />
                    <Disclosure variant="plain" className="checkbox-group-toggle" label={group.label} open={expanded} onToggle={() => toggleSkillRepoExpanded(group.key)}>
                      <div className="checkbox-group-body">
                        {group.skills.map(sk => (
                          <FormControl key={sk.id}>
                            <Checkbox checked={effectiveSkills.includes(sk.id)} onChange={() => toggleSkill(sk.id)} />
                            <FormControl.Label>{qualifiedName(sk)}</FormControl.Label>
                            {sk.description && <FormControl.Caption><span className="list-clip" title={sk.description}>{sk.description}</span></FormControl.Caption>}
                          </FormControl>
                        ))}
                      </div>
                    </Disclosure>
                    <span className="checkbox-group-header-count">{selectedCount}/{ids.length}</span>
                  </div>
                );
              })}
            </div>
            <div className="FormControl-caption">Select which installed skills this agent can use</div>
          </div>}
        </SettingsGroup>
        <SettingsGroup title="Advanced" summary={advancedWarning
          ? <InlineMeta mode="stack" className="agent-setting-warning">{advancedWarning}</InlineMeta> : advancedSummary}>
          <CheckboxRow label="Override the system prompt" checked={form.override_system_prompt || false} onChange={v => set('override_system_prompt', v)}
            description="Use only this agent’s instructions, even if they are empty." />

          <AgentOptionSection title="Model parameters" summary={modelSummary || 'Provider defaults'}>
            {unsupported.length > 0 && <div className="FormControl-caption">This provider does not support {unsupported.join(', ')}.</div>}
            {fc('Context window',
              <TextInput name="context_window" block type="number" min={0} step={1000} value={form.context_window} placeholder="0"
                onChange={(e: React.ChangeEvent<HTMLInputElement>) => set('context_window', e.target.value)} />,
              'Tokens this model accepts — the Context panel needs it to show how full the window is (0 = unknown, no provider reports it)')}
            <div className="form-row">
              <div>
                {fc('Temperature', <TextInput name="temperature" type="number" step={0.1} min={0} max={2} value={temperature} onChange={(e: React.ChangeEvent<HTMLInputElement>) => setTemperature(e.target.value)} block />)}
              </div>
              <div>
                {fc('Top-p', <TextInput name="top_p" type="number" step={0.05} min={0} max={1} value={topP} onChange={(e: React.ChangeEvent<HTMLInputElement>) => setTopP(e.target.value)} block />)}
              </div>
              <div>
                {fc('Max tokens', <TextInput name="max_tokens" type="number" step={1} min={1} value={maxTokens} onChange={(e: React.ChangeEvent<HTMLInputElement>) => setMaxTokens(e.target.value)} block />)}
              </div>
            </div>
            {/* Anthropic only; a stored budget mode stays visible on any backend,
                so switching provider never hides a value the form would save. */}
            {(meta.type === 'anthropic' || form.thinking_mode) && seg('Thinking mode', form.thinking_mode || '',
              THINKING_MODES, v => set('thinking_mode', v),
              'How the effort is sent: adaptive thinking for current models, a token budget for Claude Haiku 4.5 and older', { narrow: 'dropdown' })}
            {(meta.type === 'anthropic' || form.thinking_binding === false) && (
              <CheckboxRow label="Drop thinking the API can no longer verify" checked={form.thinking_binding !== false} onChange={v => set('thinking_binding', v)}
                description="Sent with an effort, under a beta header; turn off for an endpoint that rejects it." />
            )}
            <div data-field="extra_body">
              <JsonField label="Extra body (JSON)" value={extraBody} onChange={setExtraBody} placeholder='{"enable_thinking": true, "thinking_budget": 1024}' caption="Provider-specific parameters injected into every API request" />
            </div>
            {Object.keys(preservedMs).length > 0 && (
              <span className="FormControl-caption">
                Set via API, preserved on save: {Object.keys(preservedMs).sort().join(', ')}
              </span>
            )}
          </AgentOptionSection>

          <AgentOptionSection title="History & compaction" summary={!form.compaction_enabled && !summaryMode
            ? <span className="agent-setting-warning">Reset and hybrid require compaction</span> : historySummary || 'Full history'}>
            {fc('History limit', <TextInput name="history_limit" block type="number" min={0} value={form.history_limit} placeholder="0" onChange={(e: React.ChangeEvent<HTMLInputElement>) => set('history_limit', e.target.value)} />, 'Max recent session items loaded per turn (0 = full history)')}
            <CheckboxRow label="Enable compaction" checked={form.compaction_enabled || false} onChange={v => set('compaction_enabled', v)}
              description="Summarize old messages when history grows large (provider-agnostic)" />
            <div className="agent-dependent-options">
              {(form.compaction_enabled || !summaryMode) &&
                fc('Mode', <Select name="compaction_mode" block value={form.compaction_mode || ''} onChange={(e: React.ChangeEvent<HTMLSelectElement>) => set('compaction_mode', e.target.value)}>
                  <Select.Option value="">Summary — fold older history into a summary</Select.Option>
                  <Select.Option value="reset">Reset — start over with the session memory; the model may call new_context</Select.Option>
                  <Select.Option value="hybrid">Hybrid — reset, carrying a short recap as well</Select.Option>
                </Select>, 'Reset and hybrid turn on the memory and history tools for the agent')}
              {(form.compaction_enabled || failed?.key === 'compaction_threshold_tokens') &&
                fc('Threshold (tokens)', <TextInput name="compaction_threshold_tokens" block type="number" min={0} value={form.compaction_threshold_tokens} placeholder="0" onChange={(e: React.ChangeEvent<HTMLInputElement>) => set('compaction_threshold_tokens', e.target.value)} />, 'Token count that triggers a pass (0 = default 50000); sized from real usage, byte-estimated where unmeasured')}
              {((form.compaction_enabled && summaryMode) || failed?.key === 'compaction_window') &&
                fc('Window size', <TextInput name="compaction_window" block type="number" min={0} value={form.compaction_window} placeholder="0" onChange={(e: React.ChangeEvent<HTMLInputElement>) => set('compaction_window', e.target.value)} />, 'Recent items to keep intact (0 = default 10)')}
              {form.compaction_enabled && form.compaction_mode !== 'reset' && fc('Summary model', <TextInput value={form.compaction_model || ''} onChange={(e: React.ChangeEvent<HTMLInputElement>) => set('compaction_model', e.target.value)} placeholder="e.g. gpt-4.1-mini" block />, form.compaction_mode === 'hybrid' ? "Model that writes the short recap a reset carries (empty = the agent's model)" : "Model that writes the history summaries (empty = the agent's model)")}
              {form.compaction_enabled && summaryMode && fc('Summary prompt', <Textarea value={form.compaction_prompt || ''} onChange={(e: React.ChangeEvent<HTMLTextAreaElement>) => set('compaction_prompt', e.target.value)} rows={8} placeholder="Custom summarization instructions (leave empty for default)" block className="textarea-grow" style={{ fontFamily: 'var(--fontStack-monospace)' }} />)}
            </div>
          </AgentOptionSection>

          <AgentOptionSection title="Run limits & tool behavior" summary={summary(turnLimit || 'Unlimited turns', customBehavior && 'Customized')}>
            <div className="form-row">
              {fc('Max turns', <TextInput name="max_turns" block type="number" min={0} value={form.max_turns} placeholder="Unlimited" onChange={e => set('max_turns', e.target.value)} />, 'Leave blank or enter 0 for unlimited turns.')}
              {fc('Max tool concurrency', <TextInput name="max_tool_concurrency" block type="number" min={0} value={form.max_tool_concurrency} placeholder="0" onChange={(e: React.ChangeEvent<HTMLInputElement>) => set('max_tool_concurrency', e.target.value)} />, '0 = unlimited')}
            </div>
            {fc('Stop at tools', <TokenListInput ariaLabel="Stop at tools" placeholder="tool1, tool2"
              values={(form.stop_at_tools || '').split(',').map(s => s.trim()).filter(Boolean)}
              onChange={vals => set('stop_at_tools', vals.join(','))} />, 'End the run after a turn that calls any of these; empty = run until the model stops')}
            {/* Older configs spell the default out ("return_to_model" or its
                alias); it is the default now, so those read as the unset button. */}
            {seg('Tool not found behavior', missingToolMode, MISSING_TOOL_MODES, v => set('tool_not_found_behavior', v),
              'What happens when the model calls a tool it does not have — a name it invented, or a handoff plan mode hides', { narrow: 'dropdown' })}
            {seg('Tool loop', form.tool_loop || '', TOOL_LOOP_MODES, v => set('tool_loop', v),
              'When calls repeat the same result or keep failing to run: warn the model, then let it answer without tools', { narrow: 'dropdown' })}
            {seg('Reasoning item ID policy', form.reasoning_item_id_policy || '', REASONING_ID_POLICIES, v => set('reasoning_item_id_policy', v),
              'Whether reasoning-item ids are kept when prior items are re-sent to the model on later turns', { narrow: 'dropdown' })}
            <CheckboxRow label="Reset tool choice after use" checked={form.tool_choice_reset !== false} onChange={v => set('tool_choice_reset', v)}
              description="Clears a pinned tool_choice once a tool has run (the loop guard); off keeps it across turns." />
          </AgentOptionSection>

          <AgentOptionSection title="Retries & fallbacks" summary={missingFallback
            ? <span className="agent-setting-warning">Saving removes an unavailable fallback</span> : retrySummary || 'Off'}>
            <CheckboxRow label="Enable retry" checked={form.retry_enabled || false} onChange={v => set('retry_enabled', v)}
              description="Retry transient model failures with backoff." />
            {(form.retry_enabled || failed?.key === 'retry_policy') &&
              <div data-field="retry_policy" className="agent-dependent-options">
                <JsonField label="Retry policy (JSON)" value={form.retry_policy || ''} onChange={v => set('retry_policy', v)} placeholder='{"max_attempts":3,"base_delay_ms":500,"max_delay_ms":30000,"multiplier":2}' caption="Leave empty for default timing and attempt limits." />
              </div>}
            <FormControl>
              <FormControl.Label>Fallback models</FormControl.Label>
              <Stack gap="condensed">
                {fallbacks.map((e, i) => {
                  const { providerId, unreachable } = resolveFallbackEntry(e, visibleProviders);
                  return (
                    <div key={i} className="form-row">
                      <Select value={providerId} disabled={unreachable} aria-label={`Fallback ${i + 1} endpoint`} block
                        onChange={ev => setFallback(i, { provider_id: ev.target.value })}>
                        <Select.Option value="">{unreachable ? `No endpoint for ${e.provider_type || 'openai'} ${e.base_url || ''}`.trim() : 'Select an endpoint…'}</Select.Option>
                        {visibleProviders.map(p => <Select.Option key={p.id} value={p.id}>{p.name}</Select.Option>)}
                      </Select>
                      <TextInput value={e.model || ''} disabled={unreachable} aria-label={`Fallback ${i + 1} model`} placeholder="Model (empty = this agent's)" block
                        onChange={(ev: React.ChangeEvent<HTMLInputElement>) => setFallback(i, { model: ev.target.value })} />
                      <IconButton className="form-row-action" icon={XIcon} variant="invisible" aria-label={`Remove fallback ${i + 1}`}
                        onClick={() => set('fallback_models', fallbacks.filter((_, j) => j !== i))} />
                    </div>
                  );
                })}
                <div>
                  <Button size="small" onClick={() => set('fallback_models', [...fallbacks, { provider_id: '' }])}>Add fallback</Button>
                </div>
              </Stack>
              <FormControl.Caption>Tried in order when the endpoint fails. An entry no Providers endpoint matches cannot run and is dropped on save.</FormControl.Caption>
            </FormControl>
          </AgentOptionSection>

          <AgentOptionSection title="Guardrails & output" summary={outputSummary || 'Plain text'}
            onExpand={() => setShowGuardrails(true)}>
            {showGuardrails && <GuardrailChoices value={form.guardrails || ''} onChange={v => set('guardrails', v)} />}
            <details className="agent-json" data-field="guardrails">
              <summary>Edit guardrails as JSON</summary>
              <JsonField label="Guardrails (JSON)" value={form.guardrails || ''} onChange={v => set('guardrails', v)}
                placeholder='["content_filter","max_output_length"]' caption="Enter an array of guardrail names. Each name applies to all its configured stages." />
            </details>
            <div data-field="output_schema">
              <JsonField label="Output schema (JSON Schema)" value={form.output_schema || ''} onChange={v => set('output_schema', v)} placeholder='{"type":"object","properties":{...},"required":[...]}' caption="Structured output JSON Schema — leave empty for plain text" multiline rows={3} />
            </div>
            <div data-field="error_handlers">
              <JsonField label="Error handlers (JSON)" value={form.error_handlers || ''} onChange={v => set('error_handlers', v)} placeholder='{"max_turns":{"final_output":"Ran out of turns — please narrow the request."},"invalid_final_output":{"final_output":{...}}}' caption="Per error kind (max_turns, model_refusal, invalid_final_output): a final output the run completes with instead of failing." multiline rows={3} />
            </div>
          </AgentOptionSection>
        </SettingsGroup>
      </div>

    </Stack>
  );

  return (
    <SettingsForm draft={{
      form, reasoningEffort, serviceTier, temperature, topP, maxTokens, extraBody,
      handoffs: [...selectedHandoffs].sort(), tools: [...selectedMcp].sort(),
      skills: defaultSkills ? null : selectedSkills && [...selectedSkills].sort(),
    }}>
      {fields}
      <FormActions saveLabel={initial?.id ? 'Save changes' : 'Create agent'}
        saving={saving}
        onSave={() => {
          const ms: Record<string, unknown> = { ...preservedMs };
          const reasoning: Record<string, unknown> = { ...(initMs.reasoning as Record<string, unknown> | undefined) };
          if (reasoningEffort) reasoning.effort = reasoningEffort; else delete reasoning.effort;
          if (Object.keys(reasoning).length > 0) ms.reasoning = reasoning;
          if (serviceTier) ms.service_tier = serviceTier;
          for (const [label, raw, key] of [['Temperature', temperature, 'temperature'], ['Top-p', topP, 'top_p'], ['Max tokens', maxTokens, 'max_tokens']] as const) {
            if (raw.trim() === '') continue;
            const n = Number(raw);
            if (Number.isNaN(n)) { invalid(key, label + ' is not a number — fix or clear it before saving'); return; }
            ms[key] = n;
          }
          if (extraBody.trim()) {
            // Block the save on malformed JSON — silently dropping the field
            // would lose the user's input without any feedback.
            try { ms.extra_body = JSON.parse(extraBody); }
            catch { invalid('extra_body', 'Extra body is not valid JSON — fix or clear it before saving'); return; }
          }
          for (const [key, label] of [
            ['retry_policy', 'Retry policy'], ['guardrails', 'Guardrails'],
            ['output_schema', 'Output schema'], ['error_handlers', 'Error handlers'],
          ] as const) {
            if (!form[key]) continue;
            try { JSON.parse(form[key]); }
            catch { invalid(key, label + ' is not valid JSON — fix or clear it before saving'); return; }
          }
          if (!form.compaction_enabled && !summaryMode) {
            invalid('compaction_mode', 'Enable compaction or choose Summary to turn it off.');
            return;
          }
          const model_settings = Object.keys(ms).length > 0 ? JSON.stringify(ms) : '';
          const fallback_models = fallbacks
            .map(e => ({ provider_id: fallbackProviderId(e), model: e.model || undefined }))
            .filter(e => e.provider_id);
          const numbers: Partial<Record<NumericField, number>> = {};
          for (const [k, label] of Object.entries(NUMERIC_FIELDS) as [NumericField, string][]) {
            try { numbers[k] = parseWholeNumber(form[k], label); }
            catch (e) { invalid(k, (e as Error).message); return; }
          }
          // Dangling ids leave the saved row; what the editor cannot show it
          // does not write back.
          const tools = selectedMcp.filter(id => !danglingMcp.includes(id));
          const skillIds = effectiveSkills.filter(id => !danglingSkills.includes(id));
          const flatPayload = { ...form, ...numbers, fallback_models, handoffs: selectedHandoffs, tools, skills: skillIds, model_settings };
          onSave(nestConfig(flatPayload) as unknown as AgentFormData & AgentLists);
        }}
        onCancel={onCancel}
        onDelete={onDelete}
      />
    </SettingsForm>
  );
}

export function AgentConfigPanel() {
  const { me } = useMe();
  const isAdmin = me?.role === 'admin';
  const rowEditable = (a: Agent) => canEditRow(isAdmin, me?.id, a);
  const { items: agents, loading, error, adding, editing, startAdd, startEdit, cancel, save, saving, remove, reload } =
    useCrud<Agent, AgentFormData & AgentLists>(api.agents, 'agents');
  const [query, setQuery] = useState('');
  const scopeFilter = useScopeFilter();
  const transfer = useTransfer({ kindLabel: 'Agents', setOwner: api.agents.setOwner, onDone: reload });
  // Fork seeds the CREATE form from a row — nothing is written until Save.
  // Clear the seed when opening a blank form.
  const [forkOf, setForkOf] = useState<Agent | null>(null);
  const startFork = (a: Agent) => { setForkOf(a); startAdd(); };
  const startBlankAdd = () => { setForkOf(null); startAdd(); };
  const [requestedProvider] = useAgentSetup();
  React.useEffect(() => {
    if (requestedProvider && !adding && !editing) {
      setForkOf(null);
      startAdd();
    }
  }, [requestedProvider, adding, editing, startAdd]);
  const { data: mcpServers } = useApi<McpServer[]>(() => api.mcpServers.list() as Promise<McpServer[]>, [], 'mcp-servers');
  const { data: skills } = useApi<Skill[]>(() => api.skills.list() as Promise<Skill[]>, [], 'skills');
  const { data: providerTypes } = useApi<ProviderTypeInfo[]>(() => api.providerTypes.list() as Promise<ProviderTypeInfo[]>, [], 'provider-types');
  const { data: providers } = useApi<ProviderRef[]>(() => api.providers.list() as Promise<ProviderRef[]>, [], 'providers');
  const providerNames = new Map(providers?.map(p => [p.id, p.name]));
  const providerName = (a: Agent) => providerNames.get(a.provider_id ?? '') || 'No endpoint';
  const rows = filterRows(agents, { mine: !!scopeFilter?.mine, meId: me?.id, query },
    a => [a.name, a.description, a.model || 'No model', providerName(a)].join(' '));

  // The key remounts the form when the seed changes; the fork seed drops the id,
  // sheds scope/owner (the copy lands private, the caller's) and suffixes the name.
  const forkSeed = () => {
    const { id: _id, scope: _scope, owner_id: _owner, ...rest } = forkOf!;
    return { ...rest, name: forkOf!.name + '-fork' };
  };
  const form = adding ? <AgentForm key={forkOf ? 'fork-' + forkOf.id : 'blank'} saving={saving}
      initial={forkOf ? forkSeed() : undefined}
      onSave={save} onCancel={cancel} mcpServers={mcpServers ?? undefined} skills={skills ?? undefined} allAgents={agents} providerTypes={providerTypes ?? undefined} providers={providers ?? undefined} />
    : editing ? <AgentForm saving={saving} initial={editing} onSave={save} onCancel={cancel} onDelete={async () => { if (await remove(editing.id, editing.name)) cancel(); }} mcpServers={mcpServers ?? undefined} skills={skills ?? undefined} allAgents={agents} providerTypes={providerTypes ?? undefined} providers={providers ?? undefined} />
    : null;

  const readOnly = !!editing && !rowEditable(editing);
  const title = adding ? 'New agent' : readOnly ? 'Agent details' : editing ? 'Edit agent' : 'Agents';
  return (
    <ReadOnlyContext value={readOnly}>
      <CrudPanel title={title} onAdd={startBlankAdd} onCancel={cancel} form={form} loading={loading} error={error} onRetry={reload} isEmpty={rows.length === 0}
        search={{ value: query, onChange: setQuery, placeholder: 'Search agents' }}
        onDelete={editing && canDeleteRow(isAdmin, me?.id, editing)
          ? async () => { if (await remove(editing.id, editing.name)) cancel(); } : null}
        {...listEmpty({ noun: 'agents', addLabel: 'New agent', total: agents.length, query, mine: !!scopeFilter?.mine, hint: 'Choose a provider and model, then give your agent instructions.' })}
        table={{
          rows,
          nameHeader: 'Agent',
          leading: a => <AgentAvatar name={a.name} avatar={a.avatar} size={32} />,
          name: a => <ResourceName title={a.name} onOpen={() => startEdit(a)} badges={<ScopeBadge row={a} meId={me?.id} />} />,
          details: [
            { header: 'Model', width: '30%', renderCell: a => a.model || 'No model' },
            { header: 'Provider', width: '21%', renderCell: providerName },
          ],
          actions: a => (
            <RowActionsMenu name={a.name} editReadOnly={!rowEditable(a)} onEdit={() => startEdit(a)}
              firstAction={<ActionList.Item onSelect={() => startFork(a)}>{a.scope === 'global' ? 'Make a copy' : 'Fork'}</ActionList.Item>}
              onTransfer={isAdmin ? () => transfer.start(a) : undefined}
              scope={{ row: a, setScope: api.agents.setScope, canPromote: isAdmin, canDemote: canDemoteRow(isAdmin, me?.id, a), onDone: reload }} />
          ),
        }} />
      {transfer.dialog}
    </ReadOnlyContext>
  );
}

export default AgentConfigPanel;

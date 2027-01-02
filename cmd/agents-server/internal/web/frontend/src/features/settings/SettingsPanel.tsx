import { useState, useCallback, useEffect, useRef, type ChangeEvent, type ReactNode } from 'react';
import { ActionList, Select, Button, TextInput, Textarea, FormControl, Heading, Stack, PageHeader, Label, Flash, useConfirm } from '@primer/react';
import { LoadError } from '@/components/LoadError';
import { InlineMeta } from '@/components/InlineMeta';
import { ResourceRow } from '@/components/ResourceRow';
import { SecretInput } from '@/components/SecretInput';
import { SplitButton } from '@/components/SplitButton';
import { ToggleRow } from '@/components/ToggleRow';
import { CheckboxRow } from '@/components/CheckboxRow';
import { useReviewerTarget } from './AgentSetup';
import { openSettingsTab } from './settingsLink';
import { DecisionEvaluation } from './DecisionEvaluation';
import { SettingsGroup } from '@/features/settings/SettingsGroup';
import { UnsavedForm } from '@/components/UnsavedForm';
import { useReadOnly } from '@/lib/access';
import { api } from '@/lib/api';
import { SECRET_MASK } from '@/lib/binding';
import { useApi } from '@/lib/hooks';
import { isIMTab, readHash } from '@/lib/route';
import { toast } from '@/lib/toast';
import { UNSEALED_TEXT, useServerInfo } from '@/features/settings/serverInfo';
import './settings.css';
import './server-settings.css';

// A stored row. `unknown` marks a key the server's registry no longer defines
// — listed so it can be deleted, since nothing else would ever show it.
interface Setting { revision: string; key: string; value: string; unknown?: boolean }

// One entry of the server's settings registry (GET /setting-defs). The panel
// renders from this, so adding a global setting is a Go change alone.
interface SettingDef {
  key: string;
  kind: 'string' | 'text' | 'secret' | 'int' | 'bool';
  group: string;
  label: string;
  description?: string;
  placeholder?: string;
  default?: string;
  min?: number;
  max?: number;
}

const GROUP_TITLES: Record<string, string> = {
  prompt: 'Shared instructions',
  system_agents: 'System Agents',
  tracing: 'Privacy and tracing',
  limits: 'Run limits',
  im: 'IM',
};

// The summary and a member's policy list both describe saved values. Keep an
// empty field distinct from zero, which explicitly disables several timers.
function effectiveValue(def: SettingDef, stored: string): string {
  const value = stored.trim() || def.default || '';
  if (def.kind === 'bool') return boolOf(def, stored) ? 'On' : 'Off';
  if (def.kind === 'int') return String(Number(/^[+-]?\d+$/.test(value) ? value : def.default || 0));
  if (def.kind === 'secret') return value ? 'Configured' : 'Not configured';
  return value;
}

function duration(minutes: number): string {
  return minutes % 60 === 0 ? `${minutes / 60} hr` : `${minutes} min`;
}

function groupSummary(group: string, values: Record<string, string>): ReactNode {
  switch (group) {
    case 'system_agents': {
      const tasks = Object.values(values);
      return `${tasks.filter(v => v && v !== 'off').length} of ${tasks.length} enabled`;
    }
    case 'prompt':
      return values.system_prompt ? 'Applied unless an agent opts out' : 'No shared instructions';
    case 'tracing': {
      const days = Number(values.trace_retention_days);
      const payload = Number(values.trace_payload_retention_days);
      return <InlineMeta mode="stack">
        {values.trace_include_sensitive_data === 'On' ? 'New traces include prompts, replies and tool arguments' : 'New traces show timing and usage only'}
        {days ? `Keep traces for ${days} day${days === 1 ? '' : 's'}` : 'Kept indefinitely'}
        {payload > 0 && `Clear payloads after ${payload} idle day${payload === 1 ? '' : 's'}`}
        {values.log_sensitive_data === 'On' && <span><Label variant="attention">Sensitive debug logs on</Label></span>}
      </InlineMeta>;
    }
    case 'im': {
      const limit = values.im_relay_limit;
      return [
        values.im_pause_proactive === 'On' ? <Label key="pause" variant="attention">Paused</Label> : 'Active',
        limit === '0' ? 'Relays off' : limit + (limit === '1' ? ' relay' : ' relays'),
      ];
    }
    case 'limits': {
      const timeout = Number(values.approval_ttl_minutes);
      const idle = Number(values.sandbox_idle_minutes);
      return [
        timeout ? `Approval timeout ${duration(timeout)}` : 'No approval timeout',
        `${values.max_tasks_per_session} task${values.max_tasks_per_session === '1' ? '' : 's'} per session`,
        idle ? `Idle stop after ${duration(idle)}` : 'Idle stop off',
      ];
    }
    default:
      return null;
  }
}

const ZERO_LABELS: Record<string, string> = {
  trace_retention_days: 'Kept indefinitely',
  trace_payload_retention_days: 'Same as traces',
  approval_ttl_minutes: 'No timeout',
  task_session_retention_days: 'Kept indefinitely',
  sandbox_idle_minutes: 'Off',
  im_relay_limit: 'Relays off',
};

function PolicyList({ defs, values }: { defs: SettingDef[]; values: Record<string, string> }) {
  return (
    <dl className="server-policies">
      {defs.map(def => {
        const value = values[def.key];
        return (
          <div key={def.key} className={def.kind === 'text' ? 'server-policy-text' : undefined}>
            <dt>{def.label}</dt>
            <dd>{value === '0' ? ZERO_LABELS[def.key] ?? value : value || 'Not set'}</dd>
          </div>
        );
      })}
    </dl>
  );
}

export function SettingsPanel() {
  const [openIM] = useState(() => {
    const { hub, settings } = readHash();
    return isIMTab(hub) && settings === 'general';
  });
  const readOnly = useReadOnly();
  const confirm = useConfirm();
  const { data: defs, error: defsError, reload: retryDefs } = useApi<SettingDef[]>(() => api.settings.defs(), [], 'settings:defs');
  const { data: settings, reload, error: settingsError } = useApi<Setting[]>(() => api.settings.list(), [], 'settings');
  const [saving, setSaving] = useState<Record<string, boolean>>({});

  const getValue = useCallback((key: string): string => {
    return settings?.find(s => s.key === key)?.value ?? '';
  }, [settings]);

  const handleSave = async (key: string, value: string) => {
    if (value === 'true' && (key === 'trace_include_sensitive_data' || key === 'log_sensitive_data')) {
      const tracing = key === 'trace_include_sensitive_data';
      if (!await confirm({
        title: tracing ? 'Record sensitive data in traces?' : 'Record sensitive data in debug logs?',
        content: `Prompts, tool arguments and model outputs from all users on this server may be recorded in ${tracing ? 'new traces' : 'debug logs'}.`,
        confirmButtonContent: 'Enable',
        confirmButtonType: 'danger',
      })) return;
    }
    if (key === 'im_pause_proactive' && value === 'true' && !await confirm({
      title: 'Pause automatic replies and schedules for all Slack bots?',
      content: 'This stops automatic replies, including thread follow-ups, and skips schedules. Affected runs and tasks are asked to stop. Pending approvals close and unsent messages are dropped. In-flight posts may arrive. Mentions and DMs still work.',
      confirmButtonContent: 'Pause', confirmButtonType: 'danger',
    })) return;
    setSaving(prev => ({ ...prev, [key]: true }));
    try {
      const original = settings?.find(s => s.key === key);
      if (original) await api.settings.set(key, value, original);
      else await api.settings.create(key, value);
      await reload();
    } catch (e) {
      // A rejected value now carries the server's reason ("… must be at most 32").
      toast.error((e as Error).message);
    } finally {
      setSaving(prev => ({ ...prev, [key]: false }));
    }
  };

  // Confirms like every other delete (invariant 41).
  const handleDelete = async (key: string) => {
    const original = settings?.find(s => s.key === key);
    if (!original) return;
    if (!(await confirm({
      title: `Delete “${key}”?`,
      content: 'The stored value is removed. Nothing reads it, so nothing else changes.',
      confirmButtonContent: 'Delete',
      confirmButtonType: 'danger',
    }))) return;
    try {
      await api.settings.delete(key, original);
      reload();
    } catch (e) {
      toast.error((e as Error).message);
    }
  };

  const errors = <>
    {defsError && <LoadError what="setting definitions" error={defsError} onRetry={retryDefs} />}
    {settingsError && <LoadError what="server settings" error={settingsError} onRetry={reload} />}
  </>;
  const rows = (definitions: SettingDef[], agents?: SystemAgents) => definitions.map(def => (
    <SettingRow key={def.key + ':' + (settings?.find(s => s.key === def.key)?.revision ?? 'new')} def={def} value={getValue(def.key)} agents={agents}
      saving={saving[def.key]} onSave={v => handleSave(def.key, v)} />
  ));

  // Preserve registry order and newly registered fields, bringing debug
  // logging together with the separate trace capture policy.
  const groups = new Map<string, SettingDef[]>();
  for (const def of defs || []) {
    const name = def.group === 'logging' ? 'tracing' : def.group;
    if (!groups.has(name)) groups.set(name, []);
    groups.get(name)!.push(def);
  }
  const unknown = (settings || []).filter(s => s.unknown);
  return (
    <Stack gap="normal" className="settings-form">
      <PageHeader>
        <PageHeader.TitleArea>
          <PageHeader.Title>Server settings</PageHeader.Title>
        </PageHeader.TitleArea>
        <PageHeader.Description>
          {readOnly ? 'Admins manage these policies for everyone on this server.' : 'Changes apply to everyone on this server.'}
        </PageHeader.Description>
      </PageHeader>
      {errors}
      {settings && <div className="Box settings-groups">
        {[...groups].map(([name, fields]) => {
          if (name === 'storage') {
            return <StorageGroup key={name} defs={fields} getValue={getValue} onSaved={reload} disabled={!!settingsError} />;
          }
          const values = Object.fromEntries(fields.map(d => [d.key, effectiveValue(d, getValue(d.key))]));
          return (
            <SettingsGroup key={name} title={GROUP_TITLES[name] || name} summary={groupSummary(name, values)}
              defaultOpen={name === 'im' && openIM}>
              {name === 'system_agents'
                ? <SystemAgentFields defs={fields} values={values} disabled={!!settingsError} rows={rows} />
                : readOnly ? <PolicyList defs={fields} values={values} /> : (
                  <fieldset className="readonly-form server-fields" disabled={!!settingsError}>{rows(fields)}</fieldset>
                )}
            </SettingsGroup>
          );
        })}
      </div>}
      <ServerSection />
      {unknown.length > 0 && <UnknownSection rows={unknown} onDelete={readOnly ? null : handleDelete} />}
    </Stack>
  );
}

type SystemAgents = Awaited<ReturnType<typeof api.agents.list>>;
const isReview = (key: string) => key === 'system_guardrail_agent' || key === 'system_command_review_agent';

function SystemAgentFields({ defs, values, disabled, rows }: {
  defs: SettingDef[];
  values: Record<string, string>;
  disabled: boolean;
  rows: (defs: SettingDef[], agents: SystemAgents) => ReactNode;
}) {
  const readOnly = useReadOnly();
  const { data, error, reload } = useApi(api.agents.list, [], 'agents');
  const agents = (data ?? []).filter(a => a.scope === 'global' && a.provider_id && a.model);
  const [target, clearTarget] = useReviewerTarget();
  const panel = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!target || !panel.current) return;
    const group = panel.current.closest('details');
    if (!group) return;
    group.open = true;
    const field = panel.current.querySelector<HTMLElement>(`select[name="${target}"]`) ?? group.querySelector('summary');
    field?.focus();
    field?.scrollIntoView?.({ block: 'center' });
    clearTarget('');
  }, [target, clearTarget]);

  const display = (value: string) => {
    if (value === 'off') return 'Off';
    if (value === 'current') return 'Current agent’s primary model';
    return agents.find(a => a.id === value)?.name ?? 'Unavailable agent';
  };
  const sessionKeys = ['system_title_agent', 'system_summary_agent', 'system_memory_agent'];
  const sessions = defs.filter(d => !isReview(d.key)).sort((a, b) => sessionKeys.indexOf(a.key) - sessionKeys.indexOf(b.key));
  const reviews = defs.filter(d => isReview(d.key));
  function section(title: string, fields: SettingDef[]) {
    if (!fields.length) return null;
    return <section>
      <h3 className="system-agent-heading">{title}</h3>
      {readOnly
        ? <PolicyList defs={fields} values={Object.fromEntries(fields.map(d => [d.key, display(values[d.key])]))} />
        : <fieldset className="readonly-form server-fields" disabled={disabled}>{rows(fields, agents)}</fieldset>}
    </section>;
  }
  return <div className="system-agent-fields" ref={panel}>
    {error && <LoadError what="agents" error={error} onRetry={reload} />}
    {section('Session management', sessions)}
    {section('Review', reviews)}
    {!readOnly && data && !error && !agents.some(a => !a.behavior?.purpose) && (
      <div className="system-agent-setup">
        <span>{agents.length ? 'Session tasks need a general agent.' : 'No global agents available.'} Make both the provider and agent global under active admin accounts.</span>
        <Button size="small" onClick={() => openSettingsTab('agents')}>Manage agents</Button>
      </div>
    )}
    {!readOnly && !!agents.length && <div className="settings-groups"><DecisionEvaluation /></div>}
  </div>;
}

interface SettingRowProps {
  agents?: SystemAgents;
  def: SettingDef;
  value: string;
  saving?: boolean;
  onSave: (value: string) => Promise<void>;
}

function SettingRow({ def, value, saving, onSave, agents }: SettingRowProps) {
  const [draft, setDraft] = useState(value);
  const changed = draft !== value;
  useEffect(() => { setDraft(value); }, [value]);

  // Keep the stored value until confirmation and the write have succeeded.
  if (def.kind === 'bool') {
    return <ToggleRow label={def.label} description={def.description} checked={boolOf(def, value)}
      loading={saving} onChange={on => void onSave(String(on))} />;
  }
  const caption = agents ? def.description : settingCaption(def);
  // The row stays mounted after its Save, so the draft against the stored
  // value is its dirty flag, not the edits since mount.
  return (
    <UnsavedForm dirty={changed}>
      <FormControl className={def.kind === 'int' ? 'server-setting server-setting-number' : 'server-setting'}>
        <FormControl.Label>{def.label}</FormControl.Label>
        {caption && <FormControl.Caption>{caption}</FormControl.Caption>}
        {agents ? systemAgentInput(def, draft, setDraft, agents) : settingInput(def, draft, setDraft)}
        {changed && (
          <Button onClick={() => onSave(draft)} aria-label={`Save ${def.label}`} disabled={saving} variant="primary">
            {saving ? 'Saving…' : 'Save'}
          </Button>
        )}
      </FormControl>
    </UnsavedForm>
  );
}

// Unset reads as the registered default (Reader.Bool): the switch shows the
// default side until a value is stored.
function boolOf(def: SettingDef, draft: string) {
  const value = draft.trim();
  if (/^(1|t|true)$/i.test(value)) return true;
  if (/^(0|f|false)$/i.test(value)) return false;
  return def.default === 'true';
}

// The default goes in the caption, not a placeholder: it is what the server
// applies when the box is empty. A switch needs none; it shows the default side.
function settingCaption(def: SettingDef): string {
  return [def.description, def.default ? `Default: ${def.default}.` : null].filter(Boolean).join(' ');
}

// Keep the actual Primer input a direct child of FormControl for label and caption wiring.
function settingInput(def: SettingDef, draft: string, setDraft: (v: string) => void) {
  switch (def.kind) {
    case 'text':
      // Grows with its content (to a cap) so a long prompt never becomes a
      // scroll trap inside the page.
      return (
        <Textarea
          value={draft}
          onChange={(e: ChangeEvent<HTMLTextAreaElement>) => setDraft(e.target.value)}
          rows={4}
          placeholder={def.placeholder}
          block
          className="textarea-grow textarea-rows-4"
          style={{ fontFamily: 'var(--fontStack-monospace)' }}
        />
      );
    case 'int':
      return (
        <TextInput
          type="number"
          value={draft}
          // A whole-number setting never goes negative and `min: 0` is omitted
          // from the JSON, so the floor is 0 unless a def raises it.
          min={def.min ?? 0}
          max={def.max}
          onChange={(e: ChangeEvent<HTMLInputElement>) => setDraft(e.target.value)}
          placeholder={def.placeholder || def.default}
          block
        />
      );
    case 'secret':
      return (
        <SecretInput
          value={draft}
          onChange={(e: ChangeEvent<HTMLInputElement>) => setDraft(e.target.value)}
          placeholder={`${SECRET_MASK} keeps the stored value`}
          block
        />
      );
    default:
      return (
        <TextInput
          value={draft}
          onChange={(e: ChangeEvent<HTMLInputElement>) => setDraft(e.target.value)}
          placeholder={def.placeholder}
          block
        />
      );
  }
}

// The storage-section keys mapped to the group endpoint's field names: the
// section saves as one FORM, never as per-key rows (invariant 58).
const STORAGE_FIELDS: Record<string, string> = {
  s3_endpoint: 'endpoint',
  s3_region: 'region',
  s3_bucket: 'bucket',
  s3_access_key_id: 'access_key_id',
  s3_secret_access_key: 'secret_access_key',
  s3_public_base_url: 'public_base_url',
  s3_path_style: 'path_style',
};

interface StorageProps {
  disabled: boolean;
  defs: SettingDef[];
  getValue: (key: string) => string;
  onSaved: () => void;
}

// The server withholds the storage keys from members. Ask for the capability
// itself, including after a save, instead of inferring it from the fields.
function StorageGroup({ defs, onSaved, disabled }: StorageProps) {
  const readOnly = useReadOnly();
  const { data, error, reload } = useApi(() => api.attachments.config());
  const storage = useApi(() => readOnly ? Promise.resolve(null) : api.attachments.storage(), [readOnly]);
  const snapshot = storage.data;
  const status = error ? 'Status unavailable' : !data ? 'Checking…' :
    data.enabled ? 'Available to agents that accept images' : 'Not configured';
  return (
    <SettingsGroup title="Image uploads" summary={status}>
      {error && <LoadError what="image upload status" error={error} onRetry={reload} />}
      {readOnly ? (
        <div className="settings-card-note">
          {data?.enabled
            ? 'Anyone with a link to an uploaded image can view it.'
            : 'Image uploads require storage configured by an admin and an agent that accepts images.'}
        </div>
      ) : (
        storage.error ? <LoadError what="attachment storage" error={storage.error} onRetry={storage.reload} /> :
        snapshot && <fieldset className="readonly-form" disabled={disabled}>
          <StorageForm key={snapshot.revision} revision={snapshot.revision} defs={defs} getValue={key => String(Object.entries(snapshot).find(([field]) => field === STORAGE_FIELDS[key])?.[1] ?? '')}
            disabled={disabled} onSaved={() => { onSaved(); void reload(); void storage.reload(); }} />
        </fieldset>
      )}
    </SettingsGroup>
  );
}

const storageProgress = { save: 'Saving…', test: 'Testing…', clear: 'Clearing…' };

function StorageForm({ defs, getValue, onSaved, disabled, revision }: StorageProps & { revision: string }) {
  const confirm = useConfirm();
  const [draft, setDraft] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState<keyof typeof storageProgress | null>(null);
  const actionsDisabled = disabled || busy !== null;
  const stored = defs.map(d => getValue(d.key)).join('\u0000');
  useEffect(() => {
    const next: Record<string, string> = {};
    for (const d of defs) next[d.key] = getValue(d.key);
    setDraft(next);
    // Re-seed when the stored values change (initial load, save, clear).
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [stored]);

  // Dirty while the draft differs from what is stored (it re-seeds on save).
  const changed = defs.some(d => {
    const saved = getValue(d.key);
    const next = draft[d.key] ?? saved;
    return d.kind === 'bool' ? boolOf(d, next) !== boolOf(d, saved) : next !== saved;
  });

  const body = () => {
    const value = (key: string) => (draft[key] ?? getValue(key)).trim();
    const pathStyle = defs.find(d => d.key === 's3_path_style');
    return {
      endpoint: value('s3_endpoint'), region: value('s3_region'), bucket: value('s3_bucket'),
      access_key_id: value('s3_access_key_id'), secret_access_key: value('s3_secret_access_key'),
      public_base_url: value('s3_public_base_url'),
      path_style: pathStyle ? boolOf(pathStyle, value(pathStyle.key)) : value('s3_path_style') === 'true',
    };
  };

  const run = async (kind: keyof typeof storageProgress) => {
    setBusy(kind);
    try {
      if (kind === 'test') {
        await api.attachments.storageTest(body(), { revision });
        toast.success('Bucket verified — upload, anonymous read and delete all passed');
      } else {
        await api.attachments.storageSave(kind === 'clear' ? { action: 'clear' } : { ...body(), action: 'replace' }, { revision });
        toast.success(kind === 'clear' ? 'Attachment storage cleared — image input is off' : 'Attachment storage saved');
        onSaved();
      }
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(null);
    }
  };

  // Clearing empties the whole section at once: confirmed like every other
  // destructive action (invariant 41).
  const clear = async () => {
    if (!(await confirm({
      title: 'Clear attachment storage?',
      content: 'The bucket settings and its access keys are removed, and image input turns off.',
      confirmButtonContent: 'Clear',
      confirmButtonType: 'danger',
    }))) return;
    await run('clear');
  };

  return (
    <UnsavedForm className="server-storage" dirty={changed}>
    <Stack gap="normal">
      <div className="settings-card-note">Anyone with an image link can view it. Test checks bucket access. Save verifies the bucket and saves all attachment storage fields together.</div>
      {defs.map(def => def.kind === 'bool' ? (
        <CheckboxRow key={def.key} label={def.label} description={def.description}
          checked={boolOf(def, draft[def.key] ?? '')} onChange={on => setDraft(prev => ({ ...prev, [def.key]: String(on) }))} />
      ) : (
        <FormControl key={def.key}>
          <FormControl.Label>{def.label}</FormControl.Label>
          {def.description && <FormControl.Caption>{def.description}</FormControl.Caption>}
          {settingInput(def, draft[def.key] ?? '', v => setDraft(prev => ({ ...prev, [def.key]: v })))}
        </FormControl>
      ))}
      <Stack direction="horizontal" justify="end">
        <SplitButton label={busy ? storageProgress[busy] : 'Save'}
          onClick={() => run('save')} menuLabel="More image upload actions" disabled={actionsDisabled}>
          <ActionList.Item disabled={actionsDisabled} onSelect={() => run('test')}>Test</ActionList.Item>
          <ActionList.Divider />
          <ActionList.Item variant="danger" disabled={actionsDisabled} onSelect={clear}>Clear</ActionList.Item>
        </SplitButton>
      </Stack>
    </Stack>
    </UnsavedForm>
  );
}

// Rows the registry does not define (written before writes were validated, or
// left by a removed feature): shown, so a value nobody can see can still be cleared.
function UnknownSection({ rows, onDelete }: { rows: Setting[]; onDelete: ((key: string) => void) | null }) {
  return (
    <Stack gap="normal">
      <Stack gap="condensed">
        <Heading as="h3" variant="small">Unrecognized</Heading>
        <div className="settings-card-note">Stored keys this server does not define. Nothing reads them.</div>
      </Stack>
      <ul className="Box resource-list" aria-label="Unrecognized settings">
        {rows.map(r => (
          <ResourceRow key={r.key} title={r.key} badges={<Label variant="attention">unknown</Label>}
            sub={r.value} actions={onDelete && (
              <Button onClick={() => onDelete(r.key)} size="small" variant="danger" aria-label={`Delete ${r.key}`}>Delete</Button>
            )} />
        ))}
      </ul>
    </Stack>
  );
}

// Keep server facts and the credential warning visible with all groups closed.
function ServerSection() {
  const { data: info, error, reload } = useServerInfo();
  if (error) return <LoadError what="server information" error={error} onRetry={reload} />;
  if (!info) return null;
  const sealed = info.credentials_sealed;
  return (
    <Stack gap="condensed" className="server-metadata">
      <Heading as="h3" variant="small">Server information</Heading>
      {sealed === false && <Flash variant="warning">{UNSEALED_TEXT}</Flash>}
      <dl className="Box server-info">
        <div><dt>Version</dt><dd>{info.version}</dd></div>
        <div><dt>Timezone</dt><dd>{info.timezone || '—'}</dd></div>
        {sealed !== undefined && (
          <div>
            <dt>Credentials at rest</dt>
            <dd><Label variant={sealed ? 'success' : 'attention'}>{sealed ? 'Encrypted' : 'Unsealed'}</Label></dd>
          </div>
        )}
      </dl>
    </Stack>
  );
}

export default SettingsPanel;

function systemAgentInput(def: SettingDef, value: string, onChange: (v: string) => void, all: SystemAgents) {
  const agents = all.filter(a => !a.behavior?.purpose || isReview(def.key));
  const current = ['system_title_agent', 'system_summary_agent'].includes(def.key);
  return <Select name={def.key} value={value} onChange={e => onChange(e.target.value)} block>
    <Select.Option value="">{def.default === 'current' ? 'Use default (current agent)' : 'Use default (off)'}</Select.Option>
    <Select.Option value="off">{def.default === 'off' ? 'Keep off' : 'Off'}</Select.Option>
    {current && <Select.Option value="current">Current agent’s primary model</Select.Option>}
    {value && !['off', 'current'].includes(value) && !agents.some(a => a.id === value) &&
      <Select.Option value={value} disabled>Unavailable agent</Select.Option>}
    {agents.map(a => <Select.Option key={a.id} value={a.id!}>{a.name} · {a.behavior?.purpose === 'decision' && 'Decision · '}{a.model}</Select.Option>)}
  </Select>;
}

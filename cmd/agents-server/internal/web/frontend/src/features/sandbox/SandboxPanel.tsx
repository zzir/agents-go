import { useRef, useState } from 'react';
import { ActionList, Button, TextInput, Textarea, Label, Select, Stack } from '@primer/react';
import { Card } from '@primer/react/experimental';
import { AlertIcon, CloudIcon, ContainerIcon, LockIcon, ServerIcon } from '@primer/octicons-react';
import { SettingsGroup } from '@/features/settings/SettingsGroup';
import { SecretInput } from '@/components/SecretInput';
import { DetailList } from '@/components/DetailList';
import { SECRET_MASK } from '@/lib/binding';
import { CheckboxRow } from '@/components/CheckboxRow';
import { FormActions } from '@/components/FormActions';
import { SettingsForm } from '@/components/SettingsForm';
import { CrudPanel, RowActionsMenu } from '@/components/CrudPanel';
import { useReadOnly } from '@/lib/access';
import { CardValue, ResourceCard } from '@/components/ResourceCard';
import { api } from '@/lib/api';
import { listEmpty } from '@/features/settings/listEmpty';
import { searchRows } from '@/lib/listFilter';
import { BADGE } from '@/lib/badges';
import { usePanelSearch } from '@/lib/panelSearch';
import { useApi, useCrud } from '@/lib/hooks';
import { fc, focusField } from '@/lib/form';
import { JsonField } from '@/lib/JsonField';
import { headersToText, parseHeadersText } from '@/lib/headers';
import { toast } from '@/lib/toast';
import { parseOptionalPositive, parseOptionalPositiveDecimal } from '@/lib/numericField';
import '@/features/settings/settings.css';
import './sandbox.css';

// Workspaces freeze the sandbox's identity, but credentials and limits stay editable (invariant 45).

type SandboxType = 'docker' | 'e2b';

interface SandboxRow {
  id: string;
  name: string;
  type: string;
  config: Record<string, unknown>;
  // A type-agnostic top-level field (NOT inside config): appended to the agent
  // instructions of any session working on this sandbox.
  prompt?: string;
  // Row version from the server; sent back on save so an edit made on a
  // stale form is refused (409) instead of overwriting a concurrent update.
  revision?: number;
}

interface TestResult {
  ok: boolean;
  detail?: string;
}

interface PackedForm {
  name: string;
  type: string;
  config?: Record<string, unknown>;
  prompt?: string;
  revision?: number;
}

interface DockerShape {
  host?: string;
  ssh_key_file?: string;
  ssh_password?: string;
  ssh_use_agent?: boolean;
  ssh_known_hosts?: string;
  ssh_insecure_host_key?: boolean;
  image?: string;
  runtime?: string;
  user?: string;
  network?: string;
  memory_mb?: number;
  cpus?: number;
  max_read_file_bytes?: number;
}

interface E2BShape {
  api_url?: string;
  domain?: string;
  api_key?: string;
  data_plane_auth?: string;
  headers?: Record<string, string>;
  template_id?: string;
  user?: string;
  timeout_seconds?: number;
  auto_pause?: boolean;
  allow_internet?: boolean;
  max_read_file_bytes?: number;
}

interface FormState {
  name: string;
  type: SandboxType;
  // Type-agnostic: appended to the agent's instructions on this sandbox.
  prompt: string;
  // docker: where
  host: string;
  ssh_key_file: string;
  ssh_password: string;
  ssh_use_agent: boolean;
  ssh_known_hosts: string;
  ssh_insecure_host_key: boolean;
  // docker: what
  image: string;
  runtime: string;
  user: string;
  network: string;
  // e2b: where
  api_url: string;
  domain: string;
  api_key: string;
  data_plane_auth: string;
  headers: string; // JSON object text; empty = none
  // e2b: what
  template_id: string;
  timeout_seconds: string;
  auto_pause: boolean;
  allow_internet: boolean;
  // numbers kept as strings so the fields can be empty (= server default)
  memory_mb: string;
  cpus: string;
  max_read_file_bytes: string;
}

// WORKING_AGREEMENT is the prompt a button offers, never a default: it is
// model-facing text in every request on the sandbox, so the operator opts in.
export const WORKING_AGREEMENT = `Working agreement for this sandbox:
- If /workspace/AGENTS.md exists, read it before anything else (CLAUDE.md when it does not) and follow it.
- Read a file before changing it; prefer apply_patch for edits.
- Run the project's tests before reporting success, and say what you ran.`;

// insertAt puts snippet into text at the caret, on its own lines; empty text
// takes it whole. Returns the new text and where the caret lands.
export function insertAt(text: string, caret: number, snippet: string): { text: string; caret: number } {
  if (!text) return { text: snippet, caret: snippet.length };
  const at = Math.max(0, Math.min(caret, text.length));
  const before = text.slice(0, at);
  const after = text.slice(at);
  const lead = before && !before.endsWith('\n') ? '\n' : '';
  const tail = after && !after.startsWith('\n') ? '\n' : '';
  const inserted = lead + snippet + tail;
  return { text: before + inserted + after, caret: at + lead.length + snippet.length };
}

export function flatten(s: Partial<SandboxRow>): FormState {
  const c = (s.config || {}) as DockerShape & E2BShape;
  const type = (s.type as SandboxType) || 'docker';
  return {
    name: s.name || '',
    type,
    prompt: s.prompt || '',
    host: c.host || '',
    ssh_key_file: c.ssh_key_file || '', ssh_password: c.ssh_password || '',
    ssh_use_agent: !!c.ssh_use_agent, ssh_known_hosts: c.ssh_known_hosts || '',
    ssh_insecure_host_key: !!c.ssh_insecure_host_key,
    image: c.image || (type === 'docker' ? 'ghcr.io/zzir/sandbox:latest' : ''),
    runtime: c.runtime || '', user: c.user || '', network: c.network || '',
    api_url: c.api_url || '', domain: c.domain || '', api_key: c.api_key || '',
    data_plane_auth: c.data_plane_auth || '',
    headers: headersToText(c.headers),
    template_id: c.template_id || '',
    timeout_seconds: c.timeout_seconds ? String(c.timeout_seconds) : '',
    auto_pause: c.auto_pause ?? true,
    allow_internet: !!c.allow_internet,
    memory_mb: c.memory_mb ? String(c.memory_mb) : '',
    cpus: c.cpus ? String(c.cpus) : '',
    max_read_file_bytes: c.max_read_file_bytes ? String(c.max_read_file_bytes) : '',
  };
}

// Keep the field with the parser error so Save can reveal a collapsed input.
class SandboxFieldError extends Error {
  constructor(readonly field: keyof FormState, message: string) { super(message); }
}

function fieldValue<T>(field: keyof FormState, parse: () => T): T {
  try { return parse(); }
  catch (e) { throw new SandboxFieldError(field, (e as Error).message); }
}

export function pack(form: FormState): PackedForm {
  // Blank limits mean the server's defaults; a limit that is not a number
  // refuses the save (invariant 80).
  const maxRead = fieldValue('max_read_file_bytes', () => parseOptionalPositive(form.max_read_file_bytes, 'Max read file bytes'));
  if (form.type === 'e2b') {
    const config: Record<string, unknown> = {
      api_url: form.api_url, domain: form.domain,
      api_key: form.api_key, data_plane_auth: form.data_plane_auth,
      template_id: form.template_id,
      user: form.user,
      auto_pause: form.auto_pause,
      allow_internet: form.allow_internet,
    };
    const headers = fieldValue('headers', () => parseHeadersText(form.headers));
    if (headers) config.headers = headers;
    const timeout = fieldValue('timeout_seconds', () => parseOptionalPositive(form.timeout_seconds, 'Timeout seconds'));
    if (timeout > 0) config.timeout_seconds = timeout;
    if (maxRead > 0) config.max_read_file_bytes = maxRead;
    return { name: form.name, type: 'e2b', config, prompt: form.prompt };
  }
  const config: Record<string, unknown> = {
    host: form.host,
    image: form.image, runtime: form.runtime, user: form.user, network: form.network,
  };
  if (form.host.startsWith('ssh://')) {
    config.ssh_use_agent = form.ssh_use_agent;
    config.ssh_key_file = form.ssh_key_file;
    config.ssh_password = form.ssh_password;
    config.ssh_known_hosts = form.ssh_known_hosts;
    config.ssh_insecure_host_key = form.ssh_insecure_host_key;
  }
  const memory = fieldValue('memory_mb', () => parseOptionalPositive(form.memory_mb, 'Memory MB'));
  if (memory > 0) config.memory_mb = memory;
  const cpus = fieldValue('cpus', () => parseOptionalPositiveDecimal(form.cpus, 'CPUs'));
  if (cpus > 0) config.cpus = cpus;
  if (maxRead > 0) config.max_read_file_bytes = maxRead;
  return { name: form.name, type: 'docker', config, prompt: form.prompt };
}

function SandboxDetails({ sandbox }: { sandbox: SandboxRow }) {
  const f = flatten(sandbox);
  const docker = f.type === 'docker';
  const ssh = docker && f.host.startsWith('ssh://');
  return <DetailList values={{
    Name: f.name,
    Type: docker ? 'Docker' : 'E2B',
    ...(docker ? {
      Image: f.image,
      Host: f.host || 'Local',
      Runtime: f.runtime || 'Daemon default',
      Network: f.network || 'None',
      'Memory (MB)': f.memory_mb,
      CPUs: f.cpus,
    } : {
      Template: f.template_id,
      'API URL': f.api_url || 'https://api.e2b.app',
      'Sandbox domain': f.domain || 'e2b.app',
      'API key': f.api_key ? SECRET_MASK : null,
      'Header names': Object.keys((sandbox.config as E2BShape)?.headers ?? {}).join(', '),
      'Daemon credential': f.data_plane_auth || 'Automatic',
      'Lease (seconds)': f.timeout_seconds,
      'On expiry': f.auto_pause ? 'Pause' : 'Delete',
      'Outbound internet': f.allow_internet,
    }),
    ...(ssh && {
      'SSH private key file': f.ssh_key_file,
      'SSH password': f.ssh_password ? SECRET_MASK : null,
      'SSH agent': f.ssh_use_agent,
      'SSH known hosts file': f.ssh_known_hosts,
      'Host key verification': f.ssh_insecure_host_key ? <span className="sandbox-warning">Disabled</span> : 'Enabled',
    }),
    User: f.user || (docker ? 'root' : 'user'),
    'Max read_file bytes': f.max_read_file_bytes,
    Prompt: f.prompt,
  }} />;
}

function SandboxForm({ initial, seed, inUse, onSave, onCancel, onDelete, saving }: {
  // initial edits that row; seed prefills a NEW one from a copy.
  initial?: SandboxRow;
  seed?: SandboxRow;
  // Whether workspaces live on the row being edited — what freezes its
  // identity fields (invariant 45). Unknown leaves them editable; the
  // server's 409 still refuses a change.
  inUse?: boolean;
  onSave: (form: PackedForm) => void;
  onCancel?: () => void;
  onDelete?: () => void;
  saving?: boolean;
}) {
  const [form, setForm] = useState<FormState>(flatten(initial ?? seed ?? { name: '' }));
  const set = (k: keyof FormState, v: unknown) => setForm(prev => ({ ...prev, [k]: v }));
  const remote = form.type === 'docker' && form.host.startsWith('ssh://');
  const frozen = !!initial && !!inUse;
  const promptRef = useRef<HTMLTextAreaElement>(null);
  const insertAgreement = () => {
    const el = promptRef.current;
    const next = insertAt(form.prompt, el?.selectionStart ?? form.prompt.length, WORKING_AGREEMENT);
    set('prompt', next.text);
    requestAnimationFrame(() => { el?.focus(); el?.setSelectionRange(next.caret, next.caret); });
  };

  const fieldsRef = useRef<HTMLDivElement>(null);
  const docker = form.type === 'docker';
  const fixed = docker ? 'Type and daemon address' : 'Type, template, endpoint, domain, expiry action and internet access';
  const sshMethods = [form.ssh_key_file && 'Private key', form.ssh_password && 'Password', form.ssh_use_agent && 'SSH agent'];
  const maxRead = fc('Max read_file bytes',
    <TextInput name="max_read_file_bytes" block inputMode="numeric" value={form.max_read_file_bytes}
      onChange={e => set('max_read_file_bytes', e.target.value)} placeholder="8388608" />,
    'Each read_file call can return up to 8 MiB by default. Larger reads fail.',
  );

  const save = () => {
    let packed: PackedForm;
    try { packed = pack(form); }
    catch (e) {
      toast.error((e as Error).message);
      if (e instanceof SandboxFieldError) {
        const input = fieldsRef.current?.querySelector<HTMLInputElement>(`[name="${e.field}"], [data-field="${e.field}"] input`);
        focusField(input);
      }
      return;
    }
    onSave({ ...packed, revision: initial?.revision });
  };

  return (
    <SettingsForm draft={form}>
      <div className="settings-editor-fields sandbox-fields" ref={fieldsRef}>
        <div className="settings-field-pair">
          {fc('Name', <TextInput block value={form.name} onChange={e => set('name', e.target.value)} placeholder="e.g. Python workspace" />, null, { missing: !form.name.trim() })}
          {fc('Type', (
            <Select block value={form.type} disabled={frozen} onChange={e => set('type', e.target.value as SandboxType)}>
              <Select.Option value="docker">Docker daemon</Select.Option>
              <Select.Option value="e2b">E2B-compatible service</Select.Option>
            </Select>
          ))}
        </div>

        {docker ? <>
          {fc('Image',
            <TextInput block value={form.image} onChange={e => set('image', e.target.value)} placeholder="ghcr.io/zzir/sandbox:latest" />, null, { missing: !form.image.trim() },
          )}
          {fc('Daemon address',
            <TextInput block value={form.host} disabled={frozen} onChange={e => set('host', e.target.value)} placeholder="Local Docker daemon" />,
            'Leave blank for local Docker or enter ssh://user@host or tcp://host:port.',
          )}
        </> : <>
          {fc('Template ID',
            <TextInput block value={form.template_id} disabled={frozen} onChange={e => set('template_id', e.target.value)} placeholder="base" />,
            'Use a template that already exists on the service.', { missing: !form.template_id.trim() },
          )}
          {fc('API key',
            <SecretInput block value={form.api_key} onChange={e => set('api_key', e.target.value)} placeholder="e2b_…" />,
            'For a custom endpoint or authentication headers, open Service connection below.',
          )}
        </>}

        <div className="sandbox-lock-note">
          <LockIcon size={16} />
          <span>{fixed} {frozen ? 'are locked while this sandbox is in use.' : 'lock once a workspace uses this sandbox.'}</span>
        </div>

        <div className="settings-groups">
          {remote && (
            <SettingsGroup title="SSH authentication" summary={form.ssh_insecure_host_key
              ? <span className="sandbox-warning">Host key verification disabled</span>
              : sshMethods.some(Boolean) ? sshMethods : 'Connection settings'}>
              <Stack gap="normal">
                {fc('SSH private key file',
                  <TextInput block value={form.ssh_key_file} onChange={e => set('ssh_key_file', e.target.value)} placeholder="~/.ssh/id_ed25519" />,
                  'Path on the server. The key is tried before the password.',
                )}
                {fc('SSH password',
                  <SecretInput block value={form.ssh_password} onChange={e => set('ssh_password', e.target.value)} placeholder="Optional" />,
                )}
                <CheckboxRow label="Use SSH agent" description="Use the agent available through SSH_AUTH_SOCK."
                  checked={form.ssh_use_agent} onChange={v => set('ssh_use_agent', v)} />
                {fc('SSH known hosts file',
                  <TextInput block value={form.ssh_known_hosts} onChange={e => set('ssh_known_hosts', e.target.value)} placeholder="~/.ssh/known_hosts" />,
                  'Leave blank to use the default known hosts file on the server.',
                )}
                <CheckboxRow label="Skip host key verification" description="Insecure. Use only for development or testing."
                  checked={form.ssh_insecure_host_key} onChange={v => set('ssh_insecure_host_key', v)} />
              </Stack>
            </SettingsGroup>
          )}
          {docker ? <>
            <SettingsGroup title="Container settings" summary={[
              form.runtime || 'Default runtime', form.user || 'root', form.network || 'No network',
            ]}>
              <Stack gap="normal">
                <div className="settings-field-pair">
                  {fc('Runtime',
                    <TextInput block value={form.runtime} onChange={e => set('runtime', e.target.value)} placeholder="Daemon default" />,
                    'Use runsc for gVisor if installed.',
                  )}
                  {fc('User',
                    <TextInput block value={form.user} onChange={e => set('user', e.target.value)} placeholder="root" />,
                    'Enter a user or user:group.',
                  )}
                </div>
                {fc('Network',
                  <TextInput block value={form.network} onChange={e => set('network', e.target.value)} placeholder="None" />,
                  'Leave blank to disable networking, or enter bridge or a Docker network name.',
                )}
              </Stack>
            </SettingsGroup>
            <SettingsGroup title="Resource limits" summary={[
              form.memory_mb ? `${form.memory_mb} MB` : '4 GiB', `${form.cpus || '2'} ${form.cpus === '1' ? 'CPU' : 'CPUs'}`,
              form.max_read_file_bytes ? `${form.max_read_file_bytes} bytes per read` : '8 MiB per read',
            ]}>
              <Stack gap="normal">
                <div className="settings-field-pair sandbox-resource-limits">
                  {fc('Memory limit (MB)',
                    <TextInput name="memory_mb" block inputMode="numeric" value={form.memory_mb} onChange={e => set('memory_mb', e.target.value)} placeholder="4096" />,
                    'Defaults to 4 GiB per container.',
                  )}
                  {fc('CPU limit',
                    <TextInput name="cpus" block inputMode="decimal" value={form.cpus} onChange={e => set('cpus', e.target.value)} placeholder="2" />,
                    'Fractional cores are allowed, e.g. 0.5.',
                  )}
                </div>
                {maxRead}
              </Stack>
            </SettingsGroup>
          </> : <>
            <SettingsGroup title="Service connection" summary={[
              form.api_url || form.domain ? 'Custom endpoint' : 'api.e2b.app', form.headers.trim() && 'Custom headers',
            ]}>
              <Stack gap="normal">
                <div className="settings-field-pair">
                  {fc('API URL',
                    <TextInput block value={form.api_url} disabled={frozen} onChange={e => set('api_url', e.target.value)} placeholder="https://api.e2b.app" />,
                    'Leave blank for the E2B API.',
                  )}
                  {fc('Sandbox domain',
                    <TextInput block value={form.domain} disabled={frozen} onChange={e => set('domain', e.target.value)} placeholder="e2b.app" />,
                    'Used for <port>-<id>.<domain>.',
                  )}
                </div>
                <div data-field="headers">
                  <JsonField label="Headers (JSON object)" value={form.headers} onChange={v => set('headers', v)}
                    placeholder='{"Authorization": "Bearer <token>"}' caption="Sent to the service and its sandboxes. Values are write-only." />
                </div>
                {fc('Daemon credential', (
                  <Select block value={form.data_plane_auth} onChange={e => set('data_plane_auth', e.target.value)}>
                    <Select.Option value="">Automatic</Select.Option>
                    <Select.Option value="access_token">Per-sandbox access token</Select.Option>
                    <Select.Option value="api_key">API key</Select.Option>
                    <Select.Option value="none">None</Select.Option>
                  </Select>
                ), 'Automatic uses a sandbox token if available, otherwise the API key.')}
                {initial && !frozen && <span className="settings-card-note">Re-enter secrets after changing the endpoint or domain.</span>}
              </Stack>
            </SettingsGroup>
            <SettingsGroup title="Runtime & access" summary={[
              form.auto_pause ? 'Pause on expiry' : 'Delete on expiry', form.allow_internet ? 'Internet enabled' : 'No internet',
            ]}>
              <Stack gap="normal">
                <div className="settings-field-pair">
                  {fc('User',
                    <TextInput block value={form.user} onChange={e => set('user', e.target.value)} placeholder="user" />,
                    'Use an account in the template.',
                  )}
                  {fc('Lease (seconds)',
                    <TextInput name="timeout_seconds" block inputMode="numeric" value={form.timeout_seconds} onChange={e => set('timeout_seconds', e.target.value)} placeholder="300" />,
                    'The lease renews while in use.',
                  )}
                </div>
                {maxRead}
                <CheckboxRow label="Pause on expiry" checked={form.auto_pause} disabled={frozen} onChange={v => set('auto_pause', v)}
                  description="Turning this off deletes files on expiry. Alibaba Cloud requires it off." />
                <CheckboxRow label="Allow outbound network access" checked={form.allow_internet} disabled={frozen} onChange={v => set('allow_internet', v)} />
              </Stack>
            </SettingsGroup>
          </>}
          <SettingsGroup title="Agent instructions" summary={form.prompt.trim() ? 'Custom prompt' : 'No prompt'}>
            {fc('Prompt', <>
              <Textarea ref={promptRef} block rows={4} value={form.prompt} onChange={e => set('prompt', e.target.value)}
                placeholder="Describe installed tools, available packages or network restrictions." />
              <div className="form-field-action"><Button size="small" onClick={insertAgreement}>Insert working agreement</Button></div>
            </>, 'Added to agent instructions on this sandbox starting with the next run.')}
          </SettingsGroup>
        </div>
      </div>
      <FormActions saveLabel={initial ? 'Save changes' : 'Create sandbox'} saving={saving} saveIssue={!form.name.trim() ? 'Enter a name' : docker && !form.image.trim() ? 'Enter an image'
          : !docker && !form.template_id.trim() && !frozen ? 'Enter a template ID' : undefined}
        onSave={save} onCancel={onCancel} onDelete={onDelete} />
    </SettingsForm>
  );
}

// Only index the fields shown in the list. Config can also contain credentials.
function sandboxFacts(s: SandboxRow) {
  if (s.type === 'e2b') {
    const c = (s.config || {}) as E2BShape;
    return {
      type: 'E2B', source: c.template_id || '(no template ID)', endpoint: c.api_url || 'api.e2b.app',
      policy: c.auto_pause === false ? 'Delete on expiry' : 'Pause on expiry',
      network: c.allow_internet ? 'Internet enabled' : 'No internet',
    };
  }
  const c = (s.config || {}) as DockerShape;
  return {
    type: c.host ? 'Remote Docker' : 'Local Docker', source: c.image, endpoint: c.host,
    policy: c.runtime && 'Runtime ' + c.runtime,
    network: c.network ? 'Network ' + c.network : 'No network',
    warning: c.ssh_insecure_host_key ? 'Host key verification disabled' : undefined,
  };
}

// copyOf is Duplicate's seed: everything but the identity and the credential.
// A credential comes back masked, and a mask resolves to empty on a create —
// carrying it would look like it copied and store nothing.
function copyOf(s: SandboxRow): SandboxRow {
  const config = { ...(s.config || {}) };
  delete config.ssh_password;
  delete config.api_key;
  delete config.headers;
  return { id: '', name: s.name + ' copy', type: s.type, config, prompt: s.prompt };
}

export function SandboxPanel() {
  const readOnly = useReadOnly();
  const { items, loading, error, reload, adding, editing, startAdd, startEdit, cancel, save, saving, remove } =
    useCrud<SandboxRow, PackedForm>(api.sandboxes, 'sandboxes');
  const [query, setQuery] = usePanelSearch();
  const rows = searchRows(items, query, s => [s.name, ...Object.values(sandboxFacts(s))].join(' '));
  const [seed, setSeed] = useState<SandboxRow | null>(null);
  const [testing, setTesting] = useState<Set<string>>(new Set());
  // Every owner's workspaces, to know which sandboxes have workspaces on them
  // (the admin's listing; a member's form is disabled as a whole anyway).
  const { data: workspaces } = useApi<{ sandbox_id?: string }[]>(
    () => (readOnly ? Promise.resolve([]) : api.workspaces.listAll() as Promise<{ sandbox_id?: string }[]>), [readOnly], readOnly ? undefined : 'admin:workspaces');
  const inUse = (id: string) => workspaces ? workspaces.some(p => p.sandbox_id === id) : undefined;

  const handleTest = async (s: SandboxRow) => {
    if (testing.has(s.id)) return;
    setTesting(prev => new Set(prev).add(s.id));
    try {
      const res = await api.sandboxes.test(s.id) as TestResult;
      if (res.ok) {
        toast.success('Sandbox "' + s.name + '" is working');
      } else {
        toast.error('Sandbox "' + s.name + '" failed: ' + (res.detail || 'unknown error'));
      }
    } catch (e) {
      toast.error((e as Error).message || 'Test failed');
    } finally {
      setTesting(prev => { const next = new Set(prev); next.delete(s.id); return next; });
    }
  };

  const close = () => { setSeed(null); cancel(); };
  const open = (row: SandboxRow) => { setSeed(null); startEdit(row); };
  const form = readOnly && editing ? <SandboxDetails sandbox={editing} />
    : adding ? <SandboxForm saving={saving} seed={seed ?? undefined} onSave={save} onCancel={close} />
    : editing ? <SandboxForm saving={saving} initial={editing} inUse={inUse(editing.id)} onSave={save} onCancel={close} onDelete={async () => { if (await remove(editing.id, editing.name)) close(); }} />
    : null;

  const title = adding ? 'New sandbox' : !editing ? 'Sandboxes' : readOnly ? 'Sandbox details' : 'Edit sandbox';
  return (
    <CrudPanel title={title} onAdd={() => { setSeed(null); startAdd(); }} onCancel={close} form={form} loading={loading} error={error} onRetry={reload} isEmpty={rows.length === 0}
      listLayout="cards" count={rows.length}
      search={{ value: query, onChange: setQuery, placeholder: 'Search sandboxes' }}
      {...listEmpty({ noun: 'sandboxes', addLabel: 'New sandbox', total: items.length, query, mine: false, addHint: readOnly ? '' : undefined,
        hint: "A sandbox is where a workspace's files live and its commands run." })}>
      {!form && rows.map(s => {
        const busy = testing.has(s.id);
        const { type, source, endpoint, policy, network, warning } = sandboxFacts(s);
        const cloud = s.type === 'e2b';
        const sourceLabel = cloud ? 'Template' : 'Image';
        return (
          <ResourceCard key={s.id} className="sandbox-card" title={s.name} onOpen={() => open(s)}
            leading={<Card.Icon icon={cloud ? CloudIcon : ContainerIcon} />}
            badges={<Label variant={BADGE.type}>{type}</Label>}
            description={source && <span className="sandbox-source">
              {sourceLabel} <code><CardValue label={sourceLabel}>{source}</CardValue></code>
            </span>}
            actions={<>
              {!readOnly && <span role="status" className={busy ? 'sandbox-testing' : 'sr-only'}>
                {busy && <>Testing<span className="sr-only"> {s.name}</span>…</>}
              </span>}
              <RowActionsMenu name={s.name} onEdit={() => open(s)}
                firstAction={!readOnly && <ActionList.Item disabled={busy} onSelect={() => void handleTest(s)}>Test sandbox</ActionList.Item>}
                onDuplicate={readOnly ? undefined : () => { setSeed(copyOf(s)); startAdd(); }} />
            </>}>
            {endpoint && <span className="sandbox-endpoint">
              <ServerIcon /><CardValue label="Endpoint">{endpoint.replace(/^ssh:\/\//, '')}</CardValue>
            </span>}
            {policy && <span className="sandbox-policy"><CardValue label={cloud ? 'Expiry' : 'Runtime'}>{policy}</CardValue></span>}
            <span><CardValue label="Network">{network}</CardValue></span>
            {warning && <span className="sandbox-warning"><AlertIcon />{warning}</span>}
          </ResourceCard>
        );
      })}
    </CrudPanel>
  );
}

export default SandboxPanel;

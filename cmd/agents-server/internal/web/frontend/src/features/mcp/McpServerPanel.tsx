import React, { useState, useEffect, useCallback } from 'react';
import { Button, TextInput, Label, Link, Select, Stack, ToggleSwitch, useConfirm } from '@primer/react';
import { SecretInput } from '@/components/SecretInput';
import { DetailList } from '@/components/DetailList';
import { SECRET_MASK } from '@/lib/binding';
import { CheckboxRow } from '@/components/CheckboxRow';
import { TokenListInput } from '@/components/TokenListInput';
import { FormActions } from '@/components/FormActions';
import { SettingsForm } from '@/components/SettingsForm';
import { CrudPanel, RowActionsMenu, ScopeBadge } from '@/components/CrudPanel';
import { useScopeFilter } from '@/components/ScopeFilter';
import { useTransfer } from '@/components/TransferDialog';
import { filterRows } from '@/lib/listFilter';
import { ReadOnlyContext, canDeleteRow, canDemoteRow, canEditRow } from '@/lib/access';
import { useMe } from '@/lib/me';
import { OverflowText } from '@/components/OverflowText';
import { ResourceRow } from '@/components/ResourceRow';
import { api, type ApiSchemas } from '@/lib/api';
import { BADGE } from '@/lib/badges';
import { useCrud } from '@/lib/hooks';
import { fc } from '@/lib/form';
import { JsonField } from '@/lib/JsonField';
import { headersToText, parseHeadersText } from '@/lib/headers';
import { draftInteger, numberDraft, parseWholeNumber } from '@/lib/numericField';
import { toast } from '@/lib/toast';
import { SettingsGroup } from '@/features/settings/SettingsGroup';
import { listEmpty } from '@/features/settings/listEmpty';
import { isSlackOAuth, SLACK_DEFAULT_SCOPES, SLACK_EMPTY_CATALOG, slackMcpEndpoint } from './slackMcp';
import { ToolPermissions, type McpTool } from './ToolPermissions';

const AUTH_MODES = [
  { value: '', label: 'None' },
  { value: 'header', label: 'Static headers' },
  { value: 'oauth', label: 'OAuth' },
] as const;

// The MCP protocol versions the connection can be pinned to (the go-sdk's
// list; the API refuses any other value). Empty is the SDK's latest.
const PROTOCOL_VERSIONS = [
  { value: '', label: 'Latest (2026-07-28)' },
  { value: '2026-07-28', label: '2026-07-28' },
  { value: '2025-11-25', label: '2025-11-25' },
  { value: '2025-06-18', label: '2025-06-18' },
  { value: '2025-03-26', label: '2025-03-26' },
  { value: '2024-11-05', label: '2024-11-05' },
] as const;

type McpServerConfig = ApiSchemas['store.HTTPMcpConfig'];

// Lifecycle status derived by the backend — the panel renders it verbatim and
// keeps no state model of its own (POST /connect + polling move it along).
type McpStatus = 'disabled' | 'connecting' | 'authorizing' | 'needs_auth' | 'disconnected' | 'connected';

interface McpServer {
  id: string | number;
  name: string;
  enabled: boolean;
  status: McpStatus;
  connection?: ApiSchemas['handler.mcpConnectionInfo'];
  has_oauth_token?: boolean;
  config?: McpServerConfig;
  scope?: string;
  owner_id?: string;
  updated_at?: string;
}

const CAPABILITY_LABELS: Record<string, string> = {
  tools: 'Tools', 'tools.listChanged': 'Tool list updates',
  prompts: 'Prompts', 'prompts.listChanged': 'Prompt list updates',
  resources: 'Resources', 'resources.listChanged': 'Resource list updates',
  'resources.subscribe': 'Resource subscriptions', completions: 'Completions',
};

function connectionDetails(server: McpServer) {
  const info = server.connection;
  if (server.status !== 'connected' || !info) return {};
  return {
    'Connected server': [info.server_name, info.server_version].filter(Boolean).join(' '),
    'Negotiated protocol': info.protocol_version,
    'Server capabilities': info.capabilities?.map(key => CAPABILITY_LABELS[key] ?? key).join(', ') || 'None reported',
  };
}

interface McpFormData {
  name: string;
  enabled: boolean;
  endpoint: string;
  headers: string;
  auth_mode: string;
  oauth_client_id: string;
  oauth_client_secret: string;
  oauth_scopes: string;
  // Whole numbers, held as strings while editing (invariant 80).
  max_retry_attempts: string;
  retry_backoff_ms: string;
  use_structured_content: boolean;
  protocol_version: string;
  enabled_tools?: string[];
  read_only_tools: string[];
}

interface McpFormProps {
  initial?: McpServer;
  onSave: (data: Partial<McpServer>) => void;
  onCancel?: () => void;
  onDelete?: () => void;
  saving?: boolean;
  onClearAuth?: () => Promise<boolean>;
}

export function flatten(s: Partial<McpServer>): McpFormData {
  const c = s.config || {};
  return {
    name: s.name || '', enabled: s.enabled !== false,
    endpoint: c.endpoint || '',
    headers: headersToText(c.headers),
    auth_mode: c.auth_mode || '',
    oauth_client_id: c.oauth_client_id || '',
    oauth_client_secret: c.oauth_client_secret || '',
    oauth_scopes: c.oauth_scopes || '',
    max_retry_attempts: numberDraft(c.max_retry_attempts),
    retry_backoff_ms: numberDraft(c.retry_backoff_ms),
    use_structured_content: c.use_structured_content || false,
    protocol_version: c.protocol_version || '',
    enabled_tools: c.enabled_tools,
    read_only_tools: c.read_only_tools || [],
  };
}

const missingClientID = (form: McpFormData) =>
  form.auth_mode === 'oauth' && !!form.oauth_client_secret && !form.oauth_client_id.trim();

const CLIENT_ID_ERROR = 'Enter the client ID or clear the client secret to use automatic registration.';

// Refuse invalid drafts before replacing the saved configuration.
export function pack(form: McpFormData): Partial<McpServer> {
  const base: Partial<McpServer> = { name: form.name, enabled: form.enabled };
  const config: McpServerConfig = { endpoint: form.endpoint.trim() };
  const slack = slackMcpEndpoint(config.endpoint) === 'official';
  if (form.auth_mode === 'header' || !form.auth_mode) {
    const headers = parseHeadersText(form.headers);
    if (slack && (form.auth_mode !== 'header' || !Object.entries(headers || {}).some(
      ([key, value]) => key.toLowerCase() === 'authorization' && value.trim(),
    ))) throw new Error('Choose Slack OAuth or set an Authorization header in static headers.');
    if (headers) config.headers = headers;
  }
  if (form.auth_mode === 'oauth') {
    if (missingClientID(form)) throw new Error(CLIENT_ID_ERROR);
    config.auth_mode = 'oauth';
    if (form.oauth_client_id) config.oauth_client_id = form.oauth_client_id;
    if (form.oauth_client_secret) config.oauth_client_secret = form.oauth_client_secret;
    if (form.oauth_scopes) config.oauth_scopes = form.oauth_scopes;
  } else if (form.auth_mode === 'header') {
    config.auth_mode = 'header';
  }
  const retries = parseWholeNumber(form.max_retry_attempts, 'Max retry attempts');
  const backoff = parseWholeNumber(form.retry_backoff_ms, 'Retry backoff');
  if (retries) config.max_retry_attempts = retries;
  if (backoff) config.retry_backoff_ms = backoff;
  if (form.use_structured_content) config.use_structured_content = true;
  if (form.protocol_version) config.protocol_version = form.protocol_version;
  if (form.enabled_tools !== undefined) config.enabled_tools = form.enabled_tools;
  const trusted = form.read_only_tools.filter(name => !form.enabled_tools || form.enabled_tools.includes(name));
  if (trusted.length > 0) config.read_only_tools = trusted;
  return { ...base, config };
}

// Only connected servers can list tools. Saved read-only permissions remain visible offline.
function useServerTools(server?: McpServer) {
  const id = server?.status === 'connected' ? server.id : undefined;
  const [tools, setTools] = useState<McpTool[] | null | undefined>(undefined);
  useEffect(() => {
    setTools(undefined);
    if (!id) return;
    let stale = false;
    (api.mcpServers.tools(id) as Promise<McpTool[]>).then(t => { if (!stale) setTools(t); }).catch(() => { if (!stale) setTools(null); });
    return () => { stale = true; };
  }, [id, server?.updated_at]);
  return tools;
}

function SlackCatalogStatus({ server }: { server: McpServer }) {
  const tools = useServerTools(server);
  return tools?.length === 0 ? <span role="status" style={{ color: 'var(--fgColor-attention)' }}>{SLACK_EMPTY_CATALOG}</span> : null;
}

function permissionSummary(form: McpFormData) {
  const count = form.enabled_tools?.length;
  const enabled = count === undefined ? 'All tools, including new tools' : count ? count + ' selected' : 'No tools enabled';
  const trusted = form.read_only_tools.length;
  return trusted ? [enabled, trusted === 1 ? '1 trusted read' : trusted + ' trusted reads'] : enabled;
}

export function McpForm({ initial, onSave, onCancel, onDelete, saving, onClearAuth }: McpFormProps) {
  const [draft, setForm] = useState<McpFormData>(() => flatten(initial || { config: { enabled_tools: [] } }));
  const [authCleared, setAuthCleared] = useState(false);
  const [clearing, setClearing] = useState(false);
  const set = (k: keyof McpFormData, v: string | boolean | number | string[]) => setForm(prev => ({ ...prev, [k]: v }));
  const connected = !authCleared && initial?.status === 'connected';
  const tools = useServerTools(connected ? initial : undefined);
  const slackEndpoint = slackMcpEndpoint(draft.endpoint);
  const slack = slackEndpoint === 'official';
  // Default only while the endpoint matches. Keep an explicit header selection intact.
  const form = slack && !draft.auth_mode ? { ...draft, auth_mode: 'oauth' } : draft;
  const isOAuth = form.auth_mode === 'oauth';
  const sharedSlack = !!slackEndpoint && initial?.scope === 'global';
  const isHeader = form.auth_mode === 'header';
  const canClearAuth = !!onClearAuth && !authCleared && isOAuth && !!initial?.has_oauth_token;

  const handleClearAuth = async () => {
    if (!onClearAuth || clearing) return;
    setClearing(true);
    const ok = await onClearAuth();
    setClearing(false);
    if (ok) setAuthCleared(true);
  };

  const needsClientID = missingClientID(form);
  const oauthFields = isOAuth && <>
    {fc('Client ID', <TextInput block value={form.oauth_client_id} onChange={e => set('oauth_client_id', e.target.value)}
      placeholder={slack ? 'Slack app client ID' : 'Automatic registration'} monospace />,
      slack ? 'Enter the client ID and secret of your Slack app with MCP enabled.'
        : 'Leave blank for automatic registration. Enter an ID only for a registered client.',
      { required: slack || needsClientID, error: needsClientID ? CLIENT_ID_ERROR : undefined })}
    {(slack || form.oauth_client_id || needsClientID) && fc('Client secret',
      <SecretInput aria-label="Client secret" block value={form.oauth_client_secret} onChange={e => set('oauth_client_secret', e.target.value)} monospace />,
      slack ? 'Register the workbench callback at /api/v1/mcp-servers/oauth/callback.' : 'Only required for confidential clients.')}
    {fc('Scopes', <TokenListInput ariaLabel="OAuth scopes" placeholder={slack ? 'Use Slack defaults' : 'Use server defaults'}
      values={form.oauth_scopes.split(/\s+/).filter(Boolean)}
      onChange={vals => set('oauth_scopes', vals.join(' '))} />,
      'Changing scopes requires a new authorization.')}
  </>;
  const retries = draftInteger(form.max_retry_attempts);
  const backoff = draftInteger(form.retry_backoff_ms);
  const invalidRetries = !Number.isSafeInteger(retries) || retries < -1;
  const invalidBackoff = !Number.isSafeInteger(backoff) || backoff < 0;
  const advanced = [
    retries === -1 ? 'Unlimited retries' : retries > 0 && `${retries} ${retries === 1 ? 'retry' : 'retries'}`,
    form.protocol_version, form.use_structured_content && 'Structured content',
  ].filter(Boolean).join(' · ');
  const oauth = [
    form.oauth_client_id ? 'Registered client' : 'Automatic registration',
    form.oauth_scopes || 'Server scopes',
  ].join(' · ');
  const fields = (
    <Stack gap="normal" className="settings-editor-fields">
      {fc('Name', <TextInput block value={form.name} onChange={e => set('name', e.target.value)} />, null, { missing: !form.name.trim() })}
      {fc('Endpoint', <TextInput block value={form.endpoint} onChange={e => set('endpoint', e.target.value)} placeholder="http://localhost:3000/mcp" />,
        sharedSlack ? 'Slack MCP requires a private server. Create a new MCP server for this connection.'
          : slackEndpoint === 'unsupported' ? 'Use https://mcp.slack.com/mcp for Slack MCP.' : null, { missing: !form.endpoint.trim() || sharedSlack || slackEndpoint === 'unsupported' })}
      {fc('Authentication',
        <Select value={form.auth_mode} onChange={e => set('auth_mode', e.target.value)}>
          {AUTH_MODES.filter(m => !slack || m.value).map(m => <Select.Option key={m.value} value={m.value}>{m.label}</Select.Option>)}
        </Select>, slack && !sharedSlack ? 'Slack MCP is private. IM bots cannot use this connection.' : null,
      )}
      {isHeader && <JsonField label="Headers (JSON object)" value={form.headers} onChange={v => set('headers', v)} placeholder='{"Authorization": "Bearer <token>"}' caption={slack ? 'Include an Authorization header. Choose OAuth to authorize with Slack instead.' : 'Sent with every request, e.g. an auth or API-key header. Leave empty for none.'} />}
      {isOAuth && slack && <>
        {oauthFields}
        {!form.oauth_scopes && <div className="FormControl-caption">
          Default access includes DM history and search in public and private channels, DMs and group DMs.
          <details><summary>View Slack scopes</summary>{SLACK_DEFAULT_SCOPES}</details>
        </div>}
      </>}
      {canClearAuth && fc('Saved authorization',
        <Button onClick={handleClearAuth} variant="danger" disabled={clearing}>Clear auth</Button>,
        'Disconnects this server and removes its saved authorization.',
      )}
      <CheckboxRow label="Enabled" checked={form.enabled} onChange={v => set('enabled', v)} />
      <div className="settings-groups">
        {isOAuth && !slack && <SettingsGroup title="OAuth settings" summary={needsClientID
          ? <span className="settings-field-error">Check client ID</span> : oauth}>
          <Stack gap="normal">{oauthFields}</Stack>
        </SettingsGroup>}
        <SettingsGroup title="Tool permissions" summary={permissionSummary(form)}>
          <ToolPermissions existing={!!initial} connected={connected} tools={tools}
            emptyMessage={isSlackOAuth(initial?.config) ? SLACK_EMPTY_CATALOG +
              ' To use the defaults, leave Scopes empty and save. For an older grant, choose Clear auth, then Authorize again.' : undefined}
            enabled={form.enabled_tools} trusted={form.read_only_tools}
            onChange={(enabled_tools, read_only_tools) => setForm(old => ({ ...old, enabled_tools, read_only_tools }))} />
        </SettingsGroup>
        <SettingsGroup title="Advanced" summary={invalidRetries || invalidBackoff
          ? <span className="settings-field-error">Check retry settings</span> : advanced || 'Default'}>
          <Stack gap="normal">
            {fc('Max retry attempts', <TextInput block type="number" min={-1} value={form.max_retry_attempts}
              placeholder="0" onChange={e => set('max_retry_attempts', e.target.value)} />,
            'Use 0 for no retries or −1 for unlimited retries.', { error: invalidRetries ? 'Enter a whole number of −1 or more.' : undefined })}
            {(retries !== 0 || invalidBackoff) && fc('Retry backoff (ms)', <TextInput block type="number" min={0} value={form.retry_backoff_ms}
              placeholder="1000" onChange={e => set('retry_backoff_ms', e.target.value)} />,
            'Initial delay between retries. Leave blank or enter 0 for 1000 ms.', { error: invalidBackoff ? 'Enter a nonnegative whole number.' : undefined })}
            {fc('Protocol version',
              <Select block value={form.protocol_version} onChange={e => set('protocol_version', e.target.value)}>
                {PROTOCOL_VERSIONS.map(v => <Select.Option key={v.value} value={v.value}>{v.label}</Select.Option>)}
              </Select>, 'Use Latest unless the server needs a specific version. Saving reconnects the server.')}
            <CheckboxRow label="Use structured content" checked={form.use_structured_content} onChange={v => set('use_structured_content', v)}
              description="Use only structured results from tools that provide them." />
          </Stack>
        </SettingsGroup>
        {connected && initial.connection && <SettingsGroup title="Connection details" summary={initial.connection.server_name}>
          <div className="settings-details"><DetailList values={connectionDetails(initial)} /></div>
        </SettingsGroup>}
      </div>
    </Stack>
  );
  return (
    <SettingsForm draft={{ ...form, enabled_tools: form.enabled_tools?.slice().sort(), read_only_tools: [...form.read_only_tools].sort() }}>
      {fields}
      <FormActions saveLabel={initial ? 'Save changes' : 'Create MCP server'}
        saving={saving}
        saveDisabled={clearing || sharedSlack || slackEndpoint === 'unsupported' || needsClientID || invalidRetries || invalidBackoff}
        saveIssue={!form.name.trim() ? 'Enter a name'
          : !form.endpoint.trim() || sharedSlack || slackEndpoint === 'unsupported' ? 'Check the endpoint'
          : needsClientID ? 'Enter a client ID' : invalidRetries || invalidBackoff ? 'Check retry settings' : undefined}
        onSave={() => {
          let packed: Partial<McpServer>;
          try { packed = pack(form); }
          catch (e) { toast.error((e as Error).message); return; }
          onSave(packed);
        }}
        onCancel={onCancel}
        onDelete={onDelete}
      />
    </SettingsForm>
  );
}

const STATUS_DOT: Record<McpStatus, string> = {
  connected: 'var(--fgColor-success)',
  connecting: 'var(--fgColor-attention, var(--fgColor-muted))',
  authorizing: 'var(--fgColor-attention, var(--fgColor-muted))',
  needs_auth: 'var(--fgColor-attention, var(--fgColor-muted))',
  disconnected: 'var(--fgColor-danger, var(--fgColor-muted))',
  disabled: 'var(--fgColor-muted)',
};

const STATUS_TEXT: Record<McpStatus, string> = {
  connected: 'Connected',
  connecting: 'Connecting…',
  authorizing: 'Authorizing…',
  needs_auth: 'Needs authorization',
  disconnected: 'Disconnected',
  disabled: 'Disabled',
};

// Authorizing stays clickable so a retry supersedes a stale attempt (invariant 8).
const STATUS_ACTION: Partial<Record<McpStatus, string>> = {
  disconnected: 'Connect',
  needs_auth: 'Authorize',
  authorizing: 'Retry',
};

function EnabledToggle({ server, pending, onToggle }: { server: McpServer; pending: boolean; onToggle: (s: McpServer) => void }) {
  const labelId = `mcp-enabled-${server.id}`;
  return (
    <>
      <span id={labelId} className="sr-only">Enable {server.name}</span>
      <ToggleSwitch
        checked={server.enabled}
        onClick={() => onToggle(server)}
        loading={pending}
        disabled={pending}
        size="small"
        aria-labelledby={labelId}
      />
    </>
  );
}

// After a mutation the backend (re)connects in the background; poll through
// this grace window until the list stabilizes — invariant 7.
const MUTATION_GRACE_MS = 8000;
const POLL_INTERVAL_MS = 1500;
const OAUTH_POPUP = 'width=520,height=640,popup=yes';

// A live authorization's URL, kept behind the row's "Open sign-in page" link
// while the flow is in flight (a blocked popup leaves that the only way in).
type AuthorizeLink = { url: string; at: number };

// AUTH_PENDING are the statuses under which a connect is expected to ask for
// authorization, and the row shows its link.
const AUTH_PENDING = new Set<McpStatus>(['needs_auth', 'authorizing']);

function McpDetails({ server }: { server: McpServer }) {
  const f = flatten(server);
  const tools = useServerTools(server);
  const emptyCatalog = isSlackOAuth(server.config) ? SLACK_EMPTY_CATALOG : 'The server lists no tools.';
  return <>
    <DetailList values={{
      Name: server.name,
      Endpoint: f.endpoint,
      Status: STATUS_TEXT[server.status] || server.status,
      Authentication: AUTH_MODES.find(m => m.value === f.auth_mode)?.label ?? f.auth_mode,
      'Header names': Object.keys(server.config?.headers ?? {}).join(', '),
      ...(f.auth_mode === 'oauth' && {
        'Client ID': f.oauth_client_id || 'Automatic registration',
        'Client secret': f.oauth_client_secret ? SECRET_MASK : null,
        Scopes: f.oauth_scopes,
        Authorization: server.has_oauth_token ? 'Saved' : 'Not saved',
      }),
    }} />
    <div className="settings-groups">
      <SettingsGroup title="Tool permissions" summary={permissionSummary(f)}>
        <DetailList values={{
          'Trusted read-only tools': f.read_only_tools.join(', ') || 'None',
          'Enabled tools': f.enabled_tools === undefined ? 'All, including new tools' : f.enabled_tools.join(', ') || 'None',
          'Tool catalog': tools?.length ? tools.map(tool => (
            <div key={tool.original_name}>
              <code>{tool.original_name}</code>{tool.enabled === false && ' (disabled)'}{tool.blocked_in_im && ' (excluded from IM)'}{tool.read_only_hint && ' (marked read-only)'}
              {tool.description && <span className="list-clip" title={tool.description}>{tool.description}</span>}
            </div>
          )) : tools?.length === 0 && server.status === 'connected' ? emptyCatalog : null,
        }} />
      </SettingsGroup>
      <SettingsGroup title="Advanced" summary={f.protocol_version || 'Latest protocol'}>
        <DetailList values={{
          'Max retry attempts': f.max_retry_attempts === '-1' ? 'Unlimited' : f.max_retry_attempts || '0',
          'Retry backoff (ms)': f.retry_backoff_ms,
          'Requested protocol': f.protocol_version || PROTOCOL_VERSIONS[0].label,
          'Structured content': f.use_structured_content,
        }} />
      </SettingsGroup>
      {server.status === 'connected' && server.connection && <SettingsGroup title="Connection details" summary={server.connection.server_name}>
        <DetailList values={connectionDetails(server)} />
      </SettingsGroup>}
    </div>
  </>;
}

export function McpServerPanel() {
  const { me } = useMe();
  const isAdmin = me?.role === 'admin';
  const rowEditable = (s: McpServer) => canEditRow(isAdmin, me?.id, s);
  const { items: servers, loading, error, reload, adding, editing, startAdd, startEdit, cancel, save, saving, remove } = useCrud<McpServer, Partial<McpServer>>(api.mcpServers, 'mcp-servers');
  const [query, setQuery] = useState('');
  const scopeFilter = useScopeFilter();
  const rows = filterRows(servers, { mine: !!scopeFilter?.mine, meId: me?.id, query }, s => `${s.name} ${(s.config && s.config.endpoint) || ''}`);
  const transfer = useTransfer({ kindLabel: 'MCP servers', setOwner: api.mcpServers.setOwner, onDone: reload });
  const confirmDialog = useConfirm();
  // busy covers only the POST /connect round-trip; every longer-lived state
  // (connecting, authorizing) is reported by the backend via status.
  const [busy, setBusy] = useState<Record<string | number, boolean>>({});
  const [toggling, setToggling] = useState<Record<string | number, boolean>>({});
  const [graceUntil, setGraceUntil] = useState(0);
  const bumpGrace = useCallback(() => setGraceUntil(Date.now() + MUTATION_GRACE_MS), []);
  const [authorizeLink, setAuthorizeLink] = useState<Record<string | number, AuthorizeLink>>({});
  // A link outlives its flow only through the grace window after the click; a
  // row seen in any other status past it (connected, needs_auth) drops it.
  useEffect(() => {
    setAuthorizeLink(prev => {
      const now = Date.now();
      const next: Record<string | number, AuthorizeLink> = {};
      for (const [id, link] of Object.entries(prev)) {
        const row = servers.find(s => String(s.id) === id);
        if (row && (row.status === 'authorizing' || now - link.at < MUTATION_GRACE_MS)) next[id] = link;
      }
      return Object.keys(next).length === Object.keys(prev).length ? prev : next;
    });
  }, [servers]);

  // One poll loop for the whole panel: run while any server is in a
  // transitional status or a recent mutation may still be settling.
  const transitional = servers.some(s => s.status === 'connecting' || s.status === 'authorizing');
  useEffect(() => {
    if (!transitional && !graceUntil) return;
    const interval = setInterval(() => {
      reload();
      if (graceUntil && Date.now() >= graceUntil) setGraceUntil(0);
    }, POLL_INTERVAL_MS);
    return () => clearInterval(interval);
  }, [transitional, graceUntil, reload]);

  // The OAuth popup notifies us when its flow ends (success or denial); the
  // poll loop above is the fallback when the message never arrives.
  useEffect(() => {
    const handler = (event: MessageEvent) => {
      if (event.data && event.data.type === 'mcp-oauth-done') {
        bumpGrace();
        reload();
      }
    };
    window.addEventListener('message', handler);
    return () => window.removeEventListener('message', handler);
  }, [reload, bumpGrace]);

  const handleConnect = async (s: McpServer) => {
    const id = s.id;
    setBusy(prev => ({ ...prev, [id]: true }));
    // A popup opened after the await is not the click's and gets blocked, so a
    // row expected to authorize opens one now and points it once the URL is known.
    let popup = AUTH_PENDING.has(s.status) ? window.open('', 'mcp_oauth', OAUTH_POPUP) : null;
    try {
      const res = await api.mcpServers.connect(id) as { status?: string; authorize_url?: string } | null;
      if (res && res.status === 'authorization_required' && res.authorize_url) {
        setAuthorizeLink(prev => ({ ...prev, [id]: { url: res.authorize_url!, at: Date.now() } }));
        if (popup) popup.location.href = res.authorize_url;
        else popup = window.open(res.authorize_url, 'mcp_oauth', OAUTH_POPUP);
      } else {
        popup?.close();
      }
    } catch (e: unknown) {
      popup?.close();
      toast.error((e as Error).message || 'Connect failed');
    }
    setBusy(prev => ({ ...prev, [id]: false }));
    bumpGrace();
    reload();
  };
  const handleClearAuth = async (id: string | number): Promise<boolean> => {
    const ok = await confirmDialog({
      title: 'Clear the saved authorization?',
      content: 'The server disconnects and its OAuth token is deleted; the next connect asks for authorization again.',
      confirmButtonContent: 'Clear auth',
      confirmButtonType: 'danger',
    });
    if (!ok) return false;
    try {
      await api.mcpServers.clearOAuth(id);
      toast.success('Authorization cleared');
      await reload();
      return true;
    } catch (e) {
      toast.error((e as Error).message);
      return false;
    }
  };

  const handleToggleEnabled = async (s: McpServer) => {
    if (toggling[s.id]) return;
    setToggling(prev => ({ ...prev, [s.id]: true }));
    try {
      await api.mcpServers.update(s.id, { ...s, enabled: !s.enabled });
      bumpGrace();
      await reload();
    } catch (e) {
      toast.error((e as Error).message);
      if ((e as { status?: number }).status === 409) await reload();
    } finally {
      setToggling(prev => ({ ...prev, [s.id]: false }));
    }
  };

  const latest = editing && servers.find(s => s.id === editing.id);
  // Follow live connection status and list toggles. Keep the draft's revision
  // on configuration changes so PUT cannot silently restore a revoked tool.
  const base = editing && latest && latest.name === editing.name && latest.owner_id === editing.owner_id
    && latest.scope === editing.scope && JSON.stringify(latest.config) === JSON.stringify(editing.config)
    ? latest : editing;
  const handleSave = async (data: Partial<McpServer>) => {
    await save(editing && base ? {
      ...data, updated_at: base.updated_at,
      enabled: data.enabled === editing.enabled ? base.enabled : data.enabled,
    } : data);
    bumpGrace();
  };

  const readOnly = !!editing && !rowEditable(editing);
  const form = readOnly && editing ? <McpDetails server={latest || editing} />
    : adding ? <McpForm saving={saving} onSave={handleSave} onCancel={cancel} />
    : base ? <McpForm saving={saving} initial={base} onSave={handleSave} onCancel={cancel} onDelete={async () => { if (await remove(base.id, base.name)) cancel(); }} onClearAuth={() => handleClearAuth(base.id)} />
    : null;

  const title = adding ? 'New MCP server' : !editing ? 'MCP servers' : readOnly ? 'MCP server details' : 'Edit MCP server';
  return (
    <ReadOnlyContext value={readOnly}>
      <CrudPanel title={title} onAdd={startAdd} onCancel={cancel} form={form} loading={loading} error={error} onRetry={reload} isEmpty={rows.length === 0}
        search={{ value: query, onChange: setQuery, placeholder: 'Search MCP servers' }}
        {...listEmpty({ noun: 'MCP servers', addLabel: 'New MCP server', total: servers.length, query, mine: !!scopeFilter?.mine, hint: 'An MCP server lends its tools to the agents that select it.' })}
        onDelete={editing && canDeleteRow(isAdmin, me?.id, editing)
          ? async () => { if (await remove(editing.id, editing.name)) cancel(); } : null}>
        {rows.map(s => {
          const action = STATUS_ACTION[s.status];
          const editable = rowEditable(s);
          const pending = !!toggling[s.id];
          const open = pending ? undefined : () => startEdit(s);
          return (
            <ResourceRow key={s.id}
              status={{ label: STATUS_TEXT[s.status] || s.status, color: STATUS_DOT[s.status] || 'var(--fgColor-muted)' }}
              title={s.name} onOpen={open}
              badges={<>
                <ScopeBadge row={s} meId={me?.id} />
                {s.config && s.config.auth_mode === 'oauth' && <Label variant={BADGE.type}>OAuth</Label>}
              </>}
              meta={<>
                {s.config?.endpoint && <OverflowText>{s.config.endpoint}</OverflowText>}
                {s.status === 'connected' && isSlackOAuth(s.config) && <SlackCatalogStatus server={s} />}
                {editable && AUTH_PENDING.has(s.status) && authorizeLink[s.id] && (
                  <Link href={authorizeLink[s.id].url} target="_blank" rel="noopener">Open sign-in page</Link>
                )}
                {/* Only an admin can reconnect a shared server. */}
                {action && !editable && s.scope === 'global' && s.status !== 'authorizing' && (
                  <div>Waiting for an admin to reconnect</div>
                )}
              </>}
              connectionAction={action && editable && (
                <Button onClick={() => handleConnect(s)} disabled={busy[s.id] || pending} size="small"
                  aria-label={s.status === 'authorizing' ? 'Retry authorization' : undefined}>
                  {action}
                </Button>
              )}
              actions={<>
                {editable && <EnabledToggle server={s} pending={pending} onToggle={handleToggleEnabled} />}
                <RowActionsMenu name={s.name} editReadOnly={!editable} onEdit={open}
                  onTransfer={isAdmin ? () => transfer.start(s) : undefined}
                  scope={{ row: s, setScope: api.mcpServers.setScope, canPromote: isAdmin && !slackMcpEndpoint(s.config?.endpoint),
                    canDemote: canDemoteRow(isAdmin, me?.id, s), onDone: reload }} />
              </>}
            />
          );
        })}
      </CrudPanel>
      {transfer.dialog}
    </ReadOnlyContext>
  );
}

export default McpServerPanel;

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
import { ResourceRow } from '@/components/ResourceRow';
import { api } from '@/lib/api';
import { BADGE } from '@/lib/badges';
import { useCrud } from '@/lib/hooks';
import { fc } from '@/lib/form';
import { JsonField } from '@/lib/JsonField';
import { headersToText, parseHeadersText } from '@/lib/headers';
import { numberDraft, parseWholeNumber } from '@/lib/numericField';
import { toast } from '@/lib/toast';
import { listEmpty } from '@/features/settings/listEmpty';

const AUTH_MODES = [
  { value: '', label: 'None' },
  { value: 'header', label: 'Static headers' },
  { value: 'oauth', label: 'OAuth' },
] as const;

// The MCP protocol versions the connection can be pinned to (the go-sdk's
// list; the API refuses any other value). Empty is the SDK's latest.
const PROTOCOL_VERSIONS = [
  { value: '', label: 'Latest (2026-07-28)' },
  { value: '2025-11-25', label: '2025-11-25' },
  { value: '2025-06-18', label: '2025-06-18' },
  { value: '2025-03-26', label: '2025-03-26' },
] as const;

interface McpServerConfig {
  endpoint?: string;
  headers?: Record<string, string>;
  auth_mode?: string;
  oauth_client_id?: string;
  oauth_client_secret?: string;
  oauth_scopes?: string;
  max_retry_attempts?: number;
  retry_backoff_ms?: number;
  use_structured_content?: boolean;
  protocol_version?: string;
  // The server's tools plan mode may call while planning, by their own names.
  read_only_tools?: string[];
}

// A tool as GET /mcp-servers/:id/tools lists it.
interface McpTool { name: string; description?: string; original_name: string; read_only_hint?: boolean }

// Lifecycle status derived by the backend — the panel renders it verbatim and
// keeps no state model of its own (POST /connect + polling move it along).
type McpStatus = 'disabled' | 'connecting' | 'authorizing' | 'needs_auth' | 'disconnected' | 'connected';

interface McpServer {
  id: string | number;
  name: string;
  enabled: boolean;
  status: McpStatus;
  has_oauth_token?: boolean;
  config?: McpServerConfig;
  scope?: string;
  owner_id?: string;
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
    read_only_tools: c.read_only_tools || [],
  };
}

// Throws on invalid JSON in Args / Headers, or a retry number that is not one,
// so the caller blocks the save instead of silently saving an empty value.
export function pack(form: McpFormData): Partial<McpServer> {
  const base: Partial<McpServer> = { name: form.name, enabled: form.enabled };
  const config: McpServerConfig = { endpoint: form.endpoint };
  if (form.auth_mode === 'header' || !form.auth_mode) {
    const headers = parseHeadersText(form.headers);
    if (headers) config.headers = headers;
  }
  if (form.auth_mode === 'oauth') {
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
  if (form.read_only_tools.length > 0) config.read_only_tools = form.read_only_tools;
  return { ...base, config };
}

// readOnlyHinted picks the tools a server marks read-only, in listing order:
// the list a person adopts with one click, as a statement of trust in the
// server's hints — the hints alone admit nothing (invariant 89).
export function readOnlyHinted(tools: McpTool[]): string[] {
  return tools.filter(t => t.read_only_hint).map(t => t.original_name);
}

// Only connected servers can list tools. Saved planning permissions remain visible offline.
function useServerTools(server?: McpServer) {
  const id = server?.status === 'connected' ? server.id : undefined;
  const [tools, setTools] = useState<McpTool[] | null>(null);
  useEffect(() => {
    if (!id) return;
    let stale = false;
    (api.mcpServers.tools(id) as Promise<McpTool[]>).then(t => { if (!stale) setTools(t); }).catch(() => { if (!stale) setTools([]); });
    return () => { stale = true; };
  }, [id]);
  return tools;
}

export function McpForm({ initial, onSave, onCancel, onDelete, saving, onClearAuth }: McpFormProps) {
  const [form, setForm] = useState<McpFormData>(flatten(initial || {}));
  const [authCleared, setAuthCleared] = useState(false);
  const [clearing, setClearing] = useState(false);
  const set = (k: keyof McpFormData, v: string | boolean | number | string[]) => setForm(prev => ({ ...prev, [k]: v }));
  const connected = initial?.status === 'connected';
  const tools = useServerTools(initial);
  const toggleReadOnly = (name: string, on: boolean) =>
    set('read_only_tools', on ? [...form.read_only_tools.filter(n => n !== name), name] : form.read_only_tools.filter(n => n !== name));
  const isOAuth = form.auth_mode === 'oauth';
  const isHeader = form.auth_mode === 'header';
  const canClearAuth = !!onClearAuth && !authCleared && isOAuth && !!initial?.has_oauth_token;

  const handleClearAuth = async () => {
    if (!onClearAuth || clearing) return;
    setClearing(true);
    const ok = await onClearAuth();
    setClearing(false);
    if (ok) setAuthCleared(true);
  };

  const fields = (
    <Stack gap="normal" className="settings-editor-fields">
      {fc('Name', <TextInput block value={form.name} onChange={e => set('name', e.target.value)} />)}
      {fc('Endpoint', <TextInput block value={form.endpoint} onChange={e => set('endpoint', e.target.value)} placeholder="http://localhost:3000/mcp" />)}
      {fc('Authentication',
        <Select value={form.auth_mode} onChange={e => set('auth_mode', e.target.value)}>
          {AUTH_MODES.map(m => <Select.Option key={m.value} value={m.value}>{m.label}</Select.Option>)}
        </Select>,
      )}
      {isHeader && <JsonField label="Headers (JSON object)" value={form.headers} onChange={v => set('headers', v)} placeholder='{"Authorization": "Bearer <token>"}' caption="Sent with every request, e.g. an auth or API-key header. Leave empty for none." />}
      {isOAuth && fc('Client ID',
        <TextInput block value={form.oauth_client_id} onChange={e => set('oauth_client_id', e.target.value)} placeholder="Leave empty for dynamic registration" monospace />,
        'Pre-registered OAuth client ID. Leave empty to use dynamic client registration (DCR).',
      )}
      {isOAuth && form.oauth_client_id && fc('Client secret',
        <SecretInput block value={form.oauth_client_secret} onChange={e => set('oauth_client_secret', e.target.value)} monospace />,
      )}
      {isOAuth && fc('Scopes',
        <TokenListInput ariaLabel="OAuth scopes" placeholder="read write"
          values={form.oauth_scopes.split(/\s+/).filter(Boolean)}
          onChange={vals => set('oauth_scopes', vals.join(' '))} />,
        'OAuth scopes to request.',
      )}
      {canClearAuth && fc('Saved authorization',
        <Button onClick={handleClearAuth} variant="danger" disabled={clearing}>Clear auth</Button>,
        'Disconnects and deletes the saved OAuth token; the next connect asks for authorization again.',
      )}
      {fc('Max retry attempts', <TextInput block type="number" min={-1} value={form.max_retry_attempts} placeholder="0" onChange={e => set('max_retry_attempts', e.target.value)} />, '0 = no retries, -1 = retry indefinitely; a call_tool is retried only when the connection could not be made')}
      {Number(form.max_retry_attempts.trim() || 0) !== 0 && fc('Retry backoff (ms)', <TextInput block type="number" min={0} value={form.retry_backoff_ms} placeholder="0" onChange={e => set('retry_backoff_ms', e.target.value)} />, 'Base delay for exponential backoff (0 = default 1000ms)')}
      {fc('Protocol version',
        <Select value={form.protocol_version} onChange={e => set('protocol_version', e.target.value)}>
          {PROTOCOL_VERSIONS.map(v => <Select.Option key={v.value} value={v.value}>{v.label}</Select.Option>)}
        </Select>,
        'Pin an older version for a server that drops the 2026-07-28 subscription stream (its tools fail with "session not found")',
      )}
      <CheckboxRow label="Use structured content" checked={form.use_structured_content} onChange={v => set('use_structured_content', v)}
        description="Use a tool result's structuredContent field exclusively (for servers that only populate it)" />
      {/* Plan mode admits an MCP tool only by name (invariant 89): the names
          are picked here, per tool, with the server's own hints one click
          away as a choice a person makes, never a default. */}
      {(initial?.id) && (
        <div className="form-group">
          <div className="form-group-title">Allowed while planning</div>
          {connected && tools === null && <div className="FormControl-caption">Asking the server for its tools…</div>}
          {connected && tools && tools.length === 0 && <div className="FormControl-caption">The server lists no tools.</div>}
          {connected && tools && tools.length > 0 && (
            <>
              <div className="form-checkbox-group">
                {tools.map(t => {
                  // The server's text, often paragraphs: one line, the rest on hover.
                  const desc = (t.read_only_hint ? 'Marked read-only by the server. ' : '') + (t.description || '');
                  return (
                    <CheckboxRow key={t.original_name} label={t.original_name} checked={form.read_only_tools.includes(t.original_name)}
                      onChange={v => toggleReadOnly(t.original_name, v)}
                      description={desc && <span className="list-clip" title={desc}>{desc}</span>} />
                  );
                })}
              </div>
              <Button size="small" onClick={() => set('read_only_tools', readOnlyHinted(tools))} disabled={readOnlyHinted(tools).length === 0}>
                Select the ones the server marks read-only
              </Button>
            </>
          )}
          {!connected && (
            <div className="FormControl-caption">
              {form.read_only_tools.length > 0 ? 'Saved: ' + form.read_only_tools.join(', ') + ' — connect the server to change the list.' : 'Connect the server to pick which of its tools plan mode may call.'}
            </div>
          )}
        </div>
      )}
      <CheckboxRow label="Enabled" checked={form.enabled} onChange={v => set('enabled', v)} />
    </Stack>
  );
  return (
    <SettingsForm draft={{ ...form, read_only_tools: [...form.read_only_tools].sort() }}>
      {fields}
      <FormActions layout="editor" saveLabel={initial ? 'Save changes' : 'Create MCP server'}
        saving={saving}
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
  return <DetailList values={{
    Name: server.name,
    Endpoint: f.endpoint,
    Status: STATUS_TEXT[server.status] || server.status,
    Authentication: AUTH_MODES.find(m => m.value === f.auth_mode)?.label ?? f.auth_mode,
    'Header names': Object.keys(server.config?.headers ?? {}).join(', '),
    ...(f.auth_mode === 'oauth' && {
      'Client ID': f.oauth_client_id || 'Dynamic registration',
      'Client secret': f.oauth_client_secret ? SECRET_MASK : null,
      Scopes: f.oauth_scopes,
      Authorization: server.has_oauth_token ? 'Saved' : 'Not saved',
    }),
    'Max retry attempts': f.max_retry_attempts === '-1' ? 'Unlimited' : f.max_retry_attempts || '0',
    'Retry backoff (ms)': f.retry_backoff_ms,
    'Protocol version': f.protocol_version || PROTOCOL_VERSIONS[0].label,
    'Structured content': f.use_structured_content,
    'Allowed while planning': f.read_only_tools.join(', ') || 'None',
    'Available tools': tools?.length ? tools.map(tool => (
      <div key={tool.original_name}>
        <code>{tool.original_name}</code>{tool.read_only_hint && ' (marked read-only)'}
        {tool.description && <span className="list-clip" title={tool.description}>{tool.description}</span>}
      </div>
    )) : null,
  }} />;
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
      reload();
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
    } finally {
      setToggling(prev => ({ ...prev, [s.id]: false }));
    }
  };

  const handleSave = async (data: Partial<McpServer>) => {
    // PUT replaces the whole record. Keep a refreshed list toggle unless
    // this draft explicitly changed it.
    const latest = editing && servers.find(s => s.id === editing.id);
    await save(latest && data.enabled === editing.enabled ? { ...data, enabled: latest.enabled } : data);
    bumpGrace();
  };

  const readOnly = !!editing && !rowEditable(editing);
  const form = readOnly && editing ? <McpDetails server={editing} />
    : adding ? <McpForm saving={saving} onSave={handleSave} onCancel={cancel} />
    : editing ? <McpForm saving={saving} initial={editing} onSave={handleSave} onCancel={cancel} onDelete={async () => { if (await remove(editing.id, editing.name)) cancel(); }} onClearAuth={() => handleClearAuth(editing.id)} />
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
                {s.config?.endpoint && <div>{s.config.endpoint}</div>}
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
                  scope={{ row: s, setScope: api.mcpServers.setScope, canPromote: isAdmin, canDemote: canDemoteRow(isAdmin, me?.id, s), onDone: reload }} />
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

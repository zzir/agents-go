import { useState } from 'react';
import { ActionList, Button, TextInput, Label, Link, Select, Stack } from '@primer/react';
import { SecretInput } from '@/components/SecretInput';
import { DetailList } from '@/components/DetailList';
import { FormActions } from '@/components/FormActions';
import { SettingsForm } from '@/components/SettingsForm';
import { CrudPanel, RowActionsMenu, ScopeBadge } from '@/components/CrudPanel';
import { useScopeFilter } from '@/components/ScopeFilter';
import { useTransfer } from '@/components/TransferDialog';
import { filterRows } from '@/lib/listFilter';
import { ReadOnlyContext, canDeleteRow, canDemoteRow, canEditRow, canReference } from '@/lib/access';
import { useMe } from '@/lib/me';
import { ResourceRow } from '@/components/ResourceRow';
import { api } from '@/lib/api';
import { BADGE } from '@/lib/badges';
import { SECRET_MASK } from '@/lib/binding';
import { invalidate, useApi, useCrud } from '@/lib/hooks';
import { fc, seg } from '@/lib/form';
import { toast } from '@/lib/toast';
import { listEmpty } from '@/features/settings/listEmpty';
import { useAgentSetup } from '@/features/settings/AgentSetup';
import { openSettingsTab } from '@/features/settings/settingsLink';
import { SettingsGroup } from '@/features/settings/SettingsGroup';
import { DEFAULT_BASE_URL, decisionModel, PROVIDERS, providerMeta, providerFacts, type ProviderTypeInfo } from '@/lib/providers';

// A configured endpoint and its credential. Agents and fallbacks point
// here by id, so this panel is the one place a model-API key is entered.
interface Provider {
  id: string;
  name: string;
  type?: string;
  auth_mode?: string;
  api_key?: string;
  base_url?: string;
  chatgpt_logged_in?: boolean;
  scope?: string;
  owner_id?: string;
}

interface ProviderFormData {
  name: string;
  type: string;
  auth_mode: string;
  api_key: string;
  base_url: string;
}

const EMPTY: ProviderFormData = { name: '', type: '', auth_mode: '', api_key: '', base_url: '' };

interface ProviderFormProps {
  initial?: ProviderFormData | null;
  // The saved row being edited; Test runs against what is stored.
  providerId?: string;
  onSave: (form: ProviderFormData) => void;
  onCancel?: (() => void) | null;
  onDelete?: (() => void) | null;
  saving?: boolean;
  providerTypes: ProviderTypeInfo[] | null;
}

// testOutcome is what one Test connection answered, in a line.
type TestOutcome = { ok: boolean; text: string };

function ProviderForm({ initial, providerId, onSave, onCancel, onDelete, saving, providerTypes }: ProviderFormProps) {
  const [form, setForm] = useState<ProviderFormData>(initial || EMPTY);
  const set = (k: keyof ProviderFormData, v: string) => setForm(prev => ({ ...prev, [k]: v }));
  // Test connection lists the provider's models with the STORED key: the
  // answer is a count or the status the provider gave, never the key.
  const [testing, setTesting] = useState(false);
  const [tested, setTested] = useState<TestOutcome | null>(null);
  const dirty = !!initial && (form.api_key !== initial.api_key || form.base_url !== initial.base_url || form.type !== initial.type || form.auth_mode !== initial.auth_mode);
  const [model, setModel] = useState(decisionModel(form));
  const runTest = async (decision = false) => {
    if (!providerId) return;
    setTesting(true);
    setTested(null);
    try {
      if (decision) {
        const r = await api.providers.testDecision(providerId, model.trim());
        const d = r.decision;
        const text = [r.ok ? 'Correct' : 'Unexpected choice', d?.choice, (r.elapsed_ms ?? 0) + ' ms',
          'Tokens in/out ' + (d?.input_tokens ?? '—') + '/' + (d?.output_tokens ?? '—')].join(' · ');
        setTested({ ok: !!r.ok, text });
        return;
      }
      const r = await api.providers.test(providerId);
      const text = initial?.auth_mode === 'chatgpt_login'
        ? (r.ok ? 'Signed in to ChatGPT' : 'Sign in to ChatGPT from the provider list.')
        : (r.ok ? `Connected — ${r.model_count ?? 0} models listed` : (r.detail || 'Not connected'));
      setTested({ ok: !!r.ok, text });
    } catch (e) {
      setTested({ ok: false, text: (e as Error).message || 'Not connected' });
    } finally {
      setTesting(false);
    }
  };

  const meta = providerMeta(form.type);
  const supportsChatGPT = meta?.type === 'openai' &&
    (providerFacts(providerTypes, form.type)?.auth_modes?.includes('chatgpt_login') ?? true);
  const chatgpt = supportsChatGPT && form.auth_mode === 'chatgpt_login';
  const systemOne = meta?.type === 'system_one';
  const chat = meta?.type === 'chat_completions';
  const switchBackend = (type: string) => {
    if (type === meta?.value) return;
    setTested(null);
    setModel(decisionModel({ type }));
    setForm({ ...EMPTY, name: form.name, type });
  };

  // A stored key belongs to the destination it was stored for; the server refuses
  // the mask across a change of backend or endpoint, so say so before the save fails.
  const initialBaseURL = initial?.base_url ?? '';
  const destinationChanged = initial &&
    (meta?.type !== providerMeta(initial.type)?.type ||
      form.base_url.trim().replace(/\/+$/, '') !== initialBaseURL.trim().replace(/\/+$/, ''));
  const staleKeyHint = destinationChanged && form.api_key === SECRET_MASK
    ? 'The stored key belongs to the previous destination — enter a new one or clear it'
    : undefined;

  // Keep an explicit destination in view throughout an edit. For the default
  // endpoint, leave the stored URL empty even after opening the disclosure.
  const baseURL = fc('Base URL', <TextInput block value={form.base_url}
    onChange={e => set('base_url', e.target.value)} placeholder={systemOne ? 'https://api.typesafe.ai/v1' : DEFAULT_BASE_URL} />,
    systemOne ? 'HTTPS base URL without /systemone. For Bailian, replace WORKSPACE with the workspace ID and check the region.' : (chat ? 'Enter the API base URL without /chat/completions. ' : '') + 'Leave blank to use the server default.');

  return (
    <SettingsForm draft={form}>
      <Stack gap="normal" className="settings-editor-fields">
        {fc('Name', <TextInput block value={form.name} onChange={e => set('name', e.target.value)}
          placeholder={meta ? `e.g. My ${meta.badge} account` : 'Provider name'} />)}
        {meta
          ? seg('Backend', meta.value, PROVIDERS.map(p => [p.value, p.label] as const), switchBackend, null, { narrow: 'dropdown' })
          : fc('Backend', <Select block name="type" value={form.type} onChange={e => switchBackend(e.target.value)}>
              <Select.Option value={form.type} disabled>Unsupported ({form.type})</Select.Option>
              {PROVIDERS.map(p => <Select.Option key={p.type} value={p.value}>{p.label}</Select.Option>)}
            </Select>, 'Choose a supported backend and configure its credentials. Check the model IDs on agents and fallbacks using this provider.')}
        {supportsChatGPT && seg('Authentication', form.auth_mode,
          [['', 'API key'], ['chatgpt_login', 'ChatGPT sign-in']], mode => {
            // ChatGPT tokens are only sent to ChatGPT. Drop both API-key fields.
            if (mode === 'chatgpt_login') setForm(prev => ({ ...prev, auth_mode: mode, api_key: '', base_url: '' }));
            else set('auth_mode', mode);
          }, chatgpt && initial?.auth_mode !== 'chatgpt_login' ? 'Save this provider, then choose Sign in from the list.' : null)}
        {meta && !chatgpt && <>
          {fc('API key', <SecretInput block value={form.api_key}
            onChange={e => set('api_key', e.target.value)} placeholder="sk-…" />,
            staleKeyHint ?? (initial?.api_key && !form.api_key ? 'Saving with an empty key removes the stored key.' : null))}
          {systemOne && <Stack direction="horizontal" gap="condensed">
            {['https://api.typesafe.ai/v1', 'https://WORKSPACE.cn-beijing.maas.aliyuncs.com/compatible-mode/v1'].map((url, index) =>
              <Button key={url} size="small" onClick={() => {
                setForm(prev => ({ ...prev, base_url: url, api_key: '' }));
                setModel(decisionModel({ type: form.type, base_url: url }));
                setTested(null);
              }}>{index ? 'Use Bailian URL' : 'Use Jev URL'}</Button>)}
          </Stack>}
          {systemOne || chat || initialBaseURL ? baseURL : (
            <div className="settings-groups">
              <SettingsGroup title="Custom endpoint" summary={form.base_url.trim() || 'Server default'}>
                {baseURL}
              </SettingsGroup>
            </div>
          )}
        </>}
        {providerId && !chatgpt && (systemOne || meta?.type === 'openai') &&
          fc('Test decision model', <TextInput block value={model} disabled={testing} onChange={e => { setModel(e.target.value); setTested(null); }}
            trailingAction={<TextInput.Action onClick={() => runTest(true)} disabled={testing || dirty || !model.trim()}>Test decision</TextInput.Action>} />,
          'Sends one synthetic example to the saved endpoint. Charges may apply.')}
        {meta && providerId && (
          <div className="provider-test">
            {systemOne && testing && <span role="status">Testing…</span>}
            {!systemOne && <Button size="small" onClick={() => runTest()} disabled={testing || dirty}>{testing ? 'Testing…' : 'Test connection'}</Button>}
            {dirty
              ? <span className="FormControl-caption">Save first — the test uses the stored key and endpoint</span>
              : tested && <span className={'FormControl-caption provider-test-result ' + (tested.ok ? 'provider-test-ok' : 'provider-test-bad')}>{tested.text}</span>}
          </div>
        )}
      </Stack>
      <FormActions saveLabel={providerId ? 'Save changes' : 'Create provider'}
        saving={saving} saveDisabled={!meta || !!staleKeyHint || (systemOne && (!form.api_key.trim() || !form.base_url.trim() || form.base_url.includes('WORKSPACE')))} onSave={() => onSave(form)} onCancel={onCancel} onDelete={onDelete} />
    </SettingsForm>
  );
}

function ProviderDetails({ provider }: { provider: Provider }) {
  const meta = providerMeta(provider.type);
  const chatgpt = meta?.type === 'openai' && provider.auth_mode === 'chatgpt_login';
  return <DetailList values={{
    Name: provider.name,
    Backend: meta?.label ?? `Unsupported (${provider.type})`,
    'Next step': !meta ? 'Ask the provider owner to choose a supported backend.' : null,
    Authentication: !meta ? null : chatgpt ? 'ChatGPT sign-in' : 'API key',
    'Sign-in status': chatgpt ? (provider.chatgpt_logged_in ? 'Signed in' : 'Signed out') : null,
    'API key': meta && !chatgpt && provider.api_key ? SECRET_MASK : null,
    'Base URL': chatgpt ? null : provider.base_url || (meta ? 'Server default' : null),
  }} />;
}

export function ProviderPanel() {
  const { me } = useMe();
  const [, requestAgent] = useAgentSetup();
  const createAgent = (id: string) => {
    requestAgent(id);
    openSettingsTab('agents');
  };
  const isAdmin = me?.role === 'admin';
  const rowEditable = (p: Provider) => canEditRow(isAdmin, me?.id, p);
  const { items: providers, loading, error, adding, editing, startAdd, startEdit, cancel, save, saving, remove, reload } =
    useCrud<Provider, ProviderFormData>(api.providers, 'providers');
  const [query, setQuery] = useState('');
  const scopeFilter = useScopeFilter();
  const rows = filterRows(providers, { mine: !!scopeFilter?.mine, meId: me?.id, query }, p => `${p.name} ${p.base_url || ''} ${p.type || ''}`);
  const transfer = useTransfer({ kindLabel: 'Providers', setOwner: api.providers.setOwner, onDone: reload });
  const { data: providerTypes } = useApi<ProviderTypeInfo[]>(() => api.providerTypes.list() as Promise<ProviderTypeInfo[]>, [], 'provider-types');
  // Sign-in is a two-step manual-paste flow (decisions §5.41): handleLogin
  // opens the authorize popup and reveals the paste field; handleComplete
  // redeems the pasted URL.
  const [pasteURL, setPasteURL] = useState<Record<string, string>>({});
  const [awaiting, setAwaiting] = useState<Record<string, boolean>>({});
  const [completing, setCompleting] = useState<Record<string, boolean>>({});
  // The authorize URL behind the paste field's link, for a blocked popup.
  const [authorizeURL, setAuthorizeURL] = useState<Record<string, string>>({});

  const handleLogin = async (id: string) => {
    // Opened on the click, before the await: a popup opened after one is
    // not the click's any more and gets blocked.
    const popup = window.open('', 'chatgpt_oauth', 'width=500,height=700');
    try {
      const d = await api.chatgpt.login(id) as { authorize_url: string };
      if (popup) popup.location.href = d.authorize_url;
      setAuthorizeURL(prev => ({ ...prev, [id]: d.authorize_url }));
      setPasteURL(prev => ({ ...prev, [id]: '' }));
      setAwaiting(prev => ({ ...prev, [id]: true }));
    } catch (e) {
      popup?.close();
      toast.error((e as Error).message);
    }
  };

  const handleComplete = async (id: string) => {
    const url = (pasteURL[id] || '').trim();
    if (!url) return;
    setCompleting(prev => ({ ...prev, [id]: true }));
    try {
      await api.chatgpt.complete(id, url);
      setAwaiting(prev => ({ ...prev, [id]: false }));
      reload();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setCompleting(prev => ({ ...prev, [id]: false }));
    }
  };

  const handleLogout = async (id: string) => {
    try {
      await api.chatgpt.logout(id);
      reload();
    } catch (e) {
      toast.error((e as Error).message);
    }
  };

  const toForm = (p: Provider): ProviderFormData => ({
    name: p.name, type: p.type || '', auth_mode: p.auth_mode || '',
    api_key: p.api_key || '', base_url: p.base_url || '',
  });

  const saveAndHint = async (f: ProviderFormData) => {
    const ok = await save(f);
    if (ok && editing) invalidate('provider-models:' + editing.id);
    if (ok && adding) {
      setQuery('');
      if (f.auth_mode === 'chatgpt_login') toast.info('Sign in to ChatGPT to use this provider.');
      else if (!f.api_key || f.api_key === SECRET_MASK) toast.info('Add an API key to use this provider.');
      else toast.success('Provider saved. Open its actions menu and choose New agent.');
    }
    return ok;
  };
  const readOnly = !!editing && !rowEditable(editing);
  const form = readOnly && editing ? <ProviderDetails provider={editing} />
    : adding ? <ProviderForm saving={saving} onSave={saveAndHint} onCancel={cancel} providerTypes={providerTypes} />
    : editing ? (
      <ProviderForm saving={saving}
        initial={toForm(editing)}
        providerId={editing.id}
        onSave={saveAndHint}
        onCancel={cancel}
        onDelete={async () => { if (await remove(editing.id, editing.name)) cancel(); }}
        providerTypes={providerTypes}
      />
    ) : null;

  const title = adding ? 'New provider' : readOnly ? 'Provider details' : editing ? 'Edit provider' : 'Providers';
  return (
    <ReadOnlyContext value={readOnly}>
      <CrudPanel title={title} onAdd={startAdd} onCancel={cancel} form={form} loading={loading} error={error} onRetry={reload} isEmpty={rows.length === 0}
        search={{ value: query, onChange: setQuery, placeholder: 'Search providers' }}
        onDelete={editing && canDeleteRow(isAdmin, me?.id, editing)
          ? async () => { if (await remove(editing.id, editing.name)) cancel(); } : null}
        {...listEmpty({ noun: 'providers', addLabel: 'New provider', total: providers.length, query, mine: !!scopeFilter?.mine,
          hint: 'A provider gives agents access to models.', addHint: 'Choose New provider to use an API key or sign in to ChatGPT.' })}>
        {rows.map(p => {
          const meta = providerMeta(p.type);
          const chatgpt = meta?.type === 'openai' && p.auth_mode === 'chatgpt_login';
          // A new agent is private. An admin browsing All can see endpoints
          // belonging to other users that their own agents cannot reference.
          const canUse = !!meta && canReference({ scope: 'private', owner_id: me?.id }, p) &&
            (chatgpt ? p.chatgpt_logged_in : !!p.api_key);
          return (
            <ResourceRow key={p.id}
              status={chatgpt ? {
                color: p.chatgpt_logged_in ? 'var(--fgColor-success)' : 'var(--fgColor-attention)',
                label: p.chatgpt_logged_in ? 'Signed in to ChatGPT' : 'Not signed in to ChatGPT',
              } : undefined}
              title={p.name} onOpen={() => startEdit(p)}
              badges={<><ScopeBadge row={p} meId={me?.id} /><Label variant={BADGE.type}>{meta?.badge ?? 'Unsupported'}</Label></>}
              sub={!meta ? 'Reconfiguration required' : !chatgpt && (p.base_url || 'Server default')}
              connectionAction={chatgpt && rowEditable(p) && !p.chatgpt_logged_in && !awaiting[p.id] &&
                <Button size="small" onClick={() => handleLogin(p.id)}>Sign in</Button>}
              actions={<>
                <RowActionsMenu name={p.name} editReadOnly={!rowEditable(p)} onEdit={() => startEdit(p)}
                  firstAction={canUse && <ActionList.Item onSelect={() => createAgent(p.id)}>New agent</ActionList.Item>}
                  onTransfer={isAdmin ? () => transfer.start(p) : undefined}
                  scope={{ row: p, setScope: api.providers.setScope, canPromote: isAdmin, canDemote: canDemoteRow(isAdmin, me?.id, p), onDone: reload }}>
                  {chatgpt && rowEditable(p) && p.chatgpt_logged_in &&
                    <ActionList.Item onSelect={() => void handleLogout(p.id)}>Sign out</ActionList.Item>}
                </RowActionsMenu>
              </>}
            >
              {chatgpt && rowEditable(p) && !p.chatgpt_logged_in && awaiting[p.id] && (
                <div className="provider-sign-in">
                  <TextInput size="small" className="provider-paste-input"
                    aria-label="Paste the ChatGPT callback URL"
                    placeholder="Paste callback URL from popup…"
                    value={pasteURL[p.id] || ''}
                    onChange={e => setPasteURL(prev => ({ ...prev, [p.id]: e.target.value }))}
                    onKeyDown={e => { if (e.key === 'Enter' && !completing[p.id]) handleComplete(p.id); }} />
                  <Button size="small" variant="primary" loading={!!completing[p.id]}
                    onClick={() => handleComplete(p.id)}>Complete</Button>
                  <Button size="small" variant="invisible"
                    onClick={() => setAwaiting(prev => ({ ...prev, [p.id]: false }))}>Cancel</Button>
                  {authorizeURL[p.id] && (
                    <Link href={authorizeURL[p.id]} target="_blank" rel="noopener">Open sign-in page</Link>
                  )}
                </div>
              )}
            </ResourceRow>
          );
        })}
      </CrudPanel>
      {transfer.dialog}
    </ReadOnlyContext>
  );
}

export default ProviderPanel;

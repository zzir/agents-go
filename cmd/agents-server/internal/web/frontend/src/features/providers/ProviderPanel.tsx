import { useState } from 'react';
import { ActionList, Button, TextInput, Label, Link, Select, Stack } from '@primer/react';
import { SecretInput } from '@/components/SecretInput';
import { DetailList } from '@/components/DetailList';
import { FormActions } from '@/components/FormActions';
import { LoadError } from '@/components/LoadError';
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
import { usePanelSearch } from '@/lib/panelSearch';
import { invalidate, useApi, useCrud } from '@/lib/hooks';
import { fc } from '@/lib/form';
import { toast } from '@/lib/toast';
import { listEmpty } from '@/features/settings/listEmpty';
import { useAgentSetup, useSetupStep } from '@/features/settings/AgentSetup';
import { openSettingsTab } from '@/features/settings/settingsLink';
import { SettingsGroup } from '@/features/settings/SettingsGroup';
import { DEFAULT_BASE_URL, readyForChat, decisionModel, decisionURL, supportsDecisions, PROVIDERS, providerMeta, providerFacts, type ProviderTypeInfo } from '@/lib/providers';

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
  const [testModel, setTestModel] = useState<string>();
  const model = testModel ?? decisionModel(form);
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
  const decisions = supportsDecisions(form, providerTypes);
  const capabilities = systemOne ? 'Decision models only' : decisions ? 'Responses and decision models' : '';
  const switchBackend = (type: string) => {
    if (type === meta?.value) return;
    setTested(null);
    setTestModel(undefined);
    setForm({ ...EMPTY, name: form.name, type });
  };

  // A stored key belongs to the destination it was stored for; the server refuses
  // the mask across a change of backend or endpoint, so say so before the save fails.
  const initialBaseURL = initial?.base_url ?? '';
  const destinationChanged = initial &&
    (meta?.type !== providerMeta(initial.type)?.type ||
      form.base_url.trim().replace(/\/+$/, '') !== initialBaseURL.trim().replace(/\/+$/, ''));
  const staleKeyHint = destinationChanged && form.api_key === SECRET_MASK
    ? (systemOne ? 'Enter a new API key for this address.' : 'The stored key belongs to the previous destination — enter a new one or clear it')
    : undefined;

  // Keep an explicit destination in view throughout an edit. For the default
  // endpoint, leave the stored URL empty even after opening the disclosure.
  const invalidURL = systemOne && !!form.base_url.trim() && !decisionURL(form.base_url.trim());
  const saveIssue = !form.name.trim() ? 'Enter a name' : !meta ? 'Choose a backend'
    : staleKeyHint || (systemOne && !form.api_key.trim()) ? 'Update the API key'
    : invalidURL || (systemOne && !form.base_url.trim()) ? 'Check the base URL' : undefined;
  const baseURL = fc('Base URL', <TextInput block value={form.base_url} validationStatus={invalidURL ? 'error' : undefined}
    onChange={e => {
      set('base_url', e.target.value);
      setTested(null);
      setTestModel(undefined);
    }} placeholder={systemOne ? 'https://example.com/v1' : DEFAULT_BASE_URL} />,
    systemOne ? 'Use the HTTPS API root without /systemone.' : (chat ? 'Enter the API base URL without /chat/completions. ' : '') + 'Leave blank to use the server default.',
    { required: systemOne, missing: systemOne && !form.base_url.trim(), error: invalidURL ? 'Enter an HTTPS API root without credentials, query parameters, a fragment or an operation name.' : undefined });
  const testSummary = systemOne ? 'Decisions' : decisions ? 'Connection and decisions' : 'Connection';

  return (
    <SettingsForm draft={form}>
      <Stack gap="normal" className="settings-editor-fields">
        {fc('Name', <TextInput block value={form.name} onChange={e => set('name', e.target.value)}
          placeholder={meta ? `e.g. My ${meta.badge} account` : 'Provider name'} />, null, { missing: !form.name.trim() })}
        <div className="settings-field-pair">
          {fc('Backend', <Select block name="type" value={meta?.value ?? form.type} onChange={e => switchBackend(e.target.value)}>
            {!meta && <Select.Option value={form.type} disabled>Unsupported ({form.type})</Select.Option>}
            {PROVIDERS.map(p => <Select.Option key={p.type} value={p.value}>{p.label}</Select.Option>)}
          </Select>, meta ? capabilities : 'Choose a supported backend and configure its credentials. Check the model IDs on agents and fallbacks using this provider.', { missing: !meta })}
          {supportsChatGPT && fc('Authentication', <Select block name="auth_mode" value={form.auth_mode} onChange={e => {
            const mode = e.target.value;
            setTested(null);
            setTestModel(undefined);
            // ChatGPT tokens are only sent to ChatGPT. Drop both API-key fields.
            if (mode === 'chatgpt_login') setForm(prev => ({ ...prev, auth_mode: mode, api_key: '', base_url: '' }));
            else set('auth_mode', mode);
          }}>
            <Select.Option value="">API key</Select.Option>
            <Select.Option value="chatgpt_login">ChatGPT sign-in</Select.Option>
          </Select>, chatgpt && initial?.auth_mode !== 'chatgpt_login' ? 'Save this provider, then choose Sign in from the list.' : null)}
        </div>
        {meta && !chatgpt && <>
          {fc('API key', <SecretInput aria-label="API key" block value={form.api_key}
            onChange={e => { set('api_key', e.target.value); setTested(null); }} placeholder="sk-…" />,
            staleKeyHint ?? (initial?.api_key && !form.api_key && !systemOne ? 'Saving with an empty key removes the stored key.' : null),
            { required: systemOne, missing: !!staleKeyHint || (systemOne && !form.api_key.trim()) })}
          {systemOne || chat || initialBaseURL ? baseURL : (
            <div className="settings-groups">
              <SettingsGroup title="Custom endpoint" summary={form.base_url.trim() || 'Server default'}>
                {baseURL}
              </SettingsGroup>
            </div>
          )}
        </>}
        {meta && providerId && (
          <div className="settings-groups">
            <SettingsGroup title="Test provider" summary={testSummary}>
              <Stack gap="condensed">
                {dirty && <span className="FormControl-caption">Save changes before testing the stored credentials.</span>}
                {!dirty && !chatgpt && !form.api_key && <span className="FormControl-caption">Save an API key to test this provider.</span>}
                {!systemOne && <div><Button size="small" onClick={() => runTest()} disabled={testing || dirty || (!chatgpt && !form.api_key)}>Test connection</Button></div>}
                {decisions && <>
                  {fc('Decision model', <TextInput block value={model} placeholder="Model ID" disabled={testing}
                    onChange={e => { setTestModel(e.target.value); setTested(null); }} />,
                  !systemOne && !form.base_url ? 'Sends one example to api.openai.com. Charges may apply.'
                    : 'Sends one example to the saved endpoint. Charges may apply.')}
                  <div><Button size="small" onClick={() => runTest(true)}
                    disabled={testing || dirty || !form.api_key || !model.trim()}>Test decision</Button></div>
                </>}
                <div role="status" className="provider-test">
                  {testing ? 'Testing…' : !dirty && tested && <span className={'FormControl-caption ' + (tested.ok ? 'provider-test-ok' : 'provider-test-bad')}>{tested.text}</span>}
                </div>
              </Stack>
            </SettingsGroup>
          </div>
        )}
      </Stack>
      <FormActions saveLabel={providerId ? 'Save changes' : 'Create provider'}
        saving={saving} saveIssue={saveIssue}
        onSave={() => onSave({ ...form, base_url: form.base_url.trim() })} onCancel={onCancel} onDelete={onDelete} />
    </SettingsForm>
  );
}

function ProviderDetails({ provider, providerTypes }: { provider: Provider; providerTypes: ProviderTypeInfo[] | null }) {
  const meta = providerMeta(provider.type);
  const chatgpt = meta?.type === 'openai' && provider.auth_mode === 'chatgpt_login';
  return <DetailList values={{
    Name: provider.name,
    Backend: meta?.label ?? `Unsupported (${provider.type})`,
    Capabilities: meta?.type === 'system_one' ? 'Decision models only'
      : supportsDecisions(provider, providerTypes) ? 'Responses and decision models' : null,
    'Next step': !meta ? 'Ask the provider owner to choose a supported backend.' : null,
    Authentication: !meta ? null : chatgpt ? 'ChatGPT sign-in' : 'API key',
    'Sign-in status': chatgpt ? (provider.chatgpt_logged_in ? 'Signed in' : 'Signed out') : null,
    'API key': meta && !chatgpt && provider.api_key ? SECRET_MASK : null,
    'Base URL': chatgpt ? null : provider.base_url || (meta ? 'Server default' : null),
  }} />;
}

export function ProviderPanel() {
  const { me } = useMe();
  const [, requestAgent, setup] = useAgentSetup();
  const createAgent = (p: Provider, decision = false) => {
    requestAgent({ providerId: p.id, decision, model: decision ? decisionModel(p) : '' });
    openSettingsTab('agents');
  };
  const isAdmin = me?.role === 'admin';
  const rowEditable = (p: Provider) => canEditRow(isAdmin, me?.id, p);
  const { items: providers, loading, error, adding, editing, startAdd, startEdit, cancel, save, saving, remove, reload } =
    useCrud<Provider, ProviderFormData>(api.providers, 'providers');
  const onCreated = useSetupStep(setup?.tab === 'providers', loading || !!error,
    !providers.length && !adding && !editing ? startAdd : undefined, id => {
      const p = providers.find(row => row.id === id);
      if (p && readyForChat(p, me?.id)) createAgent(p);
    });
  const [query, setQuery] = usePanelSearch();
  const scopeFilter = useScopeFilter();
  const rows = filterRows(providers, { mine: !!scopeFilter?.mine, meId: me?.id, query }, p => `${p.name} ${p.base_url || ''} ${p.type || ''}`);
  const transfer = useTransfer({ kindLabel: 'Providers', setOwner: api.providers.setOwner, onDone: reload });
  const { data: providerTypes, error: typesError, reload: retryTypes } = useApi<ProviderTypeInfo[]>(() => api.providerTypes.list() as Promise<ProviderTypeInfo[]>, [], 'provider-types');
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
      await reload();
      onCreated?.(id);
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
    const ok = await save(f, onCreated);
    if (ok && editing) invalidate('provider-models:' + editing.id);
    if (ok && adding) {
      setQuery('');
      if (f.auth_mode === 'chatgpt_login') toast.info('Sign in to ChatGPT to use this provider.');
      else if (!f.api_key || f.api_key === SECRET_MASK) toast.info('Add an API key to use this provider.');
      else if (f.type === 'system_one') toast.success('Provider saved. Open its actions menu and choose New decision agent.');
      else if (!setup) toast.success('Provider saved. Open its actions menu and choose New agent.');
    }
    return ok;
  };
  const readOnly = !!editing && !rowEditable(editing);
  const form = readOnly && editing ? <ProviderDetails provider={editing} providerTypes={providerTypes} />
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
        description={typesError ? <LoadError what="provider capabilities" error={typesError} onRetry={retryTypes} />
          : setup && adding ? 'A provider connects the workbench to your model service.' : undefined}
        search={{ value: query, onChange: setQuery, placeholder: 'Search providers' }}
        onDelete={editing && canDeleteRow(isAdmin, me?.id, editing)
          ? async () => { if (await remove(editing.id, editing.name)) cancel(); } : null}
        {...listEmpty({ noun: 'providers', addLabel: 'New provider', total: providers.length, query, mine: !!scopeFilter?.mine,
          hint: 'A provider gives agents access to models.', addHint: 'Choose New provider to use an API key or sign in to ChatGPT.' })}>
        {rows.map(p => {
          const meta = providerMeta(p.type);
          const chatgpt = meta?.type === 'openai' && p.auth_mode === 'chatgpt_login';
          const ready = readyForChat(p, me?.id);
          const decision = !!meta && !!p.api_key && canReference({ scope: 'private', owner_id: me?.id }, p) && supportsDecisions(p, providerTypes);
          return (
            <ResourceRow key={p.id}
              status={chatgpt ? {
                color: p.chatgpt_logged_in ? 'var(--fgColor-success)' : 'var(--fgColor-attention)',
                label: p.chatgpt_logged_in ? 'Signed in to ChatGPT' : 'Not signed in to ChatGPT',
              } : undefined}
              title={p.name} onOpen={() => startEdit(p)}
              badges={<><ScopeBadge row={p} meId={me?.id} /><Label variant={BADGE.type}>{meta?.badge ?? 'Unsupported'}</Label></>}
              sub={!meta ? 'Reconfiguration required' : !chatgpt && (p.base_url || 'Server default')}
              connectionAction={setup && ready
                ? <Button size="small" variant="primary" onClick={() => createAgent(p)}>Create agent</Button>
                : chatgpt && rowEditable(p) && !p.chatgpt_logged_in && !awaiting[p.id] &&
                  <Button size="small" onClick={() => handleLogin(p.id)}>Sign in</Button>}
              actions={<>
                <RowActionsMenu name={p.name} editReadOnly={!rowEditable(p)} onEdit={() => startEdit(p)}
                  firstAction={<>
                    {ready && <ActionList.Item onSelect={() => createAgent(p)}>New agent</ActionList.Item>}
                    {decision && <ActionList.Item onSelect={() => createAgent(p, true)}>New decision agent</ActionList.Item>}
                  </>}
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

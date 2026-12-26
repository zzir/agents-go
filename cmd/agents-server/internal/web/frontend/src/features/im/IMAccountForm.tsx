import { useId, useState } from 'react';
import { Button, Checkbox, CounterLabel, Flash, FormControl, Heading, Select, Stack, Textarea, TextInput } from '@primer/react';
import { CheckIcon, CopyIcon } from '@primer/octicons-react';
import { Disclosure } from '@/components/Disclosure';
import { SecretInput } from '@/components/SecretInput';
import { AgentAvatar } from '@/components/AgentAvatar';
import { ScopeHint, collidingNames } from '@/components/AgentPicker';
import { LoadError } from '@/components/LoadError';
import { Loading } from '@/components/Loading';
import { CheckboxRow } from '@/components/CheckboxRow';
import { HubEditor } from '@/components/HubEditor';
import { InlineMeta } from '@/components/InlineMeta';
import { NewWorkspaceDialog } from '@/features/chat/WorkspaceControls';
import { slackMcpEndpoint } from '@/features/mcp/slackMcp';
import { api, type ApiSchemas, type IMDefinition } from '@/lib/api';
import { composerWorkspaceRows, workspaceLabel, type SandboxLite, type Workspace } from '@/lib/binding';
import { fc, seg } from '@/lib/form';
import { invalidate, useApi, useCopy } from '@/lib/hooks';
import { useMe } from '@/lib/me';
import { parseOptionalPositive } from '@/lib/numericField';
import { toast } from '@/lib/toast';
import { hasMemory, responseModeHint } from './imAgent';
import { IMStatusLabel } from './IMControls';
import { IMIDs, slackIDs } from './IMIDs';
import { BehaviorFields, useBehavior } from './IMDefinitionForm';
import { IMMetadata } from './IMMetadata';

type Agent = ApiSchemas['store.AgentConfig'];
type Account = ApiSchemas['handler.IMAccount'];

function draft(a: Account) {
  return {
    name: a.name || '', enabled: !!a.enabled,
    file_replies: !!a.file_replies, image_reading: !!a.image_reading,
    workspace_id: a.workspace_id || '',
    bot_token: a.bot_token || '', app_token: a.app_token || '',
    instructions: a.instructions || '', access: a.access || 'listed', concurrency: String(a.concurrency || 4),
    members: (a.members || []).join(', '), channels: (a.channels || []).join(', '),
    approvers: (a.approvers || []).join(', '), dm_approver: a.dm_approver || '', unified_approvals: !!a.unified_approvals,
    peers: a.peers || [],
    mcp_servers: a.mcp_servers || [], allow_scheduled_peers: !!a.allow_scheduled_peers,
    task_agents: a.task_agents || [], task_workflows: a.task_workflows || [], task_commands: !!a.task_commands,
  };
}

function FileScope({ name, installed, granted, enabled }: {
  name: string; installed: boolean; granted?: boolean; enabled: boolean;
}) {
  return (
    <span className="im-caption im-file-scope">
      <code>{name}</code>
      {installed ? <IMStatusLabel status={granted ? 'enabled' : granted === false && enabled ? 'unknown' : 'disabled'}>
        {granted ? 'Granted' : granted === false ? 'Missing' : 'Not checked'}
      </IMStatusLabel> : enabled ? 'Included in manifest' : 'Optional'}
    </span>
  );
}

function ServerTools({ id }: { id: string }) {
  const { data, error, reload } = useApi(() => api.mcpServers.tools(id) as Promise<ApiSchemas['handler.mcpToolInfo'][]>, [id]);
  if (error) return <LoadError what="MCP tools" error={error} onRetry={reload} />;
  if (!data) return <Loading kind="inline" />;
  const available = data.filter(tool => tool.enabled !== false && !tool.blocked_in_im);
  const blocked = data.filter(tool => tool.enabled === false || tool.blocked_in_im);
  return (
    <Stack gap="condensed" paddingBlock="condensed">
      {available.length ? (
        <Disclosure variant="plain" label={<>Available in IM <CounterLabel>{available.length}</CounterLabel></>}>
          {available.map(tool => <p className="im-caption" key={tool.name}><code>{tool.name}</code>{tool.description}</p>)}
        </Disclosure>
      ) : <span className="im-caption">No tools available in IM.</span>}
      {!!blocked.length && (
        <Disclosure variant="plain" label={<>Excluded from IM <CounterLabel>{blocked.length}</CounterLabel></>}>
          <p className="im-caption">IM blocks Slack actions by name. Manage disabled tools in Settings → MCP servers.</p>
          {blocked.map(tool => <p className="im-caption" key={tool.name}><code>{tool.name}</code>
            {tool.enabled === false ? 'Disabled' : 'IM policy'}</p>)}
        </Disclosure>
      )}
    </Stack>
  );
}

function Manifest({ draft, disabled }: { draft: ApiSchemas['handler.imManifestRequest']; disabled: boolean }) {
  const [value, setValue] = useState<{ json: string; notice: string }>();
  const [loading, setLoading] = useState(false);
  const { copy, copied } = useCopy();
  const generate = async () => {
    setLoading(true);
    try {
      const manifest = await api.im.manifest(draft) as { display_information?: { description?: string } };
      setValue({ json: JSON.stringify(manifest, null, 2), notice: manifest.display_information?.description ?? '' });
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setLoading(false);
    }
  };
  return (
    <div>
      <div className="im-line">
        <Button size="small" disabled={disabled || loading} onClick={() => void generate()}>Generate manifest</Button>
        {value && <div className="im-actions">
          {value.notice && <Button size="small" leadingVisual={copied === 'notice' ? CheckIcon : CopyIcon}
            onClick={() => void copy(value.notice, 'notice')}>{copied === 'notice' ? 'Copied' : 'Copy privacy notice'}</Button>}
          <Button size="small" leadingVisual={copied === 'json' ? CheckIcon : CopyIcon}
            onClick={() => void copy(value.json, 'json')}>{copied === 'json' ? 'Copied' : 'Copy JSON'}</Button>
        </div>}
      </div>
      {value && <pre className="im-manifest" tabIndex={0} aria-label="Slack app manifest">{value.json}</pre>}
      <p className="im-caption">Under Basic Information, create an app-level token with connections:write. Upgrading to agent_view is permanent.</p>
    </div>
  );
}

export function IMAccountForm({ initial: existing, source, accounts, agents, onClose, onCreated, onStop, onReview, onEditBehavior, sourceUnavailable, stale }: {
  initial?: Account; source?: IMDefinition; accounts: Account[]; agents: Agent[]; onClose: () => void; onCreated?: () => void; onStop?: () => Promise<boolean>;
  onReview?: () => void; onEditBehavior?: () => void; sourceUnavailable?: boolean; stale?: boolean;
}) {
  // Keep completed steps if Slack rejects the settings. A retry must update
  // the same disabled connection without creating another agent or draft.
  const [savedSource, setSavedSource] = useState<IMDefinition>();
  const [savedAccount, setSavedAccount] = useState<Account>();
  const behavior = useBehavior(agents);
  const selected = source || savedSource;
  const creating = !existing && !selected;
  const fields = selected || behavior.values;
  const initial: Account = existing || savedAccount || {
    name: selected?.name, definition_id: selected?.id, definition_version: selected?.version,
    definition_name: selected?.name, description: fields.description,
    agent_config_id: fields.agent_config_id, response_mode: fields.response_mode,
  };
  const { me } = useMe();
  const { data: machines, error: machineError, reload: retryMachines } = useApi(() => api.sandboxes.list() as Promise<SandboxLite[]>, [], 'sandboxes');
  const { data: workspaces, mutateData, error: workspaceError, reload: retryWorkspaces } = useApi(() => api.workspaces.list() as Promise<Workspace[]>, [], 'workspaces');
  const { data: mcp, error: mcpError, reload: retryMCP } = useApi(api.mcpServers.list, [], 'mcp-servers');
  const { data: workflows, error: workflowError, reload: retryWorkflows } = useApi(api.workflows.list, [], 'workflows');
  const providers = useApi(api.providers.list, [], 'providers');
  const [creatingWorkspace, setCreatingWorkspace] = useState(false);
  const [saving, setSaving] = useState(false);
  const [stopping, setStopping] = useState(false);
  const [error, setError] = useState('');
  const [form, setForm] = useState(() => draft(initial));
  const set = <K extends keyof typeof form>(key: K, v: typeof form[K]) => setForm(old => ({ ...old, [key]: v }));
  const setReviewer = (value: string) => setForm(old => ({
    ...old, dm_approver: value,
    unified_approvals: old.unified_approvals && !!value.trim() && value.trim() === old.dm_approver.trim(),
  }));
  const visible = agents.filter((a): a is Agent & { id: string } =>
    !!a.id && (a.scope === 'global' || (!!me?.id && me.id === a.owner_id)));
  const agent = visible.find(a => a.id === initial.agent_config_id);
  const model = initial.image_model || agent?.model;
  const provider = initial.image_provider || providers.data?.find(p => p.id === agent?.provider_id)?.name;
  const visionReady = !!(agent?.behavior?.vision && model && provider);
  const verified = agent && initial.image_reading && initial.vision_verified;
  // Consent applies only to the model shown beside the checkbox.
  const [confirmed, setConfirmed] = useState('');
  const target = JSON.stringify([agent?.id, agent?.provider_id, provider, model]);
  const verify = form.image_reading && !verified && visionReady && confirmed === target;
  const settingsChanged = verify || JSON.stringify(form) !== JSON.stringify(draft(initial));
  const dirty = settingsChanged || (creating && behavior.dirty);
  const memory = agent && hasMemory(agent);
  const taskAgents = visible.filter(hasMemory);
  const duplicates = collidingNames(taskAgents);
  const missingAgents = form.task_agents.filter(id => !taskAgents.some(a => a.id === id));
  const availableWorkflows = (workflows || []).filter(w => w.id && (w.scope === 'global' || (!!me?.id && w.owner_id === me.id))
    && !!w.steps?.length && w.steps.every(step => !!step.agent_config_id && form.task_agents.includes(step.agent_config_id)
      && taskAgents.some(a => a.id === step.agent_config_id)));
  const missingWorkflows = form.task_workflows.filter(id => !availableWorkflows.some(w => w.id === id));
  const commandReady = !!form.workspace_id && !!agent?.behavior?.background_commands;
  const selectedAgents = taskAgents.filter(a => form.task_agents.includes(a.id) || a.id === agent?.id);
  const serverIDs = new Set(selectedAgents.flatMap(a => a.tools || []));
  const servers = (mcp || []).filter(s => s.id && serverIDs.has(s.id)
    && s.scope === 'global' && !slackMcpEndpoint(s.config?.endpoint));
  const unavailable = form.mcp_servers.filter(id => !servers.some(s => s.id === id && s.enabled));
  const hasUnavailable = !!mcp && unavailable.length > 0;
  const peers = accounts.filter(a => a.owned && !!a.id && a.id !== initial.id &&
    !!initial.team_id && a.team_id === initial.team_id && !!a.bot_user_id);
  const missingPeers = form.peers.filter(id => !peers.some(p => p.id === id));
  const name = creating ? behavior.values.name : form.name.trim();
  const description = initial.description || '';
  // Match Go rune counts, including characters outside the BMP.
  const nameTooLong = [...name].length > 35;
  const descriptionTooLong = [...description].length > 300;
  const nameTaken = (!creating || settingsChanged) && accounts.some(a =>
    a.owned && a.id !== initial.id && a.name?.toLowerCase() === name.toLowerCase());
  const invalidDetails = !name || nameTaken || nameTooLong || descriptionTooLong;
  const save = async () => {
    if (saving || stale || invalidDetails) return;
    setSaving(true);
    setError('');
    let account = existing || savedAccount;
    let definition = selected;
    try {
      const reviewer = form.dm_approver.trim();
      if (/[\s,]/.test(reviewer)) throw new Error('Enter one Slack member ID for DM approvals.');
      const settings = {
        ...form, name, app_token: form.app_token.trim(), bot_token: form.bot_token.trim(),
        ...(verify && { verify_image_model: true, image_model: model, image_provider: provider }),
        members: slackIDs(form.members), channels: slackIDs(form.channels), approvers: slackIDs(form.approvers), dm_approver: reviewer,
        concurrency: parseOptionalPositive(form.concurrency, 'Concurrency') || 4,
      };
      if (!account) {
        if (!definition) {
          definition = await api.im.createDefinition(behavior.values);
          invalidate(/^im:definitions:/);
          if (!settingsChanged) {
            (onCreated || onClose)();
            return;
          }
          setSavedSource(definition);
          set('name', name);
        }
        account = await api.im.createConnection({ name, definition_id: definition.id, definition_version: definition.version });
        if (!account.owned || !account.id || account.definition_id !== definition.id || account.definition_version !== definition.version) {
          throw new Error('Reopen this agent to finish setup.');
        }
        setSavedAccount(account);
      }
      if (existing || verify || JSON.stringify({ ...form, name }) !== JSON.stringify(draft(account))) {
        await api.im.save(account.id!, {
          ...settings, version: account.version, definition_id: account.definition_id, definition_version: account.definition_version,
          definition_name: account.definition_name, response_mode: account.response_mode,
          agent_config_id: account.agent_config_id, description: account.description || '',
        });
      }
      invalidate('im:accounts');
      invalidate('im:schedules');
      if (!existing && onCreated) onCreated();
      else onClose();
    } catch (e) {
      setConfirmed('');
      const partial = !existing && account ? 'Draft created. ' : creating && definition ? 'Agent created. ' : '';
      setError(partial + (e as Error).message);
      if (account || definition) invalidate('im:accounts');
      if ((e as { status?: number }).status === 409) invalidate(/^im:definitions:/);
    } finally {
      setSaving(false);
    }
  };
  const stop = async () => {
    if (!onStop || dirty || saving || stopping) return;
    setStopping(true);
    try {
      if (await onStop()) onClose();
    } finally {
      setStopping(false);
    }
  };
  const installed = !!initial.verified;
  const credentialsChanged = (initial.bot_token || '') !== form.bot_token || (initial.app_token || '') !== form.app_token;
  const credentials = (
    <div className="hub-field-pair">
      {fc('Bot token', <SecretInput block autoComplete="new-password" value={form.bot_token} onChange={e => set('bot_token', e.target.value)} placeholder="xoxb-…" />)}
      {fc('App-level token', <SecretInput block autoComplete="new-password" value={form.app_token} onChange={e => set('app_token', e.target.value)} placeholder="xapp-…" />,
        'Both tokens must match this installation. Use a new connection for another bot or workspace.')}
    </div>
  );
  const manifestInput = { name, description, file_replies: form.file_replies, image_reading: form.image_reading };
  const manifest = <Manifest key={JSON.stringify(manifestInput)} draft={manifestInput} disabled={invalidDetails || !description.trim()} />;
  const canUpload = credentialsChanged ? undefined : initial.can_upload;
  const canReadFiles = credentialsChanged ? undefined : initial.can_read_files;
  const files = (
    <div>
      <Stack gap="normal">
        <CheckboxRow label="Send long replies as files" checked={form.file_replies} onChange={v => set('file_replies', v)}
          description={<>
            Replies over four messages become a Markdown file in the thread (up to 1 MiB).
            <FileScope name="files:write" installed={installed} granted={canUpload} enabled={form.file_replies} />
          </>} />
        <CheckboxRow label="Read images" checked={form.image_reading} onChange={v => {
          setConfirmed('');
          set('image_reading', v);
        }} description={<>
          Read up to 4 static JPEG or PNG images per DM or mention. Limit each to 5 MiB and 12 megapixels (12 MiB total).
          <FileScope name="files:read" installed={installed} granted={canReadFiles} enabled={form.image_reading} />
        </>} />
      </Stack>
      {installed && form.file_replies && !canUpload && <p className="im-caption"><span>
        Add <code>files:write</code> in Slack and reinstall the app. Otherwise, long replies may be cut off.
      </span></p>}
      {installed && form.image_reading && !canReadFiles && <p className="im-caption"><span>
        Add <code>files:read</code> in Slack and reinstall the app. Images stay unread until then.
      </span></p>}
      {installed && ((!form.file_replies && canUpload) || (!form.image_reading && canReadFiles)) &&
        <p className="im-caption">Disabling a feature keeps its Slack permission.</p>}
      {form.image_reading && <Stack className="im-image-review" gap="condensed" padding="normal" paddingBlock="cozy">
        <div className="im-title">
          <strong>Primary model</strong>
          {model && <bdi>{model}</bdi>}
          {provider && <bdi className="im-caption">{provider}</bdi>}
          {verified && <IMStatusLabel status="enabled">Verified</IMStatusLabel>}
        </div>
        <span className="im-caption">Before reading the first DM image, the app sends a privacy notice. Only the primary model receives images. If any attachment is ineligible, no images are sent. The provider may retain images. Extracted text may appear in public replies, history or memory.</span>
        {!agent ? <Flash variant="warning">Select an available agent in the definition.</Flash>
          : !agent.behavior?.vision ? <Flash variant="warning">Enable “Accept image input” under Tools &amp; access on the agent.</Flash>
          : !provider && providers.error ? <LoadError what="providers" error={providers.error} onRetry={providers.reload} />
          : !visionReady ? <Flash variant="warning">Set a primary model and provider for this agent.</Flash>
          : !verified && <FormControl>
            <Checkbox checked={verify} disabled={saving} onChange={e => setConfirmed(e.target.checked ? target : '')} />
            <FormControl.Label>Verify the image model on save</FormControl.Label>
            <FormControl.Caption>
              {initial.image_reading && 'Verification is out of date. '}Sending a test image to the provider may incur charges. Image reading requires a successful check.
            </FormControl.Caption>
          </FormControl>}
      </Stack>}
    </div>
  );
  const fieldPrefix = useId();
  const idField = (key: 'members' | 'channels' | 'approvers', label: string, placeholder: string, hint: string) => {
    const id = fieldPrefix + '-' + key;
    return (
      <FormControl id={id}>
        <FormControl.Label>{label}</FormControl.Label>
        <IMIDs id={id} label={label} value={form[key]} onChange={v => set(key, v)} placeholder={placeholder} />
        <FormControl.Caption>{hint}</FormControl.Caption>
      </FormControl>
    );
  };
  return (
    <HubEditor parent="Agents" title={existing ? 'Edit agent' : creating ? 'New agent' : 'Connect Slack'} className="im-form"
      trailing={<IMStatusLabel status={initial.status} />} dirty={dirty} error={error} saving={saving}
      saveLabel={initial.id ? 'Save changes' : creating ? 'Create agent' : 'Create connection'}
      onSave={() => void save()} onCancel={onClose} cancelDisabled={stopping}
      saveDisabled={stopping || stale || (!!initial.id && !dirty) || invalidDetails || (creating && !behavior.valid)
        || ((!initial.id || !!initial.agent_config_id) && !memory) || hasUnavailable || (initial.response_mode === 'active' && !description.trim())
        || (form.image_reading && (!visionReady || (!verified && !verify))) || (form.enabled && (!agent || !form.bot_token.trim() || !form.app_token.trim()))}>
      <Stack as="section" className="hub-editor-section" gap="normal">
        <div className="im-line">
          <Heading as="h3" variant="small">General</Heading>
          <div className="im-actions">
            {onEditBehavior && <Button size="small" disabled={dirty || saving || stopping} onClick={onEditBehavior}>Edit behavior</Button>}
            {onReview && <Button size="small" disabled={dirty || saving || stopping} onClick={onReview}>Review changes</Button>}
          </div>
        </div>
        {creating ? <>
          <BehaviorFields behavior={behavior} nameTaken={nameTaken} />
          <p className="im-caption">Private by default. Leave Slack blank to save a draft. Automatic replies may incur charges.</p>
        </> : <>
          {fc('Name', <TextInput block value={form.name} aria-invalid={nameTooLong || nameTaken} onChange={e => set('name', e.target.value)} placeholder="Researcher" />,
            nameTaken ? 'You already have a connection with this name.' : nameTooLong ? 'Shorten the name to 35 characters.' : 'Unique among your connections · 35 characters max')}
          <IMMetadata fields={[
            ['Agent', agent?.name || 'Unavailable'], ['Response mode', initial.response_mode === 'active' ? 'Active' : 'Passive'],
            ['Description', description || 'None'],
          ]} />
          {selected && <p className="im-caption">{selected.scope === 'global' ? 'Global' : 'Private'} behavior · {initial.definition_name}</p>}
          {stale && <Flash variant="warning">This agent changed. Reopen it before connecting.</Flash>}
          {sourceUnavailable && <p className="im-caption">The original agent is unavailable. This version stays in use.</p>}
          {onReview && dirty && <p className="im-caption">Save or discard edits before review.</p>}
          <p className="im-caption">{responseModeHint(initial.response_mode)} Both modes answer DMs. Automatic replies may incur charges.</p>
          {!agent && <Flash variant="warning">The selected agent is unavailable.</Flash>}
          {!!agent && !memory && <Flash variant="warning">Enable memory tools for this agent in Settings.</Flash>}
        </>}
      </Stack>
      <Stack as="section" className="hub-editor-section" gap="normal">
        <div>
          <Heading as="h3" variant="small">Slack app</Heading>
          <p className="im-caption">You can read and retain members’ DMs and shared DM memory. Deleting a conversation keeps its shared memory.</p>
          <p className="im-caption">Before enabling, apply the manifest or add the privacy notice to the Slack app profile. Saving here won’t update Slack.</p>
        </div>
        {installed ? <>
          <InlineMeta className="im-caption">
            <strong>Verified installation</strong>
            {credentialsChanged && <span>Credentials changed. Save to verify.</span>}
          </InlineMeta>
          {initial.error && <Flash variant="danger">{initial.error}</Flash>}
          <Disclosure variant="plain" label="Installation details">
            <IMMetadata fields={[
              ['Behavior', initial.definition_name], ['Version', initial.definition_version], ['Agent ID', initial.agent_config_id, 'id'],
              ['Connection ID', initial.id, 'id'], ['Workspace ID', initial.team_id, 'id'], ['App ID', initial.app_id, 'id'],
              ['Bot ID', initial.bot_id, 'id'], ['Bot user ID', initial.bot_user_id, 'id'],
            ]} />
          </Disclosure>
          {files}
          <p className="im-caption">For automatic replies, add message.channels and message.groups alongside app_mention in Slack.</p>
          <Disclosure variant="plain" label="Manage credentials">
            <Stack gap="normal">
              <p className="im-caption">Leave masked tokens unchanged to keep them. Clear a field to remove its token on save.</p>
              {credentials}
              {manifest}
            </Stack>
          </Disclosure>
        </> : <>
          {files}
          {manifest}
          <Heading as="h3" variant="small">Slack credentials</Heading>
          {credentials}
        </>}
        {!(initial.enabled && onStop) && <CheckboxRow label="Enable connection" description="Requires an agent and both tokens." checked={form.enabled} onChange={v => set('enabled', v)} />}
      </Stack>
      <Stack as="section" className="hub-editor-section" gap="normal">
        <Heading as="h3" variant="small">Permissions</Heading>
        {seg('Who can ask in Slack', form.access, [['listed', 'Listed members'], ['members', 'All members']], v => set('access', v === 'members' ? 'members' : 'listed'), 'Only internal members can start conversations.')}
        <div className="hub-field-pair">
          {form.access === 'listed' && idField('members', 'Member IDs', 'U123, U456', 'Leave blank to block everyone. Unlisted members’ messages and files stay out of model context.')}
          {idField('channels', 'Channel IDs', 'C123, C456', 'Leave blank for all joined internal channels. Everyone in a channel can see replies.')}
        </div>
        {installed && <p className="im-caption">Narrowing access archives affected chats. Removing a member or peer resets all channel threads.</p>}
        <div className="hub-field-pair">
          {idField('approvers', 'Approver member IDs', 'U123, U789',
            form.unified_approvals ? 'Channel approvals go to the DM approver only.' : 'Approvers need conversation access. Channel memory reviews stay in the workbench.')}
          {fc('DM approver member ID',
            <TextInput block autoComplete="off" spellCheck={false} value={form.dm_approver} placeholder="U123"
              onChange={e => setReviewer(e.target.value)}
              onPaste={e => {
                // A single-line input would join IDs copied from separate lines.
                const text = e.clipboardData.getData('text/plain');
                if (!/[\r\n]/.test(text)) return;
                e.preventDefault();
                setReviewer(text.trim().replace(/\s+/g, ' '));
              }} />,
            'Other members’ DM requests share only their ID and action type. Sensitive requests require workbench review.')}
        </div>
        {form.dm_approver.trim() && <CheckboxRow label="Send channel and scheduled approvals by DM"
          checked={form.unified_approvals} onChange={v => set('unified_approvals', v)}
          description="Keeps cards out of channels. To review new memory text, the approver must belong to the channel and be allowed to ask." />}
        <p className="im-caption">IM uses only session and Slack chat memory. Personal, agent and global memory stay separate.</p>
      </Stack>
      {hasUnavailable && <Flash variant="warning">Remove unavailable servers under Shared MCP servers before saving.</Flash>}
      {(!!servers.length || !!form.mcp_servers.length || !!mcpError) && <Disclosure variant="plain" className="im-more"
        label={<>Shared MCP servers <CounterLabel>{form.mcp_servers.length}</CounterLabel></>}>
        <Stack gap="normal">
          <p className="im-caption">Select servers here and on each agent. Private servers and Slack MCP are excluded. Avoid tools that expose personal data or post to Slack.</p>
          {mcpError && <LoadError what="MCP servers" error={mcpError} onRetry={retryMCP} />}
          {servers.map(s => (
            <div key={s.id}>
              <FormControl>
                <Checkbox checked={form.mcp_servers.includes(s.id!)} disabled={!s.enabled && !form.mcp_servers.includes(s.id!)}
                  onChange={e => set('mcp_servers', e.target.checked ? [...form.mcp_servers, s.id!] : form.mcp_servers.filter(id => id !== s.id))} />
                <FormControl.Label>{s.name}</FormControl.Label>
                <FormControl.Caption>
                  <InlineMeta>
                    {selectedAgents.filter(a => a.tools?.includes(s.id!)).map(a => a.name).join(', ')}
                    {s.has_oauth_token ? 'Stored OAuth authorization' : 'Server configuration'}
                    {s.status}
                  </InlineMeta>
                </FormControl.Caption>
              </FormControl>
              {form.mcp_servers.includes(s.id!) && s.status === 'connected' && <ServerTools id={s.id!} />}
            </div>
          ))}
          {mcp && !servers.length && !mcpError && <span className="im-caption">No eligible shared servers.</span>}
          {hasUnavailable && <Button size="small" onClick={() => set('mcp_servers', form.mcp_servers.filter(id => !unavailable.includes(id)))}>Remove unavailable servers ({unavailable.length})</Button>}
        </Stack>
      </Disclosure>}
      <Disclosure variant="plain" className="im-more"
        label={<>Background tasks <CounterLabel>{form.task_agents.length}</CounterLabel> <span className="im-caption">{form.task_workflows.length} workflows</span></>}>
        <Stack gap="normal">
          <p className="im-caption">Agents need memory tools. Review tool requests here. Results return to the original chat.</p>
          {agent?.behavior?.subagents === false && <Flash variant="warning">Enable subagents in the agent settings.</Flash>}
          {taskAgents.map(a => (
            <FormControl key={a.id}>
              <Checkbox checked={form.task_agents.includes(a.id)}
                onChange={e => set('task_agents', e.target.checked ? [...form.task_agents, a.id] : form.task_agents.filter(id => id !== a.id))} />
              <FormControl.Label><AgentAvatar avatar={a.avatar} name={a.name} /> {a.name} <ScopeHint agent={a} colliding={duplicates} /></FormControl.Label>
            </FormControl>
          ))}
          {!taskAgents.length && <span className="im-caption">No eligible background agents.</span>}
          {!!missingAgents.length && !!agents.length && <Button size="small" onClick={() => set('task_agents', form.task_agents.filter(id => !missingAgents.includes(id)))}>Remove unavailable agents ({missingAgents.length})</Button>}
          <h4 className="im-title">Allowed workflows</h4>
          <p className="im-caption">Select all agents used by the workflow.</p>
          {workflowError && <LoadError what="workflows" error={workflowError} onRetry={retryWorkflows} />}
          {availableWorkflows.map(w => (
            <FormControl key={w.id}>
              <Checkbox checked={form.task_workflows.includes(w.id!)}
                onChange={e => set('task_workflows', e.target.checked ? [...form.task_workflows, w.id!] : form.task_workflows.filter(id => id !== w.id))} />
              <FormControl.Label>
                <InlineMeta>
                  <bdi>{w.name}</bdi>
                  <span className="im-caption">{w.scope === 'global' ? 'Global' : 'Private'}</span>
                </InlineMeta>
              </FormControl.Label>
              {w.description && <FormControl.Caption>{w.description}</FormControl.Caption>}
            </FormControl>
          ))}
          {workflows && !!agents.length && !!missingWorkflows.length && <Button size="small" onClick={() => set('task_workflows', form.task_workflows.filter(id => !missingWorkflows.includes(id)))}>Remove unavailable workflows ({missingWorkflows.length})</Button>}
        </Stack>
      </Disclosure>
      <Disclosure variant="plain" className="im-more" label={<>Collaboration <CounterLabel>{form.peers.length}</CounterLabel></>}>
        <Stack gap="normal">
          <p className="im-caption">Allow requests from your other apps in shared channels. Both apps must be present and the sender must have access. No DM relays.</p>
          {peers.map(p => (
            <FormControl key={p.id}>
              <Checkbox checked={form.peers.includes(p.id!)}
                onChange={e => set('peers', e.target.checked ? [...form.peers, p.id!] : form.peers.filter(id => id !== p.id))} />
              <FormControl.Label>{p.name}</FormControl.Label>
              <FormControl.Caption><InlineMeta>{p.bot_user_id}{p.status}</InlineMeta></FormControl.Caption>
            </FormControl>
          ))}
          {!peers.length && <p className="im-caption">{initial.team_id
            ? 'No other apps installed in this Slack workspace.'
            : 'Connect to Slack to see other apps in this workspace.'}</p>}
          <CheckboxRow label="Accept scheduled relays" description="Allow selected apps to request help on a schedule without a member prompt."
            checked={form.allow_scheduled_peers} onChange={v => set('allow_scheduled_peers', v)} />
          {!!missingPeers.length && <Button size="small" onClick={() => set('peers', form.peers.filter(id => !missingPeers.includes(id)))}>Remove unavailable peers ({missingPeers.length})</Button>}
        </Stack>
      </Disclosure>
      <Disclosure variant="plain" className="im-more" label={<>Workspace{form.workspace_id && <span className="im-caption">{workspaces?.find(w => w.id === form.workspace_id)?.name || 'Configured'}</span>}</>}>
        <Stack gap="normal">
          {machineError && <LoadError what="sandboxes" error={machineError} onRetry={retryMachines} />}
          {workspaceError && <LoadError what="workspaces" error={workspaceError} onRetry={retryWorkspaces} />}
          {fc('Workspace', <Select block value={form.workspace_id} onChange={e => set('workspace_id', e.target.value)}>
            <Select.Option value="">No workspace</Select.Option>
            {composerWorkspaceRows(workspaces, machines).map(({ workspace, sandboxName }) => (
              <Select.Option key={workspace.id} value={workspace.id}>{workspaceLabel(workspace.name, sandboxName)}</Select.Option>
            ))}
          </Select>, 'New threads share this workspace’s files and environment. Existing threads keep their workspace. Changes require approval.')}
          {!!machines?.length && <div><Button size="small" onClick={() => setCreatingWorkspace(true)}>New workspace…</Button></div>}
          {creatingWorkspace && !!machines?.length && <NewWorkspaceDialog sandboxes={machines} initialSandboxId={machines[0].id}
            onClose={() => setCreatingWorkspace(false)} onCreated={w => {
              mutateData(prev => [...(prev || []).filter(p => p.id !== w.id), w]);
              set('workspace_id', w.id);
              setCreatingWorkspace(false);
            }} />}
          <CheckboxRow label="Background commands" description="Enable on the agent and choose a workspace. Approve each command separately."
            checked={form.task_commands} disabled={!form.task_commands && !commandReady} onChange={v => set('task_commands', v)} />
        </Stack>
      </Disclosure>
      <Disclosure variant="plain" className="im-more" label="Advanced">
        <Stack gap="normal">
          {fc('Concurrent threads', <TextInput block type="number" min={1} max={32} value={form.concurrency} onChange={e => set('concurrency', e.target.value)} />, 'Each thread handles one request at a time.')}
          {fc('Additional instructions', <Textarea block value={form.instructions} rows={4} onChange={e => set('instructions', e.target.value)} />, 'Instructions cannot change access or reply destinations.')}
        </Stack>
      </Disclosure>
      {installed && initial.enabled && dirty && <Flash variant="warning">Saving skips pending follow-ups. Reschedule them from their threads.</Flash>}
      {onStop && <Stack as="section" className="hub-editor-section" gap="condensed">
        <Heading as="h3" variant="small">Danger zone</Heading>
        <div className="im-line im-danger">
          <div className="im-main">
            <strong>{initial.enabled ? 'Disable this connection' : 'Delete this connection'}</strong>
            <p className="im-caption">{dirty ? 'Save or discard your changes first.' : initial.enabled
              ? 'Pause new requests and retries. Approved runs won’t resume.'
              : 'Remove this connection and its data. Slack messages stay in place.'}</p>
          </div>
          <Button variant="danger" disabled={dirty || saving || stopping} onClick={() => void stop()}>
            {initial.enabled ? 'Disable' : 'Delete'}
          </Button>
        </div>
      </Stack>}
    </HubEditor>
  );
}

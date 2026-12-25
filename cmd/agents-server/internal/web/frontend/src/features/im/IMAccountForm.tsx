import { useId, useState } from 'react';
import { Button, Checkbox, CounterLabel, Flash, FormControl, Heading, Select, Stack, Textarea, TextInput } from '@primer/react';
import { CheckIcon, CopyIcon } from '@primer/octicons-react';
import { Disclosure } from '@/components/Disclosure';
import { SecretInput } from '@/components/SecretInput';
import { AgentAvatar } from '@/components/AgentAvatar';
import { AgentPicker, ScopeHint, collidingNames } from '@/components/AgentPicker';
import { LoadError } from '@/components/LoadError';
import { Loading } from '@/components/Loading';
import { CheckboxRow } from '@/components/CheckboxRow';
import { HubEditor } from '@/components/HubEditor';
import { InlineMeta } from '@/components/InlineMeta';
import { NewWorkspaceDialog } from '@/features/chat/WorkspaceControls';
import { isSlackOAuth, SLACK_EMPTY_CATALOG, slackMcpEndpoint } from '@/features/mcp/slackMcp';
import { api, type ApiSchemas } from '@/lib/api';
import { composerWorkspaceRows, workspaceLabel, type SandboxLite, type Workspace } from '@/lib/binding';
import { fc, seg } from '@/lib/form';
import { invalidate, useApi, useCopy } from '@/lib/hooks';
import { useMe } from '@/lib/me';
import { parseOptionalPositive } from '@/lib/numericField';
import { toast } from '@/lib/toast';
import { IMStatusLabel } from './IMControls';
import { IMIDs, slackIDs } from './IMIDs';
import { IMMetadata } from './IMMetadata';

type Agent = ApiSchemas['store.AgentConfig'];
type Account = ApiSchemas['handler.IMAccount'];

function hasMemory(a: Agent) {
  return !!a.memory?.memory_tools || (!!a.compaction?.compaction_enabled && ['hybrid', 'reset'].includes(a.compaction.compaction_mode || ''));
}

function draft(a: Account) {
  return {
    name: a.name || '', description: a.description || '', enabled: !!a.enabled,
    file_replies: !!a.file_replies, image_reading: !!a.image_reading,
    agent_config_id: a.agent_config_id || '', workspace_id: a.workspace_id || '',
    bot_token: a.bot_token || '', app_token: a.app_token || '',
    instructions: a.instructions || '', access: a.access || 'listed', concurrency: String(a.concurrency || 4),
    members: (a.members || []).join(', '), channels: (a.channels || []).join(', '),
    approvers: (a.approvers || []).join(', '), dm_approver: a.dm_approver || '', peers: a.peers || [],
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

function ServerTools({ id, slackOAuth }: { id: string; slackOAuth: boolean }) {
  const { data, error, reload } = useApi(() => api.mcpServers.tools(id) as Promise<ApiSchemas['handler.mcpToolInfo'][]>, [id]);
  if (error) return <LoadError what="MCP tools" error={error} onRetry={reload} />;
  if (!data) return <Loading kind="inline" />;
  if (slackOAuth && !data.length) return (
    <Flash variant="warning">{SLACK_EMPTY_CATALOG} Review the connection under Settings → MCP servers.</Flash>
  );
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
          <p className="im-caption">IM filters Slack actions by name. Change disabled tools under Settings → MCP servers.</p>
          {blocked.map(tool => <p className="im-caption" key={tool.name}><code>{tool.name}</code>
            {tool.enabled === false ? 'Disabled' : 'IM policy'}</p>)}
        </Disclosure>
      )}
    </Stack>
  );
}

function Manifest(props: ApiSchemas['handler.imManifestRequest']) {
  const [value, setValue] = useState('');
  const [loading, setLoading] = useState(false);
  const { copy, copied } = useCopy();
  const generate = async () => {
    setLoading(true);
    try {
      setValue(JSON.stringify(await api.im.manifest(props), null, 2));
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setLoading(false);
    }
  };
  return (
    <div>
      <div className="im-line">
        <Button size="small" disabled={!props.name?.trim() || !props.description?.trim() || loading} onClick={() => void generate()}>Generate manifest</Button>
        {value && <Button size="small" leadingVisual={copied ? CheckIcon : CopyIcon} onClick={() => void copy(value)}>{copied ? 'Copied' : 'Copy JSON'}</Button>}
      </div>
      {value && <pre className="im-manifest" tabIndex={0} aria-label="Slack app manifest">{value}</pre>}
      <p className="im-caption">In Slack, create an internal app from this manifest and install it. Under Basic Information, create an app-level token with connections:write. Upgrading an older app to agent_view is permanent.</p>
    </div>
  );
}

export function IMAccountForm({ initial, accounts, agents, onClose, onStop }: {
  initial: Account; accounts: Account[]; agents: Agent[]; onClose: () => void; onStop?: () => Promise<boolean>;
}) {
  const { me } = useMe();
  const { data: machines, error: machineError, reload: retryMachines } = useApi(() => api.sandboxes.list() as Promise<SandboxLite[]>, [], 'sandboxes');
  const { data: workspaces, mutateData, error: workspaceError, reload: retryWorkspaces } = useApi(() => api.workspaces.list() as Promise<Workspace[]>, [], 'workspaces');
  const { data: mcp, error: mcpError, reload: retryMCP } = useApi(api.mcpServers.list, [], 'mcp-servers');
  const { data: workflows, error: workflowError, reload: retryWorkflows } = useApi(api.workflows.list, [], 'workflows');
  const providers = useApi(api.providers.list, [], 'providers');
  const [creating, setCreating] = useState(false);
  const [saving, setSaving] = useState(false);
  const [stopping, setStopping] = useState(false);
  const [error, setError] = useState('');
  const [form, setForm] = useState(() => draft(initial));
  const set = <K extends keyof typeof form>(key: K, v: typeof form[K]) => setForm(old => ({ ...old, [key]: v }));
  const personal = form.access === 'personal';
  const member = form.members.trim();
  const validMember = /^[UW][A-Z0-9]{1,63}$/.test(member);
  const visible = agents.filter((a): a is Agent & { id: string } =>
    !!a.id && (personal ? a.scope === 'private' && !!me?.id && me.id === a.owner_id && hasMemory(a)
      : a.scope === 'global' || (!!me?.id && me.id === a.owner_id)));
  const agent = visible.find(a => a.id === form.agent_config_id);
  const sameAgent = agent && agent.id === initial.agent_config_id;
  const model = (sameAgent && initial.image_model) || agent?.model;
  const provider = (sameAgent && initial.image_provider) || providers.data?.find(p => p.id === agent?.provider_id)?.name;
  const visionReady = !!(agent?.behavior?.vision && model && provider);
  const verified = sameAgent && initial.image_reading && initial.vision_verified;
  // Consent applies only to the model shown beside the checkbox. Selecting
  // another agent or leaving the feature off must not start a paid probe.
  const [confirmed, setConfirmed] = useState('');
  const target = JSON.stringify([agent?.id, agent?.provider_id, provider, model]);
  const verify = form.image_reading && !verified && visionReady && confirmed === target;
  const dirty = verify || JSON.stringify(form) !== JSON.stringify(draft(initial));
  const memory = agent && hasMemory(agent);
  const taskAgents = visible.filter(hasMemory);
  const duplicates = collidingNames(taskAgents);
  const missingAgents = form.task_agents.filter(id => !taskAgents.some(a => a.id === id));
  const availableWorkflows = (workflows || []).filter(w => w.id && (w.scope === 'global' || (!!me?.id && w.owner_id === me.id))
    && !!w.steps?.length && w.steps.every(step => !!step.agent_config_id && form.task_agents.includes(step.agent_config_id)
      && taskAgents.some(a => a.id === step.agent_config_id)));
  const missingWorkflows = form.task_workflows.filter(id => !availableWorkflows.some(w => w.id === id));
  const commandReady = !!form.workspace_id && !!agent?.behavior?.background_commands;
  const servers = (mcp || []).filter(s => {
    if (!s.id || !agent?.tools?.includes(s.id)) return false;
    if (!personal) return s.scope === 'global';
    const own = s.scope === 'private' && !!me?.id && s.owner_id === me.id;
    const config = s.config;
    const slack = slackMcpEndpoint(config?.endpoint);
    if (slack) return slack === 'official' && own && config?.auth_mode === 'oauth' && !Object.keys(config.headers || {}).length;
    return own || s.scope === 'global';
  });
  const unavailable = form.mcp_servers.filter(id => !servers.some(s => s.id === id));
  const peers = accounts.filter(a => a.owned && a.access !== 'personal' && !!a.id && a.id !== initial.id &&
    !!initial.team_id && a.team_id === initial.team_id && !!a.bot_user_id);
  const missingPeers = form.peers.filter(id => !peers.some(p => p.id === id));
  const save = async () => {
    setSaving(true);
    setError('');
    try {
      const reviewer = form.dm_approver.trim();
      if (/[\s,]/.test(reviewer)) throw new Error('Enter one Slack member ID for DM approvals.');
      const data = {
        ...form, version: initial.version,
        ...(verify && { verify_image_model: true, image_model: model, image_provider: provider }),
        name: form.name.trim(), description: form.description.trim(), app_token: form.app_token.trim(), bot_token: form.bot_token.trim(),
        members: slackIDs(form.members), channels: slackIDs(form.channels), approvers: slackIDs(form.approvers), dm_approver: reviewer,
        concurrency: parseOptionalPositive(form.concurrency, 'Concurrency') || 4,
      };
      await api.im.save(initial.id, data);
      invalidate('im:accounts');
      invalidate('im:schedules');
      onClose();
    } catch (e) {
      setConfirmed('');
      setError((e as Error).message);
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
  const installed = !!(initial.id && initial.verified);
  const credentialsChanged = (initial.bot_token || '') !== form.bot_token || (initial.app_token || '') !== form.app_token;
  const credentials = (
    <div className="hub-field-pair">
      {fc('Bot token', <SecretInput block autoComplete="new-password" value={form.bot_token} onChange={e => set('bot_token', e.target.value)} placeholder="xoxb-…" />)}
      {fc('App-level token', <SecretInput block autoComplete="new-password" value={form.app_token} onChange={e => set('app_token', e.target.value)} placeholder="xapp-…" />,
        'Use tokens from the same installation. To switch workspaces or bots, create another connection.')}
    </div>
  );
  const manifestInput = { name: form.name, description: form.description, file_replies: form.file_replies, image_reading: form.image_reading,
    ...(personal && { access: 'personal' as const }) };
  const manifest = <Manifest key={JSON.stringify(manifestInput)} {...manifestInput} />;
  const canUpload = credentialsChanged ? undefined : initial.can_upload;
  const canReadFiles = credentialsChanged ? undefined : initial.can_read_files;
  const files = (
    <div>
      <Stack gap="normal">
        <CheckboxRow label="Send long replies as files" checked={form.file_replies} onChange={v => set('file_replies', v)}
          description={<>
            If a reply to a member would exceed four messages, share the full answer as a Markdown file (up to 1 MiB) in the original thread.
            <FileScope name="files:write" installed={installed} granted={canUpload} enabled={form.file_replies} />
          </>} />
        <CheckboxRow label="Read images" checked={form.image_reading} onChange={v => {
          setConfirmed('');
          set('image_reading', v);
        }} description={<>
          Read up to 4 static JPEG or PNG images in one {personal ? 'DM' : 'DM or channel mention'}, in Slack order.
          Each image can be up to 5 MiB and 12 megapixels, with a 12 MiB total limit.
          <FileScope name="files:read" installed={installed} granted={canReadFiles} enabled={form.image_reading} />
        </>} />
      </Stack>
      {installed && form.file_replies && !canUpload && <p className="im-caption"><span>
        Add <code>files:write</code> to Bot Token Scopes in Slack and reinstall the app if needed. Without this permission, long replies stay in text and may be cut off.
      </span></p>}
      {installed && form.image_reading && !canReadFiles && <p className="im-caption"><span>
        Add <code>files:read</code> to Bot Token Scopes in Slack and reinstall the app if needed. Images stay unread without this permission.
      </span></p>}
      {installed && ((!form.file_replies && canUpload) || (!form.image_reading && canReadFiles)) &&
        <p className="im-caption">Turning off a feature leaves its Slack permission in place.</p>}
      {form.image_reading && <Stack className="im-image-review" gap="condensed" padding="normal" paddingBlock="cozy">
        <div className="im-title">
          <strong>Primary model</strong>
          {model && <bdi>{model}</bdi>}
          {provider && <bdi className="im-caption">{provider}</bdi>}
          {verified && <IMStatusLabel status="enabled">Verified</IMStatusLabel>}
        </div>
        <span className="im-caption">Only the primary model receives images from the current request. If any attachment is ineligible, no images are sent. The provider may retain images. Extracted text can appear in public replies, history and memory.</span>
        {!agent ? <Flash variant="warning">Choose an agent to review its model and provider.</Flash>
          : !agent.behavior?.vision ? <Flash variant="warning">Turn on “Accept image input” in the agent’s Behavior settings to read images.</Flash>
          : !provider && providers.error ? <LoadError what="providers" error={providers.error} onRetry={providers.reload} />
          : !visionReady ? <Flash variant="warning">Choose an agent with a configured primary model and provider.</Flash>
          : !verified && <FormControl>
            <Checkbox checked={verify} disabled={saving} onChange={e => setConfirmed(e.target.checked ? target : '')} />
            <FormControl.Label>Verify the image model on save</FormControl.Label>
            <FormControl.Caption>
              {initial.image_reading && 'Verification is out of date. '}A test image with color swatches will be sent to the provider. This may incur charges. Image reading requires a successful check.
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
    <HubEditor parent="Agents" title={initial.id ? 'Edit IM agent' : 'New IM agent'} className="im-form"
      trailing={initial.id && <IMStatusLabel status={initial.status} />} dirty={dirty} error={error} saving={saving}
      saveLabel={initial.id ? 'Save changes' : 'Create IM agent'} onSave={() => void save()} onCancel={onClose} cancelDisabled={stopping}
      saveDisabled={stopping || !dirty || !form.name.trim() || (!!form.agent_config_id && !memory) || (personal && !validMember)
        || (form.image_reading && (!visionReady || (!verified && !verify))) || (form.enabled && (!agent || !form.bot_token.trim() || !form.app_token.trim()))}>
      <Stack as="section" className="hub-editor-section" gap="normal">
        <Heading as="h3" variant="small">{initial.id ? 'General' : '1. Configure agent'}</Heading>
        {initial.app_id ? <InlineMeta className="im-caption">
          <IMStatusLabel status="configured">{personal ? 'Personal' : 'Team'}</IMStatusLabel>
          <span>Create another Slack connection to change the mode.</span>
        </InlineMeta> : seg('Mode', personal ? 'personal' : 'team', [['team', 'Team'], ['personal', 'Personal']], mode => {
          if (personal === (mode === 'personal')) return;
          setConfirmed('');
          setForm(old => ({ ...old, access: mode === 'personal' ? 'personal' : 'listed',
            agent_config_id: '', members: '', channels: '', approvers: '', dm_approver: '', peers: [], mcp_servers: [],
            task_agents: [], task_workflows: [], task_commands: false, workspace_id: '', allow_scheduled_peers: false }));
        }, 'Changing modes clears the selected agent and permissions. The mode is fixed after installation.')}
        {personal && <>
          {fc('Your Slack member ID', <TextInput block readOnly={!!initial.app_id} value={form.members}
            placeholder="U123" autoComplete="off" spellCheck={false}
            onChange={e => setForm(old => ({ ...old, members: e.target.value, approvers: '' }))} />,
          'Only your direct messages and schedules can start Slack conversations. This member ID is fixed after installation.')}
          {!!member && !validMember && <Flash variant="warning">Enter one Slack member ID starting with U or W.</Flash>}
        </>}
        <div className="hub-field-pair">
          {fc('Name', <TextInput block value={form.name} onChange={e => set('name', e.target.value)} placeholder="Researcher" />, 'Up to 35 characters. Use one Slack app per agent.')}
          {fc('Agent', <AgentPicker block className="im-agent-picker" agents={visible} value={form.agent_config_id}
            onChange={id => {
              setConfirmed('');
              setForm(prev => ({ ...prev, agent_config_id: id, mcp_servers: [], task_commands: false }));
            }} />,
            personal ? 'Choose your own private agent with memory tools enabled.' :
              'Uses your credentials with restricted tools. Changes apply to the next turn in every thread.')}
        </div>
        {fc('Description', <Textarea block rows={2} value={form.description} onChange={e => set('description', e.target.value)} />,
          personal ? 'Describe your personal assistant in up to 300 characters.' :
            'Up to 300 characters. Tell members you can view DMs and memory, and how to request deletion.')}
        {!agent && !!form.agent_config_id && <Flash variant="warning">The selected agent is unavailable.</Flash>}
        {!!agent && !memory && <Flash variant="warning">Turn on Memory tools for this agent in Settings, or use reset or hybrid compaction.</Flash>}
      </Stack>
      <Stack as="section" className="hub-editor-section" gap="normal">
        <Heading as="h3" variant="small">{installed ? 'Slack connection' : initial.id ? 'Create Slack app' : '2. Create Slack app'}</Heading>
        {installed ? <>
          <InlineMeta className="im-caption">
            <strong>Verified installation</strong>
            {initial.version != null && <span>Version {initial.version}</span>}
            {credentialsChanged && <span>Credentials changed, pending verification on save</span>}
          </InlineMeta>
          {initial.error && <Flash variant="danger">{initial.error}</Flash>}
          <Disclosure variant="plain" label="Installation details">
            <IMMetadata fields={[
              ['Connection ID', initial.id, 'id'], ['Workspace ID', initial.team_id, 'id'], ['App ID', initial.app_id, 'id'],
              ['Bot ID', initial.bot_id, 'id'], ['Bot user ID', initial.bot_user_id, 'id'],
            ]} />
          </Disclosure>
          {files}
          <Disclosure variant="plain" label="Manage credentials">
            <Stack gap="normal">
              <p className="im-caption">Keep the masked values to retain stored tokens. Clearing a field removes that token on save.</p>
              {credentials}
              {manifest}
            </Stack>
          </Disclosure>
        </> : <>
          {files}
          {manifest}
          <Heading as="h3" variant="small">{initial.id ? 'Install and connect' : '3. Install and connect'}</Heading>
          {credentials}
        </>}
        {initial.enabled && onStop ? (
          <p className="im-caption">Connection enabled. Use the danger zone below to disable it.</p>
        ) : <CheckboxRow label="Enable connection" description="Leave unchecked to save a draft. Connecting requires an agent and both tokens verified by Slack." checked={form.enabled} onChange={v => set('enabled', v)} />}
      </Stack>
      <Stack as="section" className="hub-editor-section" gap="normal">
        <Heading as="h3" variant="small">Permissions</Heading>
        {personal ? <CheckboxRow label="Review requests in my Slack DM" disabled={!validMember}
          description="Only you can approve eligible calls in Slack. Sensitive actions still require review in the workbench."
          checked={!!member && form.approvers === member} onChange={v => set('approvers', v ? member : '')} /> : <>
        {seg('Who can ask', form.access, [['listed', 'Listed members'], ['members', 'All members']], v => set('access', v === 'members' ? 'members' : 'listed'), 'Guests, external users and other bots cannot start a conversation.')}
        <div className="hub-field-pair">
          {form.access === 'listed' && idField('members', 'Member IDs', 'U123, U456', 'Separate IDs with spaces or commas. An empty list allows no one.')}
          {idField('channels', 'Channel IDs', 'C123, C456', 'Leave empty for all joined internal channels. Everyone in the channel can see replies and approval notices.')}
        </div>
        <div className="hub-field-pair">
          {idField('approvers', 'Approver member IDs', 'U123, U789',
            'These members can review eligible requests in the original Slack thread if they have access to it. Asking questions requires separate access.')}
          {fc('DM approver member ID',
            <TextInput block autoComplete="off" spellCheck={false} value={form.dm_approver} placeholder="U123"
              onChange={e => set('dm_approver', e.target.value)}
              onPaste={e => {
                // A single-line input would join IDs copied from separate lines.
                const text = e.clipboardData.getData('text/plain');
                if (!/[\r\n]/.test(text)) return;
                e.preventDefault();
                set('dm_approver', text.trim().replace(/\s+/g, ' '));
              }} />,
            'For other members’ DMs, this person sees the requester’s ID and action type. They can approve eligible actions once without other agent access. Sensitive requests require workbench review. Leave blank to disable.')}
        </div>
        </>}
      </Stack>
      {(personal || !!servers.length || !!form.mcp_servers.length || !!mcpError) && <Disclosure variant="plain" className="im-more"
        label={<>{personal ? 'MCP servers' : 'Team MCP servers'} <CounterLabel>{form.mcp_servers.length}</CounterLabel></>}>
        <Stack gap="normal">
          <p className="im-caption">{personal
            ? 'Select servers already on your private agent. Authorize your private Slack MCP server with your user account. Slack tools are available only if your workspace and member ID match at run time.'
            : 'Select trusted team servers only. Review the available tools before saving. Avoid personal data and tools that can post to Slack.'}</p>
          {mcpError && <LoadError what="MCP servers" error={mcpError} onRetry={retryMCP} />}
          {servers.map(s => (
            <div key={s.id}>
              <FormControl>
                <Checkbox checked={form.mcp_servers.includes(s.id!)} disabled={!s.enabled && !form.mcp_servers.includes(s.id!)}
                  onChange={e => set('mcp_servers', e.target.checked ? [...form.mcp_servers, s.id!] : form.mcp_servers.filter(id => id !== s.id))} />
                <FormControl.Label>{s.name}</FormControl.Label>
                <FormControl.Caption>
                  <InlineMeta>
                    {personal && (s.scope === 'private' ? 'Private' : 'Global')}
                    {s.has_oauth_token ? 'Stored OAuth authorization' : 'Server configuration'}
                    {s.status}
                  </InlineMeta>
                </FormControl.Caption>
              </FormControl>
              {form.mcp_servers.includes(s.id!) && s.status === 'connected' && <ServerTools id={s.id!} slackOAuth={isSlackOAuth(s.config)} />}
            </div>
          ))}
          {mcp && !servers.length && !mcpError && <span className="im-caption">{personal ? 'No eligible MCP servers on this agent.' : 'No global MCP servers on this agent.'}</span>}
          {mcp && agent && unavailable.length > 0 && <Button size="small" onClick={() => set('mcp_servers', form.mcp_servers.filter(id => !unavailable.includes(id)))}>Remove unavailable servers ({unavailable.length})</Button>}
        </Stack>
      </Disclosure>}
      {!personal && <><Disclosure variant="plain" className="im-more"
        label={<>Background tasks <CounterLabel>{form.task_agents.length}</CounterLabel> <span className="im-caption">{form.task_workflows.length} workflows</span></>}>
        <Stack gap="normal">
          <p className="im-caption">Only agents with memory tools are eligible. Review each tool request here. Results go to the original destination.</p>
          {agent?.behavior?.subagents === false && <Flash variant="warning">Enable subagents on the selected agent to run background agents.</Flash>}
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
          <p className="im-caption">Select every step’s agent above to make a workflow available here.</p>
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
          <p className="im-caption">Choose which of your other apps may ask this agent for help in a shared channel. Both apps must be present and the original sender must have access. DMs never relay.</p>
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
            : 'Connect this app to Slack first to see apps from the same workspace.'}</p>}
          <CheckboxRow label="Accept scheduled relays" description="Selected apps may also request help without a member starting the conversation, if their schedule permits it."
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
          </Select>, 'New threads share the files and environment of this workspace. Existing threads keep their binding. Use a dedicated workspace. Changes require approval.')}
          {!!machines?.length && <div><Button size="small" onClick={() => setCreating(true)}>New workspace…</Button></div>}
          {creating && !!machines?.length && <NewWorkspaceDialog sandboxes={machines} initialSandboxId={machines[0].id}
            onClose={() => setCreating(false)} onCreated={w => {
              mutateData(prev => [...(prev || []).filter(p => p.id !== w.id), w]);
              set('workspace_id', w.id);
              setCreating(false);
            }} />}
          <CheckboxRow label="Background commands" description="Requires a workspace and background commands enabled on the agent. Each command requires approval."
            checked={form.task_commands} disabled={!form.task_commands && !commandReady} onChange={v => set('task_commands', v)} />
        </Stack>
      </Disclosure></>}
      <Disclosure variant="plain" className="im-more" label="Advanced">
        <Stack gap="normal">
          {fc('Concurrent threads', <TextInput block type="number" min={1} max={32} value={form.concurrency} onChange={e => set('concurrency', e.target.value)} />, 'Each thread handles one request at a time.')}
          {fc('Additional instructions', <Textarea block value={form.instructions} rows={4} onChange={e => set('instructions', e.target.value)} />, 'Optional guidance for the agent. This cannot change who has access or where replies go.')}
        </Stack>
      </Disclosure>
      {installed && initial.enabled && dirty && <Flash variant="warning">Saving changes skips any pending follow-ups. Schedule them again from the original threads.</Flash>}
      {initial.id && onStop && <Stack as="section" className="hub-editor-section" gap="condensed">
        <Heading as="h3" variant="small">Danger zone</Heading>
        <div className="im-line im-danger">
          <div className="im-main">
            <strong>{initial.enabled ? 'Disable this connection' : 'Delete this connection'}</strong>
            <p className="im-caption">{dirty ? 'Save or discard your changes first.' : initial.enabled
              ? 'Stop new Slack requests, delivery retries and approval resumes.'
              : 'Permanently remove credentials, schedules, Slack conversation links, chat memory and delivery records.'}</p>
          </div>
          <Button variant="danger" disabled={dirty || saving || stopping} onClick={() => void stop()}>
            {initial.enabled ? 'Disable' : 'Delete'}
          </Button>
        </div>
      </Stack>}
    </HubEditor>
  );
}

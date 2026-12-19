import { useState } from 'react';
import { Button, Checkbox, Flash, FormControl, Select, Stack, Textarea, TextInput } from '@primer/react';
import { SecretInput } from '@/components/SecretInput';
import { AgentPicker } from '@/components/AgentPicker';
import { FormActions } from '@/components/FormActions';
import { LoadError } from '@/components/LoadError';
import { ToggleRow } from '@/components/ToggleRow';
import { UnsavedForm } from '@/components/UnsavedForm';
import { NewWorkspaceDialog } from '@/features/chat/WorkspaceControls';
import { api, type ApiSchemas } from '@/lib/api';
import { composerWorkspaceRows, workspaceLabel, type SandboxLite, type Workspace } from '@/lib/binding';
import { fc, seg } from '@/lib/form';
import { invalidate, useApi, useCopy } from '@/lib/hooks';
import { useMe } from '@/lib/me';
import { parseOptionalPositive } from '@/lib/numericField';
import { toast } from '@/lib/toast';

type Agent = ApiSchemas['store.AgentConfig'];
type Account = ApiSchemas['handler.IMAccount'];

function draft(a: Account) {
  return {
    name: a.name || '', description: a.description || '', enabled: !!a.enabled,
    agent_config_id: a.agent_config_id || '', workspace_id: a.workspace_id || '',
    bot_token: a.bot_token || '', app_token: a.app_token || '',
    instructions: a.instructions || '', access: a.access || 'listed', concurrency: String(a.concurrency || 4),
    members: (a.members || []).join(', '), channels: (a.channels || []).join(', '),
    approvers: (a.approvers || []).join(', '), peers: a.peers || [],
    mcp_servers: a.mcp_servers || [],
  };
}

const ids = (text: string) => [...new Set(text.split(/[\s,]+/).filter(Boolean))];

function ServerTools({ id }: { id: string }) {
  const { data, error, reload } = useApi(() => api.mcpServers.tools(id) as Promise<{ name: string; description?: string }[]>, [id]);
  if (error) return <LoadError what="MCP tools" error={error} onRetry={reload} />;
  return (
    <details>
      <summary>Available tools{data && ' · ' + data.length}</summary>
      {data?.map(tool => <p className="im-caption" key={tool.name}><strong>{tool.name}</strong>{tool.description}</p>)}
    </details>
  );
}

function Manifest({ name, description }: { name: string; description: string }) {
  const [value, setValue] = useState('');
  const [loading, setLoading] = useState(false);
  const { copy, copied } = useCopy();
  const generate = async () => {
    setLoading(true);
    try {
      setValue(JSON.stringify(await api.im.manifest(name, description), null, 2));
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setLoading(false);
    }
  };
  return (
    <div>
      <div className="im-actions">
        <Button size="small" disabled={!name.trim() || !description.trim() || loading} onClick={() => void generate()}>Generate manifest</Button>
        {value && <Button size="small" onClick={() => void copy(value)}>{copied ? 'Copied' : 'Copy JSON'}</Button>}
      </div>
      {value && <pre className="im-manifest">{value}</pre>}
      <p className="im-caption">In Slack, create an internal app from this manifest and install it. Under Basic Information, create an app-level token with connections:write. Upgrading an older app to agent_view is permanent.</p>
    </div>
  );
}

export function IMAccountForm({ initial, accounts, agents, onClose }: { initial: Account; accounts: Account[]; agents: Agent[]; onClose: () => void }) {
  const { me } = useMe();
  const { data: machines, error: machineError, reload: retryMachines } = useApi(() => api.sandboxes.list() as Promise<SandboxLite[]>, [], 'sandboxes');
  const { data: workspaces, mutateData, error: workspaceError, reload: retryWorkspaces } = useApi(() => api.workspaces.list() as Promise<Workspace[]>, [], 'workspaces');
  const { data: mcp, error: mcpError, reload: retryMCP } = useApi(api.mcpServers.list, [], 'mcp-servers');
  const [creating, setCreating] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [form, setForm] = useState(() => draft(initial));
  const set = <K extends keyof typeof form>(key: K, v: typeof form[K]) => setForm(old => ({ ...old, [key]: v }));
  const dirty = JSON.stringify(form) !== JSON.stringify(draft(initial));
  const visible = agents.filter((a): a is Agent & { id: string } =>
    !!a.id && (a.scope === 'global' || (!!me?.id && me.id === a.owner_id)));
  const agent = visible.find(a => a.id === form.agent_config_id);
  const memory = !!agent?.memory?.memory_tools || (!!agent?.compaction?.compaction_enabled && ['hybrid', 'reset'].includes(agent.compaction.compaction_mode || ''));
  const servers = (mcp || []).filter(s => s.scope === 'global' && agent?.tools?.includes(s.id!));
  const unavailable = form.mcp_servers.filter(id => !servers.some(s => s.id === id));
  const peers = accounts.filter(a => a.owned && !!a.id && a.id !== initial.id &&
    !!initial.team_id && a.team_id === initial.team_id && !!a.bot_user_id);
  const missingPeers = form.peers.filter(id => !peers.some(p => p.id === id));
  const save = async () => {
    setSaving(true);
    setError('');
    try {
      const data = {
        ...form, version: initial.version,
        name: form.name.trim(), description: form.description.trim(), app_token: form.app_token.trim(), bot_token: form.bot_token.trim(),
        members: ids(form.members), channels: ids(form.channels), approvers: ids(form.approvers),
        concurrency: parseOptionalPositive(form.concurrency, 'Concurrency') || 4,
      };
      await api.im.save(initial.id, data);
      invalidate('im:accounts');
      onClose();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setSaving(false);
    }
  };
  return (
    <UnsavedForm dirty={dirty} className="im-form">
      <Stack gap="normal">
        <h2 className="im-heading">{initial.id ? 'Edit IM agent' : 'New IM agent'}</h2>
        {fc('Name', <TextInput block value={form.name} onChange={e => set('name', e.target.value)} placeholder="Researcher" />, 'Up to 35 characters. Use one Slack app per IM agent.')}
        {fc('Description', <Textarea block rows={2} value={form.description} onChange={e => set('description', e.target.value)} />, 'Up to 300 characters. Tell members you can view DMs and memory, and how to request deletion.')}
        <Manifest key={JSON.stringify([form.name, form.description])} name={form.name} description={form.description} />
        <div className="form-group">
          <div className="form-group-title">Installation</div>
          {initial.id && <p className="im-caption">Connection {initial.id} · version {initial.version}</p>}
          {initial.verified && <p className="im-caption">Verified · {initial.team_id} · {initial.app_id} · {initial.bot_id} · {initial.bot_user_id}</p>}
          {fc('Bot token', <SecretInput block autoComplete="new-password" value={form.bot_token} onChange={e => set('bot_token', e.target.value)} placeholder="xoxb-…" />)}
          {fc('App-level token', <SecretInput block autoComplete="new-password" value={form.app_token} onChange={e => set('app_token', e.target.value)} placeholder="xapp-…" />, 'Both tokens must belong to the same installation. To change the workspace or bot, create a new connection.')}
          <ToggleRow label="Enable connection" description="Save a draft with this switch off. Connecting requires an agent and both tokens verified by Slack." checked={form.enabled} onChange={v => set('enabled', v)} />
        </div>
        <div className="form-group">
          <div className="form-group-title">Execution</div>
          {fc('Agent', <AgentPicker block agents={visible} value={form.agent_config_id}
            onChange={id => setForm(prev => ({ ...prev, agent_config_id: id, mcp_servers: [] }))} />,
            'Changes apply to the next turn in every thread. The agent uses your credentials with restricted tools.')}
          {!agent && !!form.agent_config_id && <Flash variant="warning">The selected agent is unavailable.</Flash>}
          {!!agent && !memory && <Flash variant="warning">Turn on Memory tools for this agent in Settings, or use reset or hybrid compaction.</Flash>}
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
          {fc('Concurrent threads', <TextInput type="number" min={1} max={32} value={form.concurrency} onChange={e => set('concurrency', e.target.value)} />, 'Each thread handles one request at a time.')}
          {fc('Additional instructions', <Textarea block value={form.instructions} rows={4} onChange={e => set('instructions', e.target.value)} />, 'Optional guidance for the agent. This cannot change who has access or where replies go.')}
        </div>
        <div className="form-group">
          <div className="form-group-title">Slack access</div>
          {seg('Who can ask', form.access, [['listed', 'Listed members'], ['members', 'All members']], v => set('access', v === 'members' ? 'members' : 'listed'), 'Guests, external users and other bots cannot start a conversation.')}
          {form.access === 'listed' && fc('Member IDs', <TextInput block value={form.members} onChange={e => set('members', e.target.value)} placeholder="U123, U456" />, 'Separate IDs with commas. An empty list allows no one.')}
          {fc('Channel IDs', <TextInput block value={form.channels} onChange={e => set('channels', e.target.value)} placeholder="C123, C456" />, 'Leave empty for all internal channels the bot has joined. All channel members can see replies and approval notices.')}
          {fc('Approver member IDs', <TextInput block value={form.approvers} onChange={e => set('approvers', e.target.value)} placeholder="U123, U789" />,
            'These members can approve or reject eligible tool calls in Slack threads they can access. This does not grant permission to ask questions. Sensitive changes stay in the workbench.')}
        </div>
        <div className="form-group">
          <div className="form-group-title">Incoming Slack relays</div>
          <p className="im-caption">Choose which of your other apps may ask this agent for help in a shared channel. Both apps must be present and the original sender must have access. DMs never relay.</p>
          {peers.map(p => (
            <FormControl key={p.id}>
              <Checkbox checked={form.peers.includes(p.id!)}
                onChange={e => set('peers', e.target.checked ? [...form.peers, p.id!] : form.peers.filter(id => id !== p.id))} />
              <FormControl.Label>{p.name}</FormControl.Label>
              <FormControl.Caption>{p.bot_user_id} · {p.status}</FormControl.Caption>
            </FormControl>
          ))}
          {!peers.length && <p className="im-caption">{initial.team_id
            ? 'No other apps installed in this Slack workspace.'
            : 'Connect this app to Slack first to see apps from the same workspace.'}</p>}
          {!!missingPeers.length && <Button size="small" onClick={() => set('peers', form.peers.filter(id => !missingPeers.includes(id)))}>Remove unavailable peers ({missingPeers.length})</Button>}
        </div>
        <div className="form-group">
          <div className="form-group-title">Team MCP servers</div>
          <p className="im-caption">Select only globally shared servers authorized for team use. Never connect personal data or tools that can send Slack messages.</p>
          {mcpError && <LoadError what="MCP servers" error={mcpError} onRetry={retryMCP} />}
          {servers.map(s => (
            <div key={s.id}>
              <FormControl>
                <Checkbox checked={form.mcp_servers.includes(s.id!)} disabled={!s.enabled && !form.mcp_servers.includes(s.id!)}
                  onChange={e => set('mcp_servers', e.target.checked ? [...form.mcp_servers, s.id!] : form.mcp_servers.filter(id => id !== s.id))} />
                <FormControl.Label>{s.name}</FormControl.Label>
                <FormControl.Caption>{s.has_oauth_token ? 'Stored OAuth authorization' : 'Server configuration'} · {s.status}</FormControl.Caption>
              </FormControl>
              {form.mcp_servers.includes(s.id!) && s.status === 'connected' && <ServerTools id={s.id!} />}
            </div>
          ))}
          {!servers.length && !mcpError && <span className="im-caption">No global MCP servers on this agent.</span>}
          {mcp && agent && unavailable.length > 0 && <Button size="small" onClick={() => set('mcp_servers', form.mcp_servers.filter(id => !unavailable.includes(id)))}>Remove unavailable servers ({unavailable.length})</Button>}
        </div>
        {error && <Flash variant="danger">{error}</Flash>}
        <FormActions saving={saving} saveDisabled={!dirty || !form.name.trim() || (!!form.agent_config_id && !memory) || (form.enabled && (!agent || !form.bot_token.trim() || !form.app_token.trim()))}
          onCancel={saving ? null : onClose} onSave={() => void save()} />
      </Stack>
    </UnsavedForm>
  );
}

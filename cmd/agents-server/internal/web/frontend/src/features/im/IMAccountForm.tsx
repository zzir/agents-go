import type { HandlerImAccount, HandlerImManifestRequest, HandlerMcpToolInfo, StoreAgentConfig } from '@/lib/api/types';
import { useId, useState } from 'react';
import { Button, Checkbox, CounterLabel, Dialog, type DialogButtonProps, Flash, FormControl, Heading, Label, Select, Stack, Textarea, TextInput } from '@primer/react';
import { CheckIcon, CopyIcon, FileCodeIcon } from '@primer/octicons-react';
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
import { SettingsGroup } from '@/features/settings/SettingsGroup';
import { api, type IMDefinition } from '@/lib/api';
import { composerWorkspaceRows, workspaceLabel } from '@/lib/binding';
import { useSandboxes, useWorkspaces } from '@/lib/useWorkspaces';
import { danglingRefs, fc, hasID, seg, toggleListEntry, useFormDraft } from '@/lib/form';
import { invalidate, useApi, useCopy } from '@/lib/hooks';
import { useHighlightedJSON } from '@/lib/markdown';
import { useMe } from '@/lib/me';
import { parseOptionalPositive } from '@/lib/numericField';
import { hasMemory, responseModeHint } from './imAgent';
import { IMStatusLabel } from './IMControls';
import { IMIDs, slackIDs } from './IMIDs';
import { AgentSetup, BehaviorFields, useBehavior } from './IMDefinitionForm';
import { IMMetadata } from './IMMetadata';

type Agent = StoreAgentConfig;
type Account = HandlerImAccount;

function memberField(label: string, value: string, placeholder: string, change: (value: string) => void, hint: string) {
  return fc(label, <TextInput block autoComplete="off" spellCheck={false} value={value} placeholder={placeholder}
    onChange={e => change(e.target.value)}
    onPaste={e => {
      // A single-line input would join IDs copied from separate lines.
      const text = e.clipboardData.getData('text/plain');
      if (!/[\r\n]/.test(text)) return;
      e.preventDefault();
      change(text.trim().replace(/\s+/g, ' '));
    }} />, hint);
}

function memberID(value: string, label: string) {
  const id = value.trim();
  if (id && !/^[UW][A-Z0-9]{1,63}$/.test(id)) {
    throw new Error(`Enter one Slack member ID under Approvals → ${label}.`);
  }
  return id;
}

function draft(a: Partial<Account>) {
  return {
    name: a.name || '', enabled: !!a.enabled,
    file_replies: !!a.file_replies, image_reading: !!a.image_reading,
    workspace_id: a.workspace_id || '',
    bot_token: a.bot_token || '', app_token: a.app_token || '',
    instructions: a.instructions || '', access: a.access || 'listed', concurrency: String(a.concurrency || 4),
    members: (a.members || []).join(', '), channels: (a.channels || []).join(', '),
    approvers: (a.approvers || []).join(', '), dm_approver: a.dm_approver || '', unified_approvals: !!a.unified_approvals,
    followup_tools: !!a.followup_tools, tiered_approvals: !!a.tiered_approvals,
    guardrail_contact: a.guardrail_contact || '',
    peers: a.peers || [],
    mcp_servers: a.mcp_servers || [], allow_scheduled_peers: !!a.allow_scheduled_peers,
    task_agents: a.task_agents || [], task_workflows: a.task_workflows || [], task_commands: !!a.task_commands,
  };
}

function audience(listed: boolean, members: number, channels: number) {
  if (listed && !members) return 'Nobody can ask in DMs or channels. Add member IDs to allow requests.';
  const who = listed ? members === 1 ? 'One listed member' : members + ' listed members' : 'All internal members';
  const where = channels === 0 ? 'all joined internal channels' : channels === 1 ? 'one listed channel' : channels + ' listed channels';
  return who + ' can ask in DMs and in ' + where + '. Anyone in a channel can see its replies.';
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
  const { data, error, reload } = useApi(() => api.mcpServers.tools(id) as Promise<HandlerMcpToolInfo[]>, [id]);
  if (error) return <LoadError what="MCP tools" error={error} onRetry={reload} />;
  if (!data) return <Loading kind="inline" />;
  const available = data.filter(tool => tool.enabled !== false && !tool.blocked_in_im);
  const blocked = data.filter(tool => tool.enabled === false || tool.blocked_in_im);
  return (
    <Stack gap="condensed" paddingBlock="condensed">
      {available.length ? (
        <Disclosure variant="plain" label={<>Available in IM <CounterLabel>{available.length}</CounterLabel></>}>
          {available.map(tool => <p className="im-caption" key={tool.name}><code>{tool.name}</code>
            {tool.description && <span className="list-clip" title={tool.description}>{tool.description}</span>}
          </p>)}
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

type ManifestDraft = HandlerImManifestRequest;

function ManifestDialog({ draft, onClose }: { draft: ManifestDraft; onClose: () => void }) {
  const { data, loading, error, reload } = useApi(async () => {
    const manifest = await api.im.manifest(draft) as { display_information?: { description?: string } };
    return { json: JSON.stringify(manifest, null, 2), notice: manifest.display_information?.description };
  });
  const highlighted = useHighlightedJSON(data?.json);
  const { copy, copied } = useCopy();
  const buttons: DialogButtonProps[] = [];
  if (data?.notice) {
    const notice = data.notice;
    buttons.push({ content: 'Copy privacy notice', leadingVisual: copied === 'notice' ? CheckIcon : CopyIcon,
      onClick: () => void copy(notice, 'notice') });
  }
  if (data) {
    buttons.push({ content: 'Copy JSON', buttonType: 'primary', leadingVisual: copied === 'json' ? CheckIcon : CopyIcon,
      onClick: () => void copy(data.json, 'json') });
  }
  return (
    <Dialog title="Slack app manifest" subtitle="Upgrading to agent_view is permanent."
      className="im-manifest-dialog" width="xlarge" height="large" position={{ narrow: 'fullscreen', regular: 'center' }}
      onClose={onClose} footerButtons={buttons}>
      <span className="sr-only" role="status">{copied === 'json' ? 'JSON copied' : copied === 'notice' ? 'Privacy notice copied' : ''}</span>
      {loading ? <Loading kind="panel" /> : error ? <LoadError what="the Slack app manifest" error={error} onRetry={reload} />
        : data && <div className="code-block-wrapper im-manifest">
          <pre className="hljs-code-block" tabIndex={0} aria-label="Manifest JSON">
            {highlighted ? <code className="hljs" dangerouslySetInnerHTML={{ __html: highlighted }} /> : <code>{data.json}</code>}
          </pre>
        </div>}
    </Dialog>
  );
}

function Manifest({ draft, disabled }: { draft: ManifestDraft; disabled: boolean }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="im-title">
      <Button size="small" leadingVisual={FileCodeIcon} disabled={disabled} aria-haspopup="dialog"
        onClick={() => setOpen(true)}>Generate manifest</Button>
      <span className="im-caption">{!draft.description?.trim() ? 'Add a description to generate a manifest.' : 'Saving here won’t update Slack.'}</span>
      {open && <ManifestDialog draft={draft} onClose={() => setOpen(false)} />}
    </div>
  );
}

export function IMAccountForm({ initial: existing, source, accounts, agents, hidden, onClose, onCreated, onStop, onReview, onEditBehavior, sourceUnavailable, stale }: {
  initial?: Account; source?: IMDefinition; accounts: Account[]; agents: Agent[]; hidden?: boolean;
  onClose: () => void; onCreated?: () => void; onStop?: () => Promise<boolean>;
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
  const initial: Partial<Account> = existing || savedAccount || {
    name: selected?.name, definition_id: selected?.id, definition_revision: selected?.revision,
    definition_name: selected?.name, description: fields.description,
    agent_config_id: fields.agent_config_id, response_mode: fields.response_mode,
  };
  const { me } = useMe();
  const { data: machines, error: machineError, reload: retryMachines } = useSandboxes();
  const { data: workspaces, mutateData, error: workspaceError, reload: retryWorkspaces } = useWorkspaces();
  const { data: mcp, error: mcpError, reload: retryMCP } = useApi(api.mcpServers.list, [], 'mcp-servers');
  const { data: workflows, error: workflowError, reload: retryWorkflows } = useApi(api.workflows.list, [], 'workflows');
  const providers = useApi(api.providers.list, [], 'providers');
  const [creatingWorkspace, setCreatingWorkspace] = useState(false);
  const [needsReview, setNeedsReview] = useState(false);
  const [saving, setSaving] = useState(false);
  const [stopping, setStopping] = useState(false);
  const [error, setError] = useState('');
  const { form, set, setForm } = useFormDraft(() => draft(initial));
  const members = slackIDs(form.members);
  const channels = slackIDs(form.channels);
  const setReviewer = (value: string) => setForm(old => ({
    ...old, dm_approver: value,
    unified_approvals: old.unified_approvals && !!value.trim() && value.trim() === old.dm_approver.trim(),
  }));
  const visible = agents.filter(hasID).filter(a => a.scope === 'global' || (!!me?.id && me.id === a.owner_id));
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
  const missingAgents = danglingRefs(form.task_agents, taskAgents.map(a => a.id));
  const availableWorkflows = (workflows || []).filter(hasID).filter(w => (w.scope === 'global' || (!!me?.id && w.owner_id === me.id))
    && !!w.steps?.length && w.steps.every(step => !!step.agent_config_id && form.task_agents.includes(step.agent_config_id)
      && taskAgents.some(a => a.id === step.agent_config_id)));
  const missingWorkflows = danglingRefs(form.task_workflows, availableWorkflows.map(w => w.id));
  const commandReady = !!form.workspace_id && !!agent?.behavior?.background_commands;
  const selectedAgents = taskAgents.filter(a => form.task_agents.includes(a.id) || a.id === agent?.id);
  const serverIDs = new Set(selectedAgents.flatMap(a => a.tools || []));
  const servers = (mcp || []).filter(hasID).filter(s => serverIDs.has(s.id)
    && s.scope === 'global' && !slackMcpEndpoint(s.config?.endpoint));
  const unavailable = danglingRefs(form.mcp_servers, servers.filter(s => s.enabled).map(s => s.id));
  const hasUnavailable = !!mcp && unavailable.length > 0;
  const peers = accounts.filter(hasID).filter(a => a.owned && a.id !== initial.id &&
    !!initial.team_id && a.team_id === initial.team_id && !!a.bot_user_id);
  const missingPeers = danglingRefs(form.peers, peers.map(p => p.id));
  const name = creating ? behavior.values.name : form.name.trim();
  const description = initial.description || '';
  // Match Go rune counts, including characters outside the BMP.
  const nameTooLong = [...name].length > 35;
  const descriptionTooLong = [...description].length > 300;
  const nameTaken = (!creating || settingsChanged) && accounts.some(a =>
    a.owned && a.id !== initial.id && a.name?.toLowerCase() === name.toLowerCase());
  const nameIssue = !name ? 'Enter a name' : nameTaken ? 'Choose a unique name' : nameTooLong ? 'Shorten the name' : undefined;
  const invalidDetails = !!nameIssue || descriptionTooLong;
  const save = async () => {
    if (saving || needsReview || stale || invalidDetails) return;
    setSaving(true);
    setError('');
    let account = existing || savedAccount;
    let definition = selected;
    let submitting = false;
    try {
      const reviewer = memberID(form.dm_approver, 'DM approver member ID');
      const contact = memberID(form.guardrail_contact, 'Guardrail contact member ID');
      const concurrency = parseOptionalPositive(form.concurrency, 'Advanced → Concurrent threads') || 4;
      if (concurrency > 32) throw new Error('Choose 1–32 concurrent threads under Advanced.');
      const settings = {
        ...form, name, app_token: form.app_token.trim(), bot_token: form.bot_token.trim(),
        ...(verify && { verify_image_model: true, image_model: model, image_provider: provider }),
        members, channels, approvers: slackIDs(form.approvers), dm_approver: reviewer,
        guardrail_contact: contact,
        concurrency,
      };
      if (!account) {
        if (!definition) {
          submitting = true;
          definition = await api.im.createDefinition(behavior.values);
          invalidate(/^im:definitions:/);
          if (!settingsChanged) {
            (onCreated || onClose)();
            return;
          }
          setSavedSource(definition);
          set('name', name);
        }
        submitting = true;
        account = await api.im.createConnection({ name, definition_id: definition.id, definition_revision: definition.revision });
        if (!account.owned || !account.id || account.definition_id !== definition.id || account.definition_revision !== definition.revision) {
          throw new Error('Reopen this agent to finish setup.');
        }
        setSavedAccount(account);
      }
      if (existing || verify || JSON.stringify({ ...form, name }) !== JSON.stringify(draft(account))) {
        submitting = true;
        await api.im.save(account.id!, settings, account);
      }
      invalidate('im:accounts');
      invalidate('im:schedules');
      if (!existing && onCreated) onCreated();
      else onClose();
    } catch (e) {
      setConfirmed('');
      const partial = !existing && account ? 'Draft created. ' : creating && definition ? 'Agent created. ' : '';
      const status = (e as { status?: number }).status;
      if (submitting && (!status || status >= 500 || status === 409)) {
        setNeedsReview(true);
        invalidate(/^im:definitions:/);
        invalidate('im:accounts');
        invalidate('im:schedules');
        setError(partial + (e as Error).message + ' Reopen the saved records before continuing.');
      } else setError(partial + (e as Error).message);
      if (account || definition) invalidate('im:accounts');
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
  // Live status updates should not replace a partially edited installation.
  const live = accounts.find(a => a.owned && a.id && a.id === initial.id && a.revision === initial.revision) || initial;
  const credentialsChanged = (initial.bot_token || '') !== form.bot_token || (initial.app_token || '') !== form.app_token;
  const tokens = !!form.bot_token.trim() && !!form.app_token.trim();
  const credentialsVerified = tokens && live.verified && !credentialsChanged;
  const credentialsHint = !tokens ? 'Both tokens required' : credentialsVerified ? 'Credentials verified'
    : !form.enabled ? 'Verify when enabled' : credentialsChanged || !initial.enabled ? 'Verify on save'
    : live.status === 'connecting' ? 'Verifying credentials' : 'Credentials unverified';
  const credentials = (
    <div className="hub-field-pair">
      {fc('Bot token', <SecretInput block autoComplete="new-password" value={form.bot_token} onChange={e => set('bot_token', e.target.value)} placeholder="xoxb-…" />,
        'From OAuth & Permissions in Slack.', { required: form.enabled, missing: form.enabled && !form.bot_token.trim() })}
      {fc('App-level token', <SecretInput block autoComplete="new-password" value={form.app_token} onChange={e => set('app_token', e.target.value)} placeholder="xapp-…" />,
        'Requires connections:write on the same app.', { required: form.enabled, missing: form.enabled && !form.app_token.trim() })}
    </div>
  );
  const manifestInput = { name, description, file_replies: form.file_replies, image_reading: form.image_reading };
  const manifest = !hidden && <Manifest key={JSON.stringify(manifestInput)} draft={manifestInput} disabled={invalidDetails || !description.trim()} />;
  const tokenIssue = !form.enabled ? undefined : !form.bot_token.trim() ? 'Enter a bot token'
    : !form.app_token.trim() ? 'Enter an app-level token' : undefined;
  const missingTokens = !!tokenIssue;
  const canUpload = credentialsChanged ? undefined : initial.can_upload;
  const canReadFiles = credentialsChanged ? undefined : initial.can_read_files;
  const needsVerification = form.image_reading && (!visionReady || (!verified && !verify));
  const slackHint = missingTokens ? 'Both tokens required' : needsVerification ? 'Image verification required'
    : hasUnavailable ? 'Review shared MCP servers' : !settingsChanged ? 'Optional'
    : form.enabled ? 'Will enable on save' : 'Will create a disabled connection';
  const fileSummary = [form.file_replies && 'File replies', form.image_reading && 'Image reading'].filter(Boolean).join(', ');
  const files = (
    <SettingsGroup title="Files and images" defaultOpen={!!initial.image_reading && !initial.vision_verified}
      summary={needsVerification ? 'Image verification required' : fileSummary || 'Off'}>
      <Stack gap="normal">
        <CheckboxRow label="Send long replies as files" checked={form.file_replies} onChange={v => set('file_replies', v)}
          description={<span className="im-file-hint">
            Use Markdown for replies over four messages (up to 1 MiB).
            <FileScope name="files:write" installed={installed} granted={canUpload} enabled={form.file_replies} />
          </span>} />
        <CheckboxRow label="Read images" checked={form.image_reading} onChange={v => {
          setConfirmed('');
          set('image_reading', v);
        }} description={<span className="im-file-hint">
          Read up to 4 static JPEG or PNG images per DM or mention.
          <FileScope name="files:read" installed={installed} granted={canReadFiles} enabled={form.image_reading} />
        </span>} />
      </Stack>
      {installed && ((!form.file_replies && canUpload) || (!form.image_reading && canReadFiles)) &&
        <p className="im-caption">Disabling a feature keeps its Slack permission.</p>}
      {form.image_reading && <Stack className="im-image-review" gap="condensed" padding="normal" paddingBlock="cozy">
        <div className="im-title">
          <strong>Primary model</strong>
          {model && <bdi>{model}</bdi>}
          {provider && <bdi className="im-caption">{provider}</bdi>}
          {verified && <IMStatusLabel status="enabled">Verified</IMStatusLabel>}
        </div>
        <div className="im-caption">Limit each image to 5 MiB and 12 megapixels (12 MiB total). If any file fails, no images are sent.</div>
        <div className="im-caption">Before reading the first DM image, the bot sends a notice. Only the primary model gets images.</div>
        <div className="im-caption">The provider may retain images. Extracted text may appear in public replies, history or memory.</div>
        {!agent ? <Flash variant="warning">Select an available agent in the definition.</Flash>
          : !agent.behavior?.vision ? <Flash variant="warning">Enable “Accept image input” under Tools &amp; access on the agent.</Flash>
          : !provider && providers.error ? <LoadError what="providers" error={providers.error} onRetry={providers.reload} />
          : !visionReady ? <Flash variant="warning">Set a primary model and provider for this agent.</Flash>
          : !verified && <FormControl>
            <Checkbox checked={verify} disabled={saving} onChange={e => setConfirmed(e.target.checked ? target : '')} />
            <FormControl.Label>Verify the image model on save</FormControl.Label>
            <FormControl.Caption>
              {initial.image_reading && 'Verification is out of date. '}Sending a test image to the provider may incur charges.
            </FormControl.Caption>
          </FormControl>}
      </Stack>}
    </SettingsGroup>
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
  const advancedSummary = [
    form.mcp_servers.length > 0 && 'MCP', (form.task_agents.length > 0 || form.task_workflows.length > 0) && 'Tasks',
    (form.peers.length > 0 || form.allow_scheduled_peers) && 'Collaboration', (form.workspace_id || form.task_commands) && 'Workspace',
    form.instructions.trim() && 'Instructions', form.concurrency !== '4' && 'Concurrency',
  ].filter(Boolean).join(', ') || 'Tools, tasks, workspace and more';
  const advanced = (
    <Stack gap="normal">
      {(!!servers.length || !!form.mcp_servers.length || !!mcpError) && <Disclosure variant="plain" className="im-more"
        label={<>Shared MCP servers <CounterLabel>{form.mcp_servers.length}</CounterLabel></>}>
        <Stack gap="normal">
          <p className="im-caption">Enable global servers on the agent too. Private servers and Slack MCP are excluded.</p>
          <p className="im-caption">Avoid tools that expose personal data or post to Slack.</p>
          {mcpError && <LoadError what="MCP servers" error={mcpError} onRetry={retryMCP} />}
          {servers.map(s => (
            <div key={s.id}>
              <FormControl>
                <Checkbox checked={form.mcp_servers.includes(s.id)} disabled={!s.enabled && !form.mcp_servers.includes(s.id)}
                  onChange={e => set('mcp_servers', toggleListEntry(form.mcp_servers, s.id, e.target.checked))} />
                <FormControl.Label>{s.name}</FormControl.Label>
                <FormControl.Caption>
                  <InlineMeta>
                    {selectedAgents.filter(a => a.tools?.includes(s.id)).map(a => a.name).join(', ')}
                    {s.has_oauth_token ? 'Stored OAuth authorization' : 'Server configuration'}
                    {s.status}
                  </InlineMeta>
                </FormControl.Caption>
              </FormControl>
              {form.mcp_servers.includes(s.id) && s.status === 'connected' && <ServerTools id={s.id} />}
            </div>
          ))}
          {mcp && !servers.length && !mcpError && <span className="im-caption">No eligible shared servers.</span>}
          {hasUnavailable && <Button size="small" onClick={() => set('mcp_servers', form.mcp_servers.filter(id => !unavailable.includes(id)))}>Remove unavailable servers ({unavailable.length})</Button>}
        </Stack>
      </Disclosure>}
      <Disclosure variant="plain" className="im-more"
        label={<>Background tasks <CounterLabel>{form.task_agents.length}</CounterLabel> <span className="im-caption">{form.task_workflows.length} workflows</span></>}>
        <Stack gap="normal">
          <p className="im-caption">Agents need memory tools. Review requests here. Results return to the original chat.</p>
          {agent && !agent.behavior?.subagents && <Flash variant="warning">Enable subagents in the agent settings.</Flash>}
          {taskAgents.map(a => (
            <FormControl key={a.id}>
              <Checkbox checked={form.task_agents.includes(a.id)}
                onChange={e => set('task_agents', toggleListEntry(form.task_agents, a.id, e.target.checked))} />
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
              <Checkbox checked={form.task_workflows.includes(w.id)}
                onChange={e => set('task_workflows', toggleListEntry(form.task_workflows, w.id, e.target.checked))} />
              <FormControl.Label>
                <InlineMeta>
                  <bdi>{w.name}</bdi>
                  <span className="im-caption">{w.scope === 'global' ? 'Global' : 'Private'}</span>
                </InlineMeta>
              </FormControl.Label>
              {w.description && <FormControl.Caption>
                <span className="list-clip" title={w.description}>{w.description}</span>
              </FormControl.Caption>}
            </FormControl>
          ))}
          {workflows && !!agents.length && !!missingWorkflows.length && <Button size="small" onClick={() => set('task_workflows', form.task_workflows.filter(id => !missingWorkflows.includes(id)))}>Remove unavailable workflows ({missingWorkflows.length})</Button>}
        </Stack>
      </Disclosure>
      <Disclosure variant="plain" className="im-more" label={<>Collaboration <CounterLabel>{form.peers.length}</CounterLabel></>}>
        <Stack gap="normal">
          <p className="im-caption">Allow other apps in shared channels to relay requests from authorized members. DMs are excluded.</p>
          {peers.map(p => (
            <FormControl key={p.id}>
              <Checkbox checked={form.peers.includes(p.id)}
                onChange={e => set('peers', toggleListEntry(form.peers, p.id, e.target.checked))} />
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
          </Select>, 'Use a dedicated workspace. Threads bound to a different workspace cannot use it. Commands and writes need your workbench approval.')}
          {!!machines?.length && <div><Button size="small" onClick={() => setCreatingWorkspace(true)}>New workspace…</Button></div>}
          {creatingWorkspace && !!machines?.length && <NewWorkspaceDialog sandboxes={machines} initialSandboxId={machines[0].id}
            onClose={() => setCreatingWorkspace(false)} onCreated={w => {
              mutateData(prev => [...(prev || []).filter(p => p.id !== w.id), w]);
              set('workspace_id', w.id);
              void retryWorkspaces();
              setCreatingWorkspace(false);
            }} />}
          <CheckboxRow label="Background commands" description="Enable on the agent and choose a workspace. Approve each command separately."
            checked={form.task_commands} disabled={!form.task_commands && !commandReady} onChange={v => set('task_commands', v)} />
        </Stack>
      </Disclosure>
      <div className="im-concurrency">
        {fc('Concurrent threads', <TextInput type="number" min={1} max={32} value={form.concurrency}
          onChange={e => set('concurrency', e.target.value)} />, 'Choose 1–32 threads. Leave blank for 4.')}
      </div>
      {fc('Additional instructions', <Textarea block value={form.instructions} rows={4} onChange={e => set('instructions', e.target.value)} />, 'Instructions cannot change access or reply destinations.')}
    </Stack>
  );
  const connection = (
    <Stack gap="normal" className="im-connection">
      <Stack as="section" className="hub-editor-section" gap="normal">
        <div>
          <Heading as="h3" variant="small">Slack app</Heading>
          <p className="im-caption">This private connection holds the tokens and access rules for one installation. You can read and retain DMs and shared DM memory.</p>
          {!initial.enabled && <p className="im-caption">Before enabling, apply the manifest or add the privacy notice to the Slack app profile.</p>}
        </div>
        <InlineMeta as="div" className="im-caption">
          <span>{memory && <CheckIcon size={12} />} {memory ? 'Workbench agent eligible' : 'Eligible workbench agent required'}</span>
          <span>{credentialsVerified && <CheckIcon size={12} />} {credentialsHint}</span>
          {live.id && <span>{live.uncertain === 1 ? '1 delivery' : (live.uncertain || 0) + ' deliveries'} to review</span>}
        </InlineMeta>
        {live.error && <Flash variant="danger">{live.error}</Flash>}
        <div className="settings-groups">
          {installed && <SettingsGroup title="Installation details" summary={credentialsChanged ? 'Saved installation' : 'Verified'}>
            <IMMetadata fields={[
              ['Behavior', initial.definition_name], ['Version', initial.definition_revision?.split('.').pop()], ['Agent ID', initial.agent_config_id, 'id'],
              ['Connection ID', initial.id, 'id'], ['Workspace ID', initial.team_id, 'id'], ['App ID', initial.app_id, 'id'],
              ['Bot ID', initial.bot_id, 'id'], ['Bot user ID', initial.bot_user_id, 'id'],
            ]} />
          </SettingsGroup>}
          {files}
          {installed && <SettingsGroup title="Manage credentials" unmountOnClose
            summary={missingTokens ? 'Both tokens required' : credentialsChanged ? 'Credentials changed. Save to verify.' : 'Tokens and manifest'}>
            <Stack gap="normal">
              <p className="im-caption">Clear a token to remove it. Use a new connection for a different bot or workspace.</p>
              {credentials}
              {manifest}
              {initial.response_mode === 'active' && <p className="im-caption">Automatic replies need message.channels, message.groups and app_mention in Slack.</p>}
            </Stack>
          </SettingsGroup>}
        </div>
        {installed && form.file_replies && canUpload === false && <p className="im-caption"><span>
          Add <code>files:write</code> in Slack and reinstall the app. Long replies may be cut off.
        </span></p>}
        {installed && form.image_reading && canReadFiles === false && <p className="im-caption"><span>
          Add <code>files:read</code> in Slack and reinstall the app. Images stay unread until then.
        </span></p>}
        {!installed && <>
          {manifest}
          {credentials}
        </>}
        {!(initial.enabled && onStop) && <CheckboxRow label="Enable connection" description="Requires both tokens. Automatic replies may incur charges." checked={form.enabled} onChange={v => set('enabled', v)} />}
        <Disclosure variant="plain" label="Check the connection in Slack">
          <ol className="im-checks">
            <li>Save and wait for Connected. Check the workspace and bot IDs under Installation details.</li>
            <li>As an allowed member, send a short test DM and check for a reply.</li>
            <li>Invite the bot to an allowed private test channel. Mention it and check for a threaded reply.</li>
          </ol>
          <p className="im-caption">These are manual checks. Test messages may incur model charges.</p>
        </Disclosure>
      </Stack>
      <Stack as="section" className="hub-editor-section" gap="normal">
        <Heading as="h3" variant="small">Permissions</Heading>
        {seg('Who can ask in Slack', form.access, [['listed', 'Listed members'], ['members', 'All members']], v => set('access', v === 'members' ? 'members' : 'listed'), 'Internal members only. Invite the bot to each allowed channel.')}
        <div className="hub-field-pair">
          {form.access === 'listed' && idField('members', 'Member IDs', 'U123, U456', 'Leave blank to block everyone.')}
          {idField('channels', 'Channel IDs', 'C123, C456', 'Leave blank for all joined internal channels.')}
        </div>
        <p role="status" className="im-caption">{audience(form.access === 'listed', members.length, channels.length)}</p>
        <Disclosure variant="plain" label="How access affects memory">
          {form.access === 'listed' && <p className="im-caption">Unlisted members’ messages and files stay out of model context.</p>}
          <p className="im-caption">Deleting a conversation keeps its shared memory.</p>
          <p className="im-caption">All current and future channels on this connection share IM agent memory. DMs stay separate. IM cannot read ordinary workbench memory.</p>
        </Disclosure>
        {installed && <p className="im-caption">Narrowing access archives IM agent memory and affected chats. Removing a member or peer resets all channel threads.</p>}
      </Stack>
      {hasUnavailable && <Flash variant="warning">Remove unavailable servers under Advanced → Shared MCP servers before saving.</Flash>}
      <div className="settings-groups">
        <SettingsGroup title="Approvals" summary={form.tiered_approvals ? 'Tiered approvals' : form.unified_approvals ? 'Private reviews by DM' :
          form.dm_approver.trim() || form.approvers.trim() ? 'Slack reviewers configured' : 'Workbench only'}>
          <Stack gap="normal">
            <CheckboxRow label="Allow one-time follow-ups" checked={form.followup_tools} onChange={v => set('followup_tools', v)}
              description="Let members schedule or cancel one-time follow-ups by direct mention or DM. Agent approval rules apply." />
            <CheckboxRow label="Use tiered approvals" checked={form.tiered_approvals} onChange={v => set('tiered_approvals', v)}
              description="When follow-ups are enabled, members can schedule and cancel their own thread requests without review. For a new channel post, the requester confirms the full task in Slack (up to 1,800 characters)." />
            {form.followup_tools && form.tiered_approvals && <p className="im-caption">Each member can have 5 pending follow-ups and create 10 per hour on this connection. Stricter agent rules can require owner approval instead.</p>}
            <div className="hub-field-pair">
              {!form.tiered_approvals && idField('approvers', 'Approver member IDs', 'U123, U789',
                form.unified_approvals ? 'Channel approvals go to the DM approver only.' : 'Approvers need access to the conversation.')}
              {memberField('DM approver member ID', form.dm_approver, 'U123', setReviewer,
                'Other DMs share only user ID and action type.')}
            </div>
            {form.dm_approver.trim() && <CheckboxRow label="Send channel and scheduled approvals by DM"
              checked={form.unified_approvals} onChange={v => set('unified_approvals', v)}
              description={form.tiered_approvals
                ? 'The DM reviewer can approve additions for the source channel only. They must be in that channel and allowed to ask. Only the workbench owner can share memory across channels.'
                : 'To review new memory text, the approver must be in the channel and allowed to ask. They can share additions across all channels on this connection.'} />}
            <p className="im-caption">{!form.unified_approvals && 'Channel memory reviews stay in the workbench. '}Sensitive requests require workbench review. Direct requests show approval status in the original thread. A confirmed DM may show the reviewer’s name.</p>
            {memberField('Guardrail contact member ID', form.guardrail_contact, 'U456', v => set('guardrail_contact', v),
              'Blocked requests show this member’s name without sending a notification. Leave blank to refer to an administrator.')}
          </Stack>
        </SettingsGroup>
        <SettingsGroup title="Advanced" summary={advancedSummary}>{advanced}</SettingsGroup>
      </div>
    </Stack>
  );
  return (
    <HubEditor parent="Agents" title={existing ? 'Edit agent' : creating ? 'New agent' : 'Connect Slack'} className="im-form"
      trailing={creating ? <Label>Private</Label> : <IMStatusLabel status={live.status} />} dirty={dirty} error={error} saving={saving}
      saveLabel={initial.id ? 'Save changes' : creating ? 'Create agent' : 'Create connection'}
      onSave={() => void save()} onCancel={onClose} cancelDisabled={stopping}
      saveIssue={nameIssue ?? (creating ? behavior.saveIssue : undefined) ?? (installed ? undefined : tokenIssue)}
      saveNotice={missingTokens ? 'Both Slack tokens required' : needsVerification ? 'Verify image support'
        : hasUnavailable ? 'Remove unavailable servers' : undefined}
      saveDisabled={needsReview || stopping || stale || (!!initial.id && !dirty) || descriptionTooLong
        || ((!initial.id || !!initial.agent_config_id) && !memory) || hasUnavailable || (initial.response_mode === 'active' && !description.trim())
        || needsVerification || missingTokens || (form.enabled && !agent)}>
      <Stack as="section" className="hub-editor-section" gap="normal">
        <div className="im-line">
          <Heading as="h3" variant="small">Slack behavior</Heading>
          <div className="im-actions">
            {onEditBehavior && <Button size="small" disabled={dirty || saving || stopping} onClick={onEditBehavior}>Edit behavior</Button>}
            {onReview && <Button size="small" disabled={dirty || saving || stopping} onClick={onReview}>Review changes</Button>}
          </div>
        </div>
        {creating ? <BehaviorFields behavior={behavior} nameTaken={nameTaken} /> : <>
          {fc('Name', <TextInput block value={form.name} aria-invalid={nameTooLong || nameTaken} onChange={e => set('name', e.target.value)} placeholder="Researcher" />,
            'Unique among your connections · 35 characters max', { missing: !name, error: nameTaken ? 'You already have a connection with this name.'
              : nameTooLong ? 'Shorten the name to 35 characters.' : undefined })}
          <div className="im-behavior">
            <InlineMeta as="div">
              {agent && <AgentAvatar avatar={agent.avatar} name={agent.name} />}
              <span className="im-caption">Workbench agent</span>
              <strong><bdi>{agent?.name || 'Unavailable'}</bdi></strong>
            </InlineMeta>
            <p className="im-caption">{responseModeHint(initial.response_mode)}</p>
            {description && <Disclosure variant="plain" className="im-behavior-description"
              label={<>Description <span className="im-caption im-description list-clip" title={description}>{description}</span></>}>
              <p>{description}</p>
            </Disclosure>}
            {selected && <p className="im-caption">{selected.scope === 'global' ? 'Global' : 'Private'} behavior · {initial.definition_name}</p>}
          </div>
          {stale && <Flash variant="warning">This agent changed. Reopen it before connecting.</Flash>}
          {sourceUnavailable && <p className="im-caption">The original agent is unavailable. This version stays in use.</p>}
          {onReview && dirty && <p className="im-caption">Save or discard edits before review.</p>}
          {!memory && <AgentSetup installed />}
        </>}
      </Stack>
      {creating ? (
        <>
          <p className="im-caption">Save the behavior on its own, or add a private Slack connection below.</p>
          <Disclosure variant="plain" className="im-connect" label={<>Connect Slack
            <span className="im-caption">{slackHint}</span>
          </>}>
            {connection}
          </Disclosure>
        </>
      ) : connection}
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

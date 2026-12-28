import { useState } from 'react';
import { Dialog, Flash, Stack } from '@primer/react';
import { canReference } from '@/lib/access';
import { api, type ApiSchemas, type IMDefinition } from '@/lib/api';
import { invalidate } from '@/lib/hooks';
import { SESSION_LISTS } from '@/lib/sessionPages';
import { hasMemory } from './imAgent';

type Account = ApiSchemas['handler.IMAccount'];
type Agent = ApiSchemas['store.AgentConfig'];

function modeLabel(mode?: string) {
  return mode === 'active' ? 'Active' : 'Passive';
}

function Changes({ account, definition, agents }: { account: Account; definition: IMDefinition; agents: Agent[] }) {
  const agentLabel = (id?: string) => {
    const agent = agents.find(a => a.id === id);
    return id ? (agent?.name || 'Unavailable') + ' (' + id + ')' : 'None';
  };
  const fields = [
    ['Name', account.definition_name, definition.name],
    ['Response mode', modeLabel(account.response_mode), modeLabel(definition.response_mode)],
    ['Agent', agentLabel(account.agent_config_id), agentLabel(definition.agent_config_id)],
    ['Description', account.description, definition.description],
  ].filter(([, before, after]) => (before || '') !== (after || ''));
  const replacingAgent = account.agent_config_id !== definition.agent_config_id;
  return (
    <>
      <div className="im-title">
        <strong><bdi>{account.name}</bdi></strong>
        <span>Behavior v{account.definition_version} → v{definition.version}</span>
      </div>
      {fields.length ? (
        <dl className="im-changes">
          {fields.map(([label, before, after]) => (
            <div key={label}>
              <dt>{label}</dt>
              <dd><span>Current</span><bdi>{before || 'None'}</bdi></dd>
              <dd><span>Proposed</span><bdi>{after || 'None'}</bdi></dd>
            </div>
          ))}
        </dl>
      ) : <p>No behavior changes.</p>}
      <p>This connection keeps its name, credentials and permissions.</p>
      {replacingAgent && <Flash variant="warning">
        {account.enabled && 'Disable this connection first. '}Switching agents archives existing conversations, IM agent and chat memory, and clears image model verification. Review tool grants before enabling.
      </Flash>}
      {account.enabled && <Flash variant="warning">Updates skip pending follow-ups and may interrupt active runs.</Flash>}
    </>
  );
}

export function IMReviewDialog({ definition, agents, account, stale, onClose, onSaved }: {
  definition: IMDefinition; agents: Agent[]; account: Account; stale: boolean;
  onClose: () => void; onSaved: (result: Account) => void;
}) {
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const agent = agents.find(a => !!definition.agent_config_id && a.id === definition.agent_config_id
    && canReference(definition, a) && hasMemory(a));
  const blocked = saving || stale || !agent || !account.owned ||
    (account.enabled && account.agent_config_id !== definition.agent_config_id);
  const save = async () => {
    if (blocked) return;
    setSaving(true);
    setError('');
    try {
      const result = await api.im.applyDefinition(account.id!, account.version!, definition.version);
      invalidate('im:accounts');
      invalidate('im:schedules');
      invalidate(/^im:history:/);
      invalidate(SESSION_LISTS);
      onSaved(result);
    } catch (e) {
      setError((e as Error).message);
      if ((e as { status?: number }).status === 409) {
        invalidate(/^im:definitions:/);
        invalidate('im:accounts');
      }
    } finally {
      setSaving(false);
    }
  };
  return (
    <Dialog title="Review changes" onClose={() => { if (!saving) onClose(); }}
      className="mobile-actions" width="large" position={{ narrow: 'fullscreen', regular: 'center' }}
      footerButtons={[
        { content: 'Cancel', onClick: onClose, disabled: saving },
        { content: saving ? 'Saving…' : 'Apply update',
          buttonType: 'primary', disabled: !!blocked, onClick: () => void save() },
      ]}>
      <Stack gap="normal">
        <Changes account={account} definition={definition} agents={agents} />
        {stale ? <Flash variant="warning">Settings changed. Reopen to review.</Flash>
          : !agent && <Flash variant="warning">This bot needs an available agent with memory tools.</Flash>}
        {error && <Flash variant="danger">{error}</Flash>}
      </Stack>
    </Dialog>
  );
}

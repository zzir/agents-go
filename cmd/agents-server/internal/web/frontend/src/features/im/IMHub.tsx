import { useEffect, useState } from 'react';
import { Button, Flash, Label, SegmentedControl, Stack, useConfirm } from '@primer/react';
import { ClockIcon, DependabotIcon, PlusIcon, SyncIcon } from '@primer/octicons-react';
import { AgentAvatar } from '@/components/AgentAvatar';
import { LoadError } from '@/components/LoadError';
import { Loading } from '@/components/Loading';
import { api, type ApiSchemas } from '@/lib/api';
import { useApi, invalidate } from '@/lib/hooks';
import { toast } from '@/lib/toast';
import { SettingsPanel } from '@/features/settings/SettingsPanel';
import { IMAccountForm } from './IMAccountForm';
import { IMDeliveries } from './IMDeliveries';
import type { IMTab } from '@/lib/route';
import { IMScheduled } from './IMScheduled';
import './im.css';

type Account = ApiSchemas['handler.IMAccount'];

function ScheduledApprovals({ accounts, openSession }: { accounts: Account[]; openSession: (id: string) => void }) {
  const { data, error, reload } = useApi(api.approvals, [], 'im:approvals');
  if (error) return <LoadError what="scheduled approvals" error={error} onRetry={reload} />;
  const names = new Map(accounts.map(a => [a.id, a.name]));
  const calls = data?.filter(c => c.session_id && c.im_schedule_account_id && names.has(c.im_schedule_account_id));
  if (!calls?.length) return null;
  return (
    <section className="Box">
      <h3 className="Box-header im-title">Scheduled approvals <Label variant="attention">{calls.length}</Label></h3>
      {calls.map(c => (
        <div className="im-account im-line" key={c.run_id + ':' + c.tool_call_id}>
          <div className="im-main">
            <strong>{names.get(c.im_schedule_account_id)}</strong> · {c.tool_name}
            <div className="im-caption">{c.created_at && new Date(c.created_at).toLocaleString()}</div>
          </div>
          <Button size="small" onClick={() => openSession(c.session_id!)}>Review</Button>
        </div>
      ))}
    </section>
  );
}

export function IMHub({ tab = 'im', onTabChange, openSession }: {
  tab?: IMTab; onTabChange?: (tab: IMTab) => void; openSession: (id: string) => void;
}) {
  // Preserve each view's drafts and scroll position across switches.
  const [scheduledMounted, setScheduledMounted] = useState(tab === 'im/scheduled');
  useEffect(() => { if (tab === 'im/scheduled') setScheduledMounted(true); }, [tab]);
  const { data, error, loading, reload } = useApi(api.im.overview, [], 'im:accounts');
  const { data: agents, error: agentError, reload: reloadAgents } = useApi(api.agents.list, [], 'agents');
  const [editing, setEditing] = useState<Account | null>(null);
  const [deliveries, setDeliveries] = useState('');
  const [busy, setBusy] = useState('');
  const confirm = useConfirm();
  const owned = (data?.accounts || []).filter(a => a.owned);
  const approvals = !!owned.length && <ScheduledApprovals accounts={owned} openSession={openSession} />;
  const act = async (account: Account, action: 'disable' | 'delete' | 'edit') => {
    const id = account.id!;
    if (action !== 'edit' && !await confirm({
      title: action === 'disable' ? 'Disable this connection?' : 'Delete this connection?',
      content: action === 'disable'
        ? 'This stops new Slack requests, delivery retries and approval resumes. Only the owner can enable the connection again.'
        : 'Resolve unfinished work and deliveries first. This deletes credentials, schedules, Slack conversation links, chat memory and delivery records. Existing conversations become read-only. Messages in Slack stay there.',
      confirmButtonContent: action === 'disable' ? 'Disable' : 'Delete',
      confirmButtonType: 'danger',
    })) return;
    setBusy(id);
    try {
      if (action === 'edit') {
        const current = await api.im.get(id);
        if (current.owned) setEditing(current);
        return;
      }
      if (action === 'disable') await api.im.disable(id);
      else await api.im.delete(id, account.version!);
      invalidate('im:accounts');
      invalidate('im:deliveries:' + id);
      invalidate('im:schedules');
      if (action === 'delete') invalidate(/^im:history:/);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy('');
    }
  };
  const row = (a: Account) => {
    const agent = a.owned ? agents?.find(c => c.id === a.agent_config_id) : null;
    const id = a.id!;
    return (
      <div key={id} className="im-account">
        <div className="im-line">
          <div className="im-main">
            <div className="im-title">
              <strong>{a.owned ? a.name : 'Another admin’s connection · ' + id.slice(0, 8)}</strong>
              <Label variant={a.status === 'connected' ? 'success' : a.status === 'error' ? 'danger' : 'secondary'}>{a.status}</Label>
            </div>
            {a.owned && <div className="im-caption">
              {agent && <><AgentAvatar avatar={agent.avatar} name={agent.name} />{agent.name} · </>}
              {a.queued || 0} queued · {a.awaiting || 0} awaiting approval · {a.uncertain || 0} to verify
            </div>}
            {a.owned && a.error && <span className="im-error">{a.error}</span>}
          </div>
          <div className="im-actions">
            {a.owned && <>
              <Button size="small" aria-expanded={deliveries === id} onClick={() => setDeliveries(deliveries === id ? '' : id)}>Deliveries</Button>
              <Button size="small" disabled={!!busy} onClick={() => void act(a, 'edit')}>Edit</Button>
            </>}
            {a.enabled && <Button size="small" variant="danger" disabled={!!busy} onClick={() => void act(a, 'disable')}>Disable</Button>}
            {a.owned && !a.enabled && <Button size="small" variant="danger" disabled={!!busy} onClick={() => void act(a, 'delete')}>Delete</Button>}
          </div>
        </div>
        {a.owned && deliveries === id && <IMDeliveries key={id} accountId={id} mayRetry={!!a.enabled && !!a.verified} openSession={openSession} />}
      </div>
    );
  };
  return (
    <div className="hub">
      <div className="chat-topbar hub-topbar">
        <div className="chat-topbar-info"><div className="chat-topbar-title">IM</div></div>
        <SegmentedControl aria-label="IM view" size="small" onChange={i => onTabChange?.(i === 1 ? 'im/scheduled' : 'im')}>
          <SegmentedControl.Button selected={tab === 'im'} leadingIcon={DependabotIcon}>Agents</SegmentedControl.Button>
          <SegmentedControl.Button selected={tab === 'im/scheduled'} leadingIcon={ClockIcon}>Scheduled</SegmentedControl.Button>
        </SegmentedControl>
        <div className="chat-topbar-info" aria-hidden="true" />
      </div>
      <div className="hub-body">
        <div className="hub-view" hidden={tab !== 'im'}>
          <div className="hub-content">
            <Stack gap="normal">
              {error && <LoadError what="IM connections" error={error} onRetry={reload} />}
              {agentError && <LoadError what="agents" error={agentError} onRetry={reloadAgents} />}
              {loading && !data && <Loading kind="list" />}
              {data && !data.encrypted && (
                <Flash variant="warning">Both Slack tokens will be stored in plain text in the database. Set AGENTS_SECRET_KEY or use --secret-key-file to encrypt them.</Flash>
              )}
              {editing ? (
                <IMAccountForm initial={editing} accounts={data?.accounts || []} agents={agents || []} onClose={() => setEditing(null)} />
              ) : data && <>
                {tab === 'im' && approvals}
                <div className="im-line">
                  <h2 className="im-heading">IM agents</h2>
                  <div className="im-actions">
                    <Button leadingVisual={SyncIcon} size="small" disabled={loading} onClick={() => { invalidate('im:approvals'); void reload(); }}>Refresh</Button>
                    <Button leadingVisual={PlusIcon} variant="primary" size="small" disabled={!!busy} onClick={() => setEditing({})}>New IM agent</Button>
                  </div>
                </div>
                <p className="im-caption">Each connection uses one Slack app. The admin who creates it can see conversations, including DMs, and manages its credentials and memory.</p>
                {!!data.accounts?.length ? <div className="Box">{data.accounts.map(row)}</div>
                  : <div className="Box im-empty">No Slack apps connected. Create an IM agent to generate an app manifest.</div>}
              </>}
              {/* Keep the site setting draft while editing a connection. */}
              <div hidden={!!editing}><SettingsPanel imOnly="agents" /></div>
            </Stack>
          </div>
        </div>
        {scheduledMounted && <div className="hub-view" hidden={tab !== 'im/scheduled'}>
          <div className="hub-content">
            {error && <LoadError what="IM connections" error={error} onRetry={reload} />}
            {loading && !data && <Loading kind="list" />}
            {data && <Stack gap="normal">
              {tab === 'im/scheduled' && approvals}
              <IMScheduled accounts={owned} openSession={openSession} />
            </Stack>}
          </div>
        </div>}
      </div>
    </div>
  );
}

import { useEffect, useState } from 'react';
import { ActionList, Banner, Button, CounterLabel, Flash, IconButton, PageHeader, RelativeTime, SegmentedControl, Stack, useConfirm } from '@primer/react';
import { Blankslate } from '@primer/react/experimental';
import { ClockIcon, DependabotIcon, GearIcon, PencilIcon, PlusIcon, StopIcon, SyncIcon, TrashIcon } from '@primer/octicons-react';
import { AgentAvatar } from '@/components/AgentAvatar';
import { LoadError } from '@/components/LoadError';
import { Loading } from '@/components/Loading';
import { api, type ApiSchemas } from '@/lib/api';
import { useApi, invalidate } from '@/lib/hooks';
import { toast } from '@/lib/toast';
import { SettingsPanel } from '@/features/settings/SettingsPanel';
import { IMMenu, IMStatusLabel } from './IMControls';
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
      <h3 className="Box-header im-title">Scheduled approvals <CounterLabel>{calls.length}</CounterLabel></h3>
      {calls.map(c => (
        <div className="Box-row im-account im-line" key={c.run_id + ':' + c.tool_call_id}>
          <div className="im-main">
            <strong>{names.get(c.im_schedule_account_id)}</strong> · {c.tool_name}
            <div className="im-caption">{c.created_at && <RelativeTime datetime={c.created_at} />}</div>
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
  const { data: settings } = useApi(api.settings.list, [], 'settings');
  const pauseNotice = settings?.some(s => s.key === 'im_pause_proactive' && s.value === 'true') && (
    <Banner variant="warning" title="Proactive Slack messages are paused site-wide"
      description="Scheduled runs are skipped. To resume future runs, open Site-wide pause settings in Scheduled." />
  );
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
    const name = a.owned ? a.name! : 'Another admin’s connection · ' + id.slice(0, 8);
    const details = [agent && agent.name !== name && agent.name, a.queued && `${a.queued} queued`, a.awaiting && `${a.awaiting} awaiting approval`].filter(Boolean);
    return (
      <div key={id} className="Box-row im-account">
        <div className="im-line">
          {a.owned && <AgentAvatar avatar={agent?.avatar} name={agent?.name || name} size={32} />}
          <div className="im-main">
            <div className="im-title">
              <strong>{name}</strong>
              <IMStatusLabel status={a.status} />
            </div>
            {a.owned && !!details.length && <div className="im-caption">{details.join(' · ')}</div>}
            {a.owned && a.error && <span className="im-error">{a.error}</span>}
          </div>
          <div className="im-actions">
            {a.owned && (
              <Button size="small" aria-expanded={deliveries === id} onClick={() => setDeliveries(deliveries === id ? '' : id)}>
                {a.uncertain ? `Verify (${a.uncertain})` : 'Deliveries'}
              </Button>
            )}
            {(a.owned || a.enabled) && <IMMenu name={name} disabled={!!busy}>
              {a.owned && <ActionList.Item onSelect={() => void act(a, 'edit')}>
                <ActionList.LeadingVisual><PencilIcon /></ActionList.LeadingVisual>
                Edit
              </ActionList.Item>}
              {a.enabled ? (
                <ActionList.Item variant="danger" onSelect={() => void act(a, 'disable')}>
                  <ActionList.LeadingVisual><StopIcon /></ActionList.LeadingVisual>
                  Disable
                </ActionList.Item>
              ) : (
                <ActionList.Item variant="danger" onSelect={() => void act(a, 'delete')}>
                  <ActionList.LeadingVisual><TrashIcon /></ActionList.LeadingVisual>
                  Delete
                </ActionList.Item>
              )}
            </IMMenu>}
          </div>
        </div>
        {a.owned && deliveries === id && <IMDeliveries key={id} accountId={id} mayRetry={!!a.enabled && !!a.verified} openSession={openSession} />}
      </div>
    );
  };
  return (
    <div className="hub im-hub">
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
              {pauseNotice}
              {editing ? (
                <IMAccountForm initial={editing} accounts={data?.accounts || []} agents={agents || []} onClose={() => setEditing(null)} />
              ) : data && <>
                <PageHeader className="im-page-header">
                  <PageHeader.TitleArea variant="medium">
                    <PageHeader.Title as="h2">IM agents</PageHeader.Title>
                  </PageHeader.TitleArea>
                  <PageHeader.Actions>
                    <IconButton size="small" icon={SyncIcon} variant="invisible" aria-label="Refresh" disabled={loading}
                      onClick={() => { invalidate('im:approvals'); invalidate('settings'); void reload(); }} />
                    <Button size="small" leadingVisual={PlusIcon} variant="primary" disabled={!!busy} onClick={() => setEditing({})}>New agent</Button>
                  </PageHeader.Actions>
                  <PageHeader.Description>
                    Connection owners manage credentials and memory and can read Slack conversations, including DMs.
                  </PageHeader.Description>
                </PageHeader>
                {tab === 'im' && approvals}
                {!!data.accounts?.length ? <div className="Box">{data.accounts.map(row)}</div> : (
                  <div className="Box">
                    <Blankslate>
                      <Blankslate.Visual><DependabotIcon size={24} /></Blankslate.Visual>
                      <Blankslate.Heading>No Slack apps connected</Blankslate.Heading>
                      <Blankslate.Description>Create an IM agent to generate a Slack app manifest.</Blankslate.Description>
                    </Blankslate>
                  </div>
                )}
              </>}
              {/* Native disclosure keeps an unsaved site setting mounted when collapsed. */}
              <details className="im-site-settings" hidden={!!editing}>
                <summary><GearIcon /> Site-wide IM settings</summary>
                <SettingsPanel imOnly="agents" />
              </details>
            </Stack>
          </div>
        </div>
        {scheduledMounted && <div className="hub-view" hidden={tab !== 'im/scheduled'}>
          <div className="hub-content">
            {error && <LoadError what="IM connections" error={error} onRetry={reload} />}
            {loading && !data && <Loading kind="list" />}
            {data && <Stack gap="normal">
              {pauseNotice}
              <IMScheduled accounts={owned} openSession={openSession} approvals={tab === 'im/scheduled' && approvals} />
            </Stack>}
          </div>
        </div>}
      </div>
    </div>
  );
}

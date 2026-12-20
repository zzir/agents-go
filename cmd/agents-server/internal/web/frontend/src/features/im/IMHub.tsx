import { useEffect, useState, type MouseEvent, type KeyboardEvent } from 'react';
import { ActionList, Banner, Button, CounterLabel, Flash, IconButton, Link, PageHeader, RelativeTime, TextInput, UnderlineNav, useConfirm } from '@primer/react';
import { ClockIcon, DependabotIcon, GearIcon, PencilIcon, PlusIcon, SearchIcon, StopIcon, SyncIcon, TrashIcon } from '@primer/octicons-react';
import { AgentAvatar } from '@/components/AgentAvatar';
import { LoadError } from '@/components/LoadError';
import { Loading } from '@/components/Loading';
import { api, type ApiSchemas } from '@/lib/api';
import { useApi, invalidate } from '@/lib/hooks';
import { toast } from '@/lib/toast';
import { SettingsPanel } from '@/features/settings/SettingsPanel';
import { IMEmpty, IMMenu, IMPages, IMStatusLabel } from './IMControls';
import { IMAccountForm } from './IMAccountForm';
import { IMDeliveries } from './IMDeliveries';
import type { IMTab } from '@/lib/route';
import { IMScheduled, useIMSchedules } from './IMScheduled';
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
        <div className="Box-row im-account im-line" role="group" aria-label={names.get(c.im_schedule_account_id)} key={c.run_id + ':' + c.tool_call_id}>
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
  const { data: settings, error: settingsError, reload: retrySettings } = useApi(api.settings.list, [], 'settings');
  const pauseNotice = settingsError
    ? <LoadError what="site-wide pause status" error={settingsError} onRetry={retrySettings} />
    : settings?.some(s => s.key === 'im_pause_proactive' && s.value === 'true') && (
    <Banner variant="warning" title="Proactive Slack messages are paused site-wide"
      description="Scheduled runs are skipped. To resume future runs, open Site-wide pause settings in Scheduled." />
  );
  const [editing, setEditing] = useState<Account | null>(null);
  const [deliveries, setDeliveries] = useState('');
  const [busy, setBusy] = useState('');
  const confirm = useConfirm();
  const owned = (data?.accounts || []).filter(a => a.owned);
  const scheduleQuery = useIMSchedules();
  const ownedIds = new Set(owned.map(a => a.id));
  const scheduleCount = data && !scheduleQuery.error ? scheduleQuery.data?.filter(t => ownedIds.has(t.account_id)).length : undefined;
  const navigate = (next: IMTab) => (e: MouseEvent | KeyboardEvent) => {
    if (!onTabChange || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    onTabChange(next);
  };
  const [search, setSearch] = useState('');
  const query = search.trim().toLowerCase();
  const accounts = data?.accounts || [];
  const visible = accounts.filter(a => !query || (a.owned
    ? [a.name, a.description].some(value => value?.toLowerCase().includes(query))
    : a.id?.slice(0, 8).toLowerCase().includes(query)));
  const selected = owned.find(a => a.id === deliveries);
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
    })) return false;
    setBusy(id);
    try {
      if (action === 'edit') {
        const current = await api.im.get(id);
        if (current.owned) setEditing(current);
        return false;
      }
      if (action === 'disable') await api.im.disable(id);
      else await api.im.delete(id, account.version!);
      invalidate('im:accounts');
      invalidate('im:deliveries:' + id);
      invalidate('im:schedules');
      if (action === 'delete') invalidate(/^im:history:/);
      return true;
    } catch (e) {
      toast.error((e as Error).message);
      return false;
    } finally {
      setBusy('');
    }
  };
  const row = (a: Account) => {
    const agent = a.owned ? agents?.find(c => c.id === a.agent_config_id) : null;
    const id = a.id!;
    const name = a.owned ? a.name! : 'Another admin’s connection · ' + id.slice(0, 8);
    const description = a.owned && a.description?.trim().split(/(?<=[。！？])|(?<=[.!?])\s|\n/)[0];
    const details = [agent && agent.name !== name && agent.name, a.queued && `${a.queued} queued`, a.awaiting && `${a.awaiting} awaiting approval`].filter(Boolean);
    return (
      <div key={id} className="Box-row im-account im-connection" role="group" aria-label={name}>
        <div className="im-line">
          {a.owned && <AgentAvatar avatar={agent?.avatar} name={agent?.name || name} size={32} />}
          <div className="im-main">
            <div className="im-title">
              {a.owned
                ? <Link as="button" type="button" className="im-title-link" disabled={!!busy} onClick={() => void act(a, 'edit')}>{name}</Link>
                : <strong>{name}</strong>}
              <IMStatusLabel status={a.status} />
            </div>
            {description && <p className="im-caption im-description" title={a.description}>{description}</p>}
            {a.owned && !!details.length && <div className="im-caption">{details.join(' · ')}</div>}
            {a.owned && a.error && <span className="im-error">{a.error}</span>}
          </div>
          <div className="im-actions">
            {a.owned && (a.uncertain
              ? <Button size="small" disabled={!!busy} onClick={() => setDeliveries(id)}>Verify ({a.uncertain})</Button>
              : <Link as="button" type="button" muted disabled={!!busy} onClick={() => setDeliveries(id)}>Deliveries</Link>)}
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
      </div>
    );
  };
  return (
    <div className="hub im-hub">
      <div className="chat-topbar hub-topbar im-nav">
        <div className="hub-content">
          <UnderlineNav aria-label="IM" variant="flush">
            <UnderlineNav.Item href="#/im" aria-current={tab === 'im' ? 'page' : undefined}
              onSelect={navigate('im')} leadingVisual={<DependabotIcon />} counter={data && !error ? accounts.length : undefined}>Agents</UnderlineNav.Item>
            <UnderlineNav.Item href="#/im/scheduled" aria-current={tab === 'im/scheduled' ? 'page' : undefined}
              onSelect={navigate('im/scheduled')} leadingVisual={<ClockIcon />} counter={scheduleCount}>Scheduled</UnderlineNav.Item>
          </UnderlineNav>
        </div>
      </div>
      <div className="hub-body">
        <IMPages hidden={tab !== 'im'} notice={<>
          {error && <LoadError what="IM connections" error={error} onRetry={reload} />}
          {agentError && <LoadError what="agents" error={agentError} onRetry={reloadAgents} />}
          {loading && !data && <Loading kind="list" />}
          {data && !data.encrypted && (
            <Flash variant="warning">Both Slack tokens will be stored in plain text in the database. Set AGENTS_SECRET_KEY or use --secret-key-file to encrypt them.</Flash>
          )}
          {pauseNotice}
        </>} detail={editing ? (
          <IMAccountForm initial={editing} accounts={data?.accounts || []} agents={agents || []} onClose={() => setEditing(null)}
            onStop={editing.id ? () => act(editing, editing.enabled ? 'disable' : 'delete') : undefined} />
        ) : selected && (
          <IMDeliveries key={selected.id} account={selected} openSession={openSession} onBack={() => setDeliveries('')} />
        )}>
          {data && <>
            <PageHeader className="im-page-header">
              <PageHeader.TitleArea variant="medium">
                <PageHeader.Title as="h2">Slack agents</PageHeader.Title>
              </PageHeader.TitleArea>
              <PageHeader.Actions>
                <IconButton icon={SyncIcon} variant="invisible" aria-label="Refresh" disabled={loading}
                  onClick={() => { invalidate('im:approvals'); invalidate('settings'); void reload(); }} />
                <Button leadingVisual={PlusIcon} variant="primary" disabled={!!busy} onClick={() => setEditing({})}>New agent</Button>
              </PageHeader.Actions>
              <PageHeader.Description>
                Owners manage credentials and memory and can read all conversations with their agent, including DMs.
              </PageHeader.Description>
            </PageHeader>
            {tab === 'im' && !editing && !selected && approvals}
            {(accounts.length > 5 || search) && <TextInput block leadingVisual={SearchIcon} aria-label="Search agents"
              placeholder="Search agents" value={search} onChange={e => setSearch(e.target.value)} />}
            {visible.length ? <div className="Box">{visible.map(row)}</div> : query ? (
              <IMEmpty icon={SearchIcon} title="No matching agents">
                <Button size="small" onClick={() => setSearch('')}>Clear search</Button>
              </IMEmpty>
            ) : (
              <IMEmpty icon={DependabotIcon} title="No Slack apps connected">
                Create an IM agent to generate a Slack app manifest.
              </IMEmpty>
            )}
          </>}
          {/* Native disclosure keeps an unsaved site setting mounted when collapsed. */}
          <details className="im-site-settings">
            <summary><GearIcon /> Site-wide IM settings</summary>
            <SettingsPanel imOnly="agents" />
          </details>
        </IMPages>
        {scheduledMounted && data && <IMScheduled scheduleQuery={scheduleQuery} hidden={tab !== 'im/scheduled'} accounts={owned} openSession={openSession}
          approvals={tab === 'im/scheduled' && approvals} notice={<>
            {error && <LoadError what="IM connections" error={error} onRetry={reload} />}
            {loading && !data && <Loading kind="list" />}
            {pauseNotice}
          </>} />}
      </div>
    </div>
  );
}

import { useEffect, useId, useState } from 'react';
import { ActionList, Banner, Button, CounterLabel, Flash, IconButton, Link, PageHeader, RelativeTime, useConfirm } from '@primer/react';
import { DataTable, Table, type Column } from '@primer/react/experimental';
import { ClockIcon, DependabotIcon, GearIcon, MailIcon, PencilIcon, SearchIcon, StopIcon, SyncIcon, TrashIcon } from '@primer/octicons-react';
import { AgentAvatar } from '@/components/AgentAvatar';
import { InlineMeta } from '@/components/InlineMeta';
import { actionsColumn } from '@/components/ListTable';
import { ListToolbar } from '@/components/ListToolbar';
import { useCompactTable } from '@/components/useCompactTable';
import { LoadError } from '@/components/LoadError';
import { Loading } from '@/components/Loading';
import { api, type ApiSchemas } from '@/lib/api';
import { useApi, invalidate } from '@/lib/hooks';
import { toast } from '@/lib/toast';
import { SettingsPanel } from '@/features/settings/SettingsPanel';
import { HubNav } from '@/components/HubNav';
import { HubEmpty } from '@/components/HubEmpty';
import { HubPages } from '@/components/HubPages';
import { IMMenu, IMStatusLabel } from './IMControls';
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
            <InlineMeta>
              <strong><bdi>{names.get(c.im_schedule_account_id)}</bdi></strong>
              <code>{c.tool_name}</code>
            </InlineMeta>
            <div className="im-caption">{c.created_at && <RelativeTime datetime={c.created_at} />}</div>
          </div>
          <Button size="small" onClick={() => openSession(c.session_id!)}>Review</Button>
        </div>
      ))}
    </section>
  );
}

export function IMHub({ tab, onTabChange, openSession }: {
  tab: IMTab; onTabChange: (tab: IMTab) => void; openSession: (id: string) => void;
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
  const notice = <>
    {loading && !data ? <Loading kind="list" /> : error && <LoadError what="IM connections" error={error} onRetry={reload} />}
    {pauseNotice}
  </>;
  const { container, compact } = useCompactTable();
  const [settingsOpen, setSettingsOpen] = useState(false);
  const settingsId = useId();
  const [editing, setEditing] = useState<Account | null>(null);
  const [deliveries, setDeliveries] = useState('');
  const [busy, setBusy] = useState('');
  const confirm = useConfirm();
  const accounts = data?.accounts || [];
  const owned = accounts.filter(a => a.owned);
  const scheduleQuery = useIMSchedules();
  const ownedIds = new Set(owned.map(a => a.id));
  const scheduleCount = data && !scheduleQuery.error ? scheduleQuery.data?.filter(t => ownedIds.has(t.account_id)).length : undefined;
  const [search, setSearch] = useState('');
  const query = search.trim().toLowerCase();
  const configs = new Map(agents?.map(agent => [agent.id, agent]));
  const visible = accounts.map(account => {
    const id = account.id!;
    const agent = account.owned && account.agent_config_id ? configs.get(account.agent_config_id) : undefined;
    const name = account.owned ? account.name! : `Another admin’s connection (${id.slice(0, 8)})`;
    const counts = account.owned && !!(account.queued || account.awaiting) && (
      <InlineMeta>
        {!!account.queued && <span>{account.queued} queued</span>}
        {!!account.awaiting && <span>{account.awaiting} awaiting approval</span>}
      </InlineMeta>
    );
    return { id, name, agent, account, counts };
  }).filter(({ name, agent, account }) => !query || (account.owned
    ? [name, account.description, agent?.name].some(value => value?.toLowerCase().includes(query))
    : account.id?.slice(0, 8).toLowerCase().includes(query)));
  const selected = owned.find(a => a.id === deliveries);
  const approvals = !!owned.length && <ScheduledApprovals accounts={owned} openSession={openSession} />;
  const act = async (account: Account, action: 'disable' | 'delete' | 'edit') => {
    const id = account.id!;
    if (action !== 'edit' && !await confirm({
      className: 'mobile-actions',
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
  type Row = typeof visible[number];
  const identity = ({ account: a, name, agent, counts }: Row) => {
    const description = a.owned && a.description?.trim().split(/(?<=[。！？])|(?<=[.!?])\s|\n/)[0];
    const config = compact && agent?.name !== name && agent?.name;
    return (
      <div className="im-identity">
        {a.owned && <AgentAvatar avatar={agent?.avatar} name={agent?.name || name} size={32} />}
        <div className="im-main">
          <div className="im-title">
            {a.owned
              ? <Link as="button" type="button" className="im-title-link" disabled={!!busy} onClick={() => void act(a, 'edit')}>{name}</Link>
              : <strong>{name}</strong>}
            {a.owned && a.access === 'personal' && <IMStatusLabel status="personal" />}
            {compact && <IMStatusLabel status={a.status} />}
          </div>
          {config ? <div className="im-caption">{config}</div>
            : description && <p className="im-caption im-description" title={a.description}>{description}</p>}
          {!compact && counts && <div className="im-caption">{counts}</div>}
          {a.owned && a.error && <div className="im-error">{a.error}</div>}
        </div>
      </div>
    );
  };
  const verify = ({ account: a, id }: Row) => a.owned && !!a.uncertain &&
    <Button size="small" disabled={!!busy} onClick={() => setDeliveries(id)}>Verify ({a.uncertain})</Button>;
  const menu = ({ account: a, name, id }: Row) => (a.owned || a.enabled) && (
    <IMMenu name={name} disabled={!!busy}>
      {a.owned && <ActionList.Item onSelect={() => void act(a, 'edit')}>
        <ActionList.LeadingVisual><PencilIcon /></ActionList.LeadingVisual>
        Edit
      </ActionList.Item>}
      {a.owned && !a.uncertain && <ActionList.Item onSelect={() => setDeliveries(id)}>
        <ActionList.LeadingVisual><MailIcon /></ActionList.LeadingVisual>
        Deliveries
      </ActionList.Item>}
      {a.owned && <ActionList.Divider />}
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
    </IMMenu>
  );
  const columns: Column<Row>[] = [
    { header: 'Slack agent', id: 'name', rowHeader: true, width: 'growCollapse', renderCell: identity },
    { header: 'Configuration', id: 'agent', width: '25%', renderCell: row => row.agent?.name || '—' },
    { header: 'Status', id: 'status', width: 'auto', renderCell: row => <IMStatusLabel status={row.account.status} /> },
    actionsColumn(row => <div className="im-actions">{verify(row)}{menu(row)}</div>),
  ];
  return (
    <div className="hub im-hub">
      <HubNav label="IM" active={tab} onChange={onTabChange} items={[
        { tab: 'im', label: 'Agents', icon: DependabotIcon, count: data && !error ? accounts.length : undefined },
        { tab: 'im/scheduled', label: 'Scheduled', icon: ClockIcon, count: scheduleCount },
      ]} />
      <div className="hub-body">
        <HubPages hidden={tab !== 'im'} notice={<>
          {notice}
          {agentError && <LoadError what="agents" error={agentError} onRetry={reloadAgents} />}
          {data && !data.encrypted && (
            <Flash variant="warning">Both Slack tokens will be stored in plain text in the database. Set AGENTS_SECRET_KEY or use --secret-key-file to encrypt them.</Flash>
          )}
        </>} detail={editing ? (
          <IMAccountForm initial={editing} accounts={accounts} agents={agents || []} onClose={() => setEditing(null)}
            onStop={editing.id ? () => act(editing, editing.enabled ? 'disable' : 'delete') : undefined} />
        ) : selected && (
          <IMDeliveries key={selected.id} account={selected} openSession={openSession} onBack={() => setDeliveries('')} />
        )}>
          <PageHeader className="im-page-header">
            <PageHeader.TitleArea variant="medium">
              <PageHeader.Title as="h2"><span id="im-agents-title">Slack agents</span></PageHeader.Title>
            </PageHeader.TitleArea>
            <PageHeader.Actions>
              <IconButton icon={GearIcon} size="small" variant="invisible" aria-label="Site-wide IM settings"
                aria-expanded={settingsOpen} aria-controls={settingsId} onClick={() => setSettingsOpen(!settingsOpen)} />
              <IconButton icon={SyncIcon} size="small" variant="invisible" aria-label="Refresh" disabled={loading}
                onClick={() => { invalidate('im:approvals'); invalidate('settings'); void reload(); }} />
            </PageHeader.Actions>
            <PageHeader.Description>
              Owners manage credentials and memory and can read all conversations with their agent, including DMs.
            </PageHeader.Description>
          </PageHeader>
          <div id={settingsId} hidden={!settingsOpen}><SettingsPanel imOnly="agents" /></div>
          {data && <>
            {tab === 'im' && !editing && !selected && approvals}
            <ListToolbar search={{ placeholder: 'Search agents', value: search, onChange: setSearch }}>
              <Button size="small" variant="primary" disabled={!!busy} onClick={() => setEditing({})}>New agent</Button>
            </ListToolbar>
            {visible.length ? (
              <div className="im-list" ref={container}>
                {compact ? (
                  <ul className="Box im-compact" aria-labelledby="im-agents-title">
                    {visible.map(row => (
                      <li key={row.id} className="Box-row" aria-description={row.account.owned ? row.account.description : undefined}>
                        {identity(row)}
                        <div className="im-actions">{menu(row)}</div>
                        {(row.counts || (row.account.owned && !!row.account.uncertain)) && (
                          <div className="im-queue im-caption">
                            <span className="im-main">{row.counts}</span>
                            {verify(row)}
                          </div>
                        )}
                      </li>
                    ))}
                  </ul>
                ) : (
                  <Table.Container>
                    <DataTable aria-labelledby="im-agents-title" data={visible} columns={columns} cellPadding="spacious" />
                  </Table.Container>
                )}
              </div>
            ) : query ? (
              <HubEmpty icon={SearchIcon} title="No matching agents" actions={
                <Button size="small" onClick={() => setSearch('')}>Clear search</Button>
              }>Try another name, description or configuration.</HubEmpty>
            ) : !error && (
              <HubEmpty icon={DependabotIcon} title="No Slack apps connected">
                Create an IM agent to generate a Slack app manifest.
              </HubEmpty>
            )}
          </>}
        </HubPages>
        {scheduledMounted && (data
          ? <IMScheduled scheduleQuery={scheduleQuery} hidden={tab !== 'im/scheduled'} accounts={owned} openSession={openSession}
              approvals={tab === 'im/scheduled' && approvals} notice={notice} />
          : <HubPages hidden={tab !== 'im/scheduled'}>{notice}</HubPages>)}
      </div>
    </div>
  );
}

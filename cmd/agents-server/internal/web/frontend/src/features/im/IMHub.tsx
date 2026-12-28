import { useRunnableAgents } from '@/lib/useRunnableAgents';
import { type ComponentProps, useEffect, useState } from 'react';
import { Banner, Button, CounterLabel, Flash, Link, RelativeTime } from '@primer/react';
import { ClockIcon, DependabotIcon } from '@primer/octicons-react';
import { InlineMeta } from '@/components/InlineMeta';
import { LoadError } from '@/components/LoadError';
import { Loading } from '@/components/Loading';
import { api, type ApiSchemas, type IMDefinition } from '@/lib/api';
import { useApi, invalidate } from '@/lib/hooks';
import { useMe } from '@/lib/me';
import { HubNav } from '@/components/HubNav';
import { HubPages } from '@/components/HubPages';
import { IMAgents } from './IMAgents';
import { IMMemoryProposals } from './IMMemoryProposals';
import { agentRows } from './imAgent';
import { imPaused } from '@/lib/im';
import { settingsHash, viewHash, type IMTab } from '@/lib/route';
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

type HubProps = {
  tab: IMTab; onTabChange: (tab: IMTab) => void; openSession: (id: string) => void;
};

export function IMHub(props: HubProps) {
  const { me, loading } = useMe();
  if (!me?.id || loading) return <Loading kind="list" />;
  return <IMViews key={me.id + ':' + me.role} {...props} userId={me.id} admin={me.role === 'admin'} />;
}

type Library = Pick<ComponentProps<typeof IMAgents>, 'agents' | 'hidden' | 'notice' | 'refreshing' | 'onChanged'> & { definitions: IMDefinition[] };

function agentsTab(count?: number) {
  return { tab: 'im' as const, label: 'Agents', icon: DependabotIcon, count };
}

function IMViews({ userId, admin, ...props }: HubProps & { userId: string; admin: boolean }) {
  const query = useApi(api.im.listDefinitions, [], 'im:definitions:' + userId + ':' + admin);
  const agents = useRunnableAgents();
  const notice = (query.loading && !query.data) || (agents.loading && !agents.data) ? <Loading kind="list" />
    : query.error ? <LoadError what="IM agents" error={query.error} onRetry={query.reload} />
    : agents.error ? <LoadError what="agents" error={agents.error} onRetry={agents.reload} /> : null;
  const library: Library = {
    agents: agents.data || [], definitions: (query.data || []).filter(d => admin || d.owner_id === userId || d.scope === 'global'),
    hidden: props.tab !== 'im', notice, refreshing: query.loading || agents.loading,
    onChanged: () => { invalidate(/^im:definitions:/); invalidate('agents'); },
  };
  if (admin) return <AdminHub {...props} userId={userId} library={library} />;
  return (
    <div className="hub im-hub">
      <HubNav label="IM" active={props.tab} onChange={props.onTabChange}
        items={[agentsTab(query.data && !query.error ? library.definitions.length : undefined)]} />
      <div className="hub-body">
        <IMAgents {...library} ready={!notice} rows={agentRows(library.definitions, [], userId)} />
        {props.tab !== 'im' && <HubPages hidden={false}>
          <Flash variant="warning">Only admins can manage schedules.</Flash>
          <div><Button size="small" onClick={() => props.onTabChange('im')}>View agents</Button></div>
        </HubPages>}
      </div>
    </div>
  );
}

function AdminHub({ tab, onTabChange, openSession, userId, library }: HubProps & { userId: string; library: Library }) {
  // Preserve each view's drafts and scroll position across switches.
  const [scheduledMounted, setScheduledMounted] = useState(tab === 'im/scheduled');
  useEffect(() => { if (tab === 'im/scheduled') setScheduledMounted(true); }, [tab]);
  const { data, error, loading, reload } = useApi(api.im.overview, [], 'im:accounts');
  const { data: settings, error: settingsError, reload: retrySettings } = useApi(api.settings.list, [], 'settings');
  const pauseNotice = settingsError
    ? <LoadError what="site-wide pause status" error={settingsError} onRetry={retrySettings} />
    : imPaused(settings) && (
      <Banner variant="warning" title="Automatic Slack replies and schedules are paused site-wide"
        description={<>Mentions and DMs still work. <Link href={settingsHash(viewHash(null, null, tab), 'general')}>Manage in Settings</Link></>} />
    );
  const notice = <>
    {loading && !data ? <Loading kind="list" /> : error && <LoadError what="IM connections" error={error} onRetry={reload} />}
    {pauseNotice}
  </>;
  const accounts = data?.accounts || [];
  const owned = accounts.filter(a => a.owned);
  const scheduleQuery = useIMSchedules();
  const ownedIds = new Set(owned.map(a => a.id));
  const scheduleCount = data && !scheduleQuery.error ? scheduleQuery.data?.filter(t => ownedIds.has(t.account_id)).length : undefined;

  const rows = agentRows(library.definitions, accounts, userId);
  const approvals = !!owned.length && <ScheduledApprovals accounts={owned} openSession={openSession} />;
  return (
    <div className="hub im-hub">
      <HubNav label="IM" active={tab} onChange={onTabChange} items={[
        agentsTab(data && !error && !library.notice ? rows.length : undefined),
        { tab: 'im/scheduled', label: 'Scheduled', icon: ClockIcon, count: scheduleCount },
      ]} />
      <div className="hub-body">
        <IMAgents {...library} refreshing={loading || !!library.refreshing} rows={rows} accounts={accounts} openSession={openSession}
          approvals={tab === 'im' && <>
            {!!owned.length && !error && <IMMemoryProposals accounts={owned} openSession={openSession} />}
            {approvals}
          </>} ready={!!data && !error && !library.notice}
          onChanged={() => {
            invalidate('im:approvals');
            invalidate('im:memory-proposals');
            invalidate('settings');
            library.onChanged();
            void reload();
          }}
          notice={<>
            {notice}
            {(!loading || data) && library.notice}
            {data && !data.encrypted && (
              <Flash variant="warning">Slack tokens are stored in plain text. Set AGENTS_SECRET_KEY or --secret-key-file to encrypt them.</Flash>
            )}
          </>} />
        {scheduledMounted && (data
          ? <IMScheduled scheduleQuery={scheduleQuery} hidden={tab !== 'im/scheduled'} accounts={owned} openSession={openSession}
              approvals={tab === 'im/scheduled' && approvals} notice={notice} />
          : <HubPages hidden={tab !== 'im/scheduled'}>{notice}</HubPages>)}
      </div>
    </div>
  );
}

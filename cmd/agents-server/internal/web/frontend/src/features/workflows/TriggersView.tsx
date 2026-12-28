import { useRunnableAgents } from '@/lib/useRunnableAgents';
import { useRef, useState } from 'react';
import { Button, PageHeader } from '@primer/react';
import { SearchIcon } from '@primer/octicons-react';
import { api } from '@/lib/api';
import { PAGE_SIZE, useApi, usePage } from '@/lib/hooks';
import { HubPages } from '@/components/HubPages';
import { HubEmpty } from '@/components/HubEmpty';
import { RefreshButton } from '@/components/RefreshButton';
import { ListToolbar } from '@/components/ListToolbar';
import { Paged } from '@/components/Paged';
import { SecretBox, TriggerForm, TriggerListState, TriggerRow, triggerStatus, triggerTiming, useTriggerActions, type Trigger } from './TriggersDialog';
import { useServerInfo } from '@/features/settings/serverInfo';
import { nameOf, type Named } from '@/lib/named';

// TriggersView is every trigger in one list — what starts on its own, a
// workflow or an agent's turn, and how it last went — with the form to add
// one of either kind.
export function TriggersView({ sessionId, hidden }: { sessionId: string | null; hidden: boolean }) {
  const { data: triggers, loading, error, reload } = useApi<Trigger[]>(() => api.triggers.list() as Promise<Trigger[]>, [], 'triggers');
  const { data: workflows } = useApi<Named[]>(() => api.workflows.list() as Promise<Named[]>, [], 'workflows');
  const { data: agents } = useRunnableAgents<Named>();
  const { data: sessions } = useApi<Named[]>(() => api.sessions.list() as Promise<Named[]>, [], 'sessions');
  const { data: server } = useServerInfo();

  const sessionName = (id: string) => nameOf(sessions, id);
  const targetName = (t: Trigger) => t.target === 'agent' ? nameOf(agents, t.agent_config_id || '') : nameOf(workflows, t.workflow_id || '');
  const targetAvatar = (t: Trigger) => t.target === 'agent' ? (agents || []).find(a => a.id === t.agent_config_id)?.avatar : undefined;
  const actions = useTriggerActions(reload, sessionName);
  const tz = server?.timezone;

  const list = triggers || [];
  const searchRef = useRef<HTMLInputElement>(null);
  const [search, setSearch] = useState('');
  const query = search.trim().toLowerCase();
  const visible = query ? list.filter(t => [
    targetName(t), sessionName(t.session_id), t.target, t.kind, t.schedule, triggerTiming(t, tz),
    t.enabled ? 'Enabled' : 'Disabled', triggerStatus(t),
  ].some(text => text?.toLowerCase().includes(query))) : list;
  const page = usePage(visible, PAGE_SIZE);
  const changeSearch = (value: string) => {
    setSearch(value);
    page.setIndex(0);
  };
  return (
    <HubPages hidden={hidden} detail={actions.editing && (
      <TriggerForm sessionId={sessionId} timezone={tz} initial={actions.editing === 'new' ? null : actions.editing}
        onCancel={() => actions.setEditing(null)} onSaved={actions.saved} />
    )}>
      <PageHeader className="hub-page-header">
        <PageHeader.TitleArea variant="medium">
          <PageHeader.Title as="h2">Triggers</PageHeader.Title>
        </PageHeader.TitleArea>
        <PageHeader.Actions>
          <RefreshButton label="Refresh triggers" loading={loading} onRefresh={reload} />
        </PageHeader.Actions>
        <PageHeader.Description>Start a workflow or agent on a schedule or from a webhook.</PageHeader.Description>
      </PageHeader>

      <ListToolbar inputRef={searchRef} search={{ placeholder: 'Search triggers', value: search, onChange: changeSearch }}>
        <Button variant="primary" size="small" onClick={() => actions.setEditing('new')}>New trigger</Button>
      </ListToolbar>
      {actions.minted && <SecretBox trigger={actions.minted} />}
      <TriggerListState loading={loading} error={error} onRetry={reload} count={list.length} />
      {!!list.length && !visible.length && !error && (
        <HubEmpty icon={SearchIcon} title="No matching triggers" actions={
          <Button size="small" onClick={() => { changeSearch(''); searchRef.current?.focus(); }}>Clear search</Button>
        }>Try another target, session, schedule or status.</HubEmpty>
      )}
      {visible.length > 0 && (
        <Paged key={query} page={page} label="Trigger pages">
          <div className="Box">
            {page.items.map(t => <TriggerRow key={t.id} t={t} sessionName={sessionName(t.session_id)}
              targetName={targetName(t)} targetAvatar={targetAvatar(t)} timezone={tz} actions={actions} />)}
          </div>
        </Paged>
      )}
    </HubPages>
  );
}

import { useEffect, useRef, useState, type ReactNode } from 'react';
import { ActionList, Button, Label, Link, PageHeader, Select, useConfirm } from '@primer/react';
import { DependabotIcon, SearchIcon } from '@primer/octicons-react';
import { AgentAvatar } from '@/components/AgentAvatar';
import { ScopeBadge } from '@/components/CrudPanel';
import { Disclosure } from '@/components/Disclosure';
import { HubEmpty } from '@/components/HubEmpty';
import { HubPages } from '@/components/HubPages';
import { OverflowText, previewOverflow } from '@/components/OverflowText';
import { InlineMeta } from '@/components/InlineMeta';
import { RefreshButton } from '@/components/RefreshButton';
import { ListToolbar } from '@/components/ListToolbar';
import { Paged } from '@/components/Paged';
import { canDeleteRow, canDemoteRow, canEditRow, canReference } from '@/lib/access';
import { api, type ApiSchemas, type IMDefinition } from '@/lib/api';
import { invalidate, PAGE_SIZE, usePage } from '@/lib/hooks';
import { useMe } from '@/lib/me';
import { scopeFlipPrompt } from '@/lib/scopeFlipPrompt';
import { toast } from '@/lib/toast';
import { IMDefinitionForm } from './IMDefinitionForm';
import { hasMemory, responseModeHint, type IMRow } from './imAgent';
import { IMMetadata } from './IMMetadata';
import { IMAccountForm } from './IMAccountForm';
import { IMDeliveries } from './IMDeliveries';
import { IMReviewDialog } from './IMReviewDialog';
import { RowMenu } from '@/components/ListTable';
import { IMStatusLabel } from './IMControls';
import './imAgents.css';

type Agent = ApiSchemas['store.AgentConfig'];
type Account = ApiSchemas['handler.IMAccount'];
type Editor =
  | { action: 'view' | 'edit' | 'duplicate' | 'use'; source: IMDefinition; back?: Account }
  | { action: 'new' }
  | { action: 'account' | 'deliveries'; account: Account };

type Review = { account: Account; definition: IMDefinition };

export function IMAgents({ rows, agents, accounts = [], onChanged, hidden, notice, refreshing = false, ready = true, approvals, openSession }: {
  rows: IMRow[]; agents: Agent[]; accounts?: Account[]; onChanged: () => void;
  hidden: boolean; notice?: ReactNode; refreshing?: boolean; ready?: boolean; approvals?: ReactNode; openSession?: (id: string) => void;
}) {
  const { me, loading } = useMe();
  const admin = me?.role === 'admin';
  const confirm = useConfirm();
  const [editor, setEditor] = useState<Editor | null>(null);
  const [review, setReview] = useState<Review>();
  useEffect(() => { if (hidden) setReview(undefined); }, [hidden]);
  const searchRef = useRef<HTMLInputElement>(null);
  const [search, setSearch] = useState('');
  const [filter, setFilter] = useState('all');
  const [busy, setBusy] = useState(false);
  const configs = new Map(agents.map(a => [a.id, a]));
  const own = (d: IMDefinition) => !!me?.id && d.owner_id === me.id;
  const usable = (d: IMDefinition) => own(d) || d.scope === 'global';
  const owner = (d: IMDefinition) => own(d) ? 'You' : 'Author ' + d.owner_id.slice(0, 8);
  const sources = new Map<string, IMDefinition>();
  for (const { source } of rows) if (source) sources.set(source.id, source);
  const agentFor = (d: IMDefinition) => {
    const a = configs.get(d.agent_config_id);
    return a && canReference(d, a) && hasMemory(a) ? a : undefined;
  };
  const installedAgent = (a: Account) => a.owned ? configs.get(a.agent_config_id || '') : undefined;
  const query = search.trim().toLowerCase();
  const visible = rows.filter(({ name, account, source }) => {
    if (filter === 'mine' && !(account?.owned || (source && own(source)))) return false;
    if (filter === 'global' && source?.scope !== 'global') return false;
    if (!query) return true;
    const terms = [name];
    if (account?.owned) terms.push(account.description || '', account.response_mode || '', installedAgent(account)?.name || '');
    if (source) terms.push(source.name, source.description, source.response_mode, agentFor(source)?.name || '', owner(source));
    return terms.some(v => v?.toLowerCase().includes(query));
  });
  const page = usePage(visible, PAGE_SIZE);
  const clearFilters = () => { setFilter('all'); setSearch(''); page.setIndex(0); };
  const close = () => setEditor(null);
  const edit = (source: IMDefinition, back?: Account) => setEditor({ action: 'edit', source, back });
  const view = (source: IMDefinition) => setEditor({ action: 'view', source });
  const connect = (source: IMDefinition) => setEditor({ action: 'use', source });
  const duplicate = (source: IMDefinition) => setEditor({ action: 'duplicate', source });
  const open = async (a: Account) => {
    if (busy || !a.owned) return;
    setBusy(true);
    try {
      const account = await api.im.get(a.id!);
      if (account.owned && account.id === a.id) setEditor({ action: 'account', account });
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  const stop = async (account: Account) => {
    if (busy || (!account.enabled && !account.owned)) return false;
    if (!await confirm({
      className: 'mobile-actions',
      title: account.enabled ? 'Disable this connection?' : 'Delete this connection?',
      content: account.enabled
        ? 'New requests and retries stop. Approved runs won’t resume. Only the owner can re-enable this connection.'
        : 'Deletes credentials, schedules, thread links, IM agent memory, chat memory and delivery records. Conversations become read-only. Slack messages remain.',
      confirmButtonContent: account.enabled ? 'Disable' : 'Delete', confirmButtonType: 'danger',
    })) return false;
    setBusy(true);
    try {
      if (account.enabled) await api.im.disable(account.id!);
      else await api.im.delete(account.id!, account.version!);
      invalidate('im:accounts');
      invalidate('im:deliveries:' + account.id);
      invalidate('im:schedules');
      if (!account.enabled) invalidate(/^im:history:/);
      return true;
    } catch (e) {
      toast.error((e as Error).message);
      return false;
    } finally {
      setBusy(false);
    }
  };

  const change = async (d: IMDefinition, action: 'delete' | 'global' | 'private') => {
    if (busy) return;
    const agent = agentFor(d);
    if (action === 'global' && agent?.scope !== 'global') {
      const content = 'The author must choose a global agent with memory tools for “' + d.name + '”.';
      if (!own(d)) toast.error(content);
      else if (await confirm({
        className: 'mobile-actions', title: 'Choose a global agent first', content, confirmButtonContent: 'Edit behavior',
      })) edit(d);
      return;
    }
    const prompt = action === 'delete' ? {
      title: 'Delete behavior for “' + d.name + '”?',
      content: 'Connections keep their settings but lose future updates. Private copies are unaffected.',
      confirmButtonContent: 'Delete',
      confirmButtonType: 'danger' as const,
    } : {
      ...scopeFlipPrompt(d.name, action),
      content: action === 'global' ? (
        <div>
          <p>Everyone can view and copy this agent. The author can still edit it.</p>
          <IMMetadata fields={[
            ['Agent', agent?.name], ['Response mode', d.response_mode], ['Description', d.description || 'None'],
          ]} />
          <p>Connections stay private and unchanged.</p>
        </div>
      ) : 'Only the author and admins can see it. Connections and copies stay unchanged.',
    };
    if (!await confirm({ className: 'mobile-actions', ...prompt })) return;
    setBusy(true);
    try {
      if (action === 'delete') await api.im.deleteDefinition(d.id, d.version);
      else await api.im.scopeDefinition(d.id, action, d.version);
      toast.success(action === 'delete' ? 'Behavior deleted.' : action === 'global' ? 'Agent published.' : 'Agent made private.');
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
      onChanged();
    }
  };

  const updateFor = (a: Account) => {
    const d = a.owned && sources.get(a.definition_id || '');
    return d && usable(d) && d.version > (a.definition_version || 0) ? d : undefined;
  };
  const editable = (d: IMDefinition) => canEditRow(admin, me?.id, d);
  const connectButton = (d: IMDefinition) => (
    <Button size="small" disabled={!ready || !agentFor(d) || busy} onClick={() => connect(d)}>Use</Button>
  );
  const detail = () => {
    if (!editor) return null;
    if (editor.action === 'deliveries') return openSession &&
      <IMDeliveries account={editor.account} openSession={openSession} onBack={close} />;
    if (editor.action === 'account') {
      const a = editor.account;
      const source = sources.get(a.definition_id || '');
      const update = updateFor(a);
      return (
        <IMAccountForm key={a.id + ':' + a.version} initial={a} source={source && usable(source) ? source : undefined}
          accounts={accounts} agents={agents} hidden={hidden} onClose={close}
          onStop={() => stop(a)} sourceUnavailable={!source || !usable(source)}
          onEditBehavior={source && usable(source) && editable(source) ? () => edit(source, a) : undefined}
          onReview={update ? () => setReview({ account: a, definition: update }) : undefined} />
      );
    }
    const source = 'source' in editor ? editor.source : undefined;
    const current = source && sources.get(source.id);
    const stale = !!source && source.version !== current?.version;
    if (editor.action === 'view') return current && (
      <>
        <div><Button size="small" variant="invisible" onClick={close}>Agents</Button></div>
        <PageHeader className="hub-page-header">
          <PageHeader.TitleArea variant="medium">
            <PageHeader.Title as="h2">{current.name}</PageHeader.Title>
          </PageHeader.TitleArea>
          <PageHeader.Description>{current.description || 'No description yet'}</PageHeader.Description>
        </PageHeader>
        <IMMetadata fields={[
          ['Visibility', current.scope === 'global' ? 'Global' : 'Private'], ['Author', owner(current)],
          ['Agent', agentFor(current)?.name || 'Unavailable'], ['Response mode', current.response_mode === 'active' ? 'Active' : 'Passive'],
        ]} />
        <p className="im-caption">{responseModeHint(current.response_mode)}</p>
        <div className="im-actions">
          {editable(current) && <Button size="small" onClick={() => edit(current)}>Edit</Button>}
          {usable(current) && <Button size="small" onClick={() => duplicate(current)}>Duplicate</Button>}
          {admin && usable(current) && connectButton(current)}
        </div>
      </>
    );
    if (admin && (editor.action === 'new' || editor.action === 'use')) {
      return <IMAccountForm key={editor.action} agents={agents} accounts={accounts} source={source} hidden={hidden}
        stale={stale || (!!current && !usable(current))} onClose={close} onCreated={() => { clearFilters(); close(); }} />;
    }
    if (source && (!current || (editor.action === 'duplicate' ? !usable(current) : !editable(current)))) return null;
    const back = 'back' in editor ? editor.back : undefined;
    const done = () => back ? setEditor({ action: 'account', account: back }) : close();
    return <IMDefinitionForm key={editor.action} initial={source} duplicate={editor.action === 'duplicate'}
      stale={stale} agents={agents} onCancel={done} onChanged={onChanged}
      onSaved={() => { if (editor.action !== 'edit') clearFilters(); done(); onChanged(); }} />;
  };
  const renderRow = ({ key, name, source: d, account: a }: IMRow) => {
    const restricted = a && !a.owned;
    const agent = a ? installedAgent(a) : d && agentFor(d);
    const mode = a ? a.response_mode : d?.response_mode;
    const description = a ? a.description : d?.description;
    const update = a && updateFor(a);
    const openRow = () => {
      if (a) void open(a);
      else if (d) {
        if (editable(d)) edit(d);
        else view(d);
      }
    };
    const deliveries = () => a && setEditor({ action: 'deliveries', account: a });
    return (
      <li key={key} className="Box-row im-agent-row">
        <div className="im-identity">
          {!restricted && <AgentAvatar avatar={agent?.avatar} name={agent?.name || name} size={32} />}
          <div className="im-main">
            <div className="im-title">
              {restricted ? <strong><OverflowText>{name}</OverflowText></strong> :
                <Link as="button" type="button" className="im-title-link list-clip" disabled={busy} onMouseEnter={previewOverflow} onClick={openRow}>{name}</Link>}
              {d ? d.scope === 'private' && own(d) ? <Label>Private</Label> : <ScopeBadge row={d} meId={me?.id} />
                : a?.owned && <Label>Private</Label>}
              {a ? <IMStatusLabel status={a.status} /> : d?.scope === 'private' && <Label>Draft</Label>}
            </div>
            {!restricted && <>
              <InlineMeta className="im-caption">
                <span>{mode === 'active' ? 'Active' : 'Passive'}</span>
                {agent ? <bdi><OverflowText>{agent.name}</OverflowText></bdi> : <span className="im-error">Agent unavailable</span>}
                {d && name !== d.name && <bdi><OverflowText>{d.name}</OverflowText></bdi>}
                {d && !own(d) && <span>{owner(d)}</span>}
                {!!a?.queued && <span>{a.queued} queued</span>}
                {!!a?.awaiting && <span>{a.awaiting} awaiting approval</span>}
                {!!a?.memory_pending && <span>{a.memory_pending} memory {a.memory_pending === 1 ? 'proposal' : 'proposals'}</span>}
              </InlineMeta>
              {description && <OverflowText className="im-caption">{description}</OverflowText>}
              {a?.error && <div className="im-error">{a.error}</div>}
            </>}
          </div>
        </div>
        <div className="im-actions im-agent-actions">
          {a?.owned && !!a.uncertain && <Button size="small" disabled={busy} onClick={deliveries}>Verify ({a.uncertain})</Button>}
          {a && update && <Button size="small" disabled={busy} onClick={() => setReview({ account: a, definition: update })}>Review changes</Button>}
          {d && !a && (admin && usable(d) ? connectButton(d)
            : !admin && usable(d) ? <Button size="small" onClick={() => duplicate(d)}>Duplicate</Button>
            : <Button size="small" onClick={() => view(d)}>View</Button>)}
        </div>
        {(a ? a.owned || a.enabled : d && (admin || own(d))) && <RowMenu label={`Actions for ${name}`} disabled={busy}>
          {a?.owned && <ActionList.Item onSelect={openRow}>Edit</ActionList.Item>}
          {a?.owned && !a.uncertain && <ActionList.Item onSelect={deliveries}>Deliveries</ActionList.Item>}
          {a?.owned && d && <ActionList.Divider />}
          {d && editable(d) && <ActionList.Item onSelect={() => edit(d, a)}>{a ? 'Edit behavior' : 'Edit'}</ActionList.Item>}
          {d && admin && usable(d) && <ActionList.Item onSelect={() => duplicate(d)}>Duplicate</ActionList.Item>}
          {a && d && <ActionList.Item disabled={!ready || !agentFor(d)} onSelect={() => connect(d)}>Add connection</ActionList.Item>}
          {d && admin && d.scope !== 'global' && <ActionList.Item onSelect={() => void change(d, 'global')}>Make global</ActionList.Item>}
          {d?.scope === 'global' && canDemoteRow(admin, me?.id, d) &&
            <ActionList.Item onSelect={() => void change(d, 'private')}>Make private</ActionList.Item>}
          {(a?.owned || (d && canDeleteRow(admin, me?.id, d))) && <ActionList.Divider />}
          {d && canDeleteRow(admin, me?.id, d) &&
            <ActionList.Item variant="danger" onSelect={() => void change(d, 'delete')}>{a ? 'Delete behavior' : 'Delete'}</ActionList.Item>}
          {a && <ActionList.Item variant="danger" onSelect={() => void stop(a)}>{a.enabled ? 'Disable' : 'Delete connection'}</ActionList.Item>}
        </RowMenu>}
      </li>
    );
  };
  return (
    <>
      <HubPages hidden={hidden} detail={detail()} notice={notice}>
        <PageHeader className="hub-page-header">
          <PageHeader.TitleArea variant="medium">
            <PageHeader.Title as="h2">IM agents</PageHeader.Title>
          </PageHeader.TitleArea>
          <PageHeader.Actions>
            <RefreshButton label="Refresh agents" loading={refreshing} onRefresh={onChanged} />
          </PageHeader.Actions>
          {!admin && <PageHeader.Description>Create a private agent or copy a shared one.</PageHeader.Description>}
        </PageHeader>
        {!editor && approvals}
        <ListToolbar inputRef={searchRef} search={{ placeholder: 'Search agents', value: search, onChange: v => { setSearch(v); page.setIndex(0); } }}>
          <Select aria-label="Filter agents" size="small" value={filter} onChange={e => { setFilter(e.target.value); page.setIndex(0); }}>
            <Select.Option value="all">All</Select.Option>
            <Select.Option value="mine">Mine</Select.Option>
            <Select.Option value="global">Global</Select.Option>
          </Select>
          <Button size="small" variant="primary" disabled={!me || loading || busy || !ready} onClick={() => setEditor({ action: 'new' })}>New agent</Button>
        </ListToolbar>
        {visible.length ? (
          <Paged page={page} label="Agent pages">
            <ul className="Box" aria-label="IM agents">{page.items.map(renderRow)}</ul>
          </Paged>
        ) : ready && rows.length ? (
          <HubEmpty icon={SearchIcon} title="No matching agents" actions={<Button size="small" onClick={() => { clearFilters(); searchRef.current?.focus(); }}>Clear filters</Button>}>
            Try a different name or filter.
          </HubEmpty>
        ) : ready && <HubEmpty icon={DependabotIcon} title="No agents yet">Choose an agent and a response mode to get started.</HubEmpty>}
        <Disclosure variant="plain" label="What does publishing share?">
          <p className="im-caption">Everyone can see the name, description, response mode and global agent.</p>
          <p className="im-caption">Credentials, permissions, conversations, memory and schedules stay private to each connection.</p>
        </Disclosure>
      </HubPages>
      {review && <IMReviewDialog {...review} agents={agents} onClose={() => setReview(undefined)}
        stale={sources.get(review.definition.id)?.version !== review.definition.version ||
          accounts.find(a => a.owned && a.id === review.account.id)?.version !== review.account.version}
        onSaved={result => {
          setReview(undefined);
          if (editor?.action === 'account') setEditor(result.owned ? { action: 'account', account: result } : null);
          toast.success('Update applied.');
        }} />}
    </>
  );
}

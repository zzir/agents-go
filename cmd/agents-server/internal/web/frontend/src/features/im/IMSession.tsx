import type { HandlerImAccount, HandlerImScheduleView } from '@/lib/api/types';
import { useEffect, useMemo, useState } from 'react';
import { ActionList, Dialog, IconButton, Link, Stack } from '@primer/react';
import { CalendarIcon, ChevronRightIcon, ClockIcon, HistoryIcon, ImageIcon, InfoIcon } from '@primer/octicons-react';
import { InlineMeta } from '@/components/InlineMeta';
import { Loading } from '@/components/Loading';
import { LoadError } from '@/components/LoadError';
import { StopButton } from '@/components/StopButton';
import { api } from '@/lib/api';
import { subscribe } from '@/lib/apiCache';
import { useMe } from '@/lib/me';
import { viewHash } from '@/lib/route';
import { useApi } from '@/lib/hooks';
import { slackPlace, type IMHistory, type IMRun, type IMSessionSource } from '@/lib/im';
import { imageStatus } from '@/lib/imMessages';
import { formatTime } from '@/lib/time';
import { RowMenu } from '@/components/ListTable';
import { IMStatusLabel } from './IMControls';
import { IMFollowUp } from './IMFollowUp';
import { IMMetadata } from './IMMetadata';
import { IMDeliveryIssues, IMReceipt } from './IMDeliveries';
import { IMRunStatus } from './IMRunStatus';
import './im.css';
import './imSession.css';

// Older pages and the trace inspector can put more than 100 runs on screen.
async function visibleHistory(id: string, scope: string) {
  const ids = scope ? scope.split(',') : [];
  const history = await api.im.history(id, ids.slice(0, 100));
  for (let i = 100; i < ids.length; i += 100) {
    const page = await api.im.history(id, ids.slice(i, i + 100));
    history.runs?.push(...page.runs || []);
    history.deliveries?.push(...page.deliveries || []);
    Object.assign(history.replies ??= {}, page.replies);
    Object.assign(history.followups ??= {}, page.followups);
  }
  // Sender labels prefer the most recent author header across pages.
  if (ids.length > 100) history.runs?.sort((a, b) => Date.parse(b.created_at!) - Date.parse(a.created_at!));
  return history;
}

export function useIMHistory(id: string | null, scope?: string) {
  const { me } = useMe();
  const enabled = !!id && !!me;
  const key = enabled ? 'im:history:' + id : undefined;
  const { data, error, reload } = useApi(async () => enabled ? {
    id, history: await (scope === undefined ? api.im.history(id) : visibleHistory(id, scope)),
  } : null, [id, enabled, scope], scope === undefined ? key : undefined);
  // A visible subset shares invalidations with the dialog, never its full-history cache.
  useEffect(() => {
    if (key && scope !== undefined) return subscribe(key, ev => { if (ev.kind === 'invalidate') void reload(); });
  }, [key, scope, reload]);
  const { data: overview } = useApi(async () => enabled ? api.im.overview() : null, [enabled], enabled ? 'im:accounts' : undefined);
  const { data: emoji } = useApi(async () => enabled ? api.im.emoji() : null, [enabled], enabled ? 'im:emoji' : undefined);
  // useApi keeps its last result during a refresh. Never label a different
  // conversation with the previous place or expose its receipt controls.
  return { ...(enabled && { accounts: overview?.accounts, emoji: emoji ?? undefined }),
    ...(enabled && scope !== undefined && { detailsID: id }),
    history: enabled && data?.id === id ? data.history : undefined, error, reload };
}

const sources: Record<string, string> = {
  peer: 'Slack relay', slack: 'Slack', workbench: 'Workbench', schedule: 'Scheduled', followup: 'Follow-up', session: 'Session tool', task: 'Background task', wake: 'Task result',
};
const targets: Record<string, string> = { thread: 'Slack thread', root: 'New Slack post', local: 'Workbench only' };

function automaticReply(r: IMRun) {
  return r.source === 'slack' && r.proactive;
}

function route(r: IMRun) {
  const source = automaticReply(r) ? 'Automatic reply' : sources[r.source || ''] || r.source;
  return [source, targets[r.destination || ''] || r.destination].filter(Boolean).join(' → ');
}

type Account = HandlerImAccount;

function HistoryView({ id, visible, account, review }: { id?: string; visible: IMHistory; account?: Account; review: boolean }) {
  const full = useIMHistory(id || null);
  if (id && full.error) return <LoadError what="deliveries" error={full.error} onRetry={full.reload} />;
  const history = id ? full.history : visible;
  if (!history) return <Loading kind="inline" />;
  if (review && account) {
    const messages = history.deliveries?.filter(m => !id || m.session_id === id) || [];
    return <IMDeliveryIssues account={account} messages={messages} />;
  }
  return <RunHistory history={history} account={account} />;
}

function RunHistory({ history, account }: { history: IMHistory; account?: Account }) {
  const byRun = useMemo(() => {
    const groups = new Map<string, NonNullable<IMHistory['deliveries']>>();
    for (const d of history.deliveries || []) {
      const key = d.run_id || '';
      const group = groups.get(key) || [];
      group.push(d);
      groups.set(key, group);
    }
    return groups;
  }, [history]);
  return (
    <Stack gap="normal">
      <IMMetadata fields={[
        ['Channel ID', history.place?.channel_id, 'id'],
        ['Member ID', history.place?.user_id, 'id'],
        ['Slack thread', history.conversation?.thread_ts, 'code'],
      ]} />
      {!!history.runs?.length && <div className="Box im-runs">
        {history.runs.map(r => {
          const posts = byRun.get(r.id!);
          const unknown = posts?.some(p => p.status === 'unknown');
          const failed = posts?.some(p => p.status === 'failed');
          return (
            <details key={r.id}>
              <summary>
                <ChevronRightIcon />
                <span className="im-main">
                  <strong>{route(r)}</strong>
                  <InlineMeta className="im-caption">
                    {r.created_at && <time dateTime={r.created_at}>{formatTime(r.created_at, 'long')}</time>}
                    {r.image_status && <span><ImageIcon size={12} /> {imageStatus(r.image_status, true)}</span>}
                    {unknown && <span className="im-status-attention">Verify delivery</span>}
                    {failed && <span className="im-error">Delivery failed</span>}
                  </InlineMeta>
                </span>
                <IMRunStatus status={r.status} />
              </summary>
              <div className="im-source-detail">
                {posts?.map(m => <IMReceipt key={m.id} message={m} account={account} />)}
                {(r.destination === 'thread' || r.destination === 'root') && !posts && <span className="im-caption">No delivery recorded.</span>}
                <IMMetadata fields={[
                  ['Run', r.id, 'id'],
                  [r.source === 'schedule' || r.source === 'followup' ? 'Recipient' : automaticReply(r) ? 'Message author' : 'Initiator', r.initiator, 'id'],
                  ['Sending connection', r.sender_id, 'id'],
                  ['Parent run', r.parent_id, 'id'],
                  [r.source === 'peer' ? 'Relay request' : 'Request timestamp', r.generation, 'code'],
                  ['Scheduled execution', r.schedule_run_id, 'id'],
                  ['Pauses', r.pause || undefined],
                ]} />
                {r.original && <details>
                  <summary>{r.source === 'schedule' || r.source === 'followup' ? 'Original brief' : 'Original message'}</summary>
                  <div className="im-original">{r.original}</div>
                </details>}
                {r.injections?.map(i => (
                  <details key={i.id}>
                    <summary><bdi>{i.initiator}</bdi> requested {i.queue} in the workbench</summary>
                    <div className="im-original">{i.original}</div>
                  </details>
                ))}
              </div>
            </details>
          );
        })}
      </div>}
      {byRun.get('')?.map(m => <IMReceipt key={m.id} message={m} account={account} />)}
      {!history.runs?.length && !history.deliveries?.length && <p className="im-caption">No runs or deliveries yet.</p>}
    </Stack>
  );
}

export function DerivedSource({ id }: { id: string }) {
  return <>Started from <Link href={viewHash(id, null, null)}>conversation {id.slice(0, 8)}</Link>.</>;
}

export function IMReplyNotice({ derived, joining }: { derived: boolean; joining: boolean }) {
  return (
    <div className="im-reply-notice" role="status">
      <InfoIcon size={14} />
      {joining ? 'Join Slack reply sends guidance to the agent answering in Slack.'
        : derived ? 'Replies stay in this workbench conversation.'
          : 'New replies stay here. Future Slack replies may use this history and shared memory.'}
    </div>
  );
}

export function IMSession({ detached, source, scheduled, task, derived, derivedFrom, onStop, pending, approvalExpires, history, accounts, error, reload, detailsID }: ReturnType<typeof useIMHistory> & {
  source?: IMSessionSource;
  detached: boolean; scheduled?: boolean; task?: boolean; derived?: boolean; derivedFrom?: string; onStop?: () => void; pending?: boolean; approvalExpires?: string;
}) {
  const [dialog, setDialog] = useState<'history' | 'review'>();
  const [followup, setFollowup] = useState<Partial<HandlerImScheduleView>>();
  if (detached) return <div className="im-banner im-banner-attention">Read-only history. This Slack connection has been deleted.</div>;
  const account = accounts?.find(a => a.owned && a.id && a.id === history?.place?.account_id);
  const thread = history?.conversation;
  const destination = history?.place;
  const canSchedule = !scheduled && !task && !derived && !error && account?.verified && account.enabled
    && destination?.channel_id && thread?.session_id && thread.session_gen && thread.thread_ts;
  // Session metadata can label the thread before history arrives. Only the
  // verified account and the thread above can enable its actions.
  const agent = account?.name || source?.agent;
  const place = slackPlace(destination || (source?.place ? { name: source.place, dm: source.dm } : undefined)) || 'Shared conversation';
  const scheduledOrigin = scheduled || source?.scheduled || (!detailsID && history?.runs?.[history.runs.length - 1]?.source === 'schedule');
  const subtitle = [agent, 'Slack', place, scheduledOrigin && 'Scheduled'].filter(Boolean).join(' · ');
  const gap = history?.conversation?.gap;
  const unknown = history?.summary?.unknown || history?.deliveries?.some(d => d.status === 'unknown');
  const failed = history?.summary?.failed || history?.deliveries?.some(d => d.status === 'failed');
  // History is newest first. An old failed run stays in the timeline, while
  // unresolved deliveries need attention regardless of the age of the run.
  const latest = history?.summary ?? history?.runs?.[0];
  const awaiting = pending || latest?.status === 'paused';
  const interrupted = latest?.status === 'interrupted' || latest?.status === 'failed';
  const expired = latest?.status === 'expired';
  const attention = error || awaiting || approvalExpires || gap || unknown || failed || interrupted || expired
    || account?.status === 'error' || account?.status === 'disabled';
  return (
    <div className={attention ? 'im-banner im-banner-attention' : 'im-banner'}>
      <div className="im-line im-source-bar">
        <InlineMeta className="im-place" title={subtitle}>
          {agent && <bdi className="im-place-agent">{agent}</bdi>}
          <span className="im-place-platform">Slack</span>
          <bdi>{place}</bdi>
          {scheduledOrigin && <span className="im-place-scheduled">
            <ClockIcon size={14} aria-label="Scheduled" />
            <span>Scheduled</span>
          </span>}
        </InlineMeta>
        {account?.status !== 'connected' && <IMStatusLabel status={account?.status} />}
        <div className="im-actions">
          {onStop && <StopButton label="Stop run" onClick={onStop} />}
          {error ? <Link as="button" type="button" onClick={() => void reload()}>Retry delivery history</Link>
            : history && <IconButton icon={HistoryIcon} size="small" variant="invisible" aria-haspopup="dialog"
              aria-label="Sources and deliveries" tooltipDirection="sw" onClick={() => setDialog('history')} />}
          {canSchedule && <RowMenu label="Actions for Slack thread">
            <ActionList.Item onSelect={() => setFollowup({
              account_id: account.id, session_id: thread.session_id, session_gen: thread.session_gen, thread_ts: thread.thread_ts,
              channel_id: destination.channel_id, user_id: destination.user_id, dm: destination.dm, target_name: destination.name,
            })}>
              <ActionList.LeadingVisual><ClockIcon /></ActionList.LeadingVisual>
              Schedule follow-up
            </ActionList.Item>
            <ActionList.LinkItem href={viewHash(null, null, 'im/scheduled')}>
              <ActionList.LeadingVisual><CalendarIcon /></ActionList.LeadingVisual>
              View schedules
            </ActionList.LinkItem>
          </RowMenu>}
        </div>
      </div>
      {scheduled ? <div className="im-session-note">Scheduled message. No confirmed Slack thread yet. Review approvals here. <Link href={viewHash(null, null, 'im/scheduled')}>Run history</Link></div>
        : task ? <div className="im-session-note">Background task. Results go back to the conversation that started it.</div>
        : derived && <div className="im-session-note">Workbench only. This conversation keeps the same Slack permissions and shared memory. {derivedFrom && <DerivedSource id={derivedFrom} />}</div>}
      <div className="im-session-note" role="status">
        {latest && (latest.status === 'running' || latest.status === 'paused') && <div>{route(latest)}</div>}
        {approvalExpires ? <div>Approval expires <time dateTime={approvalExpires}>{formatTime(approvalExpires, 'long')}</time>.</div>
          : awaiting ? <div>Awaiting approval.</div> : expired && <div>Approval expired.</div>}
        {gap && <div>Some earlier Slack messages could not be read.</div>}
        {interrupted && <div>Last run {latest.status}. Check for side effects before retrying.</div>}
        {(unknown || failed) && <div>
          {unknown && 'Slack delivery unconfirmed. '}{failed && 'Slack delivery failed. '}
          {account && !error
            ? <Link as="button" type="button" aria-haspopup="dialog" onClick={() => setDialog('review')}>Review deliveries</Link>
            : <Link href={viewHash(null, null, 'im')}>{unknown ? 'Verify in IM' : 'Review in IM'}</Link>}
        </div>}
      </div>
      {followup && account && <IMFollowUp initial={followup} account={account} onClose={() => setFollowup(undefined)}
        stale={!canSchedule || account.id !== followup.account_id || thread?.session_gen !== followup.session_gen || thread?.session_id !== followup.session_id} />}
      {dialog && history && !error && (
        <Dialog title={dialog === 'review' ? 'Review deliveries' : 'Sources and deliveries'} subtitle={subtitle}
          width="xlarge" position={{ narrow: 'fullscreen', regular: 'center' }} onClose={() => setDialog(undefined)}>
          <HistoryView id={detailsID} visible={history} account={account} review={dialog === 'review'} />
        </Dialog>
      )}
    </div>
  );
}

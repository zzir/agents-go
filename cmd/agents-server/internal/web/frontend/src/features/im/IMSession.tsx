import { useId, useMemo, useState } from 'react';
import { Button, Link } from '@primer/react';
import { ChevronDownIcon, ChevronUpIcon, InfoIcon } from '@primer/octicons-react';
import { api } from '@/lib/api';
import { viewHash } from '@/lib/route';
import { useApi } from '@/lib/hooks';
import { slackPlace, type IMHistory } from '@/lib/im';
import { formatTime } from '@/lib/time';
import { IMStatusLabel } from './IMControls';
import { IMReceipt } from './IMDeliveries';
import './im.css';

export function useIMHistory(id: string | null) {
  const { data, error, reload } = useApi(async () => id ? { id, history: await api.im.history(id) } : null,
    [id], id ? 'im:history:' + id : undefined);
  // useApi keeps its last result during a refresh. Never label a different
  // conversation with the previous place or expose its receipt controls.
  return { history: id && data?.id === id ? data.history : undefined, error, reload };
}

const sources: Record<string, string> = {
  peer: 'Slack relay', slack: 'Slack', workbench: 'Workbench', schedule: 'Scheduled', session: 'Session tool', task: 'Background task', wake: 'Task result',
};
const targets: Record<string, string> = { thread: 'Slack thread', root: 'New Slack post', local: 'Workbench only' };

function RunHistory({ history }: { history: IMHistory }) {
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
    <div className="im-runs">
      {history.conversation?.thread_ts && <span>Slack thread · {history.conversation.thread_ts}</span>}
      {history.runs?.map(r => (
        <details key={r.id}>
          <summary>
            <strong>{sources[r.source || ''] || r.source}</strong>{r.initiator && ' · ' + r.initiator} → {targets[r.destination || ''] || r.destination} · {r.status}
            {r.created_at && <time dateTime={r.created_at}> · {formatTime(r.created_at, 'long')}</time>}
          </summary>
          <div>Run <code>{r.id}</code>{r.pause ? ' · pauses ' + r.pause : ''}</div>
          {r.sender_id && <div>Sending connection <code>{r.sender_id}</code></div>}
          {r.parent_id && <div>Parent run <code>{r.parent_id}</code></div>}
          {r.generation && <div>Relay request <code>{r.generation}</code></div>}
          {r.schedule_run_id && <div>Scheduled execution <code>{r.schedule_run_id}</code></div>}
          <div className="im-original">{r.original}</div>
          {r.injections?.map(i => (
            <div key={i.id}>Workbench · {i.initiator} · {i.queue} requested<div className="im-original">{i.original}</div></div>
          ))}
          {byRun.get(r.id!)?.map(m => <IMReceipt key={m.id} message={m} />)}
          {(r.destination === 'thread' || r.destination === 'root') && !byRun.has(r.id!) && <span>No delivery recorded.</span>}
        </details>
      ))}
      {byRun.get('')?.map(m => <IMReceipt key={m.id} message={m} />)}
    </div>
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
          : 'New workbench replies stay here. Future Slack replies may use this conversation.'}
    </div>
  );
}

export function IMSession({ detached, scheduled, task, derived, derivedFrom, onStop, pending, approvalExpires, history, error, reload }: ReturnType<typeof useIMHistory> & {
  detached: boolean; scheduled?: boolean; task?: boolean; derived?: boolean; derivedFrom?: string; onStop?: () => void; pending?: boolean; approvalExpires?: string;
}) {
  const [expanded, setExpanded] = useState(false);
  const historyId = useId();
  const { data } = useApi(api.im.overview, [], 'im:accounts');
  if (detached) return <div className="im-banner im-banner-attention">Slack · Read-only history. This connection has been deleted.</div>;
  const account = data?.accounts?.find(a => a.owned && a.id && a.id === history?.place?.account_id);
  const gap = history?.conversation?.gap;
  const unknown = history?.deliveries?.some(d => d.status === 'unknown');
  const attention = error || pending || approvalExpires || gap || unknown || account?.status === 'error' || account?.status === 'disabled';
  return (
    <div className={attention ? 'im-banner im-banner-attention' : 'im-banner'}>
      <div className="im-line">
        <div className="im-title">
          <strong>Slack · <bdi>{slackPlace(history?.place) || 'Shared conversation'}</bdi></strong>
          {account?.name && <bdi>{account.name}</bdi>}
          {account?.status !== 'connected' && <IMStatusLabel status={account?.status} />}
        </div>
        <div className="im-actions">
          {onStop && <Button size="small" variant="danger" onClick={onStop}>Stop run</Button>}
          {error ? <Link as="button" type="button" onClick={() => void reload()}>Retry delivery history</Link>
            : history && <Button size="small" variant="invisible" aria-controls={historyId} aria-expanded={expanded}
              trailingVisual={expanded ? ChevronUpIcon : ChevronDownIcon} onClick={() => setExpanded(!expanded)}>Sources and deliveries</Button>}
        </div>
      </div>
      {scheduled ? <div>Scheduled message. No confirmed Slack thread yet. Review approvals here. <Link href={viewHash(null, null, 'im/scheduled')}>Run history</Link></div>
        : task ? <div>Background task. Results go back to the conversation that started it.</div>
        : derived && <div>Workbench only. This conversation keeps the same Slack permissions and chat memory. {derivedFrom && <DerivedSource id={derivedFrom} />}</div>}
      {approvalExpires ? <div>Approval expires <time dateTime={approvalExpires}>{new Date(approvalExpires).toLocaleString()}</time>.</div>
        : pending && <div>Awaiting approval.</div>}
      {gap && <div>Some earlier Slack messages could not be read.</div>}
      {unknown && <div>Slack delivery unconfirmed. <Link href={viewHash(null, null, 'im')}>Verify in IM</Link></div>}
      <div id={historyId} hidden={!expanded}>
        {expanded && history && !error && <RunHistory history={history} />}
      </div>
    </div>
  );
}

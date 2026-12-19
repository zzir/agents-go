import { useMemo } from 'react';
import { Link } from '@primer/react';
import { api } from '@/lib/api';
import { useApi } from '@/lib/hooks';
import { slackPlace, type IMHistory } from '@/lib/im';
import { IMReceipt } from './IMDeliveries';
import './im.css';

export function useIMHistory(id: string | null) {
  const { data, error, reload } = useApi(async () => id ? { id, history: await api.im.history(id) } : null,
    [id], id ? 'im:history:' + id : undefined);
  // useApi keeps its last result during a refresh. Never label a different
  // conversation with the previous place or expose its receipt controls.
  return { history: id && data?.id === id ? data.history : undefined, error, reload };
}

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
      {history.conversation?.gap && <div className="im-error">Some earlier Slack messages could not be read.</div>}
      {history.runs?.map(r => (
        <details key={r.id}>
          <summary>
            <strong>{r.source === 'peer' ? 'Slack relay' : r.source === 'slack' ? 'Slack' : 'Workbench'}</strong> · {r.initiator} → {r.destination === 'thread' ? 'Slack thread' : 'Workbench only'} · {r.status}
            {r.created_at && ' · ' + new Date(r.created_at).toLocaleString()}
          </summary>
          <div>Run <code>{r.id}</code>{r.pause ? ' · pauses ' + r.pause : ''}</div>
          {r.sender_id && <div>Sending connection <code>{r.sender_id}</code></div>}
          {r.parent_id && <div>Parent run <code>{r.parent_id}</code></div>}
          {r.generation && <div>Relay started by <code>{r.generation}</code></div>}
          <div className="im-original">{r.original}</div>
          {r.injections?.map(i => (
            <div key={i.id}>Workbench · {i.initiator} · {i.queue} requested<div className="im-original">{i.original}</div></div>
          ))}
          {byRun.get(r.id!)?.map(m => <IMReceipt key={m.id} message={m} />)}
          {r.destination === 'thread' && !byRun.has(r.id!) && <span>No delivery recorded.</span>}
        </details>
      ))}
      {byRun.get('')?.map(m => <IMReceipt key={m.id} message={m} />)}
    </div>
  );
}

export function IMSession({ detached, approvalExpires, history, error, reload }: ReturnType<typeof useIMHistory> & { detached: boolean; approvalExpires?: string }) {
  if (detached) return <div className="im-banner">Slack · Read-only history. This connection has been deleted.</div>;
  return (
    <div className="im-banner">
      <strong>Slack · <bdi>{slackPlace(history?.place) || 'Shared conversation'}</bdi></strong>
      {' · '}New workbench replies stay here. Future Slack replies may use this conversation.
      {approvalExpires && <div>Approval expires <time dateTime={approvalExpires}>{new Date(approvalExpires).toLocaleString()}</time>.</div>}
      {error ? <> <Link as="button" type="button" onClick={() => void reload()}>Retry delivery history</Link></>
        : history && <details><summary>Sources and deliveries</summary><RunHistory history={history} /></details>}
    </div>
  );
}

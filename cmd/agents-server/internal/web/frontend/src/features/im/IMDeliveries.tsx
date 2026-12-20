import { useState } from 'react';
import { Button, Link, RelativeTime, TextInput, useConfirm } from '@primer/react';
import { MailIcon } from '@primer/octicons-react';
import { api, type ApiSchemas } from '@/lib/api';
import { useApi, invalidate } from '@/lib/hooks';
import { toast } from '@/lib/toast';
import { LoadError } from '@/components/LoadError';
import { IMEmpty, IMRecordHeader, IMStatusLabel } from './IMControls';
import { Loading } from '@/components/Loading';

type Delivery = ApiSchemas['store.IMOutbound'];

export function DeliveryActions({ message, accountId, mayRetry }: { message: Delivery; accountId: string; mayRetry: boolean }) {
  const confirm = useConfirm();
  const [postedTS, setPostedTS] = useState('');
  const [busy, setBusy] = useState(false);
  const uncertain = message.status === 'unknown';
  if (!uncertain && message.status !== 'failed') return null;
  const resolve = async (action: 'posted' | 'retry' | 'abandon') => {
    if (action === 'abandon' && !await confirm({
      title: 'Abandon this delivery?', content: 'This stops delivery of this part and the remaining parts of this message. Messages already in Slack stay there.',
      confirmButtonContent: 'Abandon', confirmButtonType: 'danger',
    })) return;
    if (action === 'retry' && uncertain && !await confirm({
      title: 'Risk posting a duplicate?', content: 'Slack may already have this message. Check the channel or DM first. Only this part will be sent again.',
      confirmButtonContent: 'Send again', confirmButtonType: 'danger',
    })) return;
    setBusy(true);
    try {
      await api.im.resolve(accountId, message.id!, {
        action, version: message.version!, ...(action === 'posted' && { posted_ts: postedTS.trim() }),
      });
      invalidate('im:deliveries:' + accountId);
      invalidate('im:accounts');
      invalidate('im:schedules');
      invalidate(/^im:schedule-runs:/);
      if (message.session_id) invalidate('im:history:' + message.session_id);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="im-actions">
      {uncertain && <>
        <TextInput size="small" value={postedTS} aria-label="Slack message timestamp" onChange={e => setPostedTS(e.target.value)} placeholder="Slack timestamp (ts)" />
        <Button size="small" disabled={busy || !postedTS.trim()} onClick={() => void resolve('posted')}>Mark as posted</Button>
      </>}
      <Button size="small" disabled={busy || !mayRetry} title={mayRetry ? undefined : 'Enable and verify the connection to retry'} onClick={() => void resolve('retry')}>Retry</Button>
      <Button size="small" variant="danger" disabled={busy} onClick={() => void resolve('abandon')}>Abandon</Button>
    </div>
  );
}

export function IMReceipt({ message: m }: { message: Delivery }) {
  return (
    <div className="im-caption">
      <IMStatusLabel status={m.status} />
      {m.kind} {m.parts && m.parts > 1 ? ` · part ${m.part}/${m.parts}` : ''}
      {!!m.attempts && <span>{m.attempts} {m.attempts === 1 ? 'attempt' : 'attempts'}</span>}
      {m.posted_ts && <code>{m.posted_ts}</code>}
      {m.error && <span className={m.status === 'unknown' || m.status === 'failed' ? 'im-error' : undefined}>{m.error}</span>}
    </div>
  );
}

export function IMDeliveries({ account, openSession, onBack }: {
  account: ApiSchemas['handler.IMAccount']; openSession: (id: string) => void; onBack: () => void;
}) {
  const id = account.id!;
  const mayRetry = !!account.enabled && !!account.verified;
  const { data, error, loading, reload } = useApi(() => api.im.deliveries(id), [id], 'im:deliveries:' + id);
  const [filter, setFilter] = useState('');
  const records = data || [];
  const messages = records.filter(m => !filter || m.status === filter);
  return (
    <>
      <IMRecordHeader parent="Back to agents" onBack={onBack} title="Recent deliveries"
        description={<>{account.name} · {mayRetry ? 'Check Slack before retrying an unconfirmed delivery.' : 'Enable and verify this connection before retrying deliveries.'}</>}
        records={records} status={filter} onStatus={setFilter} loading={loading} reload={reload} />
      {error && <LoadError what="deliveries" error={error} onRetry={reload} />}
      {loading && !data && <Loading kind="list" />}
      {!loading && !error && !messages.length && (
        <IMEmpty icon={MailIcon} title={filter ? 'No matching deliveries' : 'No deliveries yet'}>
          {filter ? 'Choose a different status to see other deliveries on this page.' : 'Slack delivery attempts for this connection will appear here.'}
        </IMEmpty>
      )}
      {!!messages.length && <div className="Box">
        {messages.map(m => (
          <div key={m.id} className="Box-row im-account">
            <div className="im-line im-record">
              <div className="im-main">
                <div className="im-title">
                  <IMStatusLabel status={m.status} />
                  <strong>{m.kind}{m.parts && m.parts > 1 ? ` · part ${m.part}/${m.parts}` : ''}</strong>
                </div>
                <div className="im-caption">
                  {m.channel_id}
                  {m.created_at && <RelativeTime datetime={m.created_at} />}
                  {!!m.attempts && m.attempts > 1 && <span>· {m.attempts} attempts</span>}
                </div>
              </div>
              {m.session_id && <Link as="button" type="button" onClick={() => openSession(m.session_id!)}>Open conversation</Link>}
            </div>
            {m.error && <p className="im-error">{m.error}</p>}
            <details className="im-run-detail">
              <summary>Delivery details</summary>
              <div>Delivery <code>{m.id}</code> · Attempts {m.attempts || 0}</div>
              {m.thread_ts && <div>Slack thread <code>{m.thread_ts}</code></div>}
              {m.posted_ts && <div>Slack timestamp <code>{m.posted_ts}</code></div>}
              {m.generation && <div>Relay request <code>{m.generation}</code></div>}
            </details>
            <DeliveryActions key={m.version} accountId={id} mayRetry={mayRetry} message={m} />
          </div>
        ))}
      </div>}
    </>
  );
}

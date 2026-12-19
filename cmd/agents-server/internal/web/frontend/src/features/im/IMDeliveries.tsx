import { useState } from 'react';
import { Button, Label, Link, TextInput, useConfirm } from '@primer/react';
import { api, type ApiSchemas } from '@/lib/api';
import { useApi, invalidate } from '@/lib/hooks';
import { toast } from '@/lib/toast';
import { LoadError } from '@/components/LoadError';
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
      <Label variant={m.status === 'unknown' ? 'attention' : m.status === 'failed' ? 'danger' : m.status === 'posted' ? 'success' : 'secondary'}>{m.status}</Label>
      {m.kind} {m.parts && m.parts > 1 ? ` · part ${m.part}/${m.parts}` : ''}
      {!!m.attempts && <span>{m.attempts} {m.attempts === 1 ? 'attempt' : 'attempts'}</span>}
      {m.posted_ts && <code>{m.posted_ts}</code>}
      {m.error && <span className={m.status === 'unknown' || m.status === 'failed' ? 'im-error' : undefined}>{m.error}</span>}
    </div>
  );
}

export function IMDeliveries({ accountId, openSession, mayRetry }: { accountId: string; mayRetry: boolean; openSession: (id: string) => void }) {
  const { data, error, loading, reload } = useApi(() => api.im.deliveries(accountId), [accountId], 'im:deliveries:' + accountId);
  return (
    <div className="im-deliveries">
      <div className="im-line">
        <strong>Recent deliveries</strong>
        <Button size="small" onClick={() => void reload()} disabled={loading}>Refresh</Button>
      </div>
      {!mayRetry && <p className="im-caption">Enable and verify this connection before retrying deliveries.</p>}
      {error && <LoadError what="deliveries" error={error} onRetry={reload} />}
      {loading && !data && <Loading kind="inline" />}
      {!loading && !error && !data?.length && <span className="im-caption">No deliveries yet.</span>}
      {data?.map(m => (
        <div key={m.id} className="im-line">
          <div className="im-main">
            <IMReceipt message={m} />
            <div className="im-caption">
              {m.created_at && new Date(m.created_at).toLocaleString()} · {m.channel_id} · {m.thread_ts}
              {m.generation && <span> · Relay request {m.generation}</span>}
              {m.session_id && <Link as="button" type="button" onClick={() => openSession(m.session_id!)}>Open conversation</Link>}
            </div>
          </div>
          <DeliveryActions key={m.version} accountId={accountId} mayRetry={mayRetry} message={m} />
        </div>
      ))}
    </div>
  );
}

import { useState } from 'react';
import { Button, TextInput, useConfirm } from '@primer/react';
import { MailIcon } from '@primer/octicons-react';
import { api, type ApiSchemas } from '@/lib/api';
import { useApi, invalidate } from '@/lib/hooks';
import { toast } from '@/lib/toast';
import { LoadError } from '@/components/LoadError';
import { slackPlace } from '@/lib/im';
import { formatTime } from '@/lib/time';
import { IMEmpty, IMRecordHeader } from './IMControls';
import { IMMetadata } from './IMMetadata';
import { IMRecord } from './IMRecord';
import { IMRunStatus } from './IMRunStatus';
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
    <div className="im-resolution">
      {uncertain && <p className="im-caption">Check Slack first. A retry could post a duplicate. To confirm delivery, enter the timestamp of this exact message.</p>}
      <div className="im-actions">
        {uncertain && <>
          <TextInput size="small" value={postedTS} aria-label="Slack message timestamp" onChange={e => setPostedTS(e.target.value)} placeholder="Slack timestamp (ts)" />
          <Button size="small" disabled={busy || !postedTS.trim()} onClick={() => void resolve('posted')}>Mark as posted</Button>
        </>}
        <Button size="small" disabled={busy || !mayRetry} title={mayRetry ? undefined : 'Enable and verify the connection to retry'} onClick={() => void resolve('retry')}>Retry</Button>
        <Button size="small" variant="danger" disabled={busy} onClick={() => void resolve('abandon')}>Abandon</Button>
      </div>
    </div>
  );
}

const kinds: Record<string, string> = {
  approval: 'Approval request', disclosure: 'Privacy notice', reply: 'Reply', stop: 'Stop control',
  denied: 'Access denied', refusal: 'Request declined',
};

function kind(m: Delivery) {
  const name = m.root ? 'Scheduled post' : kinds[m.kind || ''] || m.kind || 'Message';
  return name + (m.parts && m.parts > 1 ? ` · part ${m.part}/${m.parts}` : '');
}

export function IMReceipt({ message: m }: { message: Delivery }) {
  return (
    <div className="im-caption">
      <IMRunStatus status={m.status} />
      {kind(m)}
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
  const records = (data || []).filter(m => m.account_id === id);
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
          <IMRecord key={m.id} title={kind(m)} status={m.status} timestamp={m.created_at}
            caption={<>
              <bdi title={m.channel_id}>{slackPlace({ name: m.target_name, channel_id: m.channel_id, dm: m.dm })}</bdi>
              {!!m.attempts && m.attempts > 1 && <span>· {m.attempts} attempts</span>}
            </>}
            onOpen={m.session_id ? () => openSession(m.session_id!) : undefined}
            notice={<>
              {m.error && (m.status === 'failed' || m.status === 'unknown') && <p className="im-error">{m.error}</p>}
              <DeliveryActions key={m.version} accountId={id} mayRetry={mayRetry} message={m} />
            </>}>
            <IMMetadata fields={[
              ['Delivery ID', m.id, 'id'], ['Run ID', m.run_id, 'id'], ['Execution ID', m.schedule_run_id, 'id'],
              ['Channel ID', m.channel_id, 'id'], ['Slack thread', m.thread_ts, 'code'], ['Slack timestamp', m.posted_ts, 'code'],
              ['Request timestamp', m.generation, 'code'], ['Attempts', m.attempts || 0],
              ['Note', m.status !== 'failed' && m.status !== 'unknown' ? m.error : undefined],
              ['Created', m.created_at && formatTime(m.created_at, 'long')],
              ['Updated', m.updated_at && formatTime(m.updated_at, 'long')],
            ]} />
          </IMRecord>
        ))}
      </div>}
    </>
  );
}

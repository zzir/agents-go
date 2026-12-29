import { useState } from 'react';
import { Button, TextInput, useConfirm } from '@primer/react';
import { FileIcon, MailIcon } from '@primer/octicons-react';
import { formatBytes } from '@/features/memory/MemoryTree';
import { api, type ApiSchemas } from '@/lib/api';
import { useApi, invalidate } from '@/lib/hooks';
import { toast } from '@/lib/toast';
import { LoadError } from '@/components/LoadError';
import { slackPlace } from '@/lib/im';
import { formatTime } from '@/lib/time';
import { HubEmpty } from '@/components/HubEmpty';
import { InlineMeta } from '@/components/InlineMeta';
import { IMRecordHeader } from './IMControls';
import { IMMetadata } from './IMMetadata';
import { IMRecord } from './IMRecord';
import { IMRunStatus } from './IMRunStatus';
import { Loading } from '@/components/Loading';

type Delivery = ApiSchemas['store.IMOutbound'];

// A failed upload can be replaced by ordinary text parts. Once sharing
// begins, the file may be visible even if Slack's response was lost.
function fileDelivery(message: Delivery) {
  return message.file && message.file.stage !== 'fallback' ? message.file : undefined;
}

export function DeliveryActions({ message, accountId, mayRetry }: { message: Delivery; accountId: string; mayRetry: boolean }) {
  const confirm = useConfirm();
  const [postedTS, setPostedTS] = useState('');
  const [busy, setBusy] = useState(false);
  const uncertain = message.status === 'unknown';
  const approvalDM = message.kind === 'approval_dm';
  if (!uncertain && message.status !== 'failed') return null;
  const file = fileDelivery(message);
  const retry = !message.archived && (!file || (!uncertain && (file.stage === 'planned' || file.stage === 'uploading')));
  const valid = /^\d{1,12}\.\d{1,6}$/.test(postedTS.trim());
  const resolve = async (action: 'posted' | 'retry' | 'abandon') => {
    if (action === 'abandon' && !await confirm({
      className: 'mobile-actions',
      title: 'Abandon this delivery?', content: approvalDM
        ? 'Stops this notification. You can still review the request in the workbench.'
        : 'Stops this part and all remaining parts. Posted messages stay in Slack.',
      confirmButtonContent: 'Abandon', confirmButtonType: 'danger',
    })) return;
    if (action === 'retry' && uncertain && !await confirm({
      className: 'mobile-actions',
      title: 'Risk posting a duplicate?', content: 'Check the channel or DM first. Only this part will be resent.',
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
      // A scheduled channel post also has a receipt in its source thread.
      if (message.schedule_run_id) invalidate(/^im:history:/);
      else if (message.session_id) invalidate('im:history:' + message.session_id);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="im-resolution">
      {uncertain && <p className="im-caption">{message.archived
        ? 'Archived conversation. Confirm the original post or abandon this delivery.'
        : file
        ? 'Enter the file share timestamp from the original thread. Files cannot be resent.'
        : approvalDM ? 'Use the notification timestamp from the approver’s DM. Retrying may send a duplicate.'
        : message.root ? 'Enter the opening message timestamp. Slack must confirm the delivery reference to link the thread.'
        : 'Enter this message’s Slack timestamp to confirm delivery. Retrying may post a duplicate.'}</p>}
      <div className="im-actions">
        {uncertain && <>
          <TextInput className="im-posted-time" size="small" value={postedTS} aria-label="Slack message timestamp" onChange={e => setPostedTS(e.target.value)} placeholder="Slack timestamp (ts)" />
          <Button size="small" disabled={busy || !valid} onClick={() => void resolve('posted')}>Mark as posted</Button>
        </>}
        {retry && <Button size="small" disabled={busy || !mayRetry} title={mayRetry ? undefined : 'Enable and verify the connection to retry'} onClick={() => void resolve('retry')}>Retry</Button>}
        <Button size="small" variant="danger" disabled={busy} onClick={() => void resolve('abandon')}>Abandon</Button>
      </div>
    </div>
  );
}

const kinds: Record<string, string> = {
  approval: 'Approval request', approval_dm: 'Approval DM', disclosure: 'Privacy notice', reply: 'Reply', stop: 'Stop control',
  approval_status: 'Approval status', guardrail: 'Safety notice',
  denied: 'Access denied', refusal: 'Request declined',
};

function kind(m: Delivery) {
  if (fileDelivery(m)) return 'File reply';
  const name = m.root ? 'Scheduled post' : kinds[m.kind || ''] || m.kind || 'Message';
  if (m.kind === 'approval_dm' && m.pause === 0) return 'Memory approval DM';
  return name + (m.parts && m.parts > 1 ? ` (part ${m.part}/${m.parts})` : '');
}

const stages: Record<string, string> = {
  planned: 'Planned', uploading: 'Uploading', sharing: 'Sharing', shared: 'Shared', fallback: 'Text fallback',
};

function FileSummary({ message: m }: { message: Delivery }) {
  if (!m.file) return null;
  const file = fileDelivery(m);
  return <>
    {file?.name && <span><FileIcon size={12} /> <bdi>{file.name}</bdi></span>}
    {!!file?.size && <span>{formatBytes(file.size)}</span>}
    {!file && <span>Text fallback{m.file.reason && ` (${m.file.reason})`}</span>}
    {file && m.status === 'sending' && <span>{stages[file.stage || '']}</span>}
  </>;
}

export function IMReceipt({ message: m }: { message: Delivery }) {
  return (
    <InlineMeta as="div" className="im-caption">
      <IMRunStatus status={m.status} />
      <span>{kind(m)}{m.kind === 'approval_dm' && m.target_name && <> to <bdi>{m.target_name}</bdi></>}</span>
      <IMRunStatus status={m.approval_status === 'pending' ? 'paused' : m.approval_status} />
      <FileSummary message={m} />
      {!!m.attempts && <span>{m.attempts} {m.attempts === 1 ? 'attempt' : 'attempts'}</span>}
      {m.posted_ts && <code>{m.posted_ts}</code>}
      {m.error && <span className={m.status === 'unknown' || m.status === 'failed' ? 'im-error' : undefined}>{m.error}</span>}
    </InlineMeta>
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
        description={<InlineMeta mode="stack">
          <bdi>{account.name}</bdi>
          {!mayRetry && 'Enable and verify this connection to retry.'}
        </InlineMeta>}
        records={records} status={filter} onStatus={setFilter} loading={loading} reload={reload} />
      {error && <LoadError what="deliveries" error={error} onRetry={reload} />}
      {loading && !data && <Loading kind="list" />}
      {!loading && !error && !messages.length && (
        <HubEmpty icon={MailIcon} title={filter ? 'No matching deliveries' : 'No deliveries yet'}>
          {filter ? 'Try a different status.' : 'Delivery attempts will appear here.'}
        </HubEmpty>
      )}
      {!!messages.length && <div className="Box">
        {messages.map(m => (
          <IMRecord key={m.id} title={kind(m)} status={m.status} timestamp={m.created_at}
            caption={<>
              <bdi title={m.channel_id}>{slackPlace({ name: m.target_name, channel_id: m.channel_id, dm: m.dm })}</bdi>
              <IMRunStatus status={m.approval_status === 'pending' ? 'paused' : m.approval_status} />
              <FileSummary message={m} />
              {!!m.attempts && m.attempts > 1 && <span>{m.attempts} attempts</span>}
            </>}
            onOpen={m.session_id && m.kind !== 'approval_dm' ? () => openSession(m.session_id!) : undefined}
            actions={m.kind === 'approval_dm' && m.session_id &&
              <Button size="small" onClick={() => openSession(m.session_id!)}>Open request</Button>}
            notice={<>
              {m.error && (m.status === 'failed' || m.status === 'unknown') && <p className="im-error">{m.error}</p>}
              <DeliveryActions key={m.version} accountId={id} mayRetry={mayRetry} message={m} />
            </>}>
            <IMMetadata fields={[
              ['Delivery ID', m.id, 'id'], ['Run ID', m.run_id, 'id'], ['Execution ID', m.schedule_run_id, 'id'],
              ['Channel ID', m.channel_id, 'id'], ['Slack thread', m.thread_ts, 'code'], ['Slack timestamp', m.posted_ts, 'code'],
              ['File ID', m.file?.id, 'id'], ['File name', m.file?.name], ['File size', m.file?.size ? formatBytes(m.file.size) : undefined],
              ['File stage', m.file?.stage && stages[m.file.stage]], ['File note', m.file?.reason],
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

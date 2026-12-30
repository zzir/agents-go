import { AlertIcon, CheckIcon, CircleSlashIcon, ClockIcon, XCircleIcon } from '@primer/octicons-react';
import { Disclosure } from '@/components/Disclosure';
import type { IMTurnOutcome } from '@/lib/imMessages';
import { IMReceipt } from './IMDeliveries';
import './imTurnReceipts.css';

type Followup = NonNullable<IMTurnOutcome['followup']>;

function dueTime(followup: Followup) {
  if (!followup.run_at) return null;
  const date = new Date(followup.run_at);
  const timeZone = followup.time_zone || 'UTC';
  try {
    return date.toLocaleString(undefined, { timeZone, dateStyle: 'medium', timeStyle: 'medium', hourCycle: 'h23' }) + ' · ' + timeZone;
  } catch {
    // A newer server can know zones that the browser does not.
    return date.toUTCString();
  }
}

function followupStatus({ fixed_message, status }: Followup) {
  const name = fixed_message ? 'Reminder' : 'Follow-up';
  switch (status) {
    case 'posted': return { icon: CheckIcon, label: name + ' sent' };
    case 'unknown': return { icon: AlertIcon, label: name + ' delivery unconfirmed', className: 'im-turn-warning' };
    case 'failed': return { icon: XCircleIcon, label: name + ' failed', className: 'im-turn-failed' };
    case 'paused': return { icon: ClockIcon, label: name + ' awaiting approval' };
    case 'silent': return { icon: CircleSlashIcon, label: name + ' completed without a post' };
    case 'cancelled': case 'disabled': case 'skipped': case 'abandoned':
      return { icon: CircleSlashIcon, label: name + ' ' + status };
    default: return { icon: ClockIcon, label: name + ' ' + (status || 'status unavailable') };
  }
}

// A successful file share can have no message timestamp.
function posted(part: IMTurnOutcome['deliveries'][number]) {
  return part.status === 'posted' && (!!part.posted_ts || part.file?.stage === 'shared');
}

function replyStatus({ deliveries, reply }: IMTurnOutcome) {
  const total = deliveries[0]?.parts;
  const sent = deliveries.filter(posted).length;
  const progress = sent && total && sent < total ? ' · ' + sent + '/' + total + ' sent' : '';
  if (deliveries.some(p => p.status === 'failed')) {
    return { icon: XCircleIcon, label: 'Slack reply failed' + progress, className: 'im-turn-failed' };
  }
  if (deliveries.some(p => p.status === 'cancelled')) {
    return { icon: CircleSlashIcon, label: 'Slack reply cancelled' + progress };
  }
  if (!total || total !== deliveries.length || deliveries.some((p, i) => p.part !== i + 1 || p.parts !== total ||
    !(p.status === 'pending' || p.status === 'sending' || posted(p)))) {
    return { icon: AlertIcon, label: 'Slack delivery unconfirmed' + progress, className: 'im-turn-warning' };
  }
  if (sent !== total) return { icon: ClockIcon, label: 'Sending reply to Slack…' + progress };
  if (reply?.truncated) return { icon: AlertIcon, label: 'Truncated reply sent to Slack', className: 'im-turn-warning' };
  return { icon: CheckIcon, label: 'Reply sent to Slack' };
}

export function IMTurnReceipts({ outcome }: { outcome: IMTurnOutcome }) {
  const { followup, reply, deliveries } = outcome;
  return (
    <div className="im-turn-receipts">
      {followup && (
        <Disclosure variant="plain" {...followupStatus(followup)}>
          <time dateTime={followup.run_at}>{dueTime(followup)}</time>
          <span>Once · {followup.post_to_channel ? 'New post in this channel' : 'This Slack thread'}</span>
          {followup.message && <bdi>{followup.message}</bdi>}
        </Disclosure>
      )}
      {reply && (
        <Disclosure variant="plain" {...replyStatus(outcome)}>
          {deliveries.length ? deliveries.map(p => <IMReceipt key={p.id} message={p} review />) : 'No delivery recorded.'}
        </Disclosure>
      )}
    </div>
  );
}

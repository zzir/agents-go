import { AlertFillIcon, CheckCircleFillIcon, CircleSlashIcon, ClockIcon, DotFillIcon, XCircleFillIcon } from '@primer/octicons-react';

export function IMRunStatus({ status }: { status?: string }) {
  if (!status) return null;
  const icon = status === 'posted' ? <CheckCircleFillIcon className="im-status-success" />
    : status === 'failed' ? <XCircleFillIcon className="im-status-danger" />
    : ['unknown', 'paused', 'expired'].includes(status) ? <AlertFillIcon className="im-status-attention" />
    : ['running', 'queued', 'delivering', 'sending'].includes(status) ? <ClockIcon className="im-status-accent" />
    : ['skipped', 'abandoned'].includes(status) ? <CircleSlashIcon /> : <DotFillIcon />;
  const label = status === 'unknown' ? 'Verify delivery' : status === 'paused' ? 'Awaiting approval'
    : status === 'expired' ? 'Approval expired'
    : status[0].toUpperCase() + status.slice(1);
  return <span className="im-run-status">{icon}{label}</span>;
}

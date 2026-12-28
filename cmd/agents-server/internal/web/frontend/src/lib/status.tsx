import { CheckCircleIcon, CircleSlashIcon, ClockIcon, DotFillIcon, XCircleFillIcon } from '@primer/octicons-react';
import type { TaskStatus } from '@/lib/protocol';
import { Label } from '@primer/react';

// The task/run status vocabulary every surface shows — one color table and
// one wording, whether it renders as an icon, a Label, or the wf-outcome chip.

const STATUS_VARIANT: Record<string, 'accent' | 'attention' | 'success' | 'danger' | 'secondary'> = {
  working: 'accent', input_required: 'attention', completed: 'success', failed: 'danger', cancelled: 'secondary',
};

export function statusVariant(status: string): 'accent' | 'attention' | 'success' | 'danger' | 'secondary' {
  return STATUS_VARIANT[status] || 'secondary';
}

export function statusText(status: string): string {
  return status.replace('_', ' ');
}

const icons = {
  working: DotFillIcon,
  input_required: ClockIcon,
  failed: XCircleFillIcon,
  completed: CheckCircleIcon,
  cancelled: CircleSlashIcon,
};

export function StatusIcon({ status, decorative }: { status: TaskStatus; decorative?: boolean }) {
  const Icon = icons[status];
  return <Icon size={16} className={`task-row-status task-row-status-${status}`}
    aria-label={decorative ? undefined : statusText(status)} />;
}

/** The status as a Primer Label, for table/card contexts where the words show. */
export function StatusLabel({ status, prefix, size }: { status: string; prefix?: string; size?: 'small' | 'large' }) {
  return <Label variant={statusVariant(status)} size={size}>{(prefix ? prefix + ' ' : '') + statusText(status)}</Label>;
}

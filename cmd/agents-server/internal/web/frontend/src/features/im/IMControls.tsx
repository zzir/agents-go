import type { ComponentProps, ReactNode } from 'react';
import { ActionList, ActionMenu, Button, CounterLabel, Flash, IconButton, Label, PageHeader, Select } from '@primer/react';
import { ArrowLeftIcon, KebabHorizontalIcon, SyncIcon } from '@primer/octicons-react';
import { FormActions } from '@/components/FormActions';

export function IMSaveBar({ error, ...actions }: ComponentProps<typeof FormActions> & { error: string }) {
  return (
    <div className="hub-save-bar">
      {error && <Flash variant="danger" role="alert">{error}</Flash>}
      <FormActions {...actions} />
      <span className="im-caption">Changes apply on save.</span>
    </div>
  );
}

export function IMMenu({ name, disabled, children }: { name: string; disabled?: boolean; children: ReactNode }) {
  return (
    <ActionMenu>
      <ActionMenu.Anchor>
        <IconButton icon={KebabHorizontalIcon} size="small" variant="invisible" aria-label={`Actions for ${name}`} disabled={disabled} />
      </ActionMenu.Anchor>
      <ActionMenu.Overlay align="end">
        <ActionList>{children}</ActionList>
      </ActionMenu.Overlay>
    </ActionMenu>
  );
}

function statusText(status: string) {
  return status === 'unknown' ? 'Verify delivery' : status === 'paused' ? 'Awaiting approval' : status[0].toUpperCase() + status.slice(1);
}

export function IMStatusLabel({ status, children }: { status?: string; children?: ReactNode }) {
  if (!status) return null;
  const variant = ['connected', 'posted', 'enabled'].includes(status) ? 'success'
    : ['error', 'failed'].includes(status) ? 'danger'
    : ['unknown', 'paused'].includes(status) ? 'attention'
    : ['connecting', 'queued', 'running', 'sending'].includes(status) ? 'accent' : 'secondary';
  return <Label variant={variant}>{children || statusText(status)}</Label>;
}

// The server returns recent deliveries or one page of runs, never an
// unbounded history. Make the scope of the filter explicit.
export function IMRecordHeader({ parent, onBack, title, description, reload, loading, records, status, onStatus, children }: {
  parent: string; onBack: () => void; title: string; description: ReactNode; reload: () => void;
  loading: boolean; records: { status?: string }[]; status: string; onStatus: (s: string) => void; children?: ReactNode;
}) {
  const options = new Set(records.map(r => r.status).filter((s): s is string => !!s));
  if (status) options.add(status);
  return (
    <>
      <div><Button size="small" variant="invisible" leadingVisual={ArrowLeftIcon} onClick={onBack}>{parent}</Button></div>
      <PageHeader className="im-page-header">
        <PageHeader.TitleArea variant="medium"><PageHeader.Title as="h2">{title} <CounterLabel>{records.length}</CounterLabel></PageHeader.Title></PageHeader.TitleArea>
        <PageHeader.Actions>
          {children}
          <IconButton icon={SyncIcon} variant="invisible" size="small" disabled={loading} aria-label="Refresh records" onClick={reload} />
        </PageHeader.Actions>
        <PageHeader.Description>{description}</PageHeader.Description>
      </PageHeader>
      {(options.size > 1 || status) && <div>
        <Select size="small" aria-label="Filter this page by status" value={status} onChange={e => onStatus(e.target.value)}>
          <Select.Option value="">All statuses on this page</Select.Option>
          {[...options].sort().map(s => <Select.Option key={s} value={s}>{statusText(s)}</Select.Option>)}
        </Select>
      </div>}
    </>
  );
}

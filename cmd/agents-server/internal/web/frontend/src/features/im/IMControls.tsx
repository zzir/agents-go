import { useLayoutEffect, useRef, type ComponentProps, type ReactNode } from 'react';
import { ActionList, ActionMenu, Button, CounterLabel, Flash, IconButton, Label, PageHeader, Select, Stack } from '@primer/react';
import { Blankslate } from '@primer/react/experimental';
import { ArrowLeftIcon, KebabHorizontalIcon, SyncIcon, type Icon } from '@primer/octicons-react';
import { FormActions } from '@/components/FormActions';

export function IMSaveBar({ error, ...actions }: ComponentProps<typeof FormActions> & { error: string }) {
  return (
    <div className="im-save-bar">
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

export function IMEmpty({ icon: Icon, title, children }: { icon: Icon; title: string; children: ReactNode }) {
  return (
    <div className="Box">
      <Blankslate>
        <Blankslate.Visual><Icon size={24} /></Blankslate.Visual>
        <Blankslate.Heading>{title}</Blankslate.Heading>
        <Blankslate.Description>{children}</Blankslate.Description>
      </Blankslate>
    </div>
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

// Each view owns its scroller. Keep the list mounted, including site-setting
// drafts and any manual run request waiting for an acknowledgement.
export function IMPages({ hidden, notice, detail, children }: {
  hidden?: boolean; notice?: ReactNode; detail?: ReactNode; children: ReactNode;
}) {
  const backTo = useRef<HTMLElement | null>(null);
  const panel = useRef<HTMLDivElement>(null);
  const open = !!detail;
  useLayoutEffect(() => {
    if (open) panel.current?.focus();
    else backTo.current?.focus({ preventScroll: true });
  }, [open]);
  return (
    <>
      <div className="hub-view" hidden={hidden || open} onFocus={e => {
        if (e.currentTarget.contains(e.target)) backTo.current = e.target;
      }}>
        <div className="hub-content">
          <Stack gap="normal">{!open && notice}{children}</Stack>
        </div>
      </div>
      {open && <div className="hub-view" hidden={hidden} tabIndex={-1} ref={panel}>
        <div className="hub-content">
          <Stack gap="normal">{notice}{detail}</Stack>
        </div>
      </div>}
    </>
  );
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

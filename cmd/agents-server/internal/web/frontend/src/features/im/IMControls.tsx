import type { ReactNode } from 'react';
import { ActionList, ActionMenu, IconButton, Label } from '@primer/react';
import { KebabHorizontalIcon } from '@primer/octicons-react';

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

export function IMStatusLabel({ status }: { status?: string }) {
  if (!status) return null;
  const variant = ['connected', 'posted', 'enabled'].includes(status) ? 'success'
    : ['error', 'failed'].includes(status) ? 'danger'
    : ['unknown', 'paused'].includes(status) ? 'attention'
    : ['connecting', 'queued', 'running', 'sending'].includes(status) ? 'accent' : 'secondary';
  return <Label variant={variant}>{status[0].toUpperCase() + status.slice(1)}</Label>;
}

import { Children, type ReactNode } from 'react';
import { ActionList, ActionMenu, Button, ButtonGroup } from '@primer/react';
import { TriangleDownIcon, type Icon } from '@primer/octicons-react';

/** Keep the main action one click away. Omit the arrow when there are no menu items. */
export function SplitButton({ label, onClick, menuLabel, children, leadingVisual, variant = 'primary', disabled }: {
  label: string;
  onClick: () => void;
  menuLabel: string;
  children?: ReactNode;
  leadingVisual?: Icon;
  variant?: 'primary' | 'default';
  disabled?: boolean;
}) {
  const button = (
    <Button size="small" variant={variant} leadingVisual={leadingVisual} onClick={onClick} disabled={disabled}>
      {label}
    </Button>
  );
  if (!Children.toArray(children).length) return button;
  return (
    <ButtonGroup role="group" aria-label={label}>
      {button}
      <ActionMenu>
        <ActionMenu.Button icon={TriangleDownIcon} size="small" variant={variant} disabled={disabled}
          aria-label={menuLabel} />
        <ActionMenu.Overlay align="end" width="small">
          <ActionList>{children}</ActionList>
        </ActionMenu.Overlay>
      </ActionMenu>
    </ButtonGroup>
  );
}

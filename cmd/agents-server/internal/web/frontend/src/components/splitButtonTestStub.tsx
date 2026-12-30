import type { ComponentProps, ReactNode } from 'react';

// Keep the Primer menu inline in jsdom so tests can check which actions live in it.
const Box = ({ children }: { children?: ReactNode }) => <div>{children}</div>;
const button = (component: string) => ({ children, onClick, disabled, size = 'medium', 'aria-label': label }: ComponentProps<'button'> & { size?: string }) =>
  <button type="button" data-component={component} data-size={size} onClick={onClick} disabled={disabled} aria-label={label}>{children}</button>;
const Item = ({ children, onSelect, disabled, variant, selected }: {
  children: ReactNode; onSelect: () => void; disabled?: boolean; variant?: string; selected?: boolean;
}) => (
  <button role={selected === undefined ? 'menuitem' : 'menuitemradio'} aria-checked={selected}
    onClick={onSelect} disabled={disabled} data-variant={variant}>{children}</button>
);

export const splitButtonStub = {
  Button: button('Button'), IconButton: button('IconButton'), ButtonGroup: Box,
  ActionList: Object.assign(Box, { Item, LeadingVisual: Box, Divider: () => <hr /> }),
  ActionMenu: Object.assign(Box, {
    Button: button('ActionMenu.Button'), Anchor: Box,
    Overlay: ({ children }: { children: ReactNode }) => <div role="menu">{children}</div>,
  }),
};

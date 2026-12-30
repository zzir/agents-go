import { vi } from 'vitest';
import type { ComponentProps, ReactNode } from 'react';

// Primer imports CSS that the node loader cannot consume. Keep native field,
// selection and menu events for tests that exercise the real settings panels.
vi.mock('@primer/react', async () => {
  const Box = ({ children, className }: { children?: ReactNode; className?: string }) => <div className={className}>{children}</div>;
  const Control = ({ children, className, disabled }: ComponentProps<'fieldset'>) =>
    <fieldset className={className} disabled={disabled}>{children}</fieldset>;
  const Button = ({ children, onClick, disabled, 'aria-label': label }: ComponentProps<'button'>) =>
    <button type="button" onClick={onClick} disabled={disabled} aria-label={label}>{children}</button>;
  const Input = ({ ref, name, type, value, onChange, onBlur, onFocus, onClick, onKeyDown, list, placeholder,
    role, 'aria-label': label, 'aria-expanded': expanded, 'aria-activedescendant': active, trailingAction,
  }: ComponentProps<'input'> & { trailingAction?: ReactNode }) =>
    <><input ref={ref} name={name} type={type} value={value} onChange={onChange} onBlur={onBlur} list={list}
      onFocus={onFocus} onClick={onClick} onKeyDown={onKeyDown} placeholder={placeholder}
      role={role} aria-label={label} aria-expanded={expanded} aria-activedescendant={active} />{trailingAction}</>;
  const List = ({ id, role, children }: ComponentProps<'div'>) => <div id={id} role={role}>{children}</div>;
  const Item = ({ id, role = 'menuitem', children, onSelect }: { id?: string; role?: string; children: ReactNode; onSelect: () => void }) =>
    <button type="button" id={id} role={role} onClick={onSelect}>{children}</button>;
  return {
    ...(await import('@/components/resourceCardTestStub')).cardPrimerStub,
    Stack: Box, Link: Button, Button, IconButton: Button, Label: 'span', Flash: Box,
    CounterLabel: ({ children }: { children: ReactNode }) => <span data-counter>{children}</span>,
    Truncate: ({ children, title, className, maxWidth }: ComponentProps<'div'> & { maxWidth: string }) =>
      <div className={className} title={title} style={{ maxWidth }}>{children}</div>,
    useConfirm: () => async () => true,
    ActionList: Object.assign(List, { Item, Description: Box }),
    ButtonGroup: Box,
    ActionMenu: Object.assign(Box, { Button, Anchor: Box, Overlay: ({ children }: { children: ReactNode }) => <div role="menu">{children}</div> }),
    PageHeader: Object.assign(Box, { Title: 'h2', TitleArea: Box, TrailingVisual: Box, Description: Box, Actions: Box }),
    FormControl: Object.assign(Control, { Label: Box, Caption: Box, Validation: Box }),
    TextInput: Object.assign(Input, { Action: Button }), TextInputWithTokens: Input,
    Textarea: ({ value, onChange, placeholder }: ComponentProps<'textarea'>) =>
      <textarea value={value} onChange={onChange} placeholder={placeholder} />,
    Select: Object.assign(({ name, children, value, onChange, 'aria-label': label }: ComponentProps<'select'>) =>
      <select name={name} aria-label={label} value={value} onChange={onChange}>{children}</select>, { Option: 'option' }),
    SegmentedControl: Object.assign(Box, { Button }),
    Checkbox: ({ checked, disabled, onChange }: ComponentProps<'input'>) =>
      <input type="checkbox" checked={checked} disabled={disabled} onChange={onChange} />,
    ToggleSwitch: ({ checked, onClick, disabled }: ComponentProps<'button'> & { checked: boolean }) =>
      <button type="button" role="switch" aria-checked={checked} onClick={onClick} disabled={disabled} />,
  };
});
vi.mock('@primer/react/experimental', async () => {
  type Row = { id?: string };
  type Rows = {
    'aria-labelledby': string;
    data: Row[];
    getRowId?: (row: Row) => string;
    columns: { header: string; rowHeader?: boolean; renderCell: (row: Row) => ReactNode }[];
  };
  return {
    Blankslate: Object.assign(({ children }: { children: ReactNode }) => <div>{children}</div>, { Heading: 'h3', Visual: 'span', Description: 'p' }),
    Card: (await import('@/components/resourceCardTestStub')).CardStub,
    Table: { Container: 'div', Skeleton: () => null },
    DataTable: ({ data, columns, getRowId, 'aria-labelledby': label }: Rows) => (
      <table aria-labelledby={label}>
        <thead><tr>{columns.map(c => <th key={c.header} scope="col">{c.header}</th>)}</tr></thead>
        <tbody>{data.map(row => (
          <tr key={getRowId ? getRowId(row) : row.id}>{columns.map(c => {
            const value = c.renderCell(row);
            return c.rowHeader ? <th key={c.header} scope="row">{value}</th> : <td key={c.header}>{value}</td>;
          })}</tr>
        ))}</tbody>
      </table>
    ),
  };
});
vi.mock('@/features/agents/AvatarPicker', () => ({ AvatarPicker: () => null }));
vi.mock('@/components/Loading', () => ({ Loading: () => null }));
vi.mock('@/components/TransferDialog', () => ({ useTransfer: () => ({ dialog: null }) }));

export function mockPanelWidth() {
  let measure!: (width: number) => void;
  vi.stubGlobal('ResizeObserver', class {
    constructor(callback: (entries: { contentRect: { width: number } }[]) => void) {
      measure = width => callback([{ contentRect: { width } }]);
    }
    observe() {}
    disconnect() {}
  });
  return (width: number) => measure(width);
}

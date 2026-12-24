import type { ReactNode } from 'react';
import { Checkbox, FormControl } from '@primer/react';
import './checkbox-row.css';

/** One option in a draft submitted with Create or Save (invariant 66). */
export function CheckboxRow({ label, description, checked, onChange, disabled }: {
  label: string;
  description?: ReactNode;
  checked: boolean;
  onChange: (checked: boolean) => void;
  disabled?: boolean;
}) {
  return (
    <FormControl className="settings-checkbox" disabled={disabled}>
      <Checkbox checked={checked} onChange={e => onChange(e.target.checked)} />
      <FormControl.Label>{label}</FormControl.Label>
      {description && <FormControl.Caption>{description}</FormControl.Caption>}
    </FormControl>
  );
}

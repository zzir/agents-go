import { useState, type ReactNode } from 'react';
import { FormControl, SegmentedControl } from '@primer/react';

export function useFormDraft<T extends object>(initial: T | (() => T)) {
  const [form, setForm] = useState(initial);
  const set = <K extends keyof T>(key: K, value: T[K]) => setForm(prev => ({ ...prev, [key]: value }));
  return { form, set, setForm };
}

export function hasID<T extends { id?: string }>(row: T): row is T & { id: string } {
  return !!row.id;
}

// toggleListEntry adds or removes one name, keeping the rest in place.
export function toggleListEntry(list: string[], name: string, on: boolean): string[] {
  return on ? (list.includes(name) ? list : [...list, name]) : list.filter(t => t !== name);
}

// danglingRefs returns the selected IDs no longer eligible in this form (invariant 13).
export function danglingRefs(selected: string[], visibleIds: string[]): string[] {
  const known = new Set(visibleIds);
  return selected.filter(id => !known.has(id));
}

// Reveal every enclosing group before focusing, including nested advanced settings.
export function focusField(input: HTMLElement | null | undefined) {
  if (!input) return;
  for (let group = input.closest('details'); group; group = group.parentElement?.closest('details') ?? null) {
    group.open = true;
  }
  input.focus({ preventScroll: true });
  input.scrollIntoView?.({ block: 'center' });
}

// hideLabel keeps the label for the accessibility tree but off screen, for a
// control its group title already names; Primer requires a Label child, so
// hidden is the only "no label".
export function fc(label: string | null, input: ReactNode, hint?: string | null, opts?: { hideLabel?: boolean; required?: boolean; missing?: boolean; error?: string }) {
  const required = opts?.required ?? (opts?.missing !== undefined);
  return (
    <FormControl required={required}
      className={opts?.missing || opts?.error ? 'form-field-invalid' : undefined}>
      {label && <FormControl.Label visuallyHidden={opts?.hideLabel}>{label}</FormControl.Label>}
      {input}
      {opts?.error ? <FormControl.Validation variant="error">{opts.error}</FormControl.Validation>
        : hint && <FormControl.Caption>{hint}</FormControl.Caption>}
    </FormControl>
  );
}

/** A labeled horizontal single-choice row, the segmented replacement for a short
 * Select: every option visible at a glance. For a small, fixed option set. */
export function seg(
  label: string,
  value: string,
  options: readonly (readonly [value: string, text: string])[],
  onChange: (v: string) => void,
  hint?: string | null,
  layout?: { narrow: 'dropdown' },
) {
  // Long labels need the same narrow dropdown as a row of five options.
  const variant = layout ?? (options.length > 4 ? ({ narrow: 'dropdown' } as const) : undefined);
  return fc(label, (
    <SegmentedControl aria-label={label} size="small" variant={variant}>
      {options.map(([v, text]) => (
        <SegmentedControl.Button key={v} selected={value === v} onClick={() => onChange(v)}>
          {text}
        </SegmentedControl.Button>
      ))}
    </SegmentedControl>
  ), hint);
}

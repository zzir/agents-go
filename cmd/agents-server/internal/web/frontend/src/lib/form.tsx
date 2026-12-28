import { type ReactNode } from 'react';
import { FormControl, SegmentedControl } from '@primer/react';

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

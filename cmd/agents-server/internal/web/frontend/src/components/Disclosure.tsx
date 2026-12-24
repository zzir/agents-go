import { useId, useState, type KeyboardEvent, type ReactNode, type Ref } from 'react';
import { ChevronRightIcon } from '@primer/octicons-react';
import type { Icon } from '@primer/octicons-react';
import './disclosure.css';

/** The Primer color roles in use, plus 'plain' — an inline toggle with no card chrome. */
type Variant = 'default' | 'attention' | 'danger' | 'done' | 'plain';

interface DisclosureProps {
  icon?: Icon;
  label: ReactNode;
  /** Independent controls alongside the toggle. */
  actions?: ReactNode;
  variant?: Variant;
  /** 'div' when the label nests interactive content (invalid inside a
   *  <button>); the div header stays a keyboard-operable role=button. */
  as?: 'button' | 'div';
  defaultOpen?: boolean;
  forceOpen?: boolean;
  open?: boolean;
  onToggle?: () => void;
  className?: string;
  ref?: Ref<HTMLDivElement>;
  children: ReactNode;
}

export function Disclosure({
  icon: IconCmp, label, actions, variant = 'default', as = 'button',
  defaultOpen = false, forceOpen, open: controlledOpen, onToggle,
  className, ref, children,
}: DisclosureProps) {
  const [uncontrolled, setUncontrolled] = useState(defaultOpen);
  const isControlled = controlledOpen !== undefined;
  const expanded = forceOpen || (isControlled ? controlledOpen : uncontrolled);
  const toggle = forceOpen ? undefined : isControlled ? onToggle : () => setUncontrolled(o => !o);
  const bodyId = useId();
  // Enter/Space toggle a div header, but only when the key lands on the header
  // itself — a control nested in the label handles its own keys.
  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.target !== e.currentTarget || (e.key !== 'Enter' && e.key !== ' ')) return;
    e.preventDefault();
    toggle?.();
  };
  const header = (
    <>
      {!forceOpen && <ChevronRightIcon size={14} className="disclosure-chevron" />}
      {IconCmp && <span className="disclosure-icon"><IconCmp size={14} /></span>}
      <span className="disclosure-label">{label}</span>
    </>
  );

  return (
    <div
      ref={ref}
      data-variant={variant}
      className={'disclosure' + (expanded ? ' expanded' : '') + (className ? ' ' + className : '')}
    >
      {as === 'div' ? (
        <div className="disclosure-header" role="button" tabIndex={0} aria-expanded={expanded} aria-controls={bodyId}
          aria-disabled={forceOpen || undefined} onClick={toggle} onKeyDown={onKeyDown}>
          {header}
        </div>
      ) : (
        <button type="button" className="disclosure-header" aria-expanded={expanded} aria-controls={bodyId}
          aria-disabled={forceOpen || undefined} onClick={toggle}>
          {header}
        </button>
      )}
      {actions && <div className="disclosure-actions">{actions}</div>}
      {expanded && <div id={bodyId} className="disclosure-body">{children}</div>}
    </div>
  );
}

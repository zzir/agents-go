import { useRef, useState, type ReactNode } from 'react';
import { AnchoredOverlay, IconButton, Tooltip } from '@primer/react';
import { Card } from '@primer/react/experimental';
import { XIcon } from '@primer/octicons-react';
import { InlineMeta } from './InlineMeta';
import { useTextOverflow } from './OverflowText';
import './resource-card.css';

// Only the name opens the form. Other values remain selectable or previewable.
export function ResourceCard({ className, title, onOpen, leading, badges, description, actions, children }: {
  className?: string;
  title: string;
  onOpen: () => void;
  leading: ReactNode;
  badges: ReactNode;
  description?: ReactNode;
  actions: ReactNode;
  children: ReactNode;
}) {
  const { ref, clipped } = useTextOverflow<HTMLButtonElement>(title);
  return (
    <li>
      <Card className={className} padding="regular" borderRadius="medium" shadow={false}>
        <div className="resource-card-layout">
          <div className="resource-card-heading">
            {leading}
            <InlineMeta>
              <Tooltip type="label" text={clipped ? title : ''} direction="n" delay="medium">
                <Card.Button ref={ref} className="list-clip" onClick={onOpen}>{title}</Card.Button>
              </Tooltip>
              <span className="resource-card-labels">{badges}</span>
            </InlineMeta>
          </div>
          <Card.Action>{actions}</Card.Action>
          <div className="resource-card-details">
            {description && <Card.Description>{description}</Card.Description>}
            <Card.Metadata className="resource-card-meta">{children}</Card.Metadata>
          </div>
        </div>
      </Card>
    </li>
  );
}

// A preview leaves the card's action, metadata and warnings in place.
export function CardValue({ label, children, multiline = false }: {
  label: string;
  children: string;
  multiline?: boolean;
}) {
  const { ref, clipped } = useTextOverflow<HTMLSpanElement>(children, { multiline });
  return (
    <span ref={ref} className="list-clip" data-multiline={multiline || undefined}>
      {clipped ? <ValuePreview label={label} value={children} multiline={multiline} /> : children}
    </span>
  );
}

function ValuePreview({ label, value, multiline }: { label: string; value: string; multiline: boolean }) {
  const [open, setOpen] = useState(false);
  const content = useRef<HTMLParagraphElement>(null);
  return (
    <AnchoredOverlay open={open} onOpen={() => setOpen(true)} onClose={() => setOpen(false)}
      width="medium" side={multiline ? 'outside-bottom' : 'outside-top'}
      focusTrapSettings={{ initialFocusRef: content }} focusZoneSettings={{ disabled: true }}
      overlayProps={{ role: 'dialog', 'aria-label': label, className: 'resource-card-preview' }}
      renderAnchor={props => (
        <button {...props} type="button" aria-haspopup="dialog" className="list-value">{value}</button>
      )}>
      <div className="resource-preview-heading">
        <strong>{label}</strong>
        <IconButton icon={XIcon} aria-label="Close preview" variant="invisible" size="small" unsafeDisableTooltip
          onClick={() => setOpen(false)} />
      </div>
      <p ref={content} tabIndex={0}>{value}</p>
    </AnchoredOverlay>
  );
}

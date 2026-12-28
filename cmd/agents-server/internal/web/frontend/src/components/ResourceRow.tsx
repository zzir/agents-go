import type { ReactNode } from 'react';
import { Link } from '@primer/react';
import { OverflowText, previewOverflow } from './OverflowText';
import { InlineMeta } from './InlineMeta';
import './resource-row.css';

interface ResourceNameProps {
  status?: { label: string; color: string };
  title: string;
  onOpen?: () => void;
  badges?: ReactNode;
}

/** Only resources with a detail view get a clickable name. */
export function ResourceName({ status, title, onOpen, badges }: ResourceNameProps) {
  return (
    <div className="resource-row-head">
      <span className="resource-row-title">
        {status && <span className="form-status-dot" aria-hidden="true" style={{ background: status.color }} />}
        {onOpen ? <Link as="button" type="button" className="list-clip" onClick={onOpen} onMouseEnter={previewOverflow}>{title}</Link> : <OverflowText>{title}</OverflowText>}
      </span>
      {badges}
    </div>
  );
}

export function ResourceDescription({ children }: { children: string }) {
  return <OverflowText className="resource-row-sub">{children}</OverflowText>;
}

export function ResourceRow({ sub, meta, connectionAction, actions, children, ...name }: ResourceNameProps & {
  sub?: ReactNode;
  meta?: ReactNode;
  connectionAction?: ReactNode;
  actions?: ReactNode;
  children?: ReactNode;
}) {
  return (
    <li className="Box-row resource-row">
      <div className="resource-row-main">
        <ResourceName {...name} />
        {sub && (typeof sub === 'string'
          ? <ResourceDescription>{sub}</ResourceDescription>
          : <div className="resource-row-sub">{sub}</div>)}
        {(name.status || meta) && <InlineMeta as="div" className="resource-row-meta">
          {name.status && <div>{name.status.label}</div>}
          {meta}
        </InlineMeta>}
      </div>
      {connectionAction && <div className="resource-row-connection">{connectionAction}</div>}
      {actions && <div className="resource-row-actions">{actions}</div>}
      {children}
    </li>
  );
}

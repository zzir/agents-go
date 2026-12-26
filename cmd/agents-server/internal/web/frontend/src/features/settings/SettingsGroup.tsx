import { useState, type ReactNode } from 'react';
import { ChevronDownIcon } from '@primer/octicons-react';
import { InlineMeta } from '@/components/InlineMeta';
import './settings-group.css';

// Keep drafts and validation mounted unless a group contains sensitive inputs.
export function SettingsGroup({ title, summary, defaultOpen, unmountOnClose, children }: {
  title: string;
  summary?: ReactNode;
  defaultOpen?: boolean;
  unmountOnClose?: boolean;
  children: ReactNode;
}) {
  const [open, setOpen] = useState(defaultOpen);
  return (
    <details className="settings-group" open={defaultOpen}
      onToggle={unmountOnClose ? e => setOpen(e.currentTarget.open) : undefined}>
      <summary>
        <span className="settings-group-title">{title}</span>
        <InlineMeta className="settings-group-summary">{summary}</InlineMeta>
        <ChevronDownIcon className="settings-group-chevron" size={16} />
      </summary>
      {(!unmountOnClose || open) && <div className="settings-group-body">{children}</div>}
    </details>
  );
}

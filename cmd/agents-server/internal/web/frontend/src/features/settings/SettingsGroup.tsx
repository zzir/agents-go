import type { ReactNode } from 'react';
import { ChevronDownIcon } from '@primer/octicons-react';
import { InlineMeta } from '@/components/InlineMeta';
import './settings-group.css';

// Native disclosure keeps drafts and validation mounted while closed.
export function SettingsGroup({ title, summary, defaultOpen, children }: {
  title: string;
  summary?: ReactNode;
  defaultOpen?: boolean;
  children: ReactNode;
}) {
  return (
    <details className="settings-group" open={defaultOpen}>
      <summary>
        <span className="settings-group-title">{title}</span>
        <InlineMeta className="settings-group-summary">{summary}</InlineMeta>
        <ChevronDownIcon className="settings-group-chevron" size={16} />
      </summary>
      <div className="settings-group-body">{children}</div>
    </details>
  );
}

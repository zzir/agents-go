import type { ReactNode } from 'react';
import { ChevronDownIcon } from '@primer/octicons-react';
import './settings-group.css';

// Native disclosure keeps drafts and validation mounted while closed. Its
// summary also works inside the disabled fieldset of a shared, read-only form.
export function SettingsGroup({ title, summary, children }: {
  title: string;
  summary?: ReactNode;
  children: ReactNode;
}) {
  return (
    <details className="settings-group">
      <summary>
        <span className="settings-group-title">{title}</span>
        {summary && <span className="settings-group-summary">{summary}</span>}
        <ChevronDownIcon className="settings-group-chevron" size={16} />
      </summary>
      <div className="settings-group-body">{children}</div>
    </details>
  );
}

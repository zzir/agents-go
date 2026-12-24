import type { ReactNode } from 'react';
import './detail-list.css';

// Callers choose the fields to disclose. Empty optional fields are omitted.
export function DetailList({ values }: { values: Record<string, ReactNode> }) {
  return (
    <dl className="settings-detail-list">
      {Object.entries(values).map(([label, value]) => value == null || value === '' ? null : (
        <div key={label}>
          <dt>{label}</dt>
          <dd>{typeof value === 'boolean' ? (value ? 'Enabled' : 'Disabled') : value}</dd>
        </div>
      ))}
    </dl>
  );
}

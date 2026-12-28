import type { ReactNode } from 'react';
import type { Icon } from '@primer/octicons-react';

export function CompactEmpty({ icon: Icon, title, children }: { icon: Icon; title: string; children: ReactNode }) {
  return (
    <div className="compact-empty mobile-actions" role="status">
      <Icon size={20} aria-hidden="true" />
      <strong>{title}</strong>
      {children}
    </div>
  );
}

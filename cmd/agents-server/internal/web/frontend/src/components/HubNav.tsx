import { UnderlineNav } from '@primer/react';
import type { Icon } from '@primer/octicons-react';
import { viewHash, type Hub } from '@/lib/route';

interface HubItem<T> {
  tab: T;
  label: string;
  icon: Icon;
  count?: number;
}

// Real links keep deep links and modified clicks native. An in-place switch
// keeps the current session alongside the hub and its other views mounted.
export function HubNav<T extends Hub>({ label, items, active, onChange }: {
  label: string; items: HubItem<T>[]; active: T; onChange?: (tab: T) => void;
}) {
  return (
    <div className="chat-topbar hub-topbar">
      <div className="hub-content">
        <UnderlineNav aria-label={label} variant="flush">
          {items.map(({ tab, label, icon: Icon, count }) => (
            <UnderlineNav.Item key={tab} href={viewHash(null, null, tab)} aria-current={active === tab ? 'page' : undefined}
              leadingVisual={<Icon />} counter={count}
              onSelect={e => {
                if (!onChange || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
                e.preventDefault();
                onChange(tab);
              }}>
              {label}
            </UnderlineNav.Item>
          ))}
        </UnderlineNav>
      </div>
    </div>
  );
}

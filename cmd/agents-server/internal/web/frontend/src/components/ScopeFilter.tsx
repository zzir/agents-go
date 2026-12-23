import { createContext, useContext } from 'react';
import { ActionList, ActionMenu } from '@primer/react';
import { FilterIcon } from '@primer/octicons-react';

// ScopeFilter narrows a scoped entity's list to the caller's own rows; the
// state exists only on an admin's tab (invariant 61), so a member's panel
// renders nothing.
export interface ScopeFilterState {
  mine: boolean;
  setMine: (mine: boolean) => void;
}

export const ScopeFilterContext = createContext<ScopeFilterState | null>(null);

export function useScopeFilter(): ScopeFilterState | null {
  return useContext(ScopeFilterContext);
}

export function ScopeFilter() {
  const filter = useScopeFilter();
  if (!filter) return null;
  const { mine, setMine } = filter;
  return (
    <ActionMenu>
      <ActionMenu.Button className="list-owner-filter" size="small" leadingVisual={FilterIcon}>
        Show: {mine ? 'Mine' : 'All'}
      </ActionMenu.Button>
      <ActionMenu.Overlay align="end" width="auto">
        <ActionList selectionVariant="single" aria-label="Filter by owner">
          <ActionList.Item selected={mine} onSelect={() => setMine(true)}>Mine</ActionList.Item>
          <ActionList.Item selected={!mine} onSelect={() => setMine(false)}>All</ActionList.Item>
        </ActionList>
      </ActionMenu.Overlay>
    </ActionMenu>
  );
}

import { useCallback, useRef } from 'react';
import { isIMTab, writeHash, type Hub } from '@/lib/route';
import { useUnsavedRegistry } from '@/lib/useUnsavedRegistry';

// A tab switch closes only the current dialog. Leaving IM or Workflows
// entirely also discards page editors, including those on a hidden tab.
export function useHubNavigation(tab: Hub | null, settings: string | null, onSelect: (tab: Hub) => void) {
  const { registry, guardedClose } = useUnsavedRegistry();
  const confirming = useRef(false);
  const navigate = useCallback((next: Hub | null, move: () => void) => {
    // Back may deliver both popstate and hashchange for the same move.
    if (confirming.current) return;
    const withinHub = next && isIMTab(next) === isIMTab(tab);
    if (!tab || next === tab || !registry.any(withinHub ? 'dialog' : undefined)) {
      move();
      return;
    }
    confirming.current = true;
    let left = false;
    void guardedClose(() => { left = true; move(); }).finally(() => {
      confirming.current = false;
      // Back/Forward already moved the URL. Restore it only on cancellation
      // so that accepting Back preserves Forward. A click leaves it unchanged.
      if (!left) writeHash(null, null, tab, settings, true);
    });
  }, [tab, settings, registry, guardedClose]);
  const selectTab = useCallback((next: Hub) => navigate(next, () => onSelect(next)), [navigate, onSelect]);
  const openWorkflows = useCallback(() => selectTab('definitions'), [selectTab]);
  const openIM = useCallback(() => selectTab('im'), [selectTab]);
  return { registry, navigate, selectTab, openWorkflows, openIM };
}

import { useCallback, useEffect, useRef } from 'react';
import { isIMTab, readHash, writeHash, type HashState, type Hub } from '@/lib/route';
import { useUnsavedRegistry } from '@/lib/useUnsavedRegistry';

// Settings and the hub below it keep their own drafts. Ask once for the
// editors the destination will unmount, including those on hidden tabs.
export function useHubNavigation(
  { sessionId, panel, hub: tab, settings }: HashState,
  onSelect: (tab: Hub) => void,
  applyHash: (route: HashState) => void,
) {
  const { registry, guardedClose } = useUnsavedRegistry();
  const { registry: settingsEdits, guardedClose: guardSettings } = useUnsavedRegistry();
  const confirming = useRef(false);
  const navigate = useCallback((next: Hub | null, move: () => void, nextSettings = settings) => {
    // Back may deliver both popstate and hashchange for the same move.
    if (confirming.current) return;
    const withinHub = next && isIMTab(next) === isIMTab(tab);
    const discardHub = tab && next !== tab && registry.any(withinHub ? 'dialog' : undefined);
    const discardSettings = settings !== null && nextSettings === null && settingsEdits.any();
    if (!discardHub && !discardSettings) return move();

    confirming.current = true;
    const guard = discardSettings ? guardSettings : guardedClose;
    let left = false;
    void guard(() => { left = true; move(); }).finally(() => {
      confirming.current = false;
      // Restore the full view only on cancellation. Accepting Back keeps Forward.
      if (!left) writeHash(sessionId, panel, tab, settings, true);
    });
  }, [sessionId, panel, tab, settings, registry, guardedClose, settingsEdits, guardSettings]);

  useEffect(() => {
    const onHash = () => {
      const next = readHash();
      navigate(next.hub, () => applyHash(readHash()), next.settings);
    };
    window.addEventListener('hashchange', onHash);
    window.addEventListener('popstate', onHash);
    return () => {
      window.removeEventListener('hashchange', onHash);
      window.removeEventListener('popstate', onHash);
    };
  }, [navigate, applyHash]);

  const selectTab = useCallback((next: Hub) => navigate(next, () => onSelect(next)), [navigate, onSelect]);
  const openWorkflows = useCallback(() => selectTab('definitions'), [selectTab]);
  const openIM = useCallback(() => selectTab('im'), [selectTab]);
  return { registry, settingsEdits, navigate, selectTab, openWorkflows, openIM };
}

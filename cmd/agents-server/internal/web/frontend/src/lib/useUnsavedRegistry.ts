import { useCallback, useContext, useEffect, useMemo, useRef } from 'react';
import { useConfirm } from '@primer/react';
import { DISCARD_PROMPT, UnsavedContext, type UnsavedRegistry } from '@/lib/unsaved';

/** The registry a dialog or page provides through UnsavedContext, and the close
 * that asks first while any form under it is dirty; leaving the page asks via
 * beforeunload (invariant 41). */
export function useUnsavedRegistry(source?: 'dialog'): { registry: UnsavedRegistry; guardedClose: (close: () => void) => Promise<void> } {
  // A workflow dialog owns its Close prompt but also leaves with the hub
  // on browser Back. Report its edits to both, with the same form IDs.
  const context = useContext(UnsavedContext);
  const parent = source === 'dialog' ? context : null;
  const dirtyForms = useRef(new Map<string, 'dialog' | undefined>());
  const registry = useMemo<UnsavedRegistry>(() => ({
    set: (id, dirty, origin) => {
      if (dirty) dirtyForms.current.set(id, origin);
      else dirtyForms.current.delete(id);
      parent?.set(id, dirty, 'dialog');
    },
    any: origin => origin ? [...dirtyForms.current.values()].includes(origin) : dirtyForms.current.size > 0,
  }), [parent]);
  const confirm = useConfirm();
  const guardedClose = useCallback(async (close: () => void) => {
    if (registry.any() && !(await confirm(DISCARD_PROMPT))) return;
    close();
  }, [registry, confirm]);
  useEffect(() => {
    if (parent) return;
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      if (!registry.any()) return;
      e.preventDefault();
      // What older engines read instead of the cancelled default.
      e.returnValue = '';
    };
    window.addEventListener('beforeunload', onBeforeUnload);
    return () => window.removeEventListener('beforeunload', onBeforeUnload);
  }, [registry, parent]);
  return { registry, guardedClose };
}

import { useCallback, useLayoutEffect, useRef } from 'react';
import type { InspectorPanel } from './ChatView';

// A list unmounts while reading a detail. Keep its place for just that trip.
export function useInspectorNavigation(sessionId: string | null, panel: InspectorPanel) {
  const chat = useRef<HTMLDivElement>(null);
  const saved = useRef<{ sessionId: string | null; list: 'tasks' | 'trace'; id: string; top: number } | null>(null);
  const kind = panel?.kind;
  const previous = useRef(kind);
  const traceOpener = useRef<HTMLButtonElement | null>(null);
  const remember = useCallback((list: 'tasks' | 'trace', id: string) => {
    const body = chat.current?.querySelector('.side-panel-body');
    if (body && previous.current === list) saved.current = { sessionId, list, id, top: body.scrollTop };
  }, [sessionId]);

  useLayoutEffect(() => {
    const last = previous.current;
    previous.current = kind;
    const root = chat.current;
    const opener = traceOpener.current;
    if (kind !== 'run') traceOpener.current = null;
    const entry = saved.current;
    const returning = entry?.sessionId === sessionId && entry.list === kind;
    if (entry?.sessionId !== sessionId || (kind !== 'task' && kind !== 'run')) saved.current = null;
    if (!root) return;
    const mobile = root.closest('.app-layout')?.querySelector<HTMLButtonElement>('[data-lens-trigger="mobile"]');
    if (document.activeElement !== document.body && document.activeElement !== mobile && !root.contains(document.activeElement)) return;
    if (!kind) {
      if (last && document.activeElement === document.body) {
        const trigger = last === 'task' ? 'tasks' : last === 'run' ? 'trace' : last;
        const source = last === 'run' && opener && root.contains(opener) ? opener : mobile;
        (source ?? root.querySelector<HTMLButtonElement>(`[data-lens-trigger="${trigger}"]`))?.focus({ preventScroll: true });
      }
      return;
    }
    const body = root.querySelector<HTMLElement>('.side-panel-body');
    if (body && returning) {
      const row = Array.from(body.querySelectorAll<HTMLElement>('[data-lens-item]')).find(el => el.dataset.lensItem === entry.id);
      if (row) {
        row.focus({ preventScroll: true });
        // Wait for the remounted pane to measure its parent. The number of
        // wrapped lines (and hence the scroll range) depends on that width.
        const frame = requestAnimationFrame(() => {
          body.scrollTop = entry.top;
          const bounds = body.getBoundingClientRect();
          const rect = row.getBoundingClientRect();
          if (rect.bottom < bounds.top || rect.top > bounds.bottom) row.scrollIntoView({ block: 'nearest' });
        });
        return () => cancelAnimationFrame(frame);
      }
    }
    root.querySelector<HTMLElement>('.side-panel-title-text')?.focus({ preventScroll: true });
  }, [kind, sessionId]);
  return { chat, remember, traceOpener };
}

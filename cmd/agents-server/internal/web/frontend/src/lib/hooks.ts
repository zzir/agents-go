import { deletePrompt } from '@/lib/deletePrompt';
import { useState, useEffect, useLayoutEffect, useCallback, useRef, type DependencyList, type RefCallback, type PointerEvent, type KeyboardEvent } from 'react';
import { useConfirm } from '@primer/react';
import { toast } from '@/lib/toast';
import { CACHE_TTL_MS, fetchShared, getCached, publish, subscribe } from '@/lib/apiCache';

export { invalidate } from '@/lib/apiCache';

const NARROW_QUERY = '(max-width: 767px)';

/** True below the app's mobile breakpoint (767px); tracks live via matchMedia. */
export function useNarrow(): boolean {
  const [narrow, setNarrow] = useState(() => window.matchMedia(NARROW_QUERY).matches);
  useEffect(() => {
    const mql = window.matchMedia(NARROW_QUERY);
    const handler = (e: MediaQueryListEvent) => setNarrow(e.matches);
    mql.addEventListener('change', handler);
    return () => mql.removeEventListener('change', handler);
  }, []);
  return narrow;
}

const RESIZE_ARROW_KEY_STEP = 10;
// A collapsible pane's hysteresis, in pixels inside `min`: past the first snaps
// to the rail, back past the second snaps out — invariant 68.
const COLLAPSE_GAP = 60;
const EXPAND_GAP = 40;
// How long `snapping` stays on after a snap — longer than the CSS transition.
const SNAP_MS = 200;

function clampPaneWidth(n: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, n));
}

/** A pane's stored size in pixels (a width, a height), or the fallback when
 * nothing usable is stored or storage is unavailable. */
export function readStoredSize(storageKey: string, fallback: number): number {
  try {
    const raw = localStorage.getItem(storageKey);
    if (raw === null) return fallback;
    const n = Math.round(Number(raw));
    return Number.isFinite(n) && n > 0 ? n : fallback;
  } catch {
    return fallback;
  }
}

export function saveStoredSize(storageKey: string, size: number): void {
  try {
    localStorage.setItem(storageKey, String(Math.round(size)));
  } catch {
    // Ignore write errors (private browsing, quota exceeded, etc.)
  }
}

function readStoredFlag(key: string): boolean {
  try {
    return localStorage.getItem(key) === '1';
  } catch {
    return false;
  }
}

function saveStoredFlag(key: string, on: boolean): void {
  try {
    localStorage.setItem(key, on ? '1' : '0');
  } catch {
    // As above.
  }
}

interface UseResizablePaneOptions {
  storageKey: string;
  min: number;
  max: number;
  defaultWidth: number;
  /** Which side the pane is docked to; flips the drag sign (a 'left' pane grows
   *  when its edge is dragged right, a 'right' one when dragged left). */
  edge: 'left' | 'right';
  /** The width the pane snaps to when its edge is dragged well inside `min`
   *  (the sidebar's icon rail). Absent, the drag stops at `min`. */
  collapsedWidth?: number;
}

interface ResizablePane {
  /** The expanded width, kept while `collapsed` so expanding returns to it. */
  width: number;
  collapsed: boolean;
  /** True for a moment after a snap between the two shapes: the pane animates
   *  its width then, and never while it tracks the pointer. */
  snapping: boolean;
  /** True while a pointer drag is in flight — drives the handle's accent
   *  dragging visual (Primer PageLayout.DragHandle parity). */
  dragging: boolean;
  collapse: () => void;
  expand: () => void;
  handleProps: {
    onPointerDown: (e: PointerEvent<HTMLDivElement>) => void;
    onPointerMove: (e: PointerEvent<HTMLDivElement>) => void;
    onPointerUp: (e: PointerEvent<HTMLDivElement>) => void;
    onLostPointerCapture: (e: PointerEvent<HTMLDivElement>) => void;
    onKeyDown: (e: KeyboardEvent<HTMLDivElement>) => void;
    onDoubleClick: () => void;
  };
}

/** Drag-to-resize for the sidebar and right-docked drawers: a width persisted per
 * storageKey, arrow-key nudging, double-click reset. Spread `handleProps` onto the
 * handle, `width` onto the pane. With `collapsedWidth` it snaps to a rail — invariant 68. */
export function useResizablePane({ storageKey, min, max, defaultWidth, edge, collapsedWidth }: UseResizablePaneOptions): ResizablePane {
  const collapsible = collapsedWidth !== undefined;
  const collapsedKey = storageKey + 'Collapsed';
  // A smaller workspace temporarily limits the displayed width. Start a drag
  // or key nudge at the visible edge and keep the preference until it moves.
  const [preferredWidth, setWidth] = useState(() => readStoredSize(storageKey, defaultWidth));
  const width = clampPaneWidth(preferredWidth, min, max);
  const [collapsed, setCollapsed] = useState(() => collapsible && readStoredFlag(collapsedKey));
  const [snapping, setSnapping] = useState(false);
  const [dragging, setDragging] = useState(false);
  // The handlers read the two states through refs, set eagerly so a burst of
  // events between renders sees its own changes.
  const widthRef = useRef(width);
  widthRef.current = width;
  const collapsedRef = useRef(collapsed);
  collapsedRef.current = collapsed;
  const snapTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const dragStartXRef = useRef(0);
  const dragStartWidthRef = useRef(0);
  const sign = edge === 'left' ? 1 : -1;

  useEffect(() => () => { if (snapTimer.current) clearTimeout(snapTimer.current); }, []);

  const snapTo = useCallback((to: boolean) => {
    collapsedRef.current = to;
    setCollapsed(to);
    saveStoredFlag(collapsedKey, to);
    setSnapping(true);
    if (snapTimer.current) clearTimeout(snapTimer.current);
    snapTimer.current = setTimeout(() => { snapTimer.current = null; setSnapping(false); }, SNAP_MS);
  }, [collapsedKey]);

  // A width that follows the pointer or a key is never animated: it cuts a
  // snap in progress short.
  const track = useCallback((next: number) => {
    widthRef.current = next;
    setWidth(next);
    if (snapTimer.current) {
      clearTimeout(snapTimer.current);
      snapTimer.current = null;
      setSnapping(false);
    }
  }, []);

  const onPointerDown = useCallback((e: PointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return;
    e.preventDefault();
    try {
      e.currentTarget.setPointerCapture(e.pointerId);
    } catch {
      // Pointer capture is a nice-to-have; ignore if unsupported/unavailable.
    }
    dragStartXRef.current = e.clientX;
    dragStartWidthRef.current = collapsedRef.current && collapsedWidth !== undefined ? collapsedWidth : widthRef.current;
    setDragging(true);
  }, [collapsedWidth]);

  const onPointerMove = useCallback((e: PointerEvent<HTMLDivElement>) => {
    if (!e.currentTarget.hasPointerCapture(e.pointerId)) return;
    e.preventDefault();
    // Where the edge would be if it simply followed the pointer.
    const target = dragStartWidthRef.current + (e.clientX - dragStartXRef.current) * sign;
    if (collapsible) {
      if (collapsedRef.current) {
        if (target > min - EXPAND_GAP) {
          snapTo(false);
          widthRef.current = clampPaneWidth(target, min, max);
          setWidth(widthRef.current);
        }
        return;
      }
      if (target < min - COLLAPSE_GAP) {
        snapTo(true);
        return;
      }
    }
    const next = clampPaneWidth(target, min, max);
    if (next !== widthRef.current) track(next);
  }, [collapsible, min, max, sign, snapTo, track]);

  const onPointerUp = useCallback((e: PointerEvent<HTMLDivElement>) => {
    setDragging(false);
    if (!e.currentTarget.hasPointerCapture(e.pointerId)) return;
    if (collapsible || widthRef.current !== dragStartWidthRef.current) saveStoredSize(storageKey, widthRef.current);
  }, [collapsible, storageKey]);

  const onKeyDown = useCallback((e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
    e.preventDefault();
    // Positive widens the pane, whichever side it is docked to.
    const step = (e.key === 'ArrowLeft' ? -1 : 1) * RESIZE_ARROW_KEY_STEP * sign;
    if (collapsible) {
      if (collapsedRef.current) {
        if (step > 0) snapTo(false);
        return;
      }
      if (step < 0 && widthRef.current <= min) {
        snapTo(true);
        return;
      }
    }
    const next = clampPaneWidth(widthRef.current + step, min, max);
    if (next !== widthRef.current) {
      track(next);
      saveStoredSize(storageKey, next);
    }
  }, [collapsible, min, max, sign, storageKey, snapTo, track]);

  const onDoubleClick = useCallback(() => {
    if (collapsedRef.current) snapTo(false);
    widthRef.current = defaultWidth;
    setWidth(defaultWidth);
    saveStoredSize(storageKey, defaultWidth);
  }, [defaultWidth, storageKey, snapTo]);

  const collapse = useCallback(() => {
    if (collapsible && !collapsedRef.current) snapTo(true);
  }, [collapsible, snapTo]);

  const expand = useCallback(() => {
    if (collapsedRef.current) snapTo(false);
  }, [snapTo]);

  return { width, collapsed, snapping, dragging, collapse, expand, handleProps: { onPointerDown, onPointerMove, onPointerUp, onLostPointerCapture: onPointerUp, onKeyDown, onDoubleClick } };
}

interface UseApiResult<T> {
  data: T | null;
  loading: boolean;
  error: string | null;
  reload: (opts?: { throwOnError?: boolean }) => Promise<void>;
  // mutateData updates the data without a refetch — with a key, for every
  // consumer of it — so a mutation shows at once and reconciles later.
  mutateData: (fn: (prev: T | null) => T | null) => void;
}

/** Fetches on mount and when `deps` change. With a `key` the response is shared
 * through apiCache: a mount finds the last answer at once, and a reload or
 * invalidate(key) reaches every consumer. Pass null to skip reads and subscriptions. */
export function useApi<T>(fetcher: (() => Promise<T>) | null, deps: DependencyList = [], key?: string): UseApiResult<T> {
  const enabled = fetcher !== null;
  const cached = key ? getCached(key) : undefined;
  // A local edit can supply data before the first complete response.
  const [data, setData] = useState<T | null>((cached?.data as T | undefined) ?? null);
  const [loading, setLoading] = useState(cached?.data === undefined);
  const [error, setError] = useState<string | null>(null);
  // Monotonic request id: only the newest reload/mutateData writes state, so a
  // slow earlier reload cannot overwrite a newer result or an optimistic update.
  const genRef = useRef(0);

  const reload = useCallback(async (opts?: { throwOnError?: boolean }) => {
    if (!fetcher) return;
    const gen = ++genRef.current;
    setLoading(true);
    try {
      const result = await (key ? fetchShared(key, fetcher) : fetcher());
      if (gen === genRef.current) {
        setData(result);
        setError(null);
      }
    } catch (e) {
      if (gen === genRef.current) setError((e as Error).message);
      // Auto-refreshes fire-and-forget and must not reject; only a caller that
      // opts in (a mutation awaiting the refresh) gets the error.
      if (opts?.throwOnError) throw e;
    } finally {
      if (gen === genRef.current) setLoading(false);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, key, enabled]);

  const mutateData = useCallback((fn: (prev: T | null) => T | null) => {
    if (!key) { genRef.current++; setData(fn); return; }
    const entry = getCached(key);
    const prev = (entry?.data as T | undefined) ?? null;
    const next = fn(prev);
    // A local edit leaves the age of the last full response unchanged.
    if (!Object.is(next, prev)) publish(key, next, entry?.at);
  }, [key]);

  useEffect(() => {
    if (!enabled) {
      genRef.current++;
      setData(null);
      setError(null);
      setLoading(false);
      return;
    }
    if (!key) { reload(); return; }
    const entry = getCached(key);
    if (entry?.data !== undefined) {
      // A cache hit supersedes a pending read for the previous key, even without a reload.
      genRef.current++;
      setData(entry.data as T);
      setError(null);
      setLoading(false);
      if (entry.at > 0 && Date.now() - entry.at <= CACHE_TTL_MS) return;
    }
    reload();
  }, [reload, key, enabled]);

  useEffect(() => {
    if (!enabled || !key) return;
    return subscribe(key, ev => {
      if (ev.kind === 'invalidate') { reload(); return; }
      // Every subscriber may still be awaiting the superseded shared read.
      genRef.current++;
      setData(ev.data as T);
      setError(null);
      setLoading(false);
    });
  }, [key, reload, enabled]);

  return enabled ? { data, loading, error, reload, mutateData }
    : { data: null, loading: false, error: null, reload, mutateData };
}

type CrudId = string | number;

interface CrudResource<F> {
  list: () => Promise<unknown>;
  create: (data: F) => Promise<unknown>;
  update: (id: CrudId, data: F, review?: { id: CrudId; revision?: string; set_revision?: string }) => Promise<unknown>;
  delete: (id: CrudId, review?: { id: CrudId; revision?: string; set_revision?: string }) => Promise<unknown>;
}

interface UseCrudResult<T, F> {
  items: T[];
  loading: boolean;
  error: string | null;
  reload: () => Promise<void>;
  adding: boolean;
  editing: T | null;
  // A save in flight; the form's Save button waits on it.
  saving: boolean;
  startAdd: () => void;
  startEdit: (item: T) => void;
  cancel: () => void;
  // True once the write landed and the list reloaded; false on an API error.
  save: (form: F, onCreated?: (id: string) => void) => Promise<boolean>;
  remove: (id: CrudId, label?: string) => Promise<boolean>;
}

/** The list + add/edit/delete state machine every settings panel needs, over a
 * CRUD `api.*` resource: reloads after a write and routes every mutation failure
 * through `toast.error`. `key` is the list's cache key (useApi): a write reloads every holder. */
export function useCrud<T extends { id: CrudId }, F = Partial<T>>(
  resource: CrudResource<F>,
  key?: string,
): UseCrudResult<T, F> {
  const confirmDialog = useConfirm();
  const { data, loading, error, reload } = useApi<T[]>(() => resource.list() as Promise<T[]>, [], key);
  const [adding, setAdding] = useState(false);
  const [editing, setEditing] = useState<T | null>(null);
  const [saving, setSaving] = useState(false);
  const savingRef = useRef(false);

  const startAdd = useCallback(() => { setEditing(null); setAdding(true); }, []);
  const startEdit = useCallback((item: T) => { setAdding(false); setEditing(item); }, []);
  const cancel = useCallback(() => { setAdding(false); setEditing(null); }, []);

  const save = useCallback(async (form: F, onCreated?: (id: string) => void) => {
    // The ref is the same-tick guard: two clicks can land before a state
    // write renders.
    if (savingRef.current) return false;
    savingRef.current = true;
    setSaving(true);
    try {
      let created: unknown;
      if (editing) {
        if ('revision' in editing) await resource.update(editing.id, form, editing);
        else await resource.update(editing.id, form);
      } else created = await resource.create(form);
      setAdding(false);
      setEditing(null);
      await reload();
      if (created && typeof created === 'object' && 'id' in created && typeof created.id === 'string') onCreated?.(created.id);
      return true;
    } catch (e) {
      toast.error((e as Error).message);
      const { status, code } = e as { status?: number; code?: string };
      if (status === 401 || status === 403 || status === 404) cancel();
      if (editing && code === 'revision_conflict') await reload();
      return false;
    } finally {
      savingRef.current = false;
      setSaving(false);
    }
  }, [editing, resource, reload, cancel]);

  // Every delete confirms here — invariant 41. Returns whether the row was deleted.
  const deleting = useRef(false);
  const remove = useCallback(async (id: CrudId, label?: string) => {
    if (deleting.current) return false;
    deleting.current = true;
    const row = editing?.id === id ? editing : data?.find(item => item.id === id);
    try {
      const ok = await confirmDialog(deletePrompt('Delete this item?', label, 'This action cannot be undone.'));
      if (!ok) return false;
      if (row && 'revision' in row) await resource.delete(id, row);
      else await resource.delete(id);
      await reload();
      return true;
    } catch (e) {
      toast.error((e as Error).message);
      return false;
    } finally {
      deleting.current = false;
    }
  }, [confirmDialog, resource, reload, editing, data]);

  return { items: data ?? [], loading, error, reload, adding, editing, saving, startAdd, startEdit, cancel, save, remove };
}

/** Copy-to-clipboard with the 1.5s "Copied" flip. `copied` holds the key passed
 * to `copy` (default 'default') while the flip lasts, so one hook serves multi-target
 * boxes; a denied clipboard reports by toast, and the promise says whether the copy happened. */
export function useCopy(): { copied: string | null; copy: (text: string, key?: string) => Promise<boolean> } {
  const [copied, setCopied] = useState<string | null>(null);
  const timer = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  const copy = useCallback(async (text: string, key = 'default') => {
    // No clipboard API on an insecure (plain-http LAN) origin.
    if (!navigator.clipboard) { toast.error('Could not copy — select it and copy by hand'); return false; }
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      toast.error('Could not copy — select it and copy by hand');
      return false;
    }
    setCopied(key);
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setCopied(null), 1500);
    return true;
  }, []);
  return { copied, copy };
}

// useDebouncedValue follows value after it has held still for ms.
export function useDebouncedValue<T>(value: T, ms: number): T {
  const [settled, setSettled] = useState(value);
  useEffect(() => {
    const t = window.setTimeout(() => setSettled(value), ms);
    return () => window.clearTimeout(t);
  }, [value, ms]);
  return settled;
}

/** Ticks once a second while `live`; returns the current ms timestamp for duration labels. */
export function useNowTicker(live: boolean): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!live) return;
    const id = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(id);
  }, [live]);
  return now;
}

// Shared by settings and hub lists, including server-paged histories.
export const PAGE_SIZE = 50;

interface Page<T> {
  items: T[];
  index: number;
  count: number;
  setIndex: (i: number) => void;
}

/** Slice a list into pages of `size`, clamping to the last page after a deletion. */
export function usePage<T>(all: T[], size: number): Page<T> {
  const [index, setIndex] = useState(0);
  const count = Math.max(1, Math.ceil(all.length / size));
  const cur = Math.min(index, count - 1);
  // A clamp sticks: a list that grows back must not jump to the old page.
  useEffect(() => { if (index !== cur) setIndex(cur); }, [index, cur]);
  return {
    items: all.slice(cur * size, (cur + 1) * size),
    index: cur,
    count,
    setIndex: i => { if (i !== cur) setIndex(i); },
  };
}

interface ScrollAnchor {
  ref: RefCallback<HTMLElement>;
  isSticky: boolean;
  scrollToBottom: () => void;
  preservePosition: (row: HTMLElement) => void;
}

export function useScrollToBottom(dep: unknown, resetDep: unknown): ScrollAnchor {
  const elRef = useRef<HTMLElement | null>(null);
  const cleanupRef = useRef<(() => void) | null>(null);
  const stick = useRef(true);
  const [isSticky, setIsSticky] = useState(true);

  const updateSticky = useCallback((val: boolean) => {
    if (!val) {
      const el = elRef.current;
      if (el && el.scrollHeight <= el.clientHeight) return;
    }
    if (stick.current !== val) {
      stick.current = val;
      setIsSticky(val);
    }
  }, []);

  // When the person last stopped following (selection change, upward wheel or
  // drag); each vetoes re-sticking only while recent (350ms) — invariant 18.
  const lastSelChange = useRef(0);
  const lastUpIntent = useRef(0);
  // A pointer or key pressed in the log since content last arrived: growth after
  // it is theirs (a block they opened), not content to follow.
  const pressed = useRef(false);
  // Where the hook last put or saw the view; a scroll event is read against
  // it, so a position the hook set itself never reads as the person's move.
  const seen = useRef({ top: 0, dist: 0 });
  const pin = useCallback((el: HTMLElement) => {
    el.scrollTop = el.scrollHeight;
    seen.current = { top: el.scrollTop, dist: el.scrollHeight - el.scrollTop - el.clientHeight };
  }, []);
  // A prepended row can change height several times as content-visibility
  // replaces estimates. Pin the old row to its viewport offset until a move.
  const anchor = useRef<{ row: HTMLElement; offset: number } | null>(null);
  const preservePosition = useCallback((row: HTMLElement) => {
    const el = elRef.current;
    if (!el) return;
    updateSticky(false);
    anchor.current = { row, offset: row.offsetTop - el.scrollTop };
  }, [updateSticky]);
  const restorePosition = useCallback((el: HTMLElement) => {
    if (!anchor.current || !el.contains(anchor.current.row)) return;
    const top = anchor.current.row.offsetTop - anchor.current.offset;
    if (Math.abs(top - el.scrollTop) < 1) return;
    el.scrollTop = top;
    seen.current = { top: el.scrollTop, dist: el.scrollHeight - el.scrollTop - el.clientHeight };
  }, []);
  useLayoutEffect(() => {
    if (elRef.current) restorePosition(elRef.current);
  }, [dep, restorePosition]);

  const selectionInside = useCallback(() => {
    const sel = document.getSelection();
    return !!(sel && !sel.isCollapsed && elRef.current?.contains(sel.anchorNode));
  }, []);

  const ref: RefCallback<HTMLElement> = useCallback((node: HTMLElement | null) => {
    cleanupRef.current?.();
    cleanupRef.current = null;
    elRef.current = node;
    if (node) {
      // Set below where the browser has one: while pinned it follows height
      // that arrives with no dep change (a block rendered late, a resize).
      let observer: ResizeObserver | null = null;
      // Trackpads fire scroll events well above frame rate; coalesce the
      // layout reads (scrollHeight/scrollTop) to one per frame.
      let rafId = 0;
      const onScroll = () => {
        if (Math.abs(node.scrollTop - seen.current.top) > 1) anchor.current = null;
        if (rafId) return;
        rafId = requestAnimationFrame(() => {
          rafId = 0;
          const dist = node.scrollHeight - node.scrollTop - node.clientHeight;
          // Moved up by scrollbar drag or touch scroll (wheel is caught below).
          // The dist guard keeps content shrinkage, which clamps scrollTop,
          // from reading as intent.
          const movedUp = node.scrollTop < seen.current.top - 1 && dist > seen.current.dist + 1;
          seen.current = { top: node.scrollTop, dist };
          const now = performance.now();
          if (movedUp) {
            lastUpIntent.current = now;
            updateSticky(false);
          } else if (dist >= 80) {
            // Away from the bottom without moving up: the log grew under the pin.
            // The observer decides later this frame; without one, this is the notice.
            if (!observer) updateSticky(false);
          } else if (now - lastSelChange.current > 350 && now - lastUpIntent.current > 350) {
            // At the bottom with no recent stop-following intent: (re)stick.
            updateSticky(true);
          }
          // At the bottom but vetoed: left as is — the veto blocks RE-sticking,
          // it never forces an unstick while pinned.
        });
      };
      const onWheel = (e: WheelEvent) => {
        if (e.ctrlKey) return; // pinch-zoom, not a scroll
        anchor.current = null;
        if (e.deltaY < 0) {
          lastUpIntent.current = performance.now();
          updateSticky(false);
        } else if (e.deltaY > 0) {
          lastUpIntent.current = 0; // wheeling down: let dist<80 re-stick at once
        }
      };
      const onPress = () => { pressed.current = true; anchor.current = null; };
      node.addEventListener('scroll', onScroll, { passive: true });
      node.addEventListener('wheel', onWheel, { passive: true });
      node.addEventListener('pointerdown', onPress, { passive: true });
      node.addEventListener('keydown', onPress, { passive: true });
      pin(node);
      const log = node.firstElementChild;
      if (log && typeof ResizeObserver !== 'undefined') {
        observer = new ResizeObserver(() => {
          if (!stick.current) return restorePosition(node);
          const now = performance.now();
          if (pressed.current || now - lastSelChange.current < 350 || now - lastUpIntent.current < 350) {
            // The person is working in the log (opened a block, selecting, just
            // scrolled): stay put, and unstick once growth pushes the bottom
            // out of reach.
            if (node.scrollHeight - node.scrollTop - node.clientHeight >= 80) updateSticky(false);
            return;
          }
          pin(node);
        });
        observer.observe(log);
        observer.observe(node);
      }
      cleanupRef.current = () => {
        if (rafId) cancelAnimationFrame(rafId);
        observer?.disconnect();
        node.removeEventListener('scroll', onScroll);
        node.removeEventListener('wheel', onWheel);
        node.removeEventListener('pointerdown', onPress);
        node.removeEventListener('keydown', onPress);
      };
    }
  }, [updateSticky, pin, restorePosition]);

  useEffect(() => {
    // A changing selection in the log suspends following; a static leftover one
    // does not keep re-unsticking — invariant 18.
    const onSelect = () => {
      const el = elRef.current;
      if (!el) return;
      if (selectionInside()) {
        // Record the intent, do NOT unstick yet: with nothing arriving there is
        // nothing to jump to. The pin effect unsticks on the first growth
        // during a selection.
        lastSelChange.current = performance.now();
      } else if (!stick.current) {
        // Selection cleared while still at the bottom: resume following.
        const dist = el.scrollHeight - el.scrollTop - el.clientHeight;
        if (dist < 80) updateSticky(true);
      }
    };
    document.addEventListener('selectionchange', onSelect);
    return () => document.removeEventListener('selectionchange', onSelect);
  }, [updateSticky, selectionInside]);

  useEffect(() => { anchor.current = null; updateSticky(true); }, [resetDep, updateSticky]);

  useEffect(() => {
    const el = elRef.current;
    if (!el || !stick.current) return;
    // Content arrived mid-selection: following would move the text under the
    // cursor, so unstick now, when there is newer content below. A stale
    // selection does not veto.
    if (performance.now() - lastSelChange.current < 350) {
      updateSticky(false);
      return;
    }
    // New content while pinned: following is passive again.
    pressed.current = false;
    pin(el);
  }, [dep, resetDep, updateSticky, pin]);

  const scrollToBottom = useCallback(() => {
    if (elRef.current) {
      // Explicit "follow again" (the button, or the person's own send): clear
      // every veto so the smooth scroll's trailing events can't leave the view unstuck.
      anchor.current = null;
      lastUpIntent.current = 0;
      lastSelChange.current = 0;
      pressed.current = false;
      elRef.current.scrollTo({ top: elRef.current.scrollHeight, behavior: 'smooth' });
      updateSticky(true);
    }
  }, [updateSticky]);

  return { ref, isSticky, scrollToBottom, preservePosition };
}

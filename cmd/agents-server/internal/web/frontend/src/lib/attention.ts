// What tells a person a session needs them when they are not looking: the page
// title's count, a spoken line, an opt-in desktop notification — all rendering
// the server's status, deriving none — invariant 86.

import type { SessionStatus } from '@/lib/protocol';

const APP_TITLE = 'agents-go';

/** The page title for n conversations waiting on a decision. */
export function waitingTitle(n: number): string {
  return n > 0 ? `(${n}) waiting · ${APP_TITLE}` : APP_TITLE;
}

/** How many conversations wait on a decision: each row's status, under the one
 *  session.status announced since the list was read. */
export function countWaiting(rows: Array<{ id: string; status?: SessionStatus }> | null, announced: Record<string, SessionStatus>): number {
  return (rows || []).filter(r => (announced[r.id] ?? r.status) === 'requires_action').length;
}

/** What to say when a session's status becomes `next`, or null: only entering
 *  requires_action or failed asks anything, and a repeat is not entering. */
export function attentionMessage(name: string, prev: SessionStatus | undefined, next: SessionStatus): string | null {
  if (prev === next) return null;
  const who = name || 'A session';
  if (next === 'requires_action') return `${who} needs your approval`;
  if (next === 'failed') return `${who} failed`;
  return null;
}

const NOTIFY_KEY = 'attention.notify';
const notifyListeners = new Set<() => void>();
let inMemoryPref: boolean | undefined;

/** Whether the person asked for desktop notifications in this browser. */
export function loadNotifyPref(): boolean {
  if (inMemoryPref !== undefined) return inMemoryPref;
  try { return localStorage.getItem(NOTIFY_KEY) === '1'; } catch { return false; }
}

export function saveNotifyPref(on: boolean): void {
  try {
    if (on) localStorage.setItem(NOTIFY_KEY, '1');
    else localStorage.removeItem(NOTIFY_KEY);
    inMemoryPref = undefined;
  } catch { inMemoryPref = on; }
  for (const listener of notifyListeners) listener();
}

// A storage event reaches other tabs. The menu and Preferences can also be
// mounted together in the same tab, where a write needs its own notification.
export function subscribeNotifyPref(listener: () => void): () => void {
  notifyListeners.add(listener);
  const onStorage = (event: StorageEvent) => {
    if (event.key === NOTIFY_KEY || event.key === null) listener();
  };
  window.addEventListener('storage', onStorage);
  return () => {
    notifyListeners.delete(listener);
    window.removeEventListener('storage', onStorage);
  };
}

/** Why notifications cannot be offered here, or '' when they can: browsers
 *  give them to secure contexts only. */
export function notifyUnavailable(): string {
  if (typeof Notification === 'undefined') return 'This browser has no notifications';
  if (!window.isSecureContext) return 'Notifications need https or localhost';
  return '';
}

/** Shows a desktop notification only when asked for, granted, and the page is
 *  hidden (invariant 86); one per session, a newer one replaces the older. */
export function notifyAttention(message: string, sessionId: string): boolean {
  if (!loadNotifyPref() || notifyUnavailable() || Notification.permission !== 'granted' || !document.hidden) return false;
  // Chrome for Android has the API and throws on the constructor (it wants a
  // service worker): no notification there, and no crash.
  try {
    new Notification(APP_TITLE, { body: message, tag: 'session-' + sessionId });
  } catch {
    return false;
  }
  return true;
}

import type { InspectorPanel } from '@/features/chat/ChatView';
import type { HubTab } from '@/features/workflows/WorkflowsHub';

// The URL names a session with its Inspector or a hub tab. Settings overlays
// either view. An empty tab opens the default view (directory on phones).
export type IMTab = 'im' | 'im/scheduled';
export type Hub = HubTab | IMTab;
export const isIMTab = (tab: Hub | null): tab is IMTab => tab === 'im' || tab === 'im/scheduled';
export interface HashState { sessionId: string | null; panel: InspectorPanel; hub: Hub | null; settings: string | null }

const hubHashes: Record<Hub, string> = {
  definitions: '#/workflows',
  triggers: '#/workflows/triggers',
  runs: '#/workflows/runs',
  im: '#/im',
  'im/scheduled': '#/im/scheduled',
};
const hubTabs = Object.keys(hubHashes) as Hub[];

export function readHash(): HashState {
  const hash = window.location.hash;
  const overlay = /^(#\/[^?]*)\?settings(?:=([a-zA-Z0-9_-]+))?$/.exec(hash);
  const h = overlay ? overlay[1] : hash;
  const settings = overlay ? overlay[2] || '' : null;
  if (h === '#/') return { sessionId: null, panel: null, hub: null, settings };
  const hub = hubTabs.find(tab => hubHashes[tab] === h);
  if (hub) return { sessionId: null, panel: null, hub, settings };
  const m = /^#\/session\/([a-zA-Z0-9_-]+)(?:\/(tasks|traces|context)(?:\/([a-zA-Z0-9_-]+))?)?$/.exec(h);
  // Settings can only open over a recognized view.
  if (!m || (m[2] === 'context' && m[3])) return { sessionId: null, panel: null, hub: null, settings: null };
  const [, sessionId, lens, id] = m;
  let panel: InspectorPanel = null;
  if (lens === 'tasks') panel = id ? { kind: 'task', taskId: id } : { kind: 'tasks' };
  else if (lens === 'traces') panel = id ? { kind: 'run', runId: id } : { kind: 'trace' };
  else if (lens === 'context') panel = { kind: 'context' };
  return { sessionId, panel, hub: null, settings };
}

// viewHash is the fragment naming a view, '' for the empty one.
export function viewHash(sessionId: string | null, panel: InspectorPanel, hub: Hub | null): string {
  if (hub) return hubHashes[hub];
  if (!sessionId) return '';
  let next = `#/session/${sessionId}`;
  if (panel?.kind === 'trace') next += '/traces';
  else if (panel?.kind === 'run') next += `/traces/${panel.runId}`;
  else if (panel?.kind === 'tasks') next += '/tasks';
  else if (panel?.kind === 'context') next += '/context';
  else if (panel?.kind === 'task') next += `/tasks/${panel.taskId}`;
  return next;
}

// settingsHash is a view's fragment with the Settings dialog open on tab.
export function settingsHash(view: string, tab: string): string {
  return (view || '#/') + '?settings' + (tab ? '=' + tab : '');
}

// currentViewHash is the view part of the fragment on screen, settings aside.
export function currentViewHash(): string {
  const { sessionId, panel, hub } = readHash();
  return viewHash(sessionId, panel, hub);
}

// writeHash puts the state in the URL: a new history entry when push (a view
// move, Settings opening), else the entry in place; nothing when the URL
// already says it.
export function writeHash(sessionId: string | null, panel: InspectorPanel, hub: Hub | null, settings: string | null, push: boolean) {
  const view = viewHash(sessionId, panel, hub);
  const next = settings == null ? view : settingsHash(view, settings);
  if (window.location.hash === next) return;
  const url = next || window.location.pathname;
  if (push) window.history.pushState(null, '', url);
  else window.history.replaceState(null, '', url);
}

// consumeAuthFragment strips a login-callback fragment (#auth_code= / #auth_error=)
// before the hash router parses it and returns what it carried; stripping at once
// keeps the one-time code out of history.
export function consumeAuthFragment(): { code?: string; error?: string } {
  const h = window.location.hash;
  if (h.startsWith('#auth_code=')) {
    history.replaceState(null, '', window.location.pathname);
    return { code: decodeURIComponent(h.slice('#auth_code='.length)) };
  }
  if (h.startsWith('#auth_error=')) {
    history.replaceState(null, '', window.location.pathname);
    return { error: decodeURIComponent(h.slice('#auth_error='.length)) };
  }
  return {};
}

// The deep link a sign-in started from: the OAuth round trip replaces the
// fragment, so the view is stashed before leaving and put back after the exchange.
const AUTH_RETURN_KEY = 'auth_return_hash';

export function stashReturnHash(): void {
  const h = window.location.hash;
  if (h) sessionStorage.setItem(AUTH_RETURN_KEY, h);
  else sessionStorage.removeItem(AUTH_RETURN_KEY);
}

export function restoreReturnHash(): void {
  const h = sessionStorage.getItem(AUTH_RETURN_KEY);
  sessionStorage.removeItem(AUTH_RETURN_KEY);
  if (h) window.location.hash = h;
}

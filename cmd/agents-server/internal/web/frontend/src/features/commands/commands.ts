import { isComposing } from '@/lib/keyboard';
import type { Hub } from '@/lib/route';

export type DraftPick = { kind: 'agent' | 'workspace'; id: string };
export type Command =
  | DraftPick
  | { kind: 'workflow'; id: string; revision: string }
  | { kind: 'session'; id: string }
  | { kind: 'page'; id: Hub }
  | { kind: 'action'; id: 'new' | 'help' | 'settings' }
  | { kind: 'settings'; id: string }
  | { kind: 'resource'; id: string; tab: string };

export type Result = Command & { name: string; detail?: string; type: string };
const categories = [
  ['session', 'Sessions'], ['agent', 'Agents'], ['workflow', 'Workflows'],
  ['workspace', 'Workspaces'], ['resource', 'Resources'], ['settings', 'Settings'],
] as const;
export const filters = ['All', ...categories.map(([, label]) => label)] as const;
export type Filter = typeof filters[number];

export function resultKey(item: Command) {
  return (item.kind === 'resource' ? item.tab : item.kind) + ':' + item.id;
}

function matches(item: Result, query: string) {
  // Sessions come from the server, which can also match the first message.
  if (item.kind === 'session') return true;
  if (item.kind === 'settings' && item.id.includes(query)) return true;
  return [item.name, item.detail, item.type].some(s => s?.toLowerCase().includes(query));
}

export function sections(items: Result[], filter: Filter, query: string, recent: string[]) {
  const groups: { label: string; rows: Result[] }[] = [];
  const add = (label: string, rows: Result[]) => { if (rows.length) groups.push({ label, rows }); };
  const all = filter === 'All';
  const home = all && !query;
  const needle = query.toLowerCase();
  const byKind = (kind: Result['kind']) => items.filter(i => i.kind === kind && matches(i, needle));
  if (home) {
    const known = new Map(items.map(i => [resultKey(i), i]));
    const used = recent.flatMap(key => known.get(key) ?? []);
    if (used.length) add('Recently used', used);
    else add('Recent sessions', byKind('session').slice(0, 3));
  }
  if (all) {
    const links = items.filter(i => (i.kind === 'action' || i.kind === 'page') && matches(i, needle));
    add('Go to', home ? links.filter(i => ['new', 'definitions', 'runs', 'im', 'settings'].includes(i.id)) : links);
  }
  if (!home) {
    for (const [kind, label] of categories) {
      if (all || filter === label) {
        const rows = byKind(kind);
        add(label, all ? rows.slice(0, 5) : rows);
      }
    }
  }
  return groups;
}

export function shortcut(event: KeyboardEvent) {
  if (event.defaultPrevented || isComposing(event) || event.repeat || event.altKey) return;
  const target = event.target;
  if (target instanceof Element && target.closest('.terminal-panel, [role="menu"], [role="dialog"], [role="alertdialog"]')) return;
  if (event.metaKey || event.ctrlKey) {
    if (!event.shiftKey && event.key.toLowerCase() === 'k') return 'search';
  } else if (event.key === '?' && !(target instanceof HTMLElement &&
    (target.isContentEditable || target.closest('input, textarea, select, [role="textbox"], [role="combobox"]')))) {
    return 'help';
  }
}

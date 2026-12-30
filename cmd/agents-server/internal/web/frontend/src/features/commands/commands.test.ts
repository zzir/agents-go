// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest';
import { recentKeys, remember } from '@/lib/recent';
import { sections, shortcut, type Result } from './commands';

const agent: Result = { kind: 'agent', id: 'a', name: 'Analyst', type: 'Agent', detail: 'model-x' };
const session: Result = { kind: 'session', id: 's', name: 'Notes', type: 'Session' };
const items: Result[] = [
  session, agent, { kind: 'resource', tab: 'providers', id: 'a', name: 'Company', type: 'Provider' },
  { kind: 'page', id: 'definitions', name: 'Workflows', type: 'Page' },
  { kind: 'settings', id: 'workflows', name: 'Workflows', type: 'Settings' },
];

afterEach(() => {
  localStorage.clear();
  vi.restoreAllMocks();
});

it('resolves recent IDs against the current catalog and falls back to recent sessions', () => {
  expect(sections(items, 'All', '', ['agent:deleted'])[0]).toEqual({ label: 'Recent sessions', rows: [session] });
  expect(sections(items, 'All', '', ['agent:a', 'agent:deleted', 'session:s'])).toEqual([
    { label: 'Recently used', rows: [agent, session] },
    { label: 'Go to', rows: [items[3]] },
  ]);
});

it('keeps first-message matches from the server, and filters resources and destinations locally', () => {
  expect(sections(items, 'All', 'MODEL-X', []).map(group => group.rows)).toEqual([[session], [agent]]);
  expect(sections(items, 'Resources', 'company', [])[0].rows).toEqual([items[2]]);
  expect(sections(items, 'Settings', 'workflows', [])[0].rows).toEqual([items[4]]);
  expect(sections(items, 'Agents', 'notes', [])).toEqual([]);
  const connection: Result = { kind: 'settings', id: 'providers', name: 'Model connections', type: 'Settings' };
  expect(sections([connection], 'Settings', 'Providers', [])[0].rows).toEqual([connection]);
});

it('limits previews independently and shows the full category on request', () => {
  const many = Array.from({ length: 9 }, (_, n) => ({ ...agent, id: String(n) }));
  expect(sections(many, 'All', 'analyst', [])[0].rows).toHaveLength(5);
  expect(sections(many, 'Agents', '', [])[0].rows).toEqual(many);
});

it('keeps at most five distinct IDs per user and works without persistent storage', () => {
  localStorage.setItem('recent.me', 'invalid');
  expect(recentKeys('me')).toEqual([]);
  for (const id of 'abcdefa') remember('me', 'agent', id);
  remember('me', 'workspace', 'a');
  expect(recentKeys('me')).toEqual(['workspace:a', 'agent:a', 'agent:f', 'agent:e', 'agent:d']);
  expect(recentKeys('another')).toEqual([]);
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('quota'); });
  expect(() => remember('me', 'workflow', 'w')).not.toThrow();
});

function press(key: string, init: KeyboardEventInit = {}, html = '<button></button>') {
  const root = document.createElement('div');
  root.innerHTML = html;
  const event = new KeyboardEvent('keydown', { key, ...init });
  root.querySelector('input, textarea, button')!.dispatchEvent(event);
  return shortcut(event);
}

it('respects text entry, IME, terminal keys and nested overlays', () => {
  expect(press('?', { shiftKey: true })).toBe('help');
  expect(press('?', {}, '<textarea></textarea>')).toBeUndefined();
  expect(press('k', { metaKey: true })).toBe('search');
  expect(press('k', { ctrlKey: true }, '<input>')).toBe('search');
  for (const flags of [{ isComposing: true }, { keyCode: 229 }, { altKey: true }, { shiftKey: true }, { repeat: true }]) {
    expect(press('k', { ctrlKey: true, ...flags })).toBeUndefined();
  }
  for (const attr of ['class="terminal-panel"', 'role="dialog"', 'role="menu"', 'role="alertdialog"']) {
    expect(press('k', { ctrlKey: true }, '<div ' + attr + '><input></div>')).toBeUndefined();
  }
});

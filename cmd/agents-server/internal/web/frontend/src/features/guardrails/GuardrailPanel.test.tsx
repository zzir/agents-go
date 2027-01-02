// @vitest-environment jsdom
import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { mockPanelWidth } from '@/features/agents/agentPanelMocks';
import { api } from '@/lib/api';
import { ReadOnlyContext } from '@/lib/access';
import { invalidate } from '@/lib/apiCache';
import { UnsavedContext } from '@/lib/unsaved';
import { GuardrailPanel } from './GuardrailPanel';

const custom = { id: 'custom', revision: 'custom.1', name: 'Review', description: 'Check the project policy', stages: ['input', 'tool_output'], mode: 'regex' };
const builtins = [
  { name: 'max_input_length', stages: ['input'], mode: 'max_length', description: 'Limit the length of user input.' },
  { name: 'max_output_length', description: '', stages: ['output'], mode: 'max_length' },
];
let host: HTMLElement;
let root: Root;
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  invalidate('guardrails');
  invalidate('settings');
  host = document.body.appendChild(document.createElement('div'));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it('tracks stage membership and mode as one draft', async () => {
  vi.spyOn(api.guardrails, 'list').mockResolvedValue([custom]);
  const update = vi.spyOn(api.guardrails, 'update');
  const set = vi.fn();
  await act(async () => root.render(<UnsavedContext value={{ set, any: () => false }}><GuardrailPanel /></UnsavedContext>));
  await act(async () => host.querySelector<HTMLButtonElement>('tbody th button')!.click());
  const dirty = () => set.mock.lastCall![1];
  const checks = () => host.querySelectorAll<HTMLInputElement>('input[type=checkbox]');
  expect(checks()).toHaveLength(4);
  const save = () => host.querySelector<HTMLButtonElement>('.form-actions > button:last-child')!;
  expect(save().disabled).toBe(true);
  expect(host.querySelector('.form-review')?.textContent).toBe('Enter a pattern');
  act(() => checks()[0].click());
  act(() => checks()[3].click());
  expect(host.querySelector('.form-review')?.textContent).toBe('Select a stage');
  act(() => checks()[3].click());
  expect(checks()).toHaveLength(4);
  expect(dirty()).toBe(true);
  act(() => checks()[0].click());
  expect(dirty()).toBe(false);
  act(() => [...host.querySelectorAll('button')].find(b => b.textContent === 'Max length')!.click());
  expect(dirty()).toBe(true);
  expect(save().disabled).toBe(false);
  expect(update).not.toHaveBeenCalled();
});

it('leads with the title and lets members inspect a rule without editing it', async () => {
  vi.stubGlobal('fetch', async () => Response.json([{ ...custom, config: { pattern: 'example' } }]));
  await act(async () => root.render(<ReadOnlyContext value={true}><GuardrailPanel /></ReadOnlyContext>));
  expect(host.textContent).toMatch(/^GuardrailsRead-only/);
  await act(async () => host.querySelector<HTMLButtonElement>('tbody th button')!.click());
  expect(host.querySelector('dl')?.textContent).toContain('example');
  expect(host.querySelector('input, select, [role=switch]')).toBeNull();
});

it('labels the guardrails table and keeps built-ins distinct and non-editable when filtering', async () => {
  vi.spyOn(api.guardrails, 'list').mockResolvedValue([custom, ...builtins]);
  await act(async () => root.render(<GuardrailPanel />));
  const table = host.querySelector('table')!;
  expect(document.getElementById(table.getAttribute('aria-labelledby')!)?.textContent).toBe('Guardrails');
  expect(Array.from(table.tHead!.rows[0].cells, c => c.textContent)).toEqual(['Guardrail', 'Stages', 'Mode', '']);
  const [first, input, output] = table.tBodies[0].rows;
  expect(first.querySelector('th[scope="row"] button')?.textContent).toBe('Review');
  expect(first.cells[0].textContent).toContain(custom.description);
  expect(first.cells[1].textContent).toBe('Run input, Tool result');
  expect(first.cells[2].textContent).toBe('Regex pattern');
  expect(first.cells[3].querySelector('[aria-label="Actions for Review"]')).not.toBeNull();
  for (const row of [input, output]) {
    expect(row.textContent).toContain('built-in');
    expect(row.querySelector('button')).toBeNull();
  }
  const search = host.querySelector<HTMLInputElement>('[aria-label="Search guardrails"]')!;
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(search, 'Final output');
    search.dispatchEvent(new Event('input', { bubbles: true }));
  });
  expect(table.tBodies[0].rows).toHaveLength(1);
  expect(table.tBodies[0].rows[0]).toBe(output);
});

it('keeps every guardrail in the compact list with stage and mode on the second line', async () => {
  const resize = mockPanelWidth();
  const many = Array.from({ length: 50 }, (_, i) => ({ ...custom, id: String(i), name: 'Review ' + i }));
  vi.spyOn(api.guardrails, 'list').mockResolvedValue([...many, ...builtins]);
  await act(async () => root.render(<GuardrailPanel />));
  expect(host.querySelectorAll('tbody tr')).toHaveLength(52);
  expect(host.querySelector('nav')).toBeNull();
  act(() => resize(639));
  expect(host.querySelector('table')).toBeNull();
  const items = host.querySelectorAll('ul > li');
  expect(items).toHaveLength(52);
  expect(items[0].textContent).toContain('Run input, Tool result · Regex pattern');
  expect(items[0].textContent).not.toContain(custom.description);
  expect(items[0].querySelectorAll('[aria-label="Actions for Review 0"]')).toHaveLength(1);
  expect(items[0].querySelector('details')).toBeNull();
  const builtin = items[50].querySelector('details')!;
  const summary = builtin.querySelector('summary')!;
  expect(summary.textContent).toContain('max_input_length');
  expect(summary.textContent).not.toContain(builtins[0].description);
  expect(builtin.open).toBe(false);
  act(() => summary.click());
  expect(builtin.open).toBe(true);
  expect(builtin.textContent).toContain(builtins[0].description);
  expect(items[51].querySelector('details')).toBeNull();
  expect(items[51].textContent).toContain('Final output · Max length');
  expect(items[51].querySelector('button')).toBeNull();
  expect(host.querySelector('nav')).toBeNull();
  act(() => resize(0));
  expect(items[0].isConnected).toBe(true);
  act(() => resize(640));
  expect(host.querySelectorAll('tbody tr')).toHaveLength(52);
  expect(host.querySelector('ul')).toBeNull();
});

it('explains how to set up a missing model reviewer and links to the settings tab', async () => {
  vi.spyOn(api.settings, 'list').mockResolvedValue([]);
  vi.spyOn(api.guardrails, 'list').mockResolvedValue([{ ...custom, mode: 'model' }]);
  const original = location.href;
  try {
    await act(async () => root.render(<GuardrailPanel />));
    await act(async () => host.querySelector<HTMLButtonElement>('tbody th button')!.click());
    expect(host.textContent).toContain('Guarded runs will stop');
    const policy = host.querySelector('textarea')!;
    const type = (text: string) => act(() => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(policy, text);
      policy.dispatchEvent(new Event('input', { bubbles: true }));
    });
    expect(host.querySelector('.form-review')?.textContent).toBe('Enter a policy');
    type('文'.repeat(1366));
    expect(host.querySelector('.form-review')?.textContent).toBe('Shorten the policy');
    type('文'.repeat(1365) + '.');
    expect(host.querySelector('.form-review')).toBeNull();
    await act(async () => [...host.querySelectorAll('button')].find(b => b.textContent === 'System Agents')!.click());
    expect(location.hash).toContain('settings=general');
  } finally {
    history.replaceState(null, '', original);
  }
});

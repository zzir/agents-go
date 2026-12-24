// @vitest-environment jsdom
import { act, type ComponentProps } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { SelectPanel, SelectPanelItemInput } from '@primer/react';
import { providerMeta } from '@/lib/providers';
import { ReplayOptions } from './ReplayOptions';

type ToolPanel = Extract<ComponentProps<typeof SelectPanel>, { selected: SelectPanelItemInput[] }>;
const panel = vi.hoisted(() => vi.fn<(_: ToolPanel) => null>(() => null));
vi.mock('@primer/react', () => ({
  SelectPanel: panel,
  Select: Object.assign(({ value, onChange, disabled, children }: ComponentProps<'select'>) =>
    <select value={value} onChange={onChange} disabled={disabled}>{children}</select>, { Option: 'option' }),
  TextInput: ({ value, onChange, disabled }: ComponentProps<'input'>) =>
    <input type="number" value={value} onChange={onChange} disabled={disabled} />,
  Textarea: ({ value, onChange, 'aria-describedby': hint }: ComponentProps<'textarea'>) =>
    <textarea value={value} onChange={onChange} aria-describedby={hint} />,
}));

let host: HTMLDivElement;
let root: Root;
const change = vi.fn();
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  host = document.body.appendChild(document.createElement('div'));
  root = createRoot(host);
  change.mockClear();
  panel.mockClear();
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

function render(settings?: Record<string, unknown>, error?: string, props: Partial<ComponentProps<typeof ReplayOptions>> = {}) {
  act(() => root.render(
    <ReplayOptions settings={settings} settingsError={error} onSettingsChange={change}
      settingsText={error ? '{' : settings ? JSON.stringify(settings) : ''} effortOptions={providerMeta('openai').effortOptions}
      pickerData={{ builtin: [], mcp: [], skills: [], mcpGroups: [] }} enabledTools={new Set()} onSelect={vi.fn()}
      handoffCount={0} includeHandoffs onHandoffsChange={vi.fn()} hasSchema={false} includeSchema onSchemaChange={vi.fn()}
      {...props} />,
  ));
  return host.querySelector('button')!;
}

function enter(field: HTMLInputElement | HTMLTextAreaElement, value: string) {
  act(() => {
    Object.getOwnPropertyDescriptor(Object.getPrototypeOf(field), 'value')!.set!.call(field, value);
    field.dispatchEvent(new Event('input', { bubbles: true }));
  });
}

it('keeps sampling under Advanced, shows zero in its summary and preserves unrelated settings', () => {
  const settings = { temperature: 0, top_p: 0.75, reasoning: { effort: 'custom', summary: 'auto' }, verbosity: 'low' };
  const advanced = render(settings);
  expect(advanced.getAttribute('aria-expanded')).toBe('false');
  expect(advanced.textContent).toContain('Temperature 0');
  expect(advanced.textContent).toContain('Top P 0.75');
  expect(host.querySelector('textarea')).toBeNull();
  expect(host.querySelectorAll('input')).toHaveLength(1);
  enter(host.querySelector('input')!, '1234');
  expect(JSON.parse(change.mock.lastCall![0])).toEqual({ ...settings, max_tokens: 1234 });

  const effort = host.querySelector('select')!;
  expect(effort.value).toBe('custom');
  act(() => {
    effort.value = '';
    effort.dispatchEvent(new Event('change', { bubbles: true }));
  });
  expect(JSON.parse(change.mock.lastCall![0])).toEqual({ ...settings, reasoning: { summary: 'auto' } });
  act(() => advanced.click());
  const [temperature, topP] = host.querySelectorAll<HTMLInputElement>('.replay-options-detail input');
  enter(temperature, '0.6');
  expect(JSON.parse(change.mock.lastCall![0])).toEqual({ ...settings, temperature: 0.6 });
  enter(topP, '');
  expect(JSON.parse(change.mock.lastCall![0])).not.toHaveProperty('top_p');
});

it('scrolls the advanced controls into view only when opened', () => {
  const advanced = render();
  const scroll = vi.fn();
  advanced.parentElement!.scrollIntoView = scroll;
  act(() => advanced.click());
  expect(scroll).toHaveBeenCalledWith({ block: 'nearest' });
  render({ temperature: 0.5 });
  act(() => advanced.click());
  expect(scroll).toHaveBeenCalledTimes(1);
});

it('preserves MCP groups and sends the full category when filtering tools', () => {
  const builtin = [{ id: 'read_file', text: 'read_file' }];
  const mcp = ['git', 'mail'].map(groupId => ({ groupId, id: groupId + '__list', text: groupId + '__list' }));
  const mcpGroups = mcp.map(({ groupId }) => ({ groupId, header: { title: groupId, variant: 'filled' as const } }));
  const onSelect = vi.fn();
  render(undefined, undefined, {
    pickerData: { builtin, mcp, mcpGroups, skills: [] },
    enabledTools: new Set(['read_file', 'git__list']), onSelect,
  });
  expect(panel.mock.calls.map(([p]) => p.title)).toEqual(['Built-in tools', 'MCP tools']);
  const picker = panel.mock.lastCall![0];
  expect(picker.groupMetadata).toEqual(mcpGroups);
  expect(picker.selected).toEqual([mcp[0]]);
  act(() => picker.onFilterChange('MAIL', null));
  const filtered = panel.mock.lastCall![0];
  expect(filtered.items).toEqual([mcp[1]]);
  expect(filtered.selected).toEqual([mcp[0]]);
  filtered.onSelectedChange(mcp);
  expect(onSelect).toHaveBeenCalledWith(mcp, mcp);
});

it('opens invalid JSON for repair and keeps the editor mounted after it becomes valid', () => {
  render();
  const advanced = render(undefined, 'Invalid settings');
  const editor = host.querySelector('textarea')!;
  expect(advanced.getAttribute('aria-expanded')).toBe('true');
  expect(document.getElementById(editor.getAttribute('aria-describedby')!)?.textContent).toBe('Invalid settings');
  expect(host.querySelectorAll(':disabled')).toHaveLength(4);
  enter(editor, '{}');
  expect(change).toHaveBeenLastCalledWith('{}');
  render({});
  expect(host.querySelector('textarea')).toBe(editor);
  expect(host.querySelectorAll(':disabled')).toHaveLength(0);
  enter(editor, '');
  expect(change).toHaveBeenLastCalledWith('');
});

// @vitest-environment jsdom
import { act, type ComponentProps, type ReactNode, useState } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ScopeFilterContext } from '@/components/ScopeFilter';
import { SkillsPanel } from './SkillsPanel';

vi.mock('@primer/react', async () => {
  const Box = ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  return {
    ...(await import('@/components/splitButtonTestStub')).splitButtonStub,
    PageHeader: Object.assign(Box, { Title: Box, TitleArea: Box, Actions: Box }),
    FormControl: Object.assign(Box, { Label: Box, Caption: Box }),
    Stack: Box, Link: 'button', Label: 'span',
    TextInput: ({ value, onChange, onKeyDown, autoFocus }: ComponentProps<'input'>) =>
      <input value={value} onChange={onChange} onKeyDown={onKeyDown} autoFocus={autoFocus} />,
    Textarea: ({ value, onChange, autoFocus, rows, className }: ComponentProps<'textarea'>) =>
      <textarea className={className} value={value} onChange={onChange} autoFocus={autoFocus} rows={rows} />,
    useConfirm: () => async () => true,
  };
});
vi.mock('@primer/react/experimental', () => {
  const Box = ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  return { Blankslate: Object.assign(Box, { Heading: Box, Visual: Box, Description: Box }), SkeletonText: () => null };
});
const importSkill = vi.hoisted(() => vi.fn(async () => ({ created: ['example'] })));
vi.mock('@/lib/api', () => ({ api: { skills: { list: async () => [], import: importSkill } } }));
vi.mock('@/lib/toast', () => ({ toast: { info: vi.fn() } }));
vi.mock('@/components/TransferDialog', () => ({ useTransfer: () => ({ dialog: null }) }));

let host: HTMLDivElement;
let root: Root;
beforeEach(async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  importSkill.mockClear();
  host = document.body.appendChild(document.createElement('div'));
  root = createRoot(host);
  await act(async () => root.render(<SkillsPanel />));
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

const button = (label: string) => [...host.querySelectorAll('button')].find(b => b.textContent === label);

describe('Skills add actions', () => {
  it('opens the local editor directly from New skill', () => {
    expect(button('Show: Mine')).toBeUndefined();
    expect(host.querySelector('[aria-label="More ways to add skills"]')).not.toBeNull();
    expect(button('Import from GitHub…')!.closest('[role=menu]')).not.toBeNull();
    expect(button('Import')).toBeUndefined();
    act(() => button('New skill')!.click());
    const editor = host.querySelector('textarea')!;
    expect(editor.value).toContain('name: my-skill');
    expect(editor.hasAttribute('rows')).toBe(false);
    expect(editor.closest('.settings-editor-fields')?.nextElementSibling?.classList.contains('form-actions')).toBe(true);
    expect(document.activeElement).toBe(editor);
    expect(host.querySelector('[role=menu]')).toBeNull();
    expect(importSkill).not.toHaveBeenCalled();
  });

  it('keeps the owner filter beside New skill and independent of the import menu', async () => {
    function TeamSkills() {
      const [mine, setMine] = useState(true);
      return <ScopeFilterContext value={{ mine, setMine }}><SkillsPanel /></ScopeFilterContext>;
    }
    await act(async () => root.render(<TeamSkills />));
    const actions = button('New skill')!.closest('.list-toolbar-actions')!;
    expect(actions.contains(button('Show: Mine')!)).toBe(true);
    expect(button('Mine')!.getAttribute('aria-checked')).toBe('true');
    expect(button('Mine')!.closest('[role=menu]')).not.toBe(button('Import from GitHub…')!.closest('[role=menu]'));
    act(() => button('All')!.click());
    expect(actions.contains(button('Show: All')!)).toBe(true);
    expect(button('All')!.getAttribute('aria-checked')).toBe('true');
    act(() => button('Mine')!.click());
    expect(button('Show: Mine')).toBeDefined();
    act(() => button('New skill')!.click());
    expect(host.querySelector('.list-toolbar')).toBeNull();
    expect(importSkill).not.toHaveBeenCalled();
  });

  it('focuses the source URL from the menu and imports on Enter', async () => {
    act(() => button('Import from GitHub…')!.click());
    const input = host.querySelector('input')!;
    expect(document.activeElement).toBe(input);
    expect(host.textContent).toContain('raw SKILL.md');
    expect(button('New skill')).toBeUndefined();
    expect(button('Import')!.disabled).toBe(true);
    const url = 'https://github.com/owner/repo';
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, ` ${url} `);
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });
    expect(button('Import')!.disabled).toBe(false);
    await act(async () => { input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })); });
    expect(importSkill).toHaveBeenCalledExactlyOnceWith(url, [], undefined);
    expect(button('New skill')).toBeDefined();
  });
});

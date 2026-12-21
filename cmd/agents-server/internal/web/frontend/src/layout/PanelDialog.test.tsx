// @vitest-environment jsdom
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, type ComponentProps, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';

// Primer ships CSS the node loader cannot import. The Dialog stub exposes its
// two close gestures as buttons; the confirm answers what the test set.
const primer = vi.hoisted(() => ({ answer: true, confirm: vi.fn(async () => primer.answer) }));
vi.mock('@primer/react', () => {
  const NavList = (props: ComponentProps<'nav'>) => <nav {...props} />;
  NavList.Item = ({ children, defaultOpen, ...props }: ComponentProps<'a'> & { defaultOpen?: boolean }) =>
    props.href ? <a {...props}>{children}</a> : <details open={defaultOpen}>{children}</details>;
  NavList.SubNav = ({ children }: { children: ReactNode }) => <div data-subnav>{children}</div>;
  NavList.Group = ({ title, children }: { title: string; children: ReactNode }) => <div>{title}{children}</div>;
  NavList.LeadingVisual = ({ children }: { children: ReactNode }) => <span>{children}</span>;
  NavList.Divider = () => <hr />;
  const Dialog = ({ children, onClose }: { children: ReactNode; onClose: (g: string) => void }) => (
    <div>
      <button type="button" data-gesture="escape" onClick={() => onClose('escape')}>esc</button>
      <button type="button" data-gesture="close-button" onClick={() => onClose('close-button')}>x</button>
      {children}
    </div>
  );
  Dialog.Body = ({ children }: { children: ReactNode }) => <div>{children}</div>;
  return {
    Dialog, NavList,
    Button: ({ children, onClick, ref }: ComponentProps<'button'>) => <button ref={ref} onClick={onClick}>{children}</button>,
    Flash: ({ children }: { children: ReactNode }) => <div>{children}</div>,
    useConfirm: () => primer.confirm,
  };
});
import { UnsavedForm } from '@/components/UnsavedForm';
import { useReadOnly } from '@/lib/access';
import { PanelDialog } from './PanelDialog';

const g = globalThis as Record<string, unknown>;
let savedActEnv: unknown;
let narrow = false;
beforeAll(() => {
  savedActEnv = g.IS_REACT_ACT_ENVIRONMENT; g.IS_REACT_ACT_ENVIRONMENT = true;
  window.matchMedia = (() => ({ matches: narrow, addEventListener: () => undefined, removeEventListener: () => undefined })) as unknown as typeof window.matchMedia;
});
afterAll(() => { if (savedActEnv === undefined) delete g.IS_REACT_ACT_ENVIRONMENT; else g.IS_REACT_ACT_ENVIRONMENT = savedActEnv; });
beforeEach(() => { primer.confirm.mockClear(); primer.answer = true; narrow = false; });

function Panel() { return <UnsavedForm><input aria-label="name" /></UnsavedForm>; }
const Icon = () => <svg />;
const tabs = [{ key: 'a', label: 'A', icon: Icon as never, load: async () => ({ default: Panel }) }];

describe('Settings navigation', () => {
  function Policy() { return <span>{useReadOnly() ? 'Member policy' : 'Edit policy'}</span>; }
  const entries = [
    { ...tabs[0], key: 'account', label: 'Preferences' },
    { ...tabs[0], key: 'skills', label: 'Skills', group: 'resources' as const },
    { ...tabs[0], key: 'general', label: 'Site settings', group: 'site' as const, load: async () => ({ default: Policy }) },
  ];
  const admin = [{ ...tabs[0], key: 'sessions', label: 'Sessions' }];
  const mount = async (member: boolean, initialTab?: string) => {
    const el = document.body.appendChild(document.createElement('div'));
    const root = createRoot(el);
    const onTabChange = vi.fn();
    const render = async (initialTab?: string) => act(async () => root.render(
      <PanelDialog title="Settings" tabs={entries} adminTabs={member ? undefined : admin}
        readOnly={member} initialTab={initialTab} onTabChange={onTabChange} onClose={vi.fn()} />,
    ));
    await render(initialTab);
    const click = (selector: string) => act(async () => el.querySelector<HTMLElement>(selector)!.click());
    return { el, click, render, onTabChange, unmount: () => act(() => { root.unmount(); el.remove(); }) };
  };

  it('opens both desktop sections by default even when Preferences is selected', async () => {
    const d = await mount(false);
    const groups = d.el.querySelectorAll('nav details[open] .settings-nav-group');
    expect(Array.from(groups, group => group.textContent)).toEqual(['Resources', 'Administration']);
    expect(d.el.querySelector('[aria-current]')?.textContent).toBe('Preferences');
    d.unmount();
  });

  it('keeps personal preferences editable and site policies read-only for members', async () => {
    const d = await mount(true);
    expect(d.el.querySelector('[aria-current]')?.textContent).toBe('Preferences');
    expect(d.el.textContent).not.toMatch(/Read-only|Administration|Sessions/);
    await d.click('a[href$="=general"]');
    expect(d.el.textContent).toContain('Member policy');
    expect(d.el.textContent).not.toContain('Read-only');
    expect(d.onTabChange).toHaveBeenCalledWith('general');
    d.unmount();
  });

  it('selects existing deep links within both groups and keeps the first panel mounted', async () => {
    const d = await mount(false, 'skills');
    const first = d.el.querySelector('input')!;
    first.value = 'Unsaved';
    expect(d.el.querySelector('[data-subnav] [aria-current]')?.textContent).toBe('Skills');
    await d.render('general');
    expect(d.el.querySelector('[data-subnav] [aria-current]')?.textContent).toBe('Site settings');
    expect(d.el.textContent).toContain('Edit policy');
    expect(d.el.textContent).toContain('Sessions');
    await d.render('skills');
    expect(d.el.querySelector('.settings-panel:not([hidden]) input')).toBe(first);
    expect(first.value).toBe('Unsaved');
    d.unmount();
  });

  it('opens a directory on phones and returns to it without losing edits', async () => {
    narrow = true;
    const d = await mount(false);
    expect(d.el.querySelector('nav')!.hidden).toBe(false);
    expect(d.el.querySelector('.settings-content[hidden]')).toBeTruthy();
    await d.click('a[href$="=skills"]');
    expect(d.el.querySelector('nav')!.hidden).toBe(true);
    const first = d.el.querySelector<HTMLInputElement>('.settings-panel:not([hidden]) input')!;
    first.value = 'Draft';
    await d.click('.settings-back button');
    expect(d.el.querySelector('nav')!.hidden).toBe(false);
    await d.click('a[href$="=skills"]');
    expect(d.el.querySelector<HTMLInputElement>('.settings-panel:not([hidden]) input')!.value).toBe('Draft');
    d.unmount();
  });
});

async function open() {
  const onClose = vi.fn();
  const el = document.createElement('div');
  document.body.appendChild(el);
  const root = createRoot(el);
  await act(async () => root.render(<PanelDialog title="Settings" tabs={tabs} readOnly={false} onClose={onClose} />));
  // The tab's chunk resolves after a microtask.
  await act(async () => { await Promise.resolve(); });
  const gesture = (name: string) => act(async () => { (el.querySelector(`[data-gesture="${name}"]`) as HTMLButtonElement).click(); });
  const edit = () => act(async () => { el.querySelector('input')!.dispatchEvent(new Event('input', { bubbles: true })); });
  return { onClose, gesture, edit, unmount: () => act(async () => { root.unmount(); el.remove(); }) };
}

describe('PanelDialog unsaved guard', () => {
  it('closes a dialog without edits at once', async () => {
    const d = await open();
    await d.gesture('escape');
    expect(primer.confirm).not.toHaveBeenCalled();
    expect(d.onClose).toHaveBeenCalledTimes(1);
    await d.unmount();
  });

  it('asks before discarding an edited form on Escape and on the close button', async () => {
    const d = await open();
    await d.edit();
    primer.answer = false;
    await d.gesture('escape');
    await d.gesture('close-button');
    expect(primer.confirm).toHaveBeenCalledTimes(2);
    expect(d.onClose).not.toHaveBeenCalled();
    primer.answer = true;
    await d.gesture('escape');
    expect(d.onClose).toHaveBeenCalledTimes(1);
    await d.unmount();
  });
});

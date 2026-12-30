// @vitest-environment jsdom
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, useEffect, useState, type ComponentProps, type ReactNode, type RefObject } from 'react';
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
  const Dialog = ({ children, onClose, title, renderHeader, initialFocusRef, style, position }: {
    children: ReactNode; onClose: (g: string) => void; title: string;
    style?: ComponentProps<'div'>['style'];
    position?: { narrow?: string };
    renderHeader: (props: { dialogLabelId: string; title: string; onClose: (g: string) => void }) => ReactNode;
    initialFocusRef: RefObject<HTMLElement | null>;
  }) => {
    useEffect(() => { initialFocusRef.current?.focus(); }, [initialFocusRef]);
    return (
      <div role="dialog" aria-labelledby="settings-title" style={style} data-position-narrow={position?.narrow}>
        {renderHeader({ dialogLabelId: 'settings-title', title, onClose })}
        <button type="button" data-gesture="escape" onClick={() => onClose('escape')}>esc</button>
        {children}
      </div>
    );
  };
  Dialog.Header = (props: ComponentProps<'div'>) => <div {...props} />;
  Dialog.Title = (props: ComponentProps<'h1'>) => <h1 {...props} />;
  Dialog.CloseButton = ({ onClose }: { onClose: () => void }) =>
    <button type="button" data-gesture="close-button" onClick={onClose}>x</button>;
  Dialog.Body = ({ children }: { children: ReactNode }) => <div>{children}</div>;
  return {
    Dialog, NavList,
    IconButton: ({ onClick, 'aria-label': label }: ComponentProps<'button'>) =>
      <button type="button" aria-label={label} onClick={onClick} />,
    Button: ({ children, onClick, ref }: ComponentProps<'button'>) => <button ref={ref} onClick={onClick}>{children}</button>,
    Flash: ({ children }: { children: ReactNode }) => <div>{children}</div>,
    useConfirm: () => primer.confirm,
  };
});
import { UnsavedForm } from '@/components/UnsavedForm';
import { useReadOnly } from '@/lib/access';
import { readHash, type HashState } from '@/lib/route';
import { useHubNavigation } from '@/lib/useHubNavigation';
import { PanelDialog, type DialogTab } from './PanelDialog';

const g = globalThis as Record<string, unknown>;
let savedActEnv: unknown;
let narrow = false;
beforeAll(() => {
  savedActEnv = g.IS_REACT_ACT_ENVIRONMENT; g.IS_REACT_ACT_ENVIRONMENT = true;
  window.matchMedia = (() => ({ matches: narrow, addEventListener: () => undefined, removeEventListener: () => undefined })) as unknown as typeof window.matchMedia;
});
afterAll(() => { if (savedActEnv === undefined) delete g.IS_REACT_ACT_ENVIRONMENT; else g.IS_REACT_ACT_ENVIRONMENT = savedActEnv; });
beforeEach(() => { primer.confirm.mockClear(); primer.answer = true; narrow = false; });

function Settings(props: Omit<ComponentProps<typeof PanelDialog>, 'edits'>) {
  const [restored, setRestored] = useState<HashState>();
  const route = restored ?? { ...readHash(), settings: props.activeTab ?? '' };
  const { settingsEdits, navigate } = useHubNavigation(route, vi.fn(), setRestored);
  if (route.settings === null) return null;
  return <PanelDialog {...props} activeTab={route.settings || undefined} edits={settingsEdits}
    onClose={() => navigate(route.hub, props.onClose, null)} />;
}

function Panel() { return <UnsavedForm><input aria-label="name" readOnly={useReadOnly()} /></UnsavedForm>; }
const Icon = () => <svg />;
const tabs = [{ key: 'providers', label: 'Providers', icon: Icon as never, load: async () => ({ default: Panel }) }];

describe('Settings navigation', () => {
  function Preferences() { return <><h2>Preferences</h2><Panel /></>; }
  function Skills() { return <><h2>Skills</h2><Panel /></>; }
  function Policy() { return <span>{useReadOnly() ? 'Member policy' : 'Edit policy'}</span>; }
  const entries = [
    { ...tabs[0], key: 'account', label: 'Preferences', load: async () => ({ default: Preferences }) },
    { ...tabs[0], key: 'skills', label: 'Skills', group: 'resources' as const, load: async () => ({ default: Skills }) },
    { ...tabs[0], key: 'general', label: 'Server settings', group: 'server' as const, load: async () => ({ default: Policy }) },
  ];
  const admin = [{ ...tabs[0], key: 'sessions', label: 'Sessions' }];
  const mount = async (member: boolean, initialTab?: string, focusPanelOnOpen = false, available: DialogTab[] = entries) => {
    const el = document.body.appendChild(document.createElement('div'));
    const root = createRoot(el);
    const show = (activeTab?: string) => root.render(
      <Settings title="Settings" tabs={available} adminTabs={member ? undefined : admin} focusPanelOnOpen={focusPanelOnOpen}
        readOnly={member} activeTab={activeTab} onTabChange={onTabChange} onClose={vi.fn()} />,
    );
    const onTabChange = vi.fn(show);
    const render = (tab?: string) => act(async () => show(tab));
    await render(initialTab);
    const click = (selector: string) => act(async () => el.querySelector<HTMLElement>(selector)!.click());
    return { el, click, render, onTabChange, unmount: () => act(() => { root.unmount(); el.remove(); }) };
  };

  it('caps the shared desktop dialog while leaving phone sizing to Primer', async () => {
    const desktop = await mount(false, 'skills');
    const dialog = desktop.el.querySelector<HTMLElement>('[role="dialog"]')!;
    expect(dialog.style.width).toContain('1120px');
    await desktop.render('general');
    expect(desktop.el.querySelector('[role="dialog"]')).toBe(dialog);
    desktop.unmount();

    narrow = true;
    const phone = await mount(false, 'skills');
    const mobile = phone.el.querySelector<HTMLElement>('[role="dialog"]')!;
    expect(mobile.dataset.positionNarrow).toBe('fullscreen');
    expect(mobile.style.width).toBe('');
    expect(mobile.style.height).toBe('');
    expect(phone.el.querySelector('[aria-label="Expand settings"]')).toBeNull();
    phone.unmount();
  });

  it('expands in place and keeps the same title, controls and drafts across sections', async () => {
    const d = await mount(false, 'skills');
    const dialog = d.el.querySelector<HTMLElement>('[role="dialog"]')!;
    const title = dialog.querySelector('h1')!;
    const panel = dialog.querySelector<HTMLElement>('.settings-panel')!;
    const input = panel.querySelector('input')!;
    const expand = dialog.querySelector<HTMLButtonElement>('[aria-label="Expand settings"]')!;
    expect(title.id).toBe(dialog.getAttribute('aria-labelledby'));
    expect(expand.nextElementSibling).toBe(dialog.querySelector('[data-gesture="close-button"]'));
    panel.scrollTop = 120;
    input.value = 'draft';
    await act(async () => { input.dispatchEvent(new Event('input', { bubbles: true })); });
    expand.focus();
    await d.click('[aria-label="Expand settings"]');
    expect(document.activeElement).toBe(expand);
    expect(dialog.style.width).toBe('100dvw');
    expect(dialog.style.height).toBe('100dvh');
    expect(dialog.style.maxWidth).toBe('none');
    expect(dialog.style.maxHeight).toBe('none');
    expect(dialog.style.boxShadow).toBe('none');
    expect(d.onTabChange).not.toHaveBeenCalled();
    await d.click('a[href$="=general"]');
    expect(dialog.querySelector('[aria-label="Restore settings"]')).toBe(expand);
    await d.click('a[href$="=skills"]');
    await d.click('[aria-label="Restore settings"]');
    expect(dialog.style.width).toContain('1120px');
    expect(dialog.style.maxWidth).toBe('');
    expect(dialog.style.maxHeight).toBe('');
    expect(dialog.style.boxShadow).toBe('');
    expect(dialog.querySelector('h1')).toBe(title);
    expect(dialog.querySelector('.settings-panel:not([hidden]) input')).toBe(input);
    expect(input.value).toBe('draft');
    expect(panel.scrollTop).toBe(120);
    expect(primer.confirm).not.toHaveBeenCalled();
    d.unmount();
  });

  it('guards closing an expanded dialog and resets its size on reopening', async () => {
    const d = await mount(false, 'skills');
    await d.click('[aria-label="Expand settings"]');
    await act(async () => { d.el.querySelector('input')!.dispatchEvent(new Event('input', { bubbles: true })); });
    primer.answer = false;
    await d.click('[data-gesture="close-button"]');
    await d.click('[data-gesture="escape"]');
    await act(async () => {
      d.el.querySelector('[aria-label="Restore settings"]')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
    });
    expect(primer.confirm).toHaveBeenCalledTimes(3);
    expect(d.el.querySelector('[aria-label="Restore settings"]')).toBeTruthy();
    d.unmount();
    const next = await mount(false, 'skills');
    expect(next.el.querySelector('[aria-label="Expand settings"]')).toBeTruthy();
    next.unmount();
  });

  it('focuses Settings when opened by a control, even with a preselected page', async () => {
    const d = await mount(false, 'skills');
    expect(document.activeElement).toBe(d.el.querySelector('h1[tabindex="-1"]'));
    expect(d.el.querySelector('h2')?.textContent).toBe('Skills');
    d.unmount();
  });

  it.each([false, true])('focuses the linked page heading once (narrow=%s)', async isNarrow => {
    narrow = isNarrow;
    const d = await mount(false, 'skills', true);
    expect(document.activeElement).toBe(d.el.querySelector('h2[tabindex="-1"]'));
    expect(document.activeElement?.textContent).toBe('Skills');
    const close = d.el.querySelector<HTMLButtonElement>('[data-gesture="close-button"]')!;
    close.focus();
    await d.render('account');
    expect(document.activeElement).toBe(close);
    d.unmount();
  });

  it('focuses Preferences for a bare settings URL, or Settings for the phone directory', async () => {
    const desktop = await mount(false, undefined, true);
    expect(document.activeElement?.textContent).toBe('Preferences');
    desktop.unmount();
    narrow = true;
    const phone = await mount(false, undefined, true);
    expect(document.activeElement).toBe(phone.el.querySelector('h1'));
    phone.unmount();
  });

  it.each([false, true])('waits for a delayed heading without stealing focus (moved=%s)', async moved => {
    let finish!: () => void;
    function DelayedPanel() {
      const [ready, setReady] = useState(false);
      useEffect(() => { finish = () => setReady(true); }, []);
      return ready ? <Skills /> : <span>Loading</span>;
    }
    const delayed = { ...entries[1], load: async () => ({ default: DelayedPanel }) };
    const d = await mount(false, 'skills', true, [delayed]);
    expect(document.activeElement).toBe(d.el.querySelector('h1'));
    const close = d.el.querySelector<HTMLButtonElement>('[data-gesture="close-button"]')!;
    if (moved) close.focus();
    await act(async () => { finish(); });
    expect(d.el.querySelector('h2')?.textContent).toBe('Skills');
    expect(document.activeElement).toBe(moved ? close : d.el.querySelector('h2'));
    d.unmount();
  });

  it('opens both desktop sections by default even when Preferences is selected', async () => {
    const d = await mount(false);
    const groups = d.el.querySelectorAll('nav details[open] .settings-nav-group');
    expect(Array.from(groups, group => group.textContent)).toEqual(['Resources', 'Administration']);
    expect(d.el.querySelector('[aria-current]')?.textContent).toBe('Preferences');
    d.unmount();
  });

  it.each([false, true])('explains the member fallback and keeps server policies read-only (narrow=%s)', async phone => {
    narrow = phone;
    const d = await mount(true, 'sessions', true);
    expect(d.el.querySelector('[aria-current]')?.textContent).toBe('Preferences');
    expect(d.el.textContent).toContain('administrator');
    expect(d.el.querySelector('input')?.readOnly).toBe(false);
    expect(d.el.textContent).not.toMatch(/Read-only|Administration|Sessions/);
    await d.click('a[href$="=general"]');
    expect(d.el.querySelector('[aria-current]')?.textContent).toBe('Server settings');
    expect(d.el.textContent).toContain('Member policy');
    expect(d.el.textContent).not.toContain('administrator');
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
    expect(d.el.querySelector('[data-subnav] [aria-current]')?.textContent).toBe('Server settings');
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
    expect(d.onTabChange).toHaveBeenLastCalledWith(undefined);
    expect(d.el.querySelector('nav')!.hidden).toBe(false);
    expect(d.el.querySelector('nav [aria-current]')?.textContent).toBe('Skills');
    await d.click('a[href$="=skills"]');
    expect(d.el.querySelector<HTMLInputElement>('.settings-panel:not([hidden]) input')!.value).toBe('Draft');
    d.unmount();
  });

  it('follows a bare Settings link while a phone section is open', async () => {
    narrow = true;
    const d = await mount(false, 'skills', true);
    const first = d.el.querySelector('input')!;
    await d.render(undefined);
    expect(d.el.querySelector('nav')!.hidden).toBe(false);
    expect(d.el.querySelector('.settings-back')).toBeNull();
    await d.render('skills');
    expect(d.el.querySelector('nav')!.hidden).toBe(true);
    expect(d.el.querySelector('.settings-panel:not([hidden]) input')).toBe(first);
    expect(d.onTabChange).not.toHaveBeenCalled();
    d.unmount();
  });

  it('shows Preferences for a bare Settings link on desktop without losing another section', async () => {
    const d = await mount(false, 'skills', true);
    const input = d.el.querySelector('input');
    await d.render(undefined);
    expect(d.el.querySelector('nav [aria-current]')?.textContent).toBe('Preferences');
    await d.render('skills');
    expect(d.el.querySelector('.settings-panel:not([hidden]) input')).toBe(input);
    d.unmount();
  });
});

async function open(activeTab?: string) {
  const onClose = vi.fn();
  const el = document.createElement('div');
  document.body.appendChild(el);
  const root = createRoot(el);
  await act(async () => root.render(<Settings title="Settings" tabs={tabs} activeTab={activeTab} readOnly={false} onTabChange={vi.fn()} onClose={onClose} />));
  // The tab's chunk resolves after a microtask.
  await act(async () => { await Promise.resolve(); });
  const gesture = (name: string) => act(async () => { (el.querySelector(`[data-gesture="${name}"]`) as HTMLButtonElement).click(); });
  const edit = () => act(async () => { el.querySelector('input')!.dispatchEvent(new Event('input', { bubbles: true })); });
  return { el, onClose, gesture, edit, unmount: () => act(async () => { root.unmount(); el.remove(); }) };
}

describe('PanelDialog unsaved guard', () => {
  it('keeps a draft and the full session URL when Back is canceled, then allows Back and Forward', async () => {
    const session = '#/session/s/traces/run';
    const settings = session + '?settings=providers';
    history.replaceState(null, '', session);
    history.pushState(null, '', settings);
    const d = await open('providers');
    const step = (direction: 'back' | 'forward') => act(async () => {
      const changed = new Promise(resolve => window.addEventListener('hashchange', resolve, { once: true }));
      history[direction]();
      await changed;
    });
    try {
      const input = d.el.querySelector('input')!;
      input.value = 'My provider';
      await d.edit();
      primer.answer = false;
      await step('back');
      expect(primer.confirm).toHaveBeenCalledOnce();
      expect(location.hash).toBe(settings);
      expect(d.el.querySelector('input')).toBe(input);
      expect(input.value).toBe('My provider');

      primer.answer = true;
      await step('back');
      expect(primer.confirm).toHaveBeenCalledTimes(2);
      expect(location.hash).toBe(session);
      expect(d.el.querySelector('input')).toBeNull();
      await step('forward');
      expect(location.hash).toBe(settings);
      expect(d.el.querySelector('input')?.value).toBe('');
      await step('back');
      expect(primer.confirm).toHaveBeenCalledTimes(2);
    } finally {
      await d.unmount();
      history.replaceState(null, '', '/');
    }
  });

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

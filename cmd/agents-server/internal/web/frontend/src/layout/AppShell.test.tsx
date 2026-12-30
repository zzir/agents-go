// @vitest-environment jsdom
import { act, useState, type ComponentProps } from 'react';
import { createRoot } from 'react-dom/client';
import type { FocusTrapHookSettings } from '@primer/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { UserMenu } from './UserMenu';
import { AppShell } from './AppShell';

const primer = vi.hoisted(() => ({
  useFocusTrap: vi.fn<(settings: FocusTrapHookSettings) => void>(),
  useOnEscapePress: vi.fn<(handler: (e: KeyboardEvent) => void) => void>(),
}));
vi.mock('@primer/react/experimental', () => ({
  KeybindingHint: ({ keys }: { keys: string }) => <kbd>{keys}</kbd>,
}));
vi.mock('@primer/react', () => ({
  ...primer,
  Button: ({ variant, leadingVisual: Icon, ...props }: ComponentProps<'button'> & { variant: string; leadingVisual?: React.ElementType }) =>
    <button data-variant={variant} {...props}>{Icon && <Icon />}{props.children}</button>,
  IconButton: ({ 'aria-label': label, 'aria-expanded': expanded, 'aria-controls': controls, description, onClick, ref }: ComponentProps<'button'> & { description?: string }) =>
    <button aria-label={label} aria-expanded={expanded} aria-controls={controls} data-description={description} onClick={onClick} ref={ref} />,
}));
vi.mock('./UserMenu', () => ({ UserMenu: ({ hubs }: ComponentProps<typeof UserMenu>) =>
  <button aria-label="Account menu" data-hub={hubs?.active} data-count={hubs?.notice.count} /> }));

let role = 'member';
vi.mock('@/lib/me', () => ({ useMe: () => ({ me: { role } }) }));
vi.mock('@/lib/hooks', async importOriginal => ({
  ...await importOriginal<typeof import('@/lib/hooks')>(),
  useApi: () => ({ data: { disconnected: 1 } }),
}));

const host = document.createElement('div');
let root: ReturnType<typeof createRoot>;
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  localStorage.clear();
  vi.clearAllMocks();
  vi.unstubAllGlobals();
});

function mount(narrow: boolean, admin: boolean, waitingCount = 0) {
  vi.stubGlobal('matchMedia', () => ({ matches: narrow, addEventListener() {}, removeEventListener() {} }));
  role = admin ? 'admin' : 'member';
  const onOpenIM = vi.fn();
  const onOpenHub = vi.fn();
  const onNewSession = vi.fn();
  const onSidebarSearch = vi.fn();
  const onCommands = vi.fn();
  function Shell({ waiting }: { waiting: number }) {
    const [open, setOpen] = useState(false);
    return (
      <AppShell mobileTitle="Session" onSettingsOpen={vi.fn()} sidebarPane={toggle => <>{toggle}<input /></>}
        waitingCount={waiting} onCommands={onCommands} onSidebarSearch={onSidebarSearch}
        onNewSession={onNewSession} onOpenHub={onOpenHub} activeHub="workflows" onOpenIM={onOpenIM}
        sidebarOpen={open} onSidebarToggle={setOpen}>
        Chat
      </AppShell>
    );
  }
  const render = (waiting: number) => act(() => root.render(<Shell waiting={waiting} />));
  render(waitingCount);
  return { onOpenIM, onOpenHub, onNewSession, onSidebarSearch, onCommands, render };
}

const labels = (area: string) => Array.from(host.querySelectorAll(area + ' button'), el => el.getAttribute('aria-label'));
const button = (label: string) => host.querySelector<HTMLButtonElement>(`[aria-label="${label}"]`)!;
const click = (label: string) => act(() => button(label).click());

it('renders the styled shortcut before the command palette has ever opened', () => {
  const { onCommands } = mount(false, false);
  const trigger = button('Command palette');
  expect(trigger.dataset.variant).toBe('invisible');
  expect(trigger.querySelector('svg')).toBeNull();
  expect(trigger.querySelector('kbd')?.textContent).toBe('Mod+k');
  expect(trigger.getAttribute('aria-keyshortcuts')).toBe('Control+k Meta+k');
  expect(trigger.getAttribute('aria-haspopup')).toBe('dialog');
  click('Command palette');
  expect(onCommands).toHaveBeenCalledOnce();
});

it.each([true, false])('moves hub shortcuts out of the account menu only on the rail (admin %s)', admin => {
  localStorage.setItem('paneWidth', '260');
  const { onOpenIM, onOpenHub, onNewSession } = mount(false, admin);
  const hubs = ['Workflows', 'IM'];
  const list = host.querySelector('input');
  expect(button('Workflows')).toBeNull();
  expect(button('IM')).toBeNull();
  expect(button('Account menu').dataset.hub).toBe('workflows');
  expect(button('Account menu').dataset.count).toBe(admin ? '1' : undefined);
  expect(labels('.sidebar-footer')).toEqual(['Account menu', 'Command palette']);
  const handle = host.querySelector<HTMLElement>('[role="slider"]')!;
  handle.focus();
  act(() => {
    handle.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }));
  });
  expect(document.activeElement).toBe(handle);
  expect(host.querySelector('.sidebar-footer')).toBeNull();
  expect(button('Account menu').dataset.hub).toBeUndefined();
  expect(labels('.sidebar-rail-account')).toEqual(['Account menu']);
  expect(labels('.sidebar-rail')).toEqual(['Expand sidebar', 'Search', 'New', ...hubs, 'Account menu']);
  expect(labels('.sidebar-rail-foot')).toEqual([...hubs, 'Account menu']);
  click('IM');
  click('Workflows');
  click('New');
  expect(onOpenHub).toHaveBeenCalledOnce();
  expect(onOpenIM).toHaveBeenCalledOnce();
  expect(host.querySelector('.im-count') !== null).toBe(admin);
  expect(onNewSession).toHaveBeenCalledOnce();
  click('Expand sidebar');
  expect(host.querySelector('input')).toBe(list);
  expect(button('Workflows')).toBeNull();
  expect(button('IM')).toBeNull();
  expect(button('Account menu').dataset.hub).toBe('workflows');
  expect(button('Account menu').dataset.count).toBe(admin ? '1' : undefined);
  expect(labels('.sidebar-footer')).toEqual(['Account menu', 'Command palette']);
});

it('passes focus between the desktop toggles and preserves the mounted list and chosen width', () => {
  localStorage.setItem('paneWidth', '350');
  const { render } = mount(false, true, 2);
  const input = host.querySelector('input')!;
  input.value = 'draft';
  const pane = host.querySelector<HTMLElement>('.app-sidebar-pane')!;
  const container = host.querySelector('.sidebar-container')!;
  button('Collapse sidebar').focus();
  click('Collapse sidebar');
  const expand = button('Expand sidebar');
  expect(document.activeElement).toBe(expand);
  expect(expand.getAttribute('aria-controls')).toBe(container.id);
  expect(expand.getAttribute('aria-expanded')).toBe('false');
  expect(pane.style.width).toBe('48px');
  expect(expand.dataset.description).toContain('2 sessions awaiting approval');
  expect(host.querySelector('.sidebar-rail-waiting')).not.toBeNull();
  render(0);
  expect(expand.dataset.description).toBeUndefined();
  expect(host.querySelector('.sidebar-rail-waiting')).toBeNull();
  expect(document.activeElement).toBe(expand);
  click('Expand sidebar');
  expect(document.activeElement).toBe(button('Collapse sidebar'));
  expect(button('Collapse sidebar').getAttribute('aria-expanded')).toBe('true');
  expect(pane.style.width).toBe('350px');
  expect(host.querySelector('input')).toBe(input);
  expect(input.value).toBe('draft');
});

it('searching from the rail expands and delegates focus to the search field', () => {
  localStorage.setItem('paneWidthCollapsed', '1');
  const { onSidebarSearch } = mount(false, false);
  const search = host.querySelector('input')!;
  onSidebarSearch.mockImplementation(() => search.focus());
  const frame = vi.fn<typeof requestAnimationFrame>();
  vi.stubGlobal('requestAnimationFrame', frame);
  click('Search');
  expect(host.querySelector('.sidebar-rail')).toBeNull();
  act(() => frame.mock.calls[0][0](0));
  expect(document.activeElement).toBe(search);
});

it.each([true, false])('puts both destinations in the phone account menu even after collapsing the desktop sidebar (admin %s)', admin => {
  localStorage.setItem('paneWidthCollapsed', '1');
  const { onCommands } = mount(true, admin);
  click('Command palette');
  expect(onCommands).toHaveBeenCalledOnce();
  expect(button('Account menu').dataset.hub).toBe('workflows');
  expect(button('Account menu').dataset.count).toBe(admin ? '1' : undefined);
  expect(labels('.mobile-header-actions')).toEqual(['Command palette', 'Account menu']);
  expect(host.querySelector('.sidebar-rail, .sidebar-footer')).toBeNull();
  expect(button('Collapse sidebar')).toBeNull();
});

it('keeps a close action inside the modal drawer and restores the opener for every dismissal', () => {
  mount(true, true);
  const opener = button('Open sidebar');
  const pane = host.querySelector('.app-sidebar-pane')!;
  const trap = () => primer.useFocusTrap.mock.lastCall![0];
  expect(trap().disabled).toBe(true);
  expect(trap().returnFocusRef).toBeUndefined();
  expect(pane.hasAttribute('inert')).toBe(true);
  for (const close of ['button', 'Escape', 'backdrop']) {
    click('Open sidebar');
    expect(pane.getAttribute('aria-modal')).toBe('true');
    expect(pane.hasAttribute('inert')).toBe(false);
    expect(host.querySelectorAll('.mobile-header[inert], main[inert]')).toHaveLength(2);
    expect(trap().disabled).toBe(false);
    expect(trap().containerRef?.current).toBe(pane);
    expect(trap().returnFocusRef?.current).toBe(opener);
    expect(pane.querySelector('button')).toBe(button('Close sidebar'));
    act(() => {
      if (close === 'button') button('Close sidebar').click();
      else if (close === 'Escape') primer.useOnEscapePress.mock.lastCall![0](new KeyboardEvent('keydown', { key: 'Escape' }));
      else host.querySelector<HTMLElement>('.sidebar-backdrop')!.click();
    });
    expect(trap().disabled).toBe(true);
    expect(pane.hasAttribute('inert')).toBe(true);
    expect(host.querySelector('.mobile-header[inert], main[inert]')).toBeNull();
  }
});

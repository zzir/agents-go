// @vitest-environment jsdom
import { act, type ComponentProps } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { AppShell } from './AppShell';

vi.mock('@primer/react', () => ({
  IconButton: ({ 'aria-label': label, onClick, ref }: ComponentProps<'button'>) =>
    <button aria-label={label} onClick={onClick} ref={ref} />,
  useOnEscapePress: () => {},
}));
vi.mock('./UserMenu', () => ({ UserMenu: () => <button aria-label="Account menu" /> }));

const host = document.createElement('div');
let root: ReturnType<typeof createRoot>;
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  localStorage.clear();
  vi.unstubAllGlobals();
});

function mount(narrow: boolean, admin: boolean) {
  vi.stubGlobal('matchMedia', () => ({ matches: narrow, addEventListener() {}, removeEventListener() {} }));
  const onOpenHub = vi.fn();
  const onNewSession = vi.fn();
  act(() => root.render(
    <AppShell mobileTitle="Session" onSettingsOpen={vi.fn()} sidebarPane={<input />} onSidebarSearch={vi.fn()}
      onNewSession={onNewSession} onOpenHub={onOpenHub} imEntry={admin && <button aria-label="IM" />}
      sidebarOpen={false} onSidebarToggle={vi.fn()}>
      Chat
    </AppShell>,
  ));
  return { onOpenHub, onNewSession };
}

const labels = (area: string) => Array.from(host.querySelectorAll(area + ' button'), el => el.getAttribute('aria-label'));
const click = (label: string) => act(() => host.querySelector<HTMLButtonElement>(`[aria-label="${label}"]`)!.click());

it.each([true, false])('groups desktop hubs at the bottom across collapse and expand (admin %s)', admin => {
  localStorage.setItem('paneWidth', '260');
  const { onOpenHub, onNewSession } = mount(false, admin);
  const hubs = admin ? ['Workflows', 'IM'] : ['Workflows'];
  const list = host.querySelector('input');
  expect(labels('.sidebar-footer')).toEqual(['Account menu', ...hubs]);
  click('Workflows');
  act(() => {
    host.querySelector('[role="slider"]')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }));
  });
  expect(host.querySelector('.sidebar-footer')).toBeNull();
  expect(labels('.sidebar-rail')).toEqual(['Expand sidebar', 'Search', 'New', ...hubs, 'Account menu']);
  expect(labels('.sidebar-rail-foot')).toEqual([...hubs, 'Account menu']);
  click('Workflows');
  click('New');
  expect(onOpenHub).toHaveBeenCalledTimes(2);
  expect(onNewSession).toHaveBeenCalledOnce();
  click('Expand sidebar');
  expect(host.querySelector('input')).toBe(list);
  expect(labels('.sidebar-footer')).toEqual(['Account menu', ...hubs]);
});

it('keeps IM in the phone header even when the desktop rail was collapsed', () => {
  localStorage.setItem('paneWidthCollapsed', '1');
  mount(true, true);
  expect(labels('.mobile-header-actions')).toEqual(['IM', 'Account menu']);
  expect(host.querySelector('.sidebar-rail, .sidebar-footer')).toBeNull();
});

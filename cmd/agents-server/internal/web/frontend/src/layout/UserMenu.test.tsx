// @vitest-environment jsdom
import { act, type ComponentProps, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { loadNotifyPref, saveNotifyPref } from '@/lib/attention';
import { MeContext } from '@/lib/me';
import { UserMenu } from './UserMenu';

// Keep the account state real. Primer's CSS needs a browser.
vi.mock('@primer/react', () => {
  const Pass = ({ children }: { children?: ReactNode }) => <>{children}</>;
  const Item = ({ children, onSelect, disabled, 'aria-current': current }: { children: ReactNode; onSelect: () => void; disabled?: boolean; 'aria-current'?: string }) =>
    <button aria-current={current === 'page' ? current : undefined} disabled={disabled} onClick={onSelect}>{children}</button>;
  return {
    FocusKeys: {},
    AnchoredOverlay: ({ renderAnchor, open, onOpen, onClose, children }: {
      renderAnchor: (props: object) => ReactNode; open: boolean; onOpen: () => void; onClose: () => void; children: ReactNode;
    }) => <>{renderAnchor({ onClick: open ? onClose : onOpen })}{open && <div role="dialog">{children}</div>}</>,
    ActionList: Object.assign(Pass, { Divider: () => <hr />, LeadingVisual: Pass, TrailingVisual: Pass, Description: Pass, Item }),
  };
});

const settings = vi.fn();
const el = document.createElement('div');
let root: ReturnType<typeof createRoot>;

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  localStorage.clear();
  root = createRoot(el);
});
afterEach(() => {
  act(() => root.unmount());
  vi.unstubAllGlobals();
});

function mount(compact = false, hubs?: ComponentProps<typeof UserMenu>['hubs']) {
  const account = { me: { role: 'member', id: 'me', name: 'Local', email: 'user@example.org' }, loading: false, error: false, reload: vi.fn() };
  act(() => root.render(
    <MeContext value={account}><UserMenu hubs={hubs} compact={compact} onSettingsOpen={settings} /></MeContext>,
  ));
  return el.querySelector<HTMLButtonElement>('[aria-label="Account menu"]')!;
}
const action = (name: string) => [...el.querySelectorAll('button')].find(b =>
  [...b.childNodes].some(child => child.nodeType === Node.TEXT_NODE && child.textContent === name))!;

describe('UserMenu', () => {
  it.each([
    ['workflows', false], ['im', false], ['workflows', true], ['im', true],
  ] as const)('marks %s and opens both destinations from the account menu (compact %s)', (active, compact) => {
    const onWorkflows = vi.fn();
    const onIM = vi.fn();
    const anchor = mount(compact, { active, onWorkflows, onIM, notice: { info: '2 awaiting approval', count: 2 } });
    expect(anchor.querySelector('.user-menu-dot') !== null).toBe(!compact);
    expect(anchor.querySelector('.user-menu-chevron') !== null).toBe(!compact);
    expect(anchor.querySelector('.user-menu-name')?.textContent).toBe(compact ? undefined : 'Local');
    expect(anchor.querySelector('.user-menu-avatar .im-count')?.textContent).toBe(compact ? '2' : undefined);
    expect(anchor.getAttribute('aria-description')).toContain('2 awaiting approval');
    expect(el.querySelector('.user-menu-count')).toBeNull();
    act(() => anchor.click());
    const menu = el.querySelector('[role="dialog"]')!;
    expect(menu.textContent).not.toMatch(/Local|user@example\.org/);
    expect(menu.firstElementChild).toBe(action('Workflows'));
    expect(el.querySelector('.user-menu-count')?.textContent).toBe('2');
    expect(el.querySelector('[aria-current="page"]')).toBe(action(active === 'im' ? 'IM' : 'Workflows'));
    act(() => action('Workflows').click());
    expect(onWorkflows).toHaveBeenCalledOnce();
    expect(el.querySelector('[role="dialog"]')).toBeNull();
    act(() => anchor.click());
    act(() => action('IM').click());
    expect(onIM).toHaveBeenCalledOnce();
    expect(el.querySelector('[role="dialog"]')).toBeNull();
  });

  it.each([true, false])('keeps IM without a badge when there is no notice (compact %s)', compact => {
    const anchor = mount(compact, { active: null, onWorkflows: vi.fn(), onIM: vi.fn(), notice: {} });
    expect(anchor.querySelector('.user-menu-dot, .im-count')).toBeNull();
    act(() => anchor.click());
    expect(action('IM')).toBeDefined();
    expect(el.querySelector('[aria-current], .user-menu-count')).toBeNull();
  });

  it('opens Settings without duplicating its theme controls', () => {
    const anchor = mount();
    act(() => anchor.click());
    expect(el.querySelector('[role="dialog"]')!.textContent).not.toMatch(/Theme|Light|Dark|System/);
    act(() => action('Settings').click());
    expect(settings).toHaveBeenCalledOnce();
    expect(el.querySelector('[role="dialog"]')).toBeNull();
  });

  it('keeps settings, notifications and sign out in the desktop rail menu', () => {
    vi.stubGlobal('isSecureContext', true);
    vi.stubGlobal('Notification', { permission: 'granted' });
    const anchor = mount(true);
    expect(anchor.textContent).not.toContain('Local');
    act(() => anchor.click());
    expect(el.querySelector('[role="dialog"]')!.textContent).not.toContain('Theme');
    expect(el.querySelector('[role="dialog"]')!.firstElementChild).toBe(action('Settings'));
    expect(action('Workflows')).toBeUndefined();
    expect(action('IM')).toBeUndefined();
    expect(anchor.querySelector('.user-menu-chevron, .user-menu-dot')).toBeNull();
    act(() => action('Desktop notifications').click());
    expect(el.querySelector('[role="dialog"]')).toBeNull();
    act(() => anchor.click());
    expect(action('Notifications on')).toBeDefined();
    expect(action('Sign out')).toBeDefined();
  });

  it('asks only on demand and stays off when the browser denies permission', async () => {
    const requestPermission = vi.fn(async () => 'denied');
    vi.stubGlobal('isSecureContext', true);
    vi.stubGlobal('Notification', { permission: 'default', requestPermission });
    const anchor = mount();
    act(() => anchor.click());
    expect(requestPermission).not.toHaveBeenCalled();
    await act(async () => action('Desktop notifications').click());
    expect(requestPermission).toHaveBeenCalledOnce();
    expect(loadNotifyPref()).toBe(false);
    act(() => anchor.click());
    expect(action('Desktop notifications')).toBeDefined();
  });

  it('tracks changes made in Preferences and in another tab while the menu is open', () => {
    vi.stubGlobal('isSecureContext', true);
    vi.stubGlobal('Notification', { permission: 'granted' });
    const anchor = mount();
    act(() => anchor.click());
    act(() => saveNotifyPref(true));
    expect(action('Notifications on')).toBeDefined();
    act(() => {
      localStorage.removeItem('attention.notify');
      window.dispatchEvent(new StorageEvent('storage', { key: 'attention.notify' }));
    });
    expect(action('Desktop notifications')).toBeDefined();
  });
});

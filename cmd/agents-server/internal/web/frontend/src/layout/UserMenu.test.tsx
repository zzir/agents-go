// @vitest-environment jsdom
import { act, Children, isValidElement, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { loadNotifyPref, saveNotifyPref } from '@/lib/attention';
import { MeContext } from '@/lib/me';
import { ThemeProvider } from '@/theme/ThemeProvider';
import { UserMenu } from './UserMenu';

// Keep the theme provider and account state real. Primer's CSS needs a browser.
vi.mock('@primer/react', () => {
  const Pass = ({ children }: { children?: ReactNode }) => <>{children}</>;
  const Item = ({ children, onSelect, disabled }: { children: ReactNode; onSelect: () => void; disabled?: boolean }) =>
    <button disabled={disabled} onClick={onSelect}>{children}</button>;
  return {
    ThemeProvider: Pass, BaseStyles: Pass, FocusKeys: {},
    AnchoredOverlay: ({ renderAnchor, open, onOpen, onClose, children }: {
      renderAnchor: (props: object) => ReactNode; open: boolean; onOpen: () => void; onClose: () => void; children: ReactNode;
    }) => <>{renderAnchor({ onClick: open ? onClose : onOpen })}{open && <div role="dialog">{children}</div>}</>,
    ActionList: Object.assign(Pass, { Group: Pass, GroupHeading: Pass, Divider: Pass, LeadingVisual: Pass, Description: Pass, Item }),
    SegmentedControl: Object.assign(({ children, onChange }: { children: ReactNode; onChange: (i: number) => void }) =>
      Children.map(children, (child, i) => {
        const props = isValidElement<{ selected: boolean; children: string }>(child) ? child.props : null;
        return <button aria-current={props?.selected} onClick={() => onChange(i)}>{props?.children}</button>;
      }), { Button: Pass }),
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

function mount(compact = false) {
  const account = { me: { id: 'me', name: 'Local' }, loading: false, error: false, reload: vi.fn() };
  act(() => root.render(
    <ThemeProvider>
      <MeContext value={account}><UserMenu compact={compact} onSettingsOpen={settings} /></MeContext>
    </ThemeProvider>,
  ));
  return el.querySelector<HTMLButtonElement>('[aria-label="Account menu"]')!;
}
const action = (name: string) => [...el.querySelectorAll('button')].find(b => b.textContent === name)!;

describe('UserMenu', () => {
  it('keeps theme changes open, remembers the choice and closes for Settings', () => {
    const anchor = mount();
    act(() => anchor.click());
    expect(action('System').getAttribute('aria-current')).toBe('true');
    for (const label of ['Dark', 'System', 'Light']) {
      act(() => action(label).click());
      expect(localStorage.getItem('theme')).toBe(label.toLowerCase());
      expect(el.querySelector('[aria-current="true"]')?.textContent).toBe(label);
    }
    act(() => action('Settings').click());
    expect(settings).toHaveBeenCalledOnce();
    expect(el.querySelector('[role="dialog"]')).toBeNull();
    act(() => anchor.click());
    expect(action('Light').getAttribute('aria-current')).toBe('true');
  });

  it('offers the same theme choice beside the compact account actions', () => {
    vi.stubGlobal('isSecureContext', true);
    vi.stubGlobal('Notification', { permission: 'granted' });
    localStorage.setItem('theme', 'dark');
    const anchor = mount(true);
    expect(anchor.textContent).not.toContain('Local');
    act(() => anchor.click());
    expect(action('Dark').getAttribute('aria-current')).toBe('true');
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

import { useState } from 'react';
import { ActionList, AnchoredOverlay, FocusKeys, SegmentedControl } from '@primer/react';
import { BellIcon, BellSlashIcon, DeviceDesktopIcon, GearIcon, MoonIcon, SignOutIcon, SunIcon, SyncIcon } from '@primer/octicons-react';
import { UserAvatar, displayName } from '@/components/UserAvatar';
import { logout } from '@/lib/api';
import { loadNotifyPref, notifyUnavailable, saveNotifyPref } from '@/lib/attention';
import { useMe } from '@/lib/me';
import { toast } from '@/lib/toast';
import { useTheme } from '@/theme/ThemeProvider';
import './user-menu.css';

const MODES = [
  ['light', 'Light', SunIcon],
  ['dark', 'Dark', MoonIcon],
  ['system', 'System', DeviceDesktopIcon],
] as const;

interface UserMenuProps {
  onSettingsOpen: () => void;
  // Avatar only (the narrow header and the rail); the sidebar footer shows the
  // name too.
  compact?: boolean;
  // The trigger's edge the menu lines up with: 'end' for one at the right of
  // the screen.
  align?: 'start' | 'end';
}

// Until /auth/me answers the trigger is a placeholder so the footer does not jump.
export function UserMenu({ onSettingsOpen, compact, align = 'start' }: UserMenuProps) {
  const { me: user, loading, error, reload } = useMe();
  const { preference, setPreference } = useTheme();
  const [open, setOpen] = useState(false);
  // Desktop notifications are this browser's preference, asked for here: the
  // browser's own permission prompt opens only on the person's click.
  const [notify, setNotify] = useState(loadNotifyPref);
  const notifyBlocked = notifyUnavailable();
  const toggleNotify = async () => {
    if (notify) {
      saveNotifyPref(false);
      setNotify(false);
      return;
    }
    const granted = Notification.permission === 'granted' || await Notification.requestPermission() === 'granted';
    if (!granted) {
      toast.info('Notifications are blocked for this site — allow them in the browser to turn this on');
      return;
    }
    saveNotifyPref(true);
    setNotify(true);
  };
  return (
    <AnchoredOverlay
      open={open}
      onOpen={() => setOpen(true)}
      onClose={() => setOpen(false)}
      align={align}
      width="medium"
      overlayProps={{ role: 'dialog', 'aria-label': 'Account menu' }}
      focusZoneSettings={{ bindKeys: FocusKeys.ArrowAll | FocusKeys.HomeAndEnd | FocusKeys.Tab, focusOutBehavior: 'wrap' }}
      renderAnchor={props => (
        <button {...props} type="button" className={'user-menu-trigger' + (compact ? ' user-menu-compact' : '')}
          aria-label="Account menu" aria-haspopup="dialog" disabled={loading}>
          {user ? <UserAvatar user={user} size={24} /> : <span className="user-avatar" style={{ width: 24, height: 24 }} />}
          {!compact && user && <span className="user-menu-name">{displayName(user)}</span>}
        </button>
      )}
    >
      <ActionList>
        {user && (
          <ActionList.Group className="user-menu-identity">
            <ActionList.GroupHeading as="h2" auxiliaryText={user.email}>{displayName(user)}</ActionList.GroupHeading>
          </ActionList.Group>
        )}
        {error && (
          <ActionList.Item onSelect={() => { setOpen(false); reload(); }}>
            <ActionList.LeadingVisual><SyncIcon /></ActionList.LeadingVisual>
            Retry loading account
            <ActionList.Description variant="block">Couldn&apos;t load who is signed in.</ActionList.Description>
          </ActionList.Item>
        )}
        <ActionList.Divider />
        <ActionList.Item onSelect={() => { setOpen(false); onSettingsOpen(); }}>
          <ActionList.LeadingVisual><GearIcon /></ActionList.LeadingVisual>
          Settings
        </ActionList.Item>
        <ActionList.Item disabled={!!notifyBlocked} onSelect={() => { setOpen(false); void toggleNotify(); }}>
          <ActionList.LeadingVisual>{notify ? <BellIcon /> : <BellSlashIcon />}</ActionList.LeadingVisual>
          {notify ? 'Notifications on' : 'Desktop notifications'}
          {notifyBlocked && <ActionList.Description variant="block">{notifyBlocked}</ActionList.Description>}
        </ActionList.Item>
        <ActionList.Divider />
        <ActionList.Group>
          <ActionList.GroupHeading as="h2">Theme</ActionList.GroupHeading>
          <li className="user-menu-theme">
            <SegmentedControl aria-label="Theme" fullWidth size="small" onChange={i => setPreference(MODES[i][0])}>
              {MODES.map(([value, label, icon]) => (
                <SegmentedControl.Button key={value} selected={preference === value} leadingVisual={icon}>
                  {label}
                </SegmentedControl.Button>
              ))}
            </SegmentedControl>
          </li>
        </ActionList.Group>
        <ActionList.Divider />
        <ActionList.Item onSelect={() => { setOpen(false); void logout(); }}>
          <ActionList.LeadingVisual><SignOutIcon /></ActionList.LeadingVisual>
          Sign out
        </ActionList.Item>
      </ActionList>
    </AnchoredOverlay>
  );
}

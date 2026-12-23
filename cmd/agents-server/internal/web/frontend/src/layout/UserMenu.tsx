import { useState } from 'react';
import { ActionList, AnchoredOverlay, FocusKeys } from '@primer/react';
import { BellIcon, BellSlashIcon, GearIcon, SignOutIcon, SyncIcon } from '@primer/octicons-react';
import { UserAvatar, displayName } from '@/components/UserAvatar';
import { logout } from '@/lib/api';
import { useDesktopNotifications } from '@/lib/useDesktopNotifications';
import { useMe } from '@/lib/me';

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
  const [open, setOpen] = useState(false);
  const { enabled: notify, blocked: notifyBlocked, setEnabled: setNotify } = useDesktopNotifications();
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
        <ActionList.Item disabled={!!notifyBlocked} onSelect={() => { setOpen(false); void setNotify(!notify); }}>
          <ActionList.LeadingVisual>{notify ? <BellIcon /> : <BellSlashIcon />}</ActionList.LeadingVisual>
          {notify ? 'Notifications on' : 'Desktop notifications'}
          {notifyBlocked && <ActionList.Description variant="block">{notifyBlocked}</ActionList.Description>}
        </ActionList.Item>
        <ActionList.Divider />
        <ActionList.Item onSelect={() => { setOpen(false); void logout(); }}>
          <ActionList.LeadingVisual><SignOutIcon /></ActionList.LeadingVisual>
          Sign out
        </ActionList.Item>
      </ActionList>
    </AnchoredOverlay>
  );
}

import { useState } from 'react';
import { ActionList, AnchoredOverlay, FocusKeys } from '@primer/react';
import { BellIcon, BellSlashIcon, ChevronUpIcon, CommentDiscussionIcon, GearIcon, SignOutIcon, SyncIcon, WorkflowIcon } from '@primer/octicons-react';
import { UserAvatar, displayName } from '@/components/UserAvatar';
import type { IMNotice } from '@/features/im/IMEntry';
import { logout } from '@/lib/api';
import { useDesktopNotifications } from '@/lib/useDesktopNotifications';
import { useMe } from '@/lib/me';

interface UserMenuProps {
  onSettingsOpen: () => void;
  hubs?: {
    active: 'workflows' | 'im' | null;
    onWorkflows: () => void;
    onIM: () => void;
    notice: IMNotice;
  };
  // Avatar only (the narrow header and the rail); the sidebar footer shows the
  // name too.
  compact?: boolean;
}

// Until /auth/me answers the trigger is a placeholder so the footer does not jump.
export function UserMenu({ onSettingsOpen, hubs, compact }: UserMenuProps) {
  const { me: user, loading, error, reload } = useMe();
  const [open, setOpen] = useState(false);
  const { enabled: notify, blocked: notifyBlocked, setEnabled: setNotify } = useDesktopNotifications();
  const notice = hubs?.notice;
  const inFooter = hubs && !compact;
  const avatar = user ? <UserAvatar user={user} size={24} /> : <span className="user-avatar" style={{ width: 24, height: 24 }} />;
  return (
    <AnchoredOverlay
      open={open}
      onOpen={() => setOpen(true)}
      onClose={() => setOpen(false)}
      align={compact && hubs ? 'end' : 'start'}
      side={inFooter ? 'outside-top' : undefined}
      anchorOffset={hubs ? 12 : undefined}
      width="medium"
      overlayProps={{ role: 'dialog', 'aria-label': 'Account menu' }}
      focusZoneSettings={{ bindKeys: FocusKeys.ArrowAll | FocusKeys.HomeAndEnd | FocusKeys.Tab, focusOutBehavior: 'wrap' }}
      renderAnchor={props => (
        <button {...props} type="button" className={'user-menu-trigger' + (compact ? ' user-menu-compact' : '')}
          aria-label="Account menu" aria-haspopup="dialog" disabled={loading}
          aria-description={notice?.info ? 'IM · ' + notice.info : undefined}>
          {hubs ? <span className="user-menu-avatar">
            {avatar}
            {notice?.count && <span className={compact ? 'im-count' : 'user-menu-dot'} aria-hidden="true">
              {compact && notice.count}
            </span>}
          </span> : avatar}
          {!compact && user && <span className="user-menu-name">{displayName(user)}</span>}
          {inFooter && <ChevronUpIcon className="user-menu-chevron" />}
        </button>
      )}
    >
      <ActionList className="user-menu-actions">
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
        {hubs && <>
          <ActionList.Item active={hubs.active === 'workflows'} aria-current={hubs.active === 'workflows' ? 'page' : undefined}
            onSelect={() => { setOpen(false); hubs.onWorkflows(); }}>
            <ActionList.LeadingVisual><WorkflowIcon /></ActionList.LeadingVisual>
            Workflows
          </ActionList.Item>
          <ActionList.Item active={hubs.active === 'im'} aria-current={hubs.active === 'im' ? 'page' : undefined}
            aria-description={notice?.info || undefined} onSelect={() => { setOpen(false); hubs.onIM(); }}>
            <ActionList.LeadingVisual><CommentDiscussionIcon /></ActionList.LeadingVisual>
            IM
            {notice?.count && <ActionList.TrailingVisual>
              <span className="user-menu-count" aria-hidden="true" title={notice.info}>{notice.count}</span>
            </ActionList.TrailingVisual>}
          </ActionList.Item>
          <ActionList.Divider />
        </>}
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

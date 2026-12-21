import { useSyncExternalStore } from 'react';
import { loadNotifyPref, notifyUnavailable, saveNotifyPref, subscribeNotifyPref } from '@/lib/attention';
import { toast } from '@/lib/toast';

// Only a user's explicit click can prompt for browser permission.
export function useDesktopNotifications() {
  const enabled = useSyncExternalStore(subscribeNotifyPref, loadNotifyPref);
  const blocked = notifyUnavailable();
  const setEnabled = async (on: boolean) => {
    if (on && blocked) return;
    if (on && Notification.permission !== 'granted') {
      try {
        if (await Notification.requestPermission() !== 'granted') {
          toast.info('Allow notifications for this site in your browser to turn them on');
          return;
        }
      } catch {
        toast.error('Could not request notification permission');
        return;
      }
    }
    saveNotifyPref(on);
  };
  return { enabled, blocked, setEnabled };
}

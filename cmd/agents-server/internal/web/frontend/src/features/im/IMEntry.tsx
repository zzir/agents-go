import { useEffect } from 'react';
import { IconButton } from '@primer/react';
import { CommentDiscussionIcon } from '@primer/octicons-react';
import { api } from '@/lib/api';
import { invalidate, useApi } from '@/lib/hooks';
import { useMe } from '@/lib/me';
import './im.css';

type EntryProps = { onOpen: () => void; selected: boolean };

export function IMEntry(props: EntryProps) {
  const { me } = useMe();
  return me?.role === 'admin' ? <AdminEntry {...props} /> : <Entry {...props} />;
}

function AdminEntry(props: EntryProps) {
  const { data, error } = useApi(api.im.overview, [], 'im:accounts');
  useEffect(() => {
    const next = Math.min(...(data?.accounts ?? []).filter(a => a.owned && a.memory_expires_at)
      .map(a => Date.parse(a.memory_expires_at!)).filter(Number.isFinite));
    if (!Number.isFinite(next)) return;
    const timer = window.setTimeout(() => invalidate('im:accounts'), Math.max(1000, next - Date.now() + 1000));
    return () => window.clearTimeout(timer);
  }, [data]);
  const count = (data?.disconnected || 0) + (data?.awaiting || 0) + (data?.memory_pending || 0) + (data?.uncertain || 0);
  const info = error ? 'Status unavailable' : [
    data?.disconnected && `${data.disconnected} disconnected`,
    data?.awaiting && `${data.awaiting} awaiting approval`,
    data?.memory_pending && `${data.memory_pending} memory ${data.memory_pending === 1 ? 'proposal' : 'proposals'}`,
    data?.uncertain && `${data.uncertain} to verify`,
  ].filter(Boolean).join(', ');
  return <Entry {...props} info={info} count={error ? '!' : count > 99 ? '99+' : count || undefined} />;
}

function Entry({ onOpen, selected, info, count }: EntryProps & { info?: string; count?: string | number }) {
  return (
    <span className="im-entry mobile-actions">
      <IconButton icon={CommentDiscussionIcon} variant="invisible" tooltipDirection="e" aria-current={selected ? 'page' : undefined} onClick={onOpen}
        aria-label="IM" description={info ? 'Manage IM · ' + info : 'Manage IM'} />
      {count && <span className="im-count" aria-hidden="true">{count}</span>}
    </span>
  );
}

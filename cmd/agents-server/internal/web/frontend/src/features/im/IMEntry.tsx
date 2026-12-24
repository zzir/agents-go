import { IconButton } from '@primer/react';
import { CommentDiscussionIcon } from '@primer/octicons-react';
import { api } from '@/lib/api';
import { useApi } from '@/lib/hooks';
import './im.css';

export function IMEntry({ onOpen, selected }: { onOpen: () => void; selected: boolean }) {
  const { data, error } = useApi(api.im.overview, [], 'im:accounts');
  const count = (data?.disconnected || 0) + (data?.awaiting || 0) + (data?.uncertain || 0);
  const info = error ? 'Status unavailable' : [
    data?.disconnected && `${data.disconnected} disconnected`,
    data?.awaiting && `${data.awaiting} awaiting approval`,
    data?.uncertain && `${data.uncertain} to verify`,
  ].filter(Boolean).join(', ');
  return (
    <span className="im-entry mobile-actions">
      <IconButton icon={CommentDiscussionIcon} variant="invisible" tooltipDirection="e" aria-current={selected ? 'page' : undefined} onClick={onOpen}
        aria-label="IM" description={info ? 'Manage IM · ' + info : 'Manage IM'} />
      {(!!count || !!error) && <span className="im-count" aria-hidden="true">{error ? '!' : count > 99 ? '99+' : count}</span>}
    </span>
  );
}

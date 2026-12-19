import { Button } from '@primer/react';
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
    <Button size="small" variant="invisible" className="im-entry" aria-pressed={selected} onClick={onOpen}
      title={info || 'Slack connections'} aria-label={'IM' + (info ? ' · ' + info : '')}>
      IM{(!!count || !!error) && <span className="im-count">{error ? '!' : count}</span>}
    </Button>
  );
}

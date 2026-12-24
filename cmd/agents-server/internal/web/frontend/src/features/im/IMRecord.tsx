import type { ReactNode } from 'react';
import { Button, IconButton, RelativeTime } from '@primer/react';
import { CommentDiscussionIcon } from '@primer/octicons-react';
import { Disclosure } from '@/components/Disclosure';
import { InlineMeta } from '@/components/InlineMeta';
import { IMRunStatus } from './IMRunStatus';

export function IMRecord({ title, caption, status, timestamp, onOpen, review, actions, notice, children }: {
  title: ReactNode; caption: ReactNode; status?: string; timestamp?: string; onOpen?: () => void;
  review?: boolean; actions?: ReactNode; notice?: ReactNode; children: ReactNode;
}) {
  const attention = review || (actions && (status === 'unknown' || status === 'failed'));
  return (
    <div className="Box-row im-account im-record">
      <div className="im-record-row">
        <Disclosure className="im-record-summary" variant="plain" label={
          <span className="im-main">
            <span className="im-title">
              <strong>{title}</strong>
              <IMRunStatus status={status} />
            </span>
            <InlineMeta className="im-caption">
              {caption}
              {timestamp && <RelativeTime datetime={timestamp} />}
            </InlineMeta>
          </span>
        }>
          {children}
        </Disclosure>
        {(onOpen || actions) && <div className={attention ? 'im-actions im-record-attention' : 'im-actions'}>
          {actions}
          {onOpen && (review
            ? <Button size="small" variant="primary" onClick={onOpen}>Review approval</Button>
            : <IconButton size="small" variant="invisible" icon={CommentDiscussionIcon} aria-label="Open conversation" onClick={onOpen} />)}
        </div>}
      </div>
      {notice}
    </div>
  );
}

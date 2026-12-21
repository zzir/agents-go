import type { ReactNode } from 'react';
import { Button, IconButton, RelativeTime } from '@primer/react';
import { CommentDiscussionIcon } from '@primer/octicons-react';
import { Disclosure } from '@/components/Disclosure';
import { IMRunStatus } from './IMRunStatus';

export function IMRecord({ title, caption, status, timestamp, onOpen, review, actions, notice, children }: {
  title: ReactNode; caption: ReactNode; status?: string; timestamp?: string; onOpen?: () => void;
  review?: boolean; actions?: ReactNode; notice?: ReactNode; children: ReactNode;
}) {
  return (
    <div className="Box-row im-account im-record">
      <div className="im-record-row">
        <Disclosure className="im-record-summary" variant="plain" label={
          <span className="im-main">
            <span className="im-title">
              <strong>{title}</strong>
              <IMRunStatus status={status} />
            </span>
            <span className="im-caption">
              {caption}
              {timestamp && <RelativeTime datetime={timestamp} />}
            </span>
          </span>
        }>
          {children}
        </Disclosure>
        {(onOpen || actions) && <div className="im-actions">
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

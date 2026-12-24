import { Label } from '@primer/react';
import { AlertIcon, ChevronRightIcon, ClockIcon, FileIcon, ImageIcon } from '@primer/octicons-react';
import { InlineMeta } from '@/components/InlineMeta';
import { imageStatus, messageTime, messageTimestamp, type IMMessage } from '@/lib/imMessages';
import { senderLabel } from '@/lib/imText';
import './imMessage.css';

function MessageTime({ at }: { at?: string }) {
  const label = messageTime(at);
  return at && label ? <time dateTime={at} title={messageTimestamp(at)}>{label}</time> : null;
}

export function IMMessageMeta({ message }: { message: IMMessage }) {
  const { author, source, at, requestedBy } = message;
  return (
    <InlineMeta as="div" className="im-message-meta">
      {author && <strong><bdi>{author}</bdi></strong>}
      {source === 'Relay' ? <Label variant="secondary">Agent</Label> : (
        <span>
          {(source === 'Scheduled' || source === 'Follow-up') && <ClockIcon size={12} />}
          {source}
        </span>
      )}
      {requestedBy && <span>requested by <bdi>{requestedBy}</bdi></span>}
      <MessageTime at={at} />
    </InlineMeta>
  );
}

export function IMMessageAttachment({ attachment }: { attachment: NonNullable<IMMessage['attachment']> }) {
  const { names, label, status } = attachment;
  return (
    <InlineMeta as="div" className="im-message-attachment">
      <span title={names?.join('\n')}>
        {names ? <FileIcon size={14} /> : <ImageIcon size={14} />} <bdi>{label}</bdi>
      </span>
      <span>{imageStatus(status)}</span>
    </InlineMeta>
  );
}

export function IMMessageContext({ message, names }: { message: IMMessage; names?: ReadonlyMap<string, string> }) {
  const { notice, earlier } = message;
  return (
    <div className="im-message-context">
      {notice && <div className="im-context-notice"><AlertIcon size={12} /> {notice}</div>}
      {!!earlier?.length && (
        <details>
          <summary>
            <ChevronRightIcon size={12} />
            {earlier.length} earlier {earlier.length === 1 ? 'message' : 'messages'}
          </summary>
          <div className="im-earlier-messages">
            {earlier.map(({ sender, at, body }, i) => (
              <div key={i}>
                <InlineMeta as="div" className="im-message-meta">
                  <strong title={sender}><bdi>{names?.get(sender) || senderLabel(sender)}</bdi></strong>
                  <MessageTime at={at} />
                </InlineMeta>
                <div dir="auto">{body}</div>
              </div>
            ))}
          </div>
        </details>
      )}
    </div>
  );
}

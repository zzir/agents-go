import { useCallback, useState, memo } from 'react';
import { IconButton } from '@primer/react';
import { useCopy } from '@/lib/hooks';
import { PulseIcon, CopyIcon, CheckIcon } from '@primer/octicons-react';
import { parseTaskNotification } from '@/lib/protocol';
import { IMMessageAttachment, IMMessageContext, IMMessageMeta } from '@/features/im/IMMessageMeta';
import type { IMMessage } from '@/lib/imMessages';
import { useChatActions } from '@/features/chat/ChatSessionContext';
import { ZoomOverlay } from '@/features/chat/ZoomOverlay';
import type { AttachmentMeta } from '@/lib/attachments';

interface UserMessageProps {
  content: string;
  imMessage?: IMMessage;
  imNames?: ReadonlyMap<string, string>;
  attachments?: AttachmentMeta[];
  traceRunId?: string | null;
  msgIdx: number;
}

export const UserMessage = memo(function UserMessage({ content, imMessage, imNames, attachments, traceRunId, msgIdx }: UserMessageProps) {
  const { openTrace } = useChatActions();
  const { copied, copy } = useCopy();
  const [zoomed, setZoomed] = useState<AttachmentMeta | null>(null);

  const body = imMessage?.body ?? content;
  const handleCopy = useCallback(() => {
    if (body) copy(body);
  }, [body, copy]);

  // A server-injected task notification never renders — invariant 21.
  if (parseTaskNotification(content)) return null;

  const actions = (
    <div className="message-user-actions">
      {traceRunId && (
        <IconButton
          icon={PulseIcon}
          variant="invisible"
          size="small"
          aria-label="Trace"
          onClick={() => openTrace(traceRunId)}
        />
      )}
      {(!imMessage || body) && <IconButton
        icon={copied ? CheckIcon : CopyIcon}
        variant="invisible"
        size="small"
        aria-label={copied ? 'Copied!' : 'Copy'}
        onClick={handleCopy}
        style={copied ? { color: 'var(--fgColor-success)' } : undefined}
      />}
    </div>
  );
  const hasContext = imMessage && (imMessage.earlier?.length || imMessage.notice);
  return (
    <div className="message message-user message-forkable" data-run-id={traceRunId || undefined} data-msg-idx={msgIdx}>
      {imMessage && <IMMessageMeta message={imMessage} />}
      {attachments && attachments.length > 0 && (
        <div className="message-attachments">
          {attachments.map(a => (
            <img key={a.id} src={a.url} alt="" loading="lazy" onClick={() => setZoomed(a)} />
          ))}
        </div>
      )}
      {zoomed && (
        <ZoomOverlay onClose={() => setZoomed(null)}>
          <img src={zoomed.url} alt="" style={{ maxWidth: '90vw', maxHeight: '90vh' }} />
        </ZoomOverlay>
      )}
      {(body || imMessage?.attachment) && (
        <div className="message-body">
          {body && imMessage?.attachment ? <span>{body}</span> : body}
          {imMessage?.attachment && <IMMessageAttachment attachment={imMessage.attachment} />}
        </div>
      )}
      {hasContext ? (
        <div className="im-message-footer">
          <IMMessageContext message={imMessage} names={imNames} />
          {actions}
        </div>
      ) : actions}
    </div>
  );
});

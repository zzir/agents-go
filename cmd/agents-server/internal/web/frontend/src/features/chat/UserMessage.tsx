import { memo, useEffect, useId, useRef, useState } from 'react';
import { Button, IconButton } from '@primer/react';
import { ChevronDownIcon, ChevronUpIcon, PulseIcon } from '@primer/octicons-react';
import { parseTaskNotification } from '@/lib/protocol';
import { IMMessageAttachment, IMMessageContext, IMMessageMeta } from '@/features/im/IMMessageMeta';
import type { IMMessage } from '@/lib/imMessages';
import { useChatActions } from '@/features/chat/ChatSessionContext';
import { ZoomOverlay } from '@/features/chat/ZoomOverlay';
import type { AttachmentMeta } from '@/lib/attachments';
import { MessageCopyButton } from './MessageCopyButton';

interface UserMessageProps {
  content: string;
  imMessage?: IMMessage;
  imNames?: ReadonlyMap<string, string>;
  attachments?: AttachmentMeta[];
  traceRunId?: string | null;
  msgIdx: number;
}

function PromptText({ text }: { text: string }) {
  const id = useId();
  const ref = useRef<HTMLDivElement>(null);
  const [clipped, setClipped] = useState(false);
  const [expanded, setExpanded] = useState(false);

  useEffect(() => {
    const el = ref.current;
    if (!el || expanded) return;
    // Compare with the full threshold even after the preview makes room for its button.
    const observer = new ResizeObserver(([entry]) => {
      if (entry.contentRect.height) setClipped(el.scrollHeight > Math.round(parseFloat(getComputedStyle(el).maxHeight)));
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, [expanded, text]);

  if (typeof ResizeObserver === 'undefined') return <span>{text}</span>;

  const toggle = () => {
    setExpanded(!expanded);
    if (expanded) requestAnimationFrame(() => ref.current?.parentElement?.scrollIntoView({ block: 'nearest' }));
  };
  return (
    <>
      <div id={id} ref={ref} className="message-user-text" data-expanded={clipped ? expanded : undefined}>{text}</div>
      {clipped && (
        <Button variant="invisible" size="small" leadingVisual={expanded ? ChevronUpIcon : ChevronDownIcon}
          aria-expanded={expanded} aria-controls={id} onClick={toggle}>
          {expanded ? 'Show less' : 'Show more'}
        </Button>
      )}
    </>
  );
}

export const UserMessage = memo(function UserMessage({ content, imMessage, imNames, attachments, traceRunId, msgIdx }: UserMessageProps) {
  const { openTrace } = useChatActions();
  const [zoomed, setZoomed] = useState<AttachmentMeta | null>(null);
  const body = imMessage?.body ?? content;

  // A server-injected task notification never renders — invariant 21.
  if (parseTaskNotification(content)) return null;

  const hasContext = imMessage && (imMessage.earlier?.length || imMessage.notice);
  return (
    <div className="message message-user" data-run-id={traceRunId || undefined} data-msg-idx={msgIdx}>
      {imMessage && <IMMessageMeta message={imMessage} />}
      {attachments && attachments.length > 0 && (
        <div className="message-attachments">
          {attachments.map((a, i) => (
            <button type="button" key={a.id} aria-label={`View image ${i + 1}`} onClick={() => setZoomed(a)}>
              <img src={a.url} alt="" loading="lazy" />
            </button>
          ))}
        </div>
      )}
      {(body || imMessage?.attachment) && (
        <div className="message-body">
          {body && <PromptText text={body} />}
          {imMessage?.attachment && <IMMessageAttachment attachment={imMessage.attachment} />}
        </div>
      )}
      {(traceRunId || body) && (
        <div className="message-user-actions">
          {traceRunId && (
            <IconButton icon={PulseIcon} variant="invisible" size="small" aria-label="Trace"
              onClick={e => openTrace(traceRunId, e.currentTarget)} />
          )}
          {body && <MessageCopyButton text={body} />}
        </div>
      )}
      {zoomed && (
        <ZoomOverlay onClose={() => setZoomed(null)}>
          <img src={zoomed.url} alt="Attached image" style={{ maxWidth: '90vw', maxHeight: '90vh' }} />
        </ZoomOverlay>
      )}
      {hasContext && <IMMessageContext message={imMessage} names={imNames} />}
    </div>
  );
});

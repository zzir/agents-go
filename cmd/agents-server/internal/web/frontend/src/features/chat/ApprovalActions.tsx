import { useCallback, useEffect, useMemo, useRef, type RefObject } from 'react';
import { ActionList, ActionMenu, Button } from '@primer/react';
import { formatTime } from '@/lib/time';
import { approvalExpiry } from '@/lib/approvalBatch';
import type { ToolCall } from '@/lib/timeline';
import { useChatActions, useChatSession } from './ChatSessionContext';
import { memoryActions } from './MemoryChange';
import { RejectButton, type RejectHandle } from './RejectButton';

interface ApprovalActionsProps {
  toolCall: ToolCall;
  cardRef: RefObject<HTMLDivElement | null>;
  reviewBlocked?: boolean;
  reviewMemory: boolean;
  blocked: boolean;
}

export function ApprovalActions({ toolCall, cardRef, reviewBlocked, reviewMemory, blocked }: ApprovalActionsProps) {
  const { tool_call_id, tool_name, memory_preview: preview } = toolCall;
  const { im, pending } = useChatSession();
  const { approve: onApprove, reject: onReject } = useChatActions();
  const decision = useMemo(() => !reviewBlocked && toolCall.approvalRunId && toolCall.approval_id
    ? { run_id: toolCall.approvalRunId, approval_id: toolCall.approval_id }
    : undefined, [reviewBlocked, toolCall.approvalRunId, toolCall.approval_id]);
  const approve = useCallback((scope: 'once' | 'same' | 'all' = 'once') => {
    if (decision) onApprove?.(tool_call_id, scope, decision);
  }, [onApprove, decision, tool_call_id]);
  const expires = approvalExpiry(pending, decision);
  const targets = im && reviewMemory ? memoryActions(preview) : [];
  const chooseTarget = targets.length > 0;
  const requesterOnly = !!toolCall.requester_confirmation;
  // Move focus to the header before a decision unmounts the buttons.
  const decide = (send: () => void) => {
    cardRef.current?.querySelector<HTMLElement>('.disclosure-header')?.focus();
    send();
  };
  // With focus on the card (its header or a button in it), y approves — once,
  // for a command — and n opens the reason box; a field inside keeps its keys.
  const rejectRef = useRef<RejectHandle>(null);
  useEffect(() => {
    const el = cardRef.current;
    if (!el || !decision) return;
    const onKey = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement;
      if (e.metaKey || e.ctrlKey || e.altKey || t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName)) return;
      if (e.key === 'y' && !requesterOnly && !blocked && !chooseTarget) {
        e.preventDefault();
        el.querySelector<HTMLElement>('.disclosure-header')?.focus();
        approve();
      } else if (e.key === 'n') {
        e.preventDefault();
        rejectRef.current?.ask();
      }
    };
    el.addEventListener('keydown', onKey);
    return () => el.removeEventListener('keydown', onKey);
  }, [cardRef, decision, approve, blocked, chooseTarget, requesterOnly]);
  return (
    <>
      {blocked && (
        <p role="alert">{preview?.error || 'No valid preview is available.'} Reject this request and ask the agent to propose the change again.</p>
      )}
      {toolCall.command_review && (
        <p className="color-fg-muted">{toolCall.command_review === 'allow' ? 'Reviewer suggests approval. Check the command before deciding.'
          : toolCall.command_review === 'block' ? 'Reviewer recommends rejecting this command.'
          : toolCall.command_review === 'ask' ? 'Reviewer needs your judgment.'
          : 'Reviewer unavailable. Check the command manually.'}</p>
      )}
      {expires && <p className="FormControl-caption">Approval expires <time dateTime={expires}>{formatTime(expires, 'long')}</time>.</p>}
      {requesterOnly && <p className="color-fg-muted">Waiting for the requester to confirm the channel post in Slack.</p>}
      {!decision && <p role="alert">Missing approval details. Refresh the conversation before deciding.</p>}
      {decision && (onApprove || onReject) && (
        <div className="ToolCallCard-approval">
          {blocked || requesterOnly ? null : chooseTarget ? targets.map(({ label, scope }) => (
            <Button key={scope} size="small" onClick={() => decide(() =>
              onApprove?.(tool_call_id, 'once', { ...decision, memory_scope: scope }))}>{label}</Button>
          )) : (
            <Button size="small" variant="primary" onClick={() => decide(approve)}>
              {tool_name === 'exec_command' ? 'Approve once' : tool_name === 'save_workflow' ? 'Save workflow' : 'Approve'}
            </Button>
          )}
          <RejectButton ref={rejectRef} onReject={reason => decide(() => onReject?.(tool_call_id, reason, decision))} />
          {!blocked && !requesterOnly && tool_name === 'exec_command' && !im && !toolCall.once_only && (
            <ActionMenu>
              <ActionMenu.Button className="ToolCallCard-trust" size="small" variant="invisible">Trust for this session</ActionMenu.Button>
              <ActionMenu.Overlay align="end" width="medium">
                <ActionList>
                  <ActionList.Item onSelect={() => decide(() => approve('same'))}>
                    Trust this command
                    <ActionList.Description variant="block">Approve now and skip prompts for this exact command in this session.</ActionList.Description>
                  </ActionList.Item>
                  <ActionList.Item variant="danger" onSelect={() => decide(() => approve('all'))}>
                    Trust all this session
                    <ActionList.Description variant="block">Approve now and skip prompts for all commands in this session.</ActionList.Description>
                  </ActionList.Item>
                </ActionList>
              </ActionMenu.Overlay>
            </ActionMenu>
          )}
        </div>
      )}
    </>
  );
}

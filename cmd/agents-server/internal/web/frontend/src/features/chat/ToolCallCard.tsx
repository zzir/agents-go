import { memo, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { IconButton } from '@primer/react';
import {
  ChecklistIcon, FileCodeIcon, FileDiffIcon, FileDirectoryIcon, OrganizationIcon, SearchIcon,
  ShieldCheckIcon, StackIcon, SyncIcon, TerminalIcon, ToolsIcon, XCircleIcon,
} from '@primer/octicons-react';
import { Disclosure } from '@/components/Disclosure';
import type { ToolCall } from '@/lib/timeline';
import { CHECKLIST_TOOL } from '@/lib/checklist';
import { MEMORY_MUTATIONS } from '@/lib/protocol';
import { useChatSession, useChatTaskLookups } from './ChatSessionContext';
import { ApprovalActions } from './ApprovalActions';
import { ChecklistItems } from './ChecklistItems';
import { canReviewMemory, MemoryChange } from './MemoryChange';
import { ToolCallHeader } from './ToolCallHeader';
import { ToolDetails } from './ToolDetails';
import { ToolCode, ToolOutputBody, ToolTextBlock } from './ToolOutputBody';
import { primaryArg, receiptKind } from './toolPresentation';
import { ManagementChange } from './ManagementChange';
import { WorkflowSpecBody } from './WorkflowSpecBody';

interface ToolCallCardProps {
  toolCall: ToolCall;
  reviewBlocked?: boolean;
  live?: boolean;
  reading?: boolean;
  onRead?: (streamingCallId?: string) => void;
  // The task offers, passed by the transcript that anchors the task, not read
  // from the session: the same card renders a FOREIGN transcript in the
  // Inspector. Absent = no offer.
  onInspectTask?: (taskId: string) => void;
  onRetryTask?: (taskId: string) => void;
  // A checklist card that is not the timeline's newest: it stays folded, the
  // "3/5 done" in its header being all it still says (lib/checklist.ts).
  stale?: boolean;
}

function toolIcon(name: string) {
  switch (name) {
    case 'exec_command': return TerminalIcon;
    case 'write_file':
    case 'read_file': return FileCodeIcon;
    case 'list_files': return FileDirectoryIcon;
    case 'apply_patch': return FileDiffIcon;
    case 'memory_search':
    case 'search_files': return SearchIcon;
    case 'spawn_task': return OrganizationIcon;
    case CHECKLIST_TOOL: return ChecklistIcon;
    default: return ToolsIcon;
  }
}

export const ToolCallCard = memo(function ToolCallCard({ toolCall, reviewBlocked, live, reading, onRead, onInspectTask, onRetryTask, stale }: ToolCallCardProps) {
  const { tool_call_id, tool_name, arguments: args, needs_approval, status, output, task, progress } = toolCall;
  const { im } = useChatSession();
  const body = useMemo(() => primaryArg(tool_name, args), [tool_name, args]);
  const { retryableByCallId, liveTaskStatusByCallId } = useChatTaskLookups();
  // Keyed by this session's call ids, so a card in a foreign transcript simply
  // misses — no live badge, no retry offer.
  const taskRetryable = retryableByCallId[tool_call_id];
  const liveTaskStatus = liveTaskStatusByCallId[tool_call_id];
  // The card that started a task is its anchor — spawn_task, or exec_command
  // in the background (invariant 97): the task id comes from the call's
  // display projection (invariant 21), or the result's Details bag before that lands.
  let inspectTaskId = task?.id || '';
  if (!inspectTaskId && typeof toolCall.extra?.task_id === 'string') {
    inspectTaskId = toolCall.extra.task_id;
  }

  const pendingApproval = !!needs_approval && !status;
  const reviewMemory = pendingApproval && MEMORY_MUTATIONS.has(tool_name);
  const preview = toolCall.memory_preview;
  const blocked = (pendingApproval && tool_name.startsWith('configure_') && !toolCall.management_preview) || reviewMemory && !canReviewMemory(tool_name, preview);
  const cardRef = useRef<HTMLDivElement>(null);
  // Follow a running tool automatically until the reader takes control.
  const [open, setOpen] = useState<boolean | null>(null);
  const shownOutput = output ?? progress;
  const streaming = output == null && !!progress;
  const failed = !!toolCall.is_error && status !== 'rejected';
  const expanded = open ?? (streaming || failed || (body.kind === 'todos' && !stale));
  const keepOpen = useCallback(() => {
    setOpen(true);
    onRead?.(streaming ? tool_call_id : undefined);
  }, [onRead, streaming, tool_call_id]);
  useEffect(() => {
    if (streaming && reading && open === null) keepOpen();
  }, [streaming, reading, open, keepOpen]);

  const taskStatus = task?.status || liveTaskStatus;
  const canInspect = inspectTaskId && onInspectTask;
  const canRetry = task?.status === 'failed' && taskRetryable && inspectTaskId && onRetryTask;
  const error = failed || status === 'rejected' || taskStatus === 'failed';
  const icon = pendingApproval ? ShieldCheckIcon : error ? XCircleIcon : toolIcon(tool_name);
  const language = body.kind === 'command' ? 'bash' : body.kind === 'json' ? 'json' : undefined;
  const command = body.kind === 'command';
  const input = body.kind === 'patch'
    ? <ToolTextBlock label="Patch" text={body.text} language="diff" pendingApproval={pendingApproval} onRead={keepOpen} />
    : !pendingApproval && (command || body.kind === 'json' || body.kind === 'raw')
      ? <ToolTextBlock label={command ? 'Command' : 'Arguments'} text={body.text} language={language}
          hint={command ? undefined : body.hint} onRead={keepOpen} />
      : null;
  const result = shownOutput != null && <ToolOutputBody output={shownOutput} failed={failed} receipt={receiptKind(toolCall, body)}
    file={!failed && body.kind === 'json' ? body.file : undefined} live={streaming} onRead={keepOpen} />;

  return (
    <Disclosure
      ref={cardRef}
      icon={icon}
      variant={pendingApproval ? 'attention' : 'plain'}
      label={<ToolCallHeader toolCall={toolCall} body={body} live={live} expanded={expanded}
        pendingApproval={pendingApproval} taskStatus={taskStatus} />}
      actions={canRetry || canInspect ? <>
        {canRetry && <IconButton icon={SyncIcon} variant="invisible" size="small" aria-label="Retry task" onClick={() => onRetryTask(inspectTaskId)} />}
        {canInspect && <IconButton icon={StackIcon} variant="invisible" size="small" aria-label="Inspect task" onClick={() => onInspectTask(inspectTaskId)} />}
      </> : null}
      forceOpen={pendingApproval || undefined}
      open={expanded}
      onToggle={() => expanded ? setOpen(false) : keepOpen()}
      className={'ToolCallCard' + (error ? ' ToolCallCard--error' : pendingApproval ? ' ToolCallCard--pending' : streaming ? ' ToolCallCard--live' : '')}
    >
      {pendingApproval && toolCall.management_preview ? (
        <ManagementChange preview={toolCall.management_preview} />
      ) : reviewMemory && preview && !blocked ? (
        <MemoryChange tool={tool_name} preview={preview} im={im} />
      ) : body.kind === 'workflow' ? (
        <WorkflowSpecBody spec={body.spec} />
      ) : body.kind === 'memory' ? (
        <div className="ToolCallCard-memory">
          <div className="ToolCallCard-memory-head"><bdi>{body.path}</bdi></div>
          <pre className="ToolCallCard-memory-text">{body.text}</pre>
        </div>
      ) : body.kind === 'todos' ? (
        <ChecklistItems items={body.todos} />
      ) : pendingApproval && body.kind !== 'patch' ? (
        <ToolCode text={body.text} language={language} />
      ) : null}
      <ToolDetails input={input} output={result} command={command} task={task} onRead={keepOpen}
        onInspect={canInspect ? () => onInspectTask(inspectTaskId) : undefined} />
      {pendingApproval && (
        <ApprovalActions key={toolCall.approval_id} toolCall={toolCall} cardRef={cardRef}
          reviewBlocked={reviewBlocked} reviewMemory={reviewMemory} blocked={blocked} />
      )}
    </Disclosure>
  );
});

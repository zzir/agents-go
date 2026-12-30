import { memo, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { ActionList, ActionMenu, Button, IconButton, Label } from '@primer/react';
import { StatusLabel } from '@/lib/status';
import { AlertIcon, CheckCircleIcon, StackIcon, SyncIcon, ToolsIcon, XCircleIcon } from '@primer/octicons-react';
import { Disclosure } from '@/components/Disclosure';
import { useAsyncMarkdown } from '@/lib/markdown';
import { fmtDuration, formatTime } from '@/lib/time';
import { approvalExpiry } from '@/lib/approvalBatch';
import { type ToolCall } from '@/lib/timeline';
import { useChatActions, useChatSession, useChatTaskLookups } from '@/features/chat/ChatSessionContext';
import { RejectButton, type RejectHandle } from '@/features/chat/RejectButton';
import { ToolOutputBody, ToolTextBlock } from '@/features/chat/ToolOutputBody';
import { WorkflowSpecBody } from '@/features/chat/WorkflowSpecBody';
import { parseWorkflowSpec, type WorkflowSpec } from '@/lib/workflowArgs';
import { CHECKLIST_TOOL, parseChecklist, type ChecklistItem } from '@/lib/checklist';
import { MEMORY_MUTATIONS } from '@/lib/protocol';
import { canReviewMemory, memoryActions, MemoryChange } from '@/features/chat/MemoryChange';
import { ChecklistItems } from '@/features/chat/ChecklistItems';

interface ToolCallCardProps {
  toolCall: ToolCall;
  reviewBlocked?: boolean;
  live?: boolean;
  reading?: boolean;
  onRead?: () => void;
  // The task offers, passed by the transcript that anchors the task, not read
  // from the session: the same card renders a FOREIGN transcript in the
  // Inspector. Absent = no offer.
  onInspectTask?: (taskId: string) => void;
  onRetryTask?: (taskId: string) => void;
  // A checklist card that is not the timeline's newest: it stays folded, the
  // "3/5 done" in its header being all it still says (lib/checklist.ts).
  stale?: boolean;
}

type ArgBody =
  | { kind: 'patch' | 'command' | 'json'; text: string }
  | { kind: 'todos'; text: string; todos: ChecklistItem[] }
  | { kind: 'workflow'; text: string; spec: WorkflowSpec }
  | { kind: 'memory'; text: string; path: string };

// primaryArg picks what a tool call's card shows: the raw field with real
// newlines for the tools reviewed at approval time (patch, command,
// checklist, definition), else pretty JSON.
function primaryArg(toolName: string, args: string): ArgBody {
  try {
    const parsed = JSON.parse(args);
    if (toolName === 'apply_patch' && typeof parsed.patch === 'string') {
      return { kind: 'patch', text: parsed.patch };
    }
    if (toolName === 'save_workflow') {
      const spec = parseWorkflowSpec(args);
      if (spec) return { kind: 'workflow', text: '', spec };
    }
    if (toolName === 'exec_command' && typeof parsed.cmd === 'string') {
      const cmd = parsed.workdir ? `cd ${parsed.workdir} && ${parsed.cmd}` : parsed.cmd;
      return { kind: 'command', text: cmd };
    }
    if ((toolName === 'memory_write' || toolName === 'memory_append') && typeof parsed.text === 'string') {
      const path = typeof parsed.path === 'string' ? parsed.path
        : typeof parsed.key === 'string' ? (parsed.scope || 'session') + '/' + parsed.key : '';
      return { kind: 'memory', text: parsed.text, path };
    }
    if (toolName === CHECKLIST_TOOL) {
      const todos = parseChecklist(args);
      if (todos) return { kind: 'todos', text: '', todos };
    }
    return { kind: 'json', text: JSON.stringify(parsed, null, 2) };
  } catch {
    return { kind: 'json', text: args };
  }
}

// backgroundArg reads exec_command's background flag as the tool does: true or
// 1 is on, anything else off.
function backgroundArg(args: string): boolean {
  try {
    const b = (JSON.parse(args) as { background?: unknown }).background;
    return b === true || b === 1;
  } catch {
    return false;
  }
}

// patchFiles lists the paths a patch touches, for the card header.
function patchFiles(patch: string): string[] {
  const files: string[] = [];
  for (const line of patch.split('\n')) {
    const m = line.match(/^\*\*\* (?:Update|Add|Delete) File: (.+)$/);
    if (m) files.push(m[1].trim());
  }
  return files;
}

// diffPreview strips the patch framing so the body is just the hunks; a
// multi-file patch keeps its "*** ... File:" lines as group separators.
function diffPreview(patch: string, multiFile: boolean): string {
  return patch.split('\n').filter((line) => {
    if (line.startsWith('*** Begin Patch') || line.startsWith('*** End Patch')) return false;
    if (!multiFile && line.startsWith('*** ')) return false;
    return true;
  }).join('\n');
}

// argSummary picks a one-line header title from the call args (mono for paths
// and commands, sans for prose); null when nothing fits. apply_patch and
// spawn_task resolve theirs in the component.
function argSummary(toolName: string, args: string): { text: string; mono: boolean } | null {
  try {
    const p = JSON.parse(args);
    switch (toolName) {
      case 'exec_command':
        return typeof p.cmd === 'string' && p.cmd ? { text: p.cmd.split('\n')[0], mono: true } : null;
      case 'read_file':
        return typeof p.path === 'string' && p.path ? { text: p.path, mono: true } : null;
      case 'list_files':
        return { text: typeof p.path === 'string' && p.path ? p.path : 'working dir', mono: true };
      case 'todo_write': {
        const todos = Array.isArray(p.todos) ? p.todos : [];
        const done = todos.filter((td: { status?: string }) => td?.status === 'completed').length;
        return todos.length ? { text: `${done}/${todos.length} done`, mono: false } : null;
      }
      case 'save_workflow':
      case 'get_workflow':
        return typeof p.name === 'string' && p.name ? { text: p.name, mono: false } : null;
      case 'memory_write':
      case 'memory_append':
      case 'memory_edit':
      case 'memory_delete':
      case 'memory_view':
      case 'memory_move':
      case 'memory_read':
        if (typeof p.path === 'string' && p.path) {
          return { text: toolName === 'memory_move' && typeof p.to === 'string' ? p.path + ' → ' + p.to : p.path, mono: true };
        }
        return typeof p.key === 'string' && p.key ? { text: (typeof p.scope === 'string' && p.scope ? p.scope + '/' : '') + p.key, mono: true } : null;
      case 'memory_search':
        return typeof p.query === 'string' && p.query ? { text: p.query, mono: false } : null;
      case 'multi_tool_use.parallel': {
        const uses = Array.isArray(p.tool_uses) ? p.tool_uses : [];
        const names = uses
          .map((u: { recipient_name?: string; name?: string }) => (typeof u?.recipient_name === 'string' ? u.recipient_name.replace(/^functions\./, '') : u?.name))
          .filter(Boolean);
        return names.length ? { text: names.join(', '), mono: false } : null;
      }
      default:
        return null;
    }
  } catch {
    return null;
  }
}

// mcpArgSummary scans an MCP call's args for parameter names common across
// servers (path, query, command, …); null when nothing useful is found.
function mcpArgSummary(args: string): { text: string; mono: boolean } | null {
  try {
    const p = JSON.parse(args);
    if (typeof p !== 'object' || p === null) return null;
    const mono = ['path', 'uri', 'url', 'file', 'name', 'command', 'cmd', 'label'];
    const sans = ['query', 'q', 'search', 'prompt', 'message'];
    for (const k of mono) {
      if (typeof p[k] === 'string' && p[k]) return { text: p[k], mono: true };
    }
    for (const k of sans) {
      if (typeof p[k] === 'string' && p[k]) return { text: p[k], mono: false };
    }
    return null;
  } catch {
    return null;
  }
}

export const ToolCallCard = memo(function ToolCallCard({ toolCall, reviewBlocked, live, reading, onRead, onInspectTask, onRetryTask, stale }: ToolCallCardProps) {
  const { tool_call_id, tool_name, arguments: args, needs_approval, status, output, task, progress } = toolCall;
  const { im, pending } = useChatSession();
  const { approve: onApprove, reject: onReject } = useChatActions();
  const decision = useMemo(() => !reviewBlocked && toolCall.approvalRunId && toolCall.approval_id
    ? { run_id: toolCall.approvalRunId, approval_id: toolCall.approval_id }
    : undefined, [reviewBlocked, toolCall.approvalRunId, toolCall.approval_id]);
  const approve = useCallback((scope: 'once' | 'same' | 'all' = 'once') => {
    if (decision) onApprove?.(tool_call_id, scope, decision);
  }, [onApprove, decision, tool_call_id]);
  const { retryableByCallId, liveTaskStatusByCallId, liveTaskLabelByCallId, taskLabelById } = useChatTaskLookups();
  // Keyed by this session's call ids, so a card in a foreign transcript simply
  // misses — no live badge, no retry offer.
  const taskRetryable = retryableByCallId[tool_call_id];
  const liveTaskStatus = liveTaskStatusByCallId[tool_call_id];
  const liveTaskLabel = liveTaskLabelByCallId[tool_call_id];

  // The card that started a task is its anchor — spawn_task, or exec_command
  // in the background (invariant 97): the task id comes from the call's
  // display projection (invariant 21), or the result's Details bag before that lands.
  let inspectTaskId = task?.id || '';
  if (!inspectTaskId && typeof toolCall.extra?.task_id === 'string') {
    inspectTaskId = toolCall.extra.task_id;
  }
  // A command asked for in the background: tagged on the approval card, since
  // that is what the decision is about, and on the card after.
  const background = tool_name === 'exec_command' && backgroundArg(args);

  const sepIdx = tool_name.indexOf('__');
  const mcpServer = sepIdx > 0 ? tool_name.substring(0, sepIdx) : null;
  // The tool's own heading wins over its name, per the display contract
  // (Title is "a card heading, when the tool name is not it").
  const displayTitle = (toolCall.title || '').trim();
  const displayName = displayTitle || (sepIdx > 0 ? tool_name.substring(sepIdx + 2) : tool_name);

  // The spawn label, shown next to the name: terminal from the display
  // projection, pre-terminal from the live run event. Empty for non-task tools.
  const taskTitle = (task?.label || liveTaskLabel || '').trim();
  // The tool's one-line account of what happened ("3 files changed"), from its
  // result's display; it outranks everything inferred from the arguments below.
  const resultSummary = (toolCall.summary || '').trim();

  const body = useMemo(() => primaryArg(tool_name, args), [tool_name, args]);
  const patchFileList = body.kind === 'patch' ? patchFiles(body.text) : [];
  const multiFile = patchFileList.length > 1;
  const fileHint = patchFileList.length === 1
    ? patchFileList[0]
    : multiFile
      ? `${patchFileList[0]} +${patchFileList.length - 1}`
      : '';

  // One-line header title: the spawn label, else the result summary, else the
  // patched file(s), else an arg summary, else a task_status/task_stop's target.
  let headerSummary: { text: string; mono: boolean } | null = null;
  if (taskTitle) headerSummary = { text: taskTitle, mono: tool_name === 'exec_command' };
  else if (resultSummary) headerSummary = { text: resultSummary, mono: false };
  else if (fileHint) headerSummary = { text: fileHint, mono: true };
  else if (mcpServer) headerSummary = mcpArgSummary(args);
  else {
    headerSummary = argSummary(tool_name, args);
    if (!headerSummary && (tool_name === 'task_status' || tool_name === 'task_stop')) {
      try {
        const tid = (JSON.parse(args) as { task_id?: string }).task_id;
        const lbl = tid ? taskLabelById[tid] : '';
        if (lbl) headerSummary = { text: lbl, mono: false };
      } catch { /* unparseable args → no title */ }
    }
  }

  // Render the patch as a ```diff block through the shared markdown pipeline, so
  // it uses the same hljs theme (and dark mode) as every other code block.
  const diffText = body.kind === 'patch' ? diffPreview(body.text, multiFile) : '';
  const diffHtml = useAsyncMarkdown(diffText ? '```diff\n' + diffText + '\n```' : '');

  const pendingApproval = !!needs_approval && !status;
  const expires = pendingApproval && approvalExpiry(pending, decision);
  const reviewMemory = pendingApproval && MEMORY_MUTATIONS.has(tool_name);
  const preview = toolCall.memory_preview;
  const targets = im && reviewMemory ? memoryActions(preview) : [];
  const chooseTarget = targets.length > 0;
  const requesterOnly = !!toolCall.requester_confirmation;
  const blocked = reviewMemory && !canReviewMemory(tool_name, preview);
  // A call an abandoned pause never ran: the pause was stopped, or a newer
  // message superseded it (invariant 19).
  const notRun = status === 'not_run';
  const isRunning = !!live && !pendingApproval && !notRun && !output && status !== 'completed' && status !== 'rejected';
  const cardRef = useRef<HTMLDivElement>(null);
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
    if (!el || !pendingApproval || !decision) return;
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
  }, [pendingApproval, decision, approve, blocked, chooseTarget, requesterOnly]);
  // Follow a running tool automatically until the reader takes control.
  const [open, setOpen] = useState<boolean | null>(null);
  const shownOutput = output ?? progress;
  const streaming = output == null && !!progress;
  const failed = !!toolCall.is_error && status !== 'rejected';
  const expanded = open ?? (streaming || failed || (body.kind === 'todos' && !stale));
  const keepOpen = useCallback(() => {
    setOpen(true);
    onRead?.();
  }, [onRead]);
  useEffect(() => {
    if (streaming && reading && open === null) keepOpen();
  }, [streaming, reading, open, keepOpen]);

  // A failed result gets a badge even on cards that would otherwise stay quiet;
  // it outranks 'approved' but not 'rejected' (a rejection is not the tool failing).
  const showStatus = status === 'approved' || status === 'rejected' || pendingApproval || (isRunning && (!streaming || !expanded)) || failed || notRun;
  const statusLabel = status === 'rejected' ? 'rejected'
    : failed ? 'error'
    : notRun ? 'not run — ' + (toolCall.not_run === 'expired' ? 'approval expired' : toolCall.not_run === 'superseded' ? 'superseded by a newer message' : 'stopped')
    : status === 'approved' ? 'approved'
    : pendingApproval ? 'pending'
    : tool_name === 'exec_command' && !streaming ? 'processing…'
    : 'running…';
  const statusVariant = status === 'rejected' ? 'danger'
    : failed ? 'danger'
    : notRun ? 'secondary'
    : status === 'approved' ? 'success'
    : pendingApproval ? 'attention'
    : 'accent';

  const taskStatus = task?.status || liveTaskStatus;
  const canInspect = inspectTaskId && onInspectTask;
  const canRetry = task?.status === 'failed' && taskRetryable && inspectTaskId && onRetryTask;
  const error = failed || status === 'rejected' || taskStatus === 'failed';
  const complete = taskStatus ? taskStatus === 'completed' : status === 'completed';
  const icon = error ? XCircleIcon : pendingApproval ? AlertIcon : complete ? CheckCircleIcon : ToolsIcon;
  const repeatsCommand = (expanded || pendingApproval) && body.kind === 'command' && !taskTitle && !resultSummary;
  const headerLabel = (
    <>
      <span className="ToolCallCard-title">
        <span className="ToolCallCard-name">{displayName}</span>
        {headerSummary && !repeatsCommand && (
          <span
            className={'ToolCallCard-tasktitle' + (headerSummary.mono ? ' ToolCallCard-tasktitle--mono' : '')}
            title={headerSummary.text}
          >{headerSummary.text}</span>
        )}
      </span>
      <span className="ToolCallCard-meta">
        {toolCall.timing && <span className="tool-elapsed">{fmtDuration(toolCall.timing.end - toolCall.timing.start)}</span>}
        {showStatus && <Label variant={statusVariant}>{statusLabel}</Label>}
        {taskStatus && <StatusLabel status={taskStatus} prefix="task" />}
        {background && <Label variant="secondary">background</Label>}
        {task?.attempt && task.attempt > 1 ? <Label variant="secondary">{'attempt ' + task.attempt}</Label> : null}
        {mcpServer && <Label>{mcpServer}</Label>}
      </span>
    </>
  );

  return (
    <Disclosure
      ref={cardRef}
      icon={icon}
      label={headerLabel}
      actions={canRetry || canInspect ? <>
        {canRetry && <IconButton icon={SyncIcon} variant="invisible" size="small" aria-label="Retry task" onClick={() => onRetryTask(inspectTaskId)} />}
        {canInspect && <IconButton icon={StackIcon} variant="invisible" size="small" aria-label="Inspect task" onClick={() => onInspectTask(inspectTaskId)} />}
      </> : null}
      forceOpen={pendingApproval || undefined}
      open={expanded}
      onToggle={() => expanded ? setOpen(false) : keepOpen()}
      className={'ToolCallCard' + (error ? ' ToolCallCard--error' : pendingApproval ? ' ToolCallCard--pending' : complete ? ' ToolCallCard--complete' : '')}
    >
      {reviewMemory && preview && !blocked ? (
        <MemoryChange tool={tool_name} preview={preview} im={im} />
      ) : body.kind === 'patch' ? (
        <div className="ToolCallCard-diff markdown-body" dangerouslySetInnerHTML={{ __html: diffHtml }} />
      ) : body.kind === 'workflow' ? (
        <WorkflowSpecBody spec={body.spec} pending={pendingApproval} />
      ) : body.kind === 'memory' ? (
        <div className="ToolCallCard-memory">
          <div className="ToolCallCard-memory-head"><bdi>{body.path}</bdi></div>
          <pre className="ToolCallCard-memory-text">{body.text}</pre>
        </div>
      ) : body.kind === 'todos' ? (
        <ChecklistItems items={body.todos} />
      ) : pendingApproval ? (
        <pre>{body.text}</pre>
      ) : (
        <ToolTextBlock label={body.kind === 'command' ? 'Command' : 'Arguments'} text={body.text} onRead={keepOpen} />
      )}
      {task?.summary && <ToolTextBlock label="Task result" text={task.summary} onRead={keepOpen} />}
      {shownOutput != null && <ToolOutputBody output={shownOutput} live={streaming} onRead={keepOpen} />}
      {blocked && (
        <p role="alert">{preview?.error || 'No valid preview is available.'} Reject this request and ask the agent to propose the change again.</p>
      )}
      {pendingApproval && toolCall.command_review && (
        <p className="color-fg-muted">{toolCall.command_review === 'allow' ? 'Reviewer suggests approval. Check the command before deciding.'
          : toolCall.command_review === 'block' ? 'Reviewer recommends rejecting this command.'
          : toolCall.command_review === 'ask' ? 'Reviewer needs your judgment.'
          : 'Reviewer unavailable. Check the command manually.'}</p>
      )}
      {expires && <p className="FormControl-caption">Approval expires <time dateTime={expires}>{formatTime(expires, 'long')}</time>.</p>}
      {pendingApproval && requesterOnly && <p className="color-fg-muted">Waiting for the requester to confirm the channel post in Slack.</p>}
      {pendingApproval && !decision && <p role="alert">Missing approval details. Refresh the conversation before deciding.</p>}
      {pendingApproval && decision && (onApprove || onReject) && (
        <div className="ToolCallCard-approval" key={toolCall.approval_id}>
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
              <ActionMenu.Button size="small" variant="invisible">Trust for this session</ActionMenu.Button>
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
    </Disclosure>
  );
});

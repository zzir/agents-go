import { useMemo } from 'react';
import { Label } from '@primer/react';
import { StatusLabel } from '@/lib/status';
import type { ToolCall } from '@/lib/timeline';
import { useChatSession, useChatTaskLookups } from './ChatSessionContext';
import { executedAction, toolDuration, toolSummary, type ArgBody } from './toolPresentation';

interface HeaderProps {
  toolCall: ToolCall;
  body: ArgBody;
  live?: boolean;
  expanded: boolean;
  pendingApproval: boolean;
  taskStatus?: string;
}

function actionName(call: ToolCall, failed: boolean) {
  const { tool_name: tool, status, needs_approval, progress, output } = call;
  if (tool === 'exec_command') {
    if (needs_approval && !status) return 'Run this command?';
    if (failed) return 'Command failed';
    if (progress && output == null) return 'Running';
    return executedAction(call) ?? 'Command';
  }
  return executedAction(call) ?? tool;
}

export function ToolCallHeader({ toolCall, body, live, expanded, pendingApproval, taskStatus }: HeaderProps) {
  const { tool_name, tool_call_id, arguments: args, task, status, output } = toolCall;
  const { liveTaskLabelByCallId, taskLabelById } = useChatTaskLookups();
  const { workspaceBound } = useChatSession();
  const taskTitle = (task?.label || liveTaskLabelByCallId[tool_call_id] || '').trim();
  const result = toolCall.summary?.trim() || '';
  // Display projections win over anything inferred from arguments.
  const headerSummary = useMemo(() => {
    if (taskTitle) return { text: taskTitle, mono: tool_name === 'exec_command' };
    if (result) return { text: result, mono: false };
    return toolSummary(tool_name, args, body, taskLabelById);
  }, [tool_name, args, body, taskTitle, result, taskLabelById]);
  const background = body.kind === 'command' && body.background;
  const streaming = output == null && !!toolCall.progress;
  const failed = !!toolCall.is_error && status !== 'rejected';
  const elapsed = toolCall.timing && toolDuration(toolCall.timing.end - toolCall.timing.start, failed);
  // A call an abandoned pause never ran: the pause was stopped, or a newer
  // message superseded it (invariant 19).
  const notRun = status === 'not_run';
  const isRunning = !!live && !pendingApproval && !notRun && !output && status !== 'completed' && status !== 'rejected';
  const sepIdx = tool_name.indexOf('__');
  const mcpServer = sepIdx > 0 ? tool_name.substring(0, sepIdx) : null;
  // The tool's own heading wins over its name, per the display contract
  // (Title is "a card heading, when the tool name is not it").
  const displayTitle = (toolCall.title || '').trim();
  const displayName = displayTitle || (mcpServer ? tool_name.substring(sepIdx + 2) : actionName(toolCall, failed));

  // A failed result gets a badge even on cards that would otherwise stay quiet;
  // it outranks 'approved' but not 'rejected' (a rejection is not the tool failing).
  const runningInTitle = tool_name === 'exec_command' && streaming && expanded && !displayTitle;
  const showStatus = status === 'approved' || status === 'rejected' || (isRunning && !runningInTitle) || failed || notRun;
  const statusLabel = status === 'rejected' ? 'rejected'
    : failed ? 'error'
    : notRun ? 'not run — ' + (toolCall.not_run === 'expired' ? 'approval expired' : toolCall.not_run === 'superseded' ? 'superseded by a newer message' : 'stopped')
    : status === 'approved' ? 'approved'
    : tool_name === 'exec_command' && !streaming ? 'processing…'
    : 'running…';
  const statusVariant = status === 'rejected' ? 'danger'
    : failed ? 'danger'
    : notRun ? 'secondary'
    : status === 'approved' ? 'success'
    : 'accent';

  const repeatsCommand = (expanded || pendingApproval) && body.kind === 'command' && !taskTitle && !result;
  return (
    <>
      <span className="ToolCallCard-title">
        <span className="ToolCallCard-name" title={tool_name}>{displayName}</span>
        {headerSummary && !repeatsCommand && (
          <span
            className={'ToolCallCard-tasktitle' + (headerSummary.mono ? ' ToolCallCard-tasktitle--mono' : '')}
            title={headerSummary.text}
          >{headerSummary.text}</span>
        )}
      </span>
      <span className="ToolCallCard-meta">
        {body.kind === 'patch' && (body.added > 0 || body.removed > 0) && (
          <span className="ToolCallCard-changes">
            <span>+{body.added}</span> <span>−{body.removed}</span>
          </span>
        )}
        {pendingApproval && body.kind === 'command' && <span>{workspaceBound ? 'Session workspace' : tool_name}</span>}
        {elapsed && <span className="tool-elapsed">{elapsed}</span>}
        {showStatus && <Label variant={statusVariant}>{statusLabel}</Label>}
        {taskStatus && <StatusLabel status={taskStatus} prefix="task" />}
        {background && <Label variant="secondary">background</Label>}
        {task?.attempt && task.attempt > 1 ? <Label variant="secondary">{'attempt ' + task.attempt}</Label> : null}
        {mcpServer && <Label>{mcpServer}</Label>}
      </span>
    </>
  );
}

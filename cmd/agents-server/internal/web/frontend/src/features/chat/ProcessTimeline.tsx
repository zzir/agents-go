import { useCallback, useState } from 'react';
import { Label, Spinner } from '@primer/react';
import { ArrowSwitchIcon, CheckCircleIcon, ChevronRightIcon, ClockIcon, EyeClosedIcon, EyeIcon, XCircleIcon } from '@primer/octicons-react';
import { DIAGNOSTIC_LABELS, type RunDiagnostic } from '@/lib/protocol';
import type { ToolCall, TurnPart } from '@/lib/timeline';
import { ToolCallCard } from '@/features/chat/ToolCallCard';
import { CHECKLIST_TOOL } from '@/lib/checklist';
import { useChatSession, useChatActions } from '@/features/chat/ChatSessionContext';
import { AgentAvatar } from '@/components/AgentAvatar';
import { confirmedCompletion, toolDuration } from './toolPresentation';

export function WorkingStatus({ compacting }: { compacting: boolean }) {
  return (
    <div className="process-working" role="status">
      <Spinner size="small" srText={null} />
      {compacting ? 'Compacting context…' : 'Working…'}
    </div>
  );
}

function TimelineThinking({ content }: { content: string }) {
  return (
    <div className="pt-entry">
      <div className="pt-thinking">{content}</div>
    </div>
  );
}

function TimelineHandoff({ part }: { part: Extract<TurnPart, { type: 'handoff' }> }) {
  const { agentAvatars } = useChatSession();
  return (
    <div className="pt-entry">
      <div className="pt-handoff">
        <ArrowSwitchIcon size={14} />
        {part.from && part.to ? (
          <span className="pt-handoff-agents">
            <AgentAvatar name={part.from} avatar={part.fromId ? agentAvatars[part.fromId] : undefined} size={20} />
            {part.from}
            <span className="pt-handoff-arrow">→</span>
            <AgentAvatar name={part.to} avatar={part.toId ? agentAvatars[part.toId] : undefined} size={20} />
            {part.to}
          </span>
        ) : (
          <span>{part.content}</span>
        )}
      </div>
    </div>
  );
}

// DiagnosticBadge reports trouble the run survived (retries, a fallback model):
// it sits on the process group, not in the transcript, since it describes how
// the turn went, not what the agent said.
function DiagnosticBadge({ diagnostics }: { diagnostics?: RunDiagnostic[] }) {
  if (!diagnostics || diagnostics.length === 0) return null;
  // Counted by kind: three retries is one fact, not three.
  const counts = new Map<string, number>();
  for (const d of diagnostics) counts.set(d.type, (counts.get(d.type) || 0) + 1);
  const summary = [...counts.entries()]
    .map(([type, n]) => (DIAGNOSTIC_LABELS[type] || type) + (n > 1 ? ' ×' + n : ''))
    .join(', ');
  const detail = diagnostics
    .map(d => (DIAGNOSTIC_LABELS[d.type] || d.type) + (d.message ? ': ' + d.message : ''))
    .join('\n');
  return (
    <Label variant="attention" className="process-status" title={detail}>{summary}</Label>
  );
}

interface ProcessTimelineProps {
  parts: TurnPart[];
  live: boolean;
  reasoning: string | null;
  // The turn's answer text has started streaming, so this group's thinking/tool
  // phase is done even while the run is still live.
  textStreaming?: boolean;
  reading?: boolean;
}

function inProgress(tc: ToolCall) {
  return tc.output === null && (!tc.status || tc.status === 'approved') && !tc.is_error;
}

// Only the trailing group follows the live run. Folding prior steps keeps
// pending decisions visible and leaves live tool output mounted.
export function ProcessTimeline({ parts, live, reasoning, textStreaming, reading }: ProcessTimelineProps) {
  // The live run's state (compaction, diagnostics) belongs to the executing
  // group only; a settled group shows none of it.
  const { compacting, diagnostics, checklist } = useChatSession();
  const { inspectTask, retryTask } = useChatActions();
  // null = auto (open while live, closed once done); true/false = user override.
  const [expanded, setExpanded] = useState<boolean | null>(null);
  const [showThinking, setShowThinking] = useState(false);
  // Folding older steps must not discard a live snapshot when its result lands.
  const [retained, setRetained] = useState<string[]>([]);
  const keepOpen = useCallback((id?: string) => {
    setExpanded(previous => previous ?? true);
    if (id) setRetained(ids => ids.includes(id) ? ids : [...ids, id]);
  }, []);

  let thinkingCount = live && reasoning ? 1 : 0;
  let toolCount = 0;
  let handoffCount = 0;
  let first = Infinity;
  let last = -Infinity;
  let timed = 0;
  let pendingCount = 0;
  let failedCount = 0;
  let completedCount = 0;
  let skippedCount = 0;
  let skippedLabel = '';
  const runningTools: ToolCall[] = [];
  let commandWithoutProgress = false;
  for (const p of parts) {
    if (p.type === 'tools') {
      toolCount += p.toolCalls.length;
      for (const tc of p.toolCalls) {
        // Use the wall-clock span so parallel calls do not double-count time.
        if (tc.timing) {
          first = Math.min(first, tc.timing.start);
          last = Math.max(last, tc.timing.end);
          timed++;
        }
        if (tc.needs_approval && !tc.status) pendingCount++;
        else if (tc.is_error && tc.status !== 'rejected') failedCount++;
        else if (tc.status === 'not_run' || tc.status === 'rejected') {
          skippedCount++;
          skippedLabel = tc.status === 'rejected' ? 'Rejected'
            : tc.not_run === 'expired' ? 'Approval expired' : tc.not_run === 'superseded' ? 'Skipped' : 'Stopped';
        } else if (tc.status === 'completed' || tc.output !== null) {
          if (confirmedCompletion(tc)) completedCount++;
        } else if (inProgress(tc)) {
          // A command call can still be waiting for its checks and reviewer.
          if (tc.tool_name === 'exec_command' && !tc.progress && !tc.status) commandWithoutProgress = true;
          runningTools.push(tc);
        }
      }
    } else if (p.type === 'thinking') thinkingCount++;
    else if (p.type === 'handoff') handoffCount++;
  }

  const stepCount = thinkingCount + toolCount + handoffCount;
  if (stepCount === 0) return null;

  // Streaming answer text ends this group's phase even while the run is live:
  // the live `reasoning` state only settles after the whole model call.
  const active = live && !textStreaming && !pendingCount;
  const runningToolCount = runningTools.length;
  const priorTools = toolCount - pendingCount - (active ? runningToolCount : 0);
  const priorCount = thinkingCount + handoffCount + priorTools;
  const keepRunning = active && runningToolCount > 0 && priorCount > 0;
  const count = priorCount || stepCount;
  // When the only collapsible content is thinking, the heading is its switch.
  const thinkingOnly = count === thinkingCount;
  const showSteps = thinkingOnly ? showThinking : expanded ?? (active || pendingCount > 0);
  const toggleSteps = () => {
    if (thinkingOnly) return setShowThinking(!showThinking);
    if (showSteps && retained.length) {
      setRetained(keepRunning ? retained.filter(id => runningTools.some(tc => tc.tool_call_id === id)) : []);
    }
    setExpanded(!showSteps);
  };
  const elapsed = timed > 0 && timed === priorCount ? toolDuration(last - first, failedCount > 0) : '';
  const settled = !active && !pendingCount && !failedCount;
  let label = '';
  if (active) {
    if (compacting) label = 'Compacting context…';
    else if (commandWithoutProgress) label = runningToolCount > 1 ? 'Processing tools…' : 'Processing command…';
    else if (runningToolCount > 1) label = 'Running ' + runningToolCount + ' tools…';
    else if (runningToolCount) label = 'Running ' + runningTools[0].tool_name + '…';
    else label = reasoning ? 'Thinking…' : 'Working…';
  }

  const errors = failedCount + (failedCount === 1 ? ' tool error' : ' tool errors');
  return (
    <div className="process-group">
      <div className="process-heading">
        {pendingCount < stepCount && (
          <button type="button" className="process-group-toggle" aria-expanded={showSteps} onClick={toggleSteps}>
            <ChevronRightIcon size={14} className="process-icon" />
            {thinkingOnly && !active ? <span>Thinking ({thinkingCount})</span> : <span>{count}{count === 1 ? ' step' : ' steps'}</span>}
            {showSteps && thinkingCount > 0 && priorTools > 0 && (
              <span className="process-time">· {priorTools}{priorTools === 1 ? ' tool call' : ' tool calls'}</span>
            )}
            {elapsed && <span className="process-time">· {elapsed}</span>}
            {active && <span className="process-active"><Spinner size="small" srText={null} />{label}</span>}
          </button>
        )}
        {pendingCount > 0 && (
          <span className="process-pending" role="status">
            <ClockIcon size={14} /> Waiting for approval
            {pendingCount > 1 && <Label variant="attention">{pendingCount} pending</Label>}
          </span>
        )}
        {settled && skippedCount > 0 && <span>{skippedCount === 1 ? skippedLabel : skippedCount + ' skipped'}</span>}
        {settled && completedCount === stepCount && (
          <span className="process-completed"><CheckCircleIcon size={14} /> Completed</span>
        )}
        {failedCount > 0 && (
          <button type="button" className="process-error-link" aria-expanded={showSteps} onClick={toggleSteps}>
            <XCircleIcon size={14} />{errors}
          </button>
        )}
        <DiagnosticBadge diagnostics={live ? diagnostics : undefined} />
        {showSteps && !thinkingOnly && thinkingCount > 0 && (
          <button type="button" className="process-group-toggle process-thinking-toggle"
            aria-expanded={showThinking} onClick={() => setShowThinking(!showThinking)}>
            {showThinking ? <EyeClosedIcon size={14} /> : <EyeIcon size={14} />}
            {showThinking ? 'Hide thinking' : 'Show thinking'} ({thinkingCount})
          </button>
        )}
      </div>
      {(showSteps || pendingCount > 0 || keepRunning || retained.length > 0) && (
        <div className="process-timeline">
          {parts.map((p, i) => {
            if (!showSteps && p.type !== 'tools') return null;
            if (p.type === 'thinking') return showThinking && <TimelineThinking key={'pt-' + i} content={p.content} />;
            if (p.type === 'handoff') return <TimelineHandoff key={'pt-' + i} part={p} />;
            if (p.type === 'tools') {
              return p.toolCalls.map((tc, index) => {
                const pending = tc.needs_approval && !tc.status;
                if (!showSteps && !pending && !(keepRunning && inProgress(tc)) && !retained.includes(tc.tool_call_id)) return null;
                return (
                  <ToolCallCard key={tc.tool_call_id + '/' + index}
                    toolCall={tc} live={live} reading={reading} onRead={keepOpen} onInspectTask={inspectTask} onRetryTask={retryTask}
                    stale={tc.tool_name === CHECKLIST_TOOL && !!checklist && tc.tool_call_id !== checklist.callId} />
                );
              });
            }
            return null;
          })}
          {showSteps && showThinking && live && reasoning && <TimelineThinking content={reasoning} />}
        </div>
      )}
    </div>
  );
}

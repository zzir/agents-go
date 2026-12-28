import { useCallback, useState } from 'react';
import { Label, Spinner } from '@primer/react';
import { ArrowSwitchIcon, ChevronRightIcon, XCircleIcon } from '@primer/octicons-react';
import { DIAGNOSTIC_LABELS, type RunDiagnostic } from '@/lib/protocol';
import { fmtDuration } from '@/lib/time';
import type { TurnPart } from '@/lib/timeline';
import { ToolCallCard } from '@/features/chat/ToolCallCard';
import { CHECKLIST_TOOL } from '@/lib/checklist';
import { useChatSession, useChatActions } from '@/features/chat/ChatSessionContext';
import { AgentAvatar } from '@/components/AgentAvatar';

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

// One collapsible group of thinking + tool-call parts. `live` marks the group
// still executing (the trailing one while its run is live): it stays open and
// shows a status label; settled groups collapse to "N steps".
export function ProcessTimeline({ parts, live, reasoning, textStreaming, reading }: ProcessTimelineProps) {
  // The live run's state (compaction, diagnostics) belongs to the executing
  // group only; a settled group shows none of it.
  const { compacting, diagnostics, checklist } = useChatSession();
  const { inspectTask, retryTask } = useChatActions();
  // null = auto (open while live, closed once done); true/false = user override.
  const [expanded, setExpanded] = useState<boolean | null>(null);
  const keepOpen = useCallback(() => setExpanded(true), []);

  let stepCount = 0;
  let first = Infinity;
  let last = -Infinity;
  let timed = 0;
  let pendingCount = 0;
  let failedCount = 0;
  let runningTool: string | null = null;
  let runningToolCount = 0;
  let commandWithoutProgress = false;
  for (const p of parts) {
    if (p.type === 'tools') {
      stepCount += p.toolCalls.length;
      for (const tc of p.toolCalls) {
        // Use the wall-clock span so parallel calls do not double-count time.
        if (tc.timing) {
          first = Math.min(first, tc.timing.start);
          last = Math.max(last, tc.timing.end);
          timed++;
        }
        if (tc.needs_approval && !tc.status) pendingCount++;
        else if (tc.is_error && tc.status !== 'rejected') failedCount++;
        else if (tc.output === null && (!tc.status || tc.status === 'approved')) {
          // A command call can still be waiting for its checks and reviewer.
          if (tc.tool_name === 'exec_command' && !tc.progress && !tc.status) commandWithoutProgress = true;
          runningToolCount++;
          runningTool ??= tc.tool_name;
        }
      }
    } else {
      stepCount++;
    }
  }
  if (live && reasoning) stepCount++;

  if (stepCount === 0) return null;

  // Streaming answer text ends this group's phase even while the run is live:
  // the live `reasoning` state only settles after the whole model call.
  const active = live && !textStreaming && !pendingCount;
  const shouldShow = pendingCount > 0 || (expanded ?? active);
  let label = stepCount + (stepCount === 1 ? ' step' : ' steps');
  if (active) {
    if (compacting) label = 'Compacting context…';
    else if (commandWithoutProgress) label = runningToolCount > 1 ? 'Processing tools…' : 'Processing command…';
    else if (runningToolCount > 1) label = 'Running ' + runningToolCount + ' tools…';
    else if (runningTool) label = 'Running ' + runningTool + '…';
    else label = reasoning ? 'Thinking…' : 'Working…';
  }

  const errors = failedCount + (failedCount === 1 ? ' tool error' : ' tool errors');
  return (
    <div className="process-group">
      <div className="process-heading">
        {pendingCount > 0 ? (
          <span className="process-pending" role="status">
            Waiting for approval
            {pendingCount > 1 && <Label variant="accent">{pendingCount} pending</Label>}
          </span>
        ) : (
          <button type="button" className="process-group-toggle" aria-expanded={shouldShow} onClick={() => setExpanded(!shouldShow)}>
            <ChevronRightIcon size={14} className="process-icon" />
            {active && <Spinner size="small" srText={null} />}
            <span>{label}</span>
            {!active && timed === stepCount && <span className="process-time">· {fmtDuration(last - first)}</span>}
          </button>
        )}
        {failedCount > 0 && (pendingCount
          ? <Label variant="danger">{errors}</Label>
          : <button type="button" className="process-error-link" aria-expanded={shouldShow} onClick={() => setExpanded(!shouldShow)}>
            <XCircleIcon size={14} />{errors}
          </button>)}
        <DiagnosticBadge diagnostics={live ? diagnostics : undefined} />
      </div>
      {shouldShow && (
        <div className="process-timeline mobile-actions">
          {parts.map((p, i) => {
            if (p.type === 'thinking') return <TimelineThinking key={'pt-' + i} content={p.content || ''} />;
            if (p.type === 'handoff') return <TimelineHandoff key={'pt-' + i} part={p} />;
            if (p.type === 'tools') {
              return p.toolCalls.map((tc, index) => (
                <ToolCallCard key={tc.tool_call_id + '/' + index}
                  toolCall={tc} live={live} reading={reading} onRead={keepOpen} onInspectTask={inspectTask} onRetryTask={retryTask}
                  stale={tc.tool_name === CHECKLIST_TOOL && !!checklist && tc.tool_call_id !== checklist.callId} />
              ));
            }
            return null;
          })}
          {live && reasoning && <TimelineThinking content={reasoning} />}
        </div>
      )}
    </div>
  );
}

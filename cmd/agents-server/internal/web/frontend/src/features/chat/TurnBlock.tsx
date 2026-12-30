import { useMemo, useRef, memo } from 'react';
import { ActionList, Button, IconButton, Tooltip } from '@primer/react';
import { ChevronRightIcon, ChevronLeftIcon, RepoForkedIcon, SyncIcon, AlertIcon, StopIcon, ShieldIcon, PlayIcon, PulseIcon } from '@primer/octicons-react';
import { Disclosure } from '@/components/Disclosure';
import { RowMenu } from '@/components/ListTable';
import { MessageCopyButton } from './MessageCopyButton';
import { ReplayDialog } from './ReplayDialog';
import { replayAvailability } from './TracePayload';
import { toast } from '@/lib/toast';
import { type TurnPart, type ErrorPart, type CancelledPart, type Branches } from '@/lib/timeline';
import type { TraceEventData } from './TracePanel';
import { lastGenerationSpan, withToolTimings } from '@/lib/traceGroups';
import { ERR } from '@/lib/protocol';
import { approvalBatch } from '@/lib/approvalBatch';
import { StreamingMarkdown } from '@/features/chat/StreamingMarkdown';
import { TextContent } from '@/features/chat/TextContent';
import { IMTurnReceipts } from '@/features/im/IMTurnReceipts';
import type { IMTurnOutcome } from '@/lib/imMessages';
import { ProcessTimeline, WorkingStatus } from '@/features/chat/ProcessTimeline';
import { useChatSession, useChatActions, useReplay } from '@/features/chat/ChatSessionContext';

// STAGE_NOTES says what a trip at each stage stopped: a guardrail runs at four
// of them, and "blocked before the model ran" misdescribes a tool-result trip.
const STAGE_NOTES: Record<string, string> = {
  input: 'The request was blocked before the model ran.',
  output: 'The response above was blocked before delivery.',
  tool_input: 'A tool call was blocked before the tool ran.',
  tool_output: "A tool's result was blocked before the model could read it.",
};

// SHARED_FILES_COPY is what the turn controls add on a workspace-bound session: a
// fork, a regenerate and an attempt switch act on the one shared working tree
// (decisions §5.28).
export const SHARED_FILES_COPY = {
  fork: "The new session shares this workspace's files.",
  regenerate: "the workspace's files keep what the first attempt changed",
  attempts: "attempts share the workspace's files",
};

// endpointTrouble recognizes the pre-flight failures a Providers edit fixes: no
// endpoint on the agent, or one it cannot reach; the messages are the runner's
// (bridge/runner.go).
export function endpointTrouble(message: string): boolean {
  return /no API key configured|names provider|provider \S+: not found|provider \S+ is out of the agent's scope/i.test(message);
}

// ERROR_TITLES is the card's first line per run.error code (protocol.md,
// "Run error codes"): what failed, in words. Raw text waits in Error details.
export const ERROR_TITLES: Record<string, string> = {
  [ERR.configError]: 'The agent could not be built from its configuration',
  [ERR.maxTurns]: 'The run hit its turn limit',
  [ERR.modelRefusal]: 'The model refused to answer',
  [ERR.toolLoop]: 'The tool calls stopped making progress',
  [ERR.toolTimeout]: 'A tool ran out of time',
  [ERR.sandboxExec]: 'The sandbox could not run the command',
  [ERR.mcp]: 'An MCP server call failed',
  [ERR.sessionBusy]: 'The session already had a run going',
  [ERR.providerError]: 'The model provider answered with an error',
  [ERR.contextOverflow]: 'The conversation no longer fits the model\'s context',
};

export function errorTitle(code?: string): string {
  return (code && ERROR_TITLES[code]) || 'The run failed';
}

interface ErrorCardProps {
  message: string;
  code?: string;
  guardrail?: string;
  stage?: string;
  onOpenProviders?: () => void;
  onOpenContext?: () => void;
  // Runs the turn again (the regenerate), when the turn can be.
  onRetry?: () => void;
  retryHint?: string;
  completedTools?: string[];
  onOpenTrace?: (opener: HTMLButtonElement) => void;
  // Folds the session, offered when the context overflowed.
  onCompact?: () => void;
}

export function ErrorCard({ message, code, guardrail, stage, onOpenProviders, onOpenContext, onRetry, retryHint, completedTools, onOpenTrace, onCompact }: ErrorCardProps) {
  // A guardrail block is not a system failure — render it as a distinct
  // "blocked" state.
  if (guardrail) {
    const label = `Blocked by guardrail “${guardrail}”`;
    const note = STAGE_NOTES[stage || ''] || 'The run was blocked by a guardrail.';
    return (
      <Disclosure icon={ShieldIcon} label={label} variant="attention" className="error-card">
        <pre>{note + '\n\n' + message}</pre>
      </Disclosure>
    );
  }
  const overflow = code === ERR.contextOverflow;
  const review = overflow && onOpenContext ? <Button size="small" onClick={onOpenContext}>Review context</Button>
    : onOpenProviders && (code === ERR.providerError || endpointTrouble(message))
      ? <Button size="small" onClick={onOpenProviders}>Open model connections</Button> : null;
  const retry = onRetry && <Button size="small" variant={review ? 'invisible' : 'default'} onClick={onRetry}>Retry</Button>;
  const retryButton = retry && retryHint ? <Tooltip text={retryHint}>{retry}</Tooltip> : retry;
  const compact = overflow && onCompact && <Button size="small" onClick={onCompact}>Compact</Button>;
  return (
    <div className="error-card error-card-failure">
      <div className="error-card-summary">
        <AlertIcon size={16} />
        <strong>{errorTitle(code)}</strong>
        {review || retryButton}
      </div>
      {onRetry && !!completedTools?.length && (
        <div className="error-card-retry-note">Completed tools include {completedTools.join(', ')}. Retry starts a new attempt. Tools may run again.</div>
      )}
      {(compact || onOpenTrace || (review && retryButton)) && (
        <div className="error-card-actions">
          {compact}
          {onOpenTrace && <Button size="small" variant="invisible" onClick={e => onOpenTrace(e.currentTarget)}>View trace</Button>}
          {review && retryButton}
        </div>
      )}
      <Disclosure label="Error details" variant="plain" className="error-card-details">
        <pre>{message}</pre>
      </Disclosure>
    </div>
  );
}

function CancelledCard({ expired }: { expired: boolean }) {
  return (
    <div className="cancelled-card">
      <StopIcon size={16} className="cancelled-card-icon" />
      <span>{expired ? 'Approval expired' : 'Run cancelled'}</span>
    </div>
  );
}

// Groups a turn's parts into render segments: texts flat in order, each run of
// thinking/tool parts between them one process group, notices last; empty texts
// split nothing.
type TurnSegment =
  | { kind: 'text'; content: string }
  | { kind: 'process'; parts: TurnPart[] };

function buildSegments(parts: TurnPart[]): { segments: TurnSegment[]; notices: (ErrorPart | CancelledPart)[] } {
  const segments: TurnSegment[] = [];
  const notices: (ErrorPart | CancelledPart)[] = [];
  for (const p of parts) {
    if (p.type === 'error' || p.type === 'cancelled') { notices.push(p); continue; }
    if (p.type === 'text') {
      if (p.content) segments.push({ kind: 'text', content: p.content });
      continue;
    }
    const last = segments[segments.length - 1];
    if (last?.kind === 'process') last.parts.push(p);
    else segments.push({ kind: 'process', parts: [p] });
  }
  return { segments, notices };
}

// Inspect the potentially long request only while the menu is mounted.
function ReplayItem({ span, loading, onSelect }: { span: TraceEventData; loading: boolean; onSelect: () => void }) {
  const issue = !span.payloadOmitted && span.data && replayAvailability(span.data, span.attachments).request;
  return (
    <ActionList.Item onSelect={onSelect} disabled={loading || !!issue} aria-haspopup="dialog">
      <ActionList.LeadingVisual><PlayIcon /></ActionList.LeadingVisual>
      Replay
      {issue && <ActionList.Description variant="block">{issue}</ActionList.Description>}
    </ActionList.Item>
  );
}

function TurnMenu({ runId, span, onTrace, onFork }: {
  runId?: string;
  span?: TraceEventData;
  onTrace?: (anchor: HTMLButtonElement | null) => void;
  onFork?: () => void;
}) {
  const { sessionId, im, workspaceBound } = useChatSession();
  const forkHint = !im && workspaceBound ? SHARED_FILES_COPY.fork : undefined;
  const { loadSpan } = useChatActions();
  const anchor = useRef<HTMLButtonElement>(null);
  const replay = useReplay();
  const { data, payloadOmitted, span_id: id } = span ?? {};
  const load = payloadOmitted && id && sessionId && runId && loadSpan ? () => loadSpan(sessionId, runId, id) : undefined;
  const canReplay = payloadOmitted ? !!load : data?.input !== undefined || data?.output !== undefined;
  if (!onTrace && !canReplay && !onFork && !replay.open) return null;
  const show = () => {
    replay.show();
    load?.().catch(() => {
      replay.close();
      toast.error('Could not load the model call');
    });
  };
  return (
    <>
      <RowMenu label="More response actions" anchorRef={anchor} align="start" width="auto">
        {onTrace && <ActionList.Item onSelect={() => onTrace(anchor.current)}>
          <ActionList.LeadingVisual><PulseIcon /></ActionList.LeadingVisual>
          Trace
        </ActionList.Item>}
        {canReplay && span && <ReplayItem span={span} onSelect={show} loading={replay.open && !!payloadOmitted} />}
        {onFork && <ActionList.Item onSelect={onFork} title={forkHint} aria-description={forkHint}>
          <ActionList.LeadingVisual><RepoForkedIcon /></ActionList.LeadingVisual>
          {im ? 'Fork privately' : 'Fork'}
        </ActionList.Item>}
      </RowMenu>
      {/* The menu unmounts its items on selection, including while the payload loads. */}
      {replay.open && !payloadOmitted && (
        <ReplayDialog data={data || {}} attachments={span?.attachments} onClose={replay.close} returnFocusRef={anchor} />
      )}
    </>
  );
}

interface TurnBlockProps {
  parts: TurnPart[];
  imOutcome?: IMTurnOutcome;
  spans?: TraceEventData[];
  displayText?: (text: string) => string;
  // Per-delta live text, set on the ONE live turn only (null elsewhere), so a
  // delta re-renders that turn and no other — the memo boundary below.
  streaming: string | null;
  reasoning: string | null;
  isLive: boolean;
  reading?: boolean;
  // The user message this turn answers, or null. Regenerating branches back to
  // its ENTRY id (not a row id) and runs again.
  prompt: { entryId?: string; content?: string } | null;
  duration?: string;
  // The run's output throughput ("233 tok/s"), shown in the duration's place
  // while showSpeed; a click flips every turn, so the flag lives in the view.
  speed?: string;
  showSpeed?: boolean;
  onToggleSpeed?: () => void;
  messageId?: string | number;
  // Sibling attempts at this point.
  branches?: Branches;
  // The run that produced the turn, when known: the trace and the replay
  // open on it.
  runId?: string;
}

export const TurnBlock = memo(function TurnBlock({ parts, imOutcome, spans, displayText, streaming, reasoning, isLive, reading, prompt, duration, speed, showSpeed, onToggleSpeed, messageId, branches, runId }: TurnBlockProps) {
  // Live-run state applies to the live turn only — every read below is gated
  // on isLive.
  const { sessionId, running, compacting, workspaceBound, im } = useChatSession();
  const { regenerate, fork, switchBranch, openSettings, approveAll, openTrace, openContext, compact } = useChatActions();
  // On a bound session the attempts and forks share the workspace's files,
  // and the controls say so (decisions §5.28).
  const shared = workspaceBound ? SHARED_FILES_COPY : null;
  const isEmpty = parts.length === 0 && !streaming && !reasoning;
  // A turn paused on a decision offers no fork, regenerate or attempt switch:
  // the decision is what it waits for, and a branch here would abandon it.
  const pendingCalls = parts.flatMap(p => p.type === 'tools' ? p.toolCalls.filter(tc => tc.needs_approval && !tc.status) : []);
  const awaitingDecision = pendingCalls.length > 0;
  const batch = !isLive && !im && approveAll ? approvalBatch(pendingCalls) : null;

  const { segments, notices } = useMemo(() => buildSegments(withToolTimings(parts, spans)), [parts, spans]);

  // While live, the trailing process group is the executing one (live reasoning
  // and status attach there); if the tail is text or empty, a tail group holds
  // streaming reasoning.
  const lastSeg = segments[segments.length - 1];
  const activeIdx = isLive && lastSeg?.kind === 'process' ? segments.length - 1 : -1;
  const liveTail = isLive && activeIdx === -1 && !!reasoning;

  const reply = !isLive && imOutcome?.reply?.text;
  const turnText = useMemo(
    () => reply || parts.flatMap(p => p.type === 'text' ? [p.content] : []).join('\n\n'),
    [parts, reply],
  );

  const regenEntryId = prompt?.entryId;
  const rerun = !isLive && !running && !awaitingDecision && regenEntryId && prompt?.content && regenerate
    ? () => regenerate(regenEntryId) : undefined;
  // One Retry on the error replaces Regenerate. A guardrail block stays distinct.
  const failure = notices.find(p => p.type === 'error' && !p.guardrail);
  const completedTools = failure && rerun ? [...new Set(parts.flatMap(p => p.type === 'tools'
    ? p.toolCalls.filter(tc => tc.status === 'completed' && !tc.is_error).map(tc => tc.tool_name) : []))] : undefined;
  const onFork = !awaitingDecision && messageId && fork ? () => fork(String(messageId)) : undefined;
  // An earlier run may have an id before its trace page is loaded.
  const trace = runId && spans?.length !== 0 && !failure ? (anchor: HTMLButtonElement | null) => openTrace(runId, anchor) : undefined;
  const generation = !isLive && runId ? lastGenerationSpan(spans) : undefined;
  const showBranches = !awaitingDecision && branches && branches.tips.length > 1 && switchBranch;

  return (
    <div className="message message-turn">
      {segments.map((seg, i) =>
        seg.kind === 'text'
          ? <TextContent key={'seg-' + i} content={seg.content} displayText={displayText} />
          : <ProcessTimeline
              key={'seg-' + i}
              parts={seg.parts}
              live={i === activeIdx}
              reading={i === activeIdx && reading}
              reasoning={i === activeIdx ? reasoning : null}
              textStreaming={i === activeIdx && !!streaming}
            />
      )}
      {liveTail && (
        <ProcessTimeline parts={[]} live reasoning={reasoning} textStreaming={!!streaming} />
      )}
      {streaming && <StreamingMarkdown text={streaming} displayText={displayText} />}
      {reply && !(lastSeg?.kind === 'text' && lastSeg.content === reply) && (
        <TextContent content={reply} displayText={displayText} />
      )}
      {!isLive && imOutcome && <IMTurnReceipts outcome={imOutcome} />}
      {notices.map((part, i) => (
        part.type === 'cancelled'
          ? <CancelledCard key={'notice-' + i} expired={parts.some(p => p.type === 'tools' && p.toolCalls.some(tc => tc.not_run === 'expired'))} />
          : <ErrorCard key={'notice-' + i} message={part.content || 'Unknown error'} code={part.code} guardrail={part.guardrail} stage={part.stage}
              onOpenProviders={openSettings ? () => openSettings('providers') : undefined}
              onRetry={part === failure ? rerun : undefined}
              retryHint={shared?.regenerate}
              completedTools={completedTools}
              onOpenTrace={runId ? opener => openTrace(runId, opener) : undefined}
              onOpenContext={openContext}
              onCompact={!running && !compacting && !awaitingDecision ? compact : undefined} />
      ))}
      {isLive && (compacting ? activeIdx === -1 && !liveTail : isEmpty) && (
        <WorkingStatus compacting={compacting} />
      )}
      {sessionId && batch && approveAll && (
        <div className="turn-approve-all">
          <Button size="small" variant="primary" onClick={() => approveAll(sessionId, batch)}>Approve all ({batch.tool_call_ids.length})</Button>
        </div>
      )}
      {!isLive && (turnText || (rerun && !failure) || onFork || trace || generation || showBranches || duration) && (
        <div className="turn-actions">
          {showBranches && (
            <span className="branch-switcher">
              <IconButton
                icon={ChevronLeftIcon}
                variant="invisible"
                size="small"
                aria-label={shared ? 'Previous attempt — ' + shared.attempts : 'Previous attempt'}
                disabled={running || branches.active === 0}
                onClick={() => switchBranch(branches.tips[branches.active - 1])}
              />
              <span className="branch-count">{branches.active + 1} / {branches.tips.length}</span>
              <IconButton
                icon={ChevronRightIcon}
                variant="invisible"
                size="small"
                aria-label={shared ? 'Next attempt — ' + shared.attempts : 'Next attempt'}
                disabled={running || branches.active >= branches.tips.length - 1}
                onClick={() => switchBranch(branches.tips[branches.active + 1])}
              />
            </span>
          )}
          {turnText && <MessageCopyButton text={turnText} />}
          {rerun && !failure && (
            <IconButton
              icon={SyncIcon}
              variant="invisible"
              size="small"
              aria-label={shared ? 'Regenerate — ' + shared.regenerate : 'Regenerate'}
              onClick={rerun}
            />
          )}
          {(trace || generation || onFork) && (
            <TurnMenu key={`${runId}/${generation?.span_id}`} runId={runId} span={generation} onTrace={trace} onFork={onFork} />
          )}
          {duration && (speed && onToggleSpeed
            ? <Tooltip text={showSpeed ? 'Duration: ' + duration : 'Speed: ' + speed}>
                <Button size="small" variant="invisible" className="turn-duration" onClick={onToggleSpeed}>{showSpeed ? speed : duration}</Button>
              </Tooltip>
            : <span className="turn-duration">{duration}</span>)}
        </div>
      )}
    </div>
  );
});

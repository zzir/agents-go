import { Fragment, useEffect, useId, useRef, useState, useMemo } from 'react';
import { ActionList, Button, CounterLabel, IconButton, Tooltip, useConfirm } from '@primer/react';
import {
  CheckIcon, ChevronRightIcon, CopyIcon, StackIcon, SyncIcon, TerminalIcon, WorkflowIcon,
} from '@primer/octicons-react';
import { SidePanel } from '@/layout/SidePanel';
import { LensHead } from '@/layout/LensHead';
import { CompactEmpty } from '@/components/CompactEmpty';
import { Loading } from '@/components/Loading';
import { LoadError } from '@/components/LoadError';
import { RowMenu } from '@/components/ListTable';
import { StopButton } from '@/components/StopButton';
import { Disclosure } from '@/components/Disclosure';
import { ToolDetails } from './ToolDetails';
import { ToolCallCard } from '@/features/chat/ToolCallCard';
import { CHECKLIST_KEY, CHECKLIST_TOOL, latestChecklist } from '@/lib/checklist';
import { queuedInputMarkers } from '@/lib/queuedInputs';
import { StreamingMarkdown } from '@/features/chat/StreamingMarkdown';
import { TraceDetail, type TraceEventData } from '@/features/chat/TracePanel';
import { MarkdownContent } from './MarkdownContent';
import { fmtDuration, formatTime } from '@/lib/time';
import { approvalExpiry } from '@/lib/approvalBatch';
import { itemDuration, reportedWorkflowFailure, stepRows, workflowStepGate, type BackgroundItem } from '@/lib/background';
import type { TaskViewState } from '@/lib/taskEvents';
import { findToolCall, type TurnPart } from '@/lib/timeline';
import { useChatActions, useChatSession, useChatBackground } from '@/features/chat/ChatSessionContext';
import { RejectButton } from '@/features/chat/RejectButton';
import { useDecisionHold } from '@/features/chat/useDecisionHold';
import { AgentAvatar } from '@/components/AgentAvatar';
import { api } from '@/lib/api';
import { toast } from '@/lib/toast';
import { StatusIcon, statusText } from '@/lib/status';
import { isLive } from '@/lib/streamReducer';
import { useCopy, useNowTicker } from '@/lib/hooks';
import { diagnosticTooltip } from './errorSummary';

// The panel behind the top bar's Tasks button: spawned tasks and workflow
// executions in one list, under the one word "Tasks" — invariant 36.

// The list's group order: live work first, then terminal states by kind.
const GROUPS: Array<{ title: string; status: BackgroundItem['status'] }> = [
  { title: 'Active', status: 'working' },
  { title: 'Failed', status: 'failed' },
  { title: 'Completed', status: 'completed' },
  { title: 'Cancelled', status: 'cancelled' },
];

function TaskErrorNotice({ message }: { message: string }) {
  const { copy, copied } = useCopy();
  return (
    <div className="task-error">
      <div className="task-error-head">
        Error details
        <IconButton icon={copied ? CheckIcon : CopyIcon} aria-label={copied ? 'Copied' : 'Copy error'}
          size="small" variant="invisible" onClick={() => void copy(message)} />
      </div>
      <div className="task-reason" tabIndex={0}>{message}</div>
    </div>
  );
}

function attemptText(item: BackgroundItem) {
  if (!item.attempt || (item.attempt === 1 && !item.retryable)) return '';
  return 'Attempt ' + item.attempt + (item.maxAttempts ? ' of ' + item.maxAttempts : '');
}

export function BackgroundListPanel({ onClose, loading }: { onClose: () => void; loading: boolean }) {
  const items = useChatBackground();
  const { tasksError, agentNames } = useChatSession();
  const { inspectTask: onOpen, stopTask, retryTask, retryTasks } = useChatActions();
  const now = useNowTicker(items.some(it => isLive(it.status)));
  const [hideCompleted, setHideCompleted] = useState(false);
  const groups = useMemo(() => GROUPS
    .map(g => ({
      ...g,
      items: items.filter(it => g.status === 'working' ? isLive(it.status) : it.status === g.status)
        .sort((a, b) => (b.createdAt || 0) - (a.createdAt || 0)),
    }))
    .filter(g => g.items.length > 0), [items]);

  return (
    <SidePanel icon={StackIcon} title="Tasks" count={items.length} onClose={onClose}>
      {tasksError && <LoadError what="background tasks" error={tasksError} onRetry={retryTasks} />}
      {items.length === 0 && !tasksError && (loading ? <Loading kind="list" /> : <CompactEmpty icon={StackIcon} title="No background work">Tasks and workflows for this session will appear here.</CompactEmpty>)}
      {groups.length > 0 && (
        <div className="task-counts">
          {groups.map(g => (
            <span key={g.status}><StatusIcon status={g.status} decorative />{g.items.length} {g.title.toLowerCase()}</span>
          ))}
        </div>
      )}
      {groups.map(g => (
        <section key={g.title} className="task-group">
          <h3 className="task-group-title">
            {g.status === 'completed' ? (
              <button type="button" aria-expanded={!hideCompleted} onClick={() => setHideCompleted(hidden => !hidden)}>
                <ChevronRightIcon size={14} className="process-icon" />{g.title} <CounterLabel>{g.items.length}</CounterLabel>
              </button>
            ) : <>{g.title} <CounterLabel>{g.items.length}</CounterLabel></>}
          </h3>
          <div className="lens-list" hidden={g.status === 'completed' && hideCompleted}>
            {g.items.map(it => {
              const agent = it.requestedBy && (agentNames?.[it.requestedBy] || it.requestedBy.slice(0, 8));
              const pending = it.status === 'input_required';
              const elapsed = itemDuration(it, now);
              const attempt = attemptText(it);
              const failure = diagnosticTooltip(it.error);
              return (
                <div key={it.id} className="lens-row task-row">
                  <Tooltip {...failure}>
                    <button type="button" data-lens-item={it.id} className="task-row-open" onClick={() => onOpen(it.id)}
                      data-workflow-failure={reportedWorkflowFailure(it) || undefined}>
                      <span className="task-row-head">
                        <StatusIcon status={it.status} />
                        <span className="task-row-label">
                          <span className="lens-row-name" title={it.label}>{it.label}</span>
                          {it.kind === 'workflow' && <WorkflowIcon size={14} className="task-row-kind" aria-label="Workflow" />}
                          {it.kind === 'command' && <TerminalIcon size={14} className="task-row-kind" aria-label="Command" />}
                        </span>
                        {!it.retryable && <ChevronRightIcon className="lens-row-chevron" />}
                      </span>
                      <span className="task-row-meta">
                        {it.kind === 'task' ? 'Subagent' : it.kind === 'workflow' ? 'Workflow' : 'Command'}
                        {elapsed && <span className="lens-row-duration"> · {elapsed}</span>}
                        {attempt && <> · <span className="task-attempt" title={attempt}>{attempt}</span></>}
                      </span>
                      {failure.text && <span className="task-row-failure">{failure.text}</span>}
                      {pending && it.activity && <span className="task-row-activity">{it.activity}</span>}
                      {pending && <span className="task-row-approval">Approval requested{agent && <> by <bdi>{agent}</bdi></>}</span>}
                    </button>
                  </Tooltip>
                  {it.summary && !it.error && !isLive(it.status) && (
                    <Disclosure variant="plain" label="View result" className="task-row-result">
                      <ToolDetails task={it} onInspect={() => onOpen(it.id)} />
                    </Disclosure>
                  )}
                  {it.retryable && (
                    <IconButton icon={SyncIcon} size="small" variant="invisible" className="task-row-retry"
                      aria-label="Retry task" tooltipDirection="sw" onClick={() => retryTask(it.id)} />
                  )}
                  {isLive(it.status) && (
                    <div className="task-row-actions">
                      {pending && <Button size="small" onClick={() => onOpen(it.id)}>Review</Button>}
                      {!pending && <span className="task-row-activity" title={it.activity}>{it.activity || 'Running'}</span>}
                      <StopButton label="Stop task" className="task-row-stop" onClick={() => stopTask(it.id)} />
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        </section>
      ))}
    </SidePanel>
  );
}

// TaskViewHandoff is the agent switch inside a task's transcript — the
// avatars when the event carried the config ids, the plain line otherwise.
function TaskViewHandoff({ part }: { part: Extract<TurnPart, { type: 'handoff' }> }) {
  const { agentAvatars } = useChatSession();
  if (!part.from || !part.to) return <div className="task-view-handoff">{part.content}</div>;
  return (
    <div className="task-view-handoff pt-handoff-agents">
      <AgentAvatar name={part.from} avatar={part.fromId ? agentAvatars[part.fromId] : undefined} size={20} />
      {part.from}
      <span className="pt-handoff-arrow">→</span>
      <AgentAvatar name={part.to} avatar={part.toId ? agentAvatars[part.toId] : undefined} size={20} />
      {part.to}
    </div>
  );
}

function MdBlock({ text }: { text: string }) {
  return <MarkdownContent className="markdown-body task-view-text" text={text} />;
}

interface BackgroundDetailPanelProps {
  item: BackgroundItem;
  view: TaskViewState | null;
  onBack: () => void;
  onClose: () => void;
  onRetryView?: () => void;
}

// BackgroundMissingPanel stands in for the detail lens while a deep-linked task
// is not in the session's list (still loading, removed with its session, or
// never carried by a fork's copy): it says so and leads back to the list.
export function BackgroundMissingPanel({ taskId, loading, onBack, onClose }: { taskId: string; loading: boolean; onBack: () => void; onClose: () => void }) {
  const count = useChatBackground().length;
  const { tasksError } = useChatSession();
  const { retryTasks } = useChatActions();
  return (
    <SidePanel icon={StackIcon} title="Tasks" count={count} onClose={onClose}>
      <LensHead onBack={onBack} backLabel="Back to tasks" id={taskId} />
      {tasksError
        ? <LoadError what="background tasks" error={tasksError} onRetry={retryTasks} />
        : loading
        ? <Loading kind="inline" />
        : <div className="trace-empty">This task is not in this session. It may have been removed or belong to another session.</div>}
    </SidePanel>
  );
}

type TaskTab = 'steps' | 'transcript' | 'trace';

// BackgroundDetailPanel is the Inspector's "task" lens: the child session's
// transcript (read-only, live-tailing while the work runs) and its trace; a
// workflow's steps share that session, so its transcript is every step in order.
export function BackgroundDetailPanel({ item, view, onBack, onClose, onRetryView }: BackgroundDetailPanelProps) {
  const { approve: onApprove, reject: onReject, stopTask, dismissTask, retryTask, retryTasks } = useChatActions();
  const { sessionId, im, tasksError, agentNames, pending } = useChatSession();
  // Tool approvals must show the child card, including its arguments and
  // the server's memory preview. Only a step gate has no such card.
  const stepGate = workflowStepGate(item);
  const approval = stepGate?.approval;
  const reviewInTranscript = item.status === 'input_required' && !stepGate;
  const decision = item.pendingDecision;
  const expires = stepGate && approvalExpiry(pending, decision);
  const call = reviewInTranscript && view && item.pendingCallId ? findToolCall(view.messages, item.pendingCallId) : null;
  const matched = call?.needs_approval && decision && call.approvalRunId === decision.run_id && call.approval_id === decision.approval_id;
  const confirm = useConfirm();
  const workflowMenu = useRef<HTMLButtonElement>(null);
  // Run again starts a NEW execution with the same brief (side effects happen
  // again, hence the confirmation); a retry resumes this one where it stopped.
  const rerunnable = !im && item.kind === 'workflow' && !isLive(item.status) && !!item.state?.workflow_id && !!sessionId;
  const runAgain = async () => {
    if (!item.state?.workflow_id || !sessionId) return;
    const reviewed = await api.workflows.get(item.state.workflow_id).catch(e => {
      toast.error(e.message);
      return null;
    });
    if (!reviewed) return;
    const confirmed = await confirm({
      title: 'Run again?',
      content: 'A new execution starts from the first step, with the same brief. Whatever the steps do — files, commands, sends — happens again.',
      confirmButtonContent: 'Run again',
    });
    // The menu item that opened the dialog has already unmounted.
    workflowMenu.current?.focus({ preventScroll: true });
    if (!confirmed) return;
    try {
      await api.workflows.run(item.state.workflow_id, { session_id: sessionId, input: item.state.input || '' }, reviewed);
      toast.success(`Started "${item.label}" again`);
    } catch (e) {
      toast.error((e as Error).message || 'Could not start the workflow');
    }
  };
  // A workflow opens on its steps: how far it got and what each cost is the
  // question a sequence gets asked; a task's only shape is its transcript.
  const [tab, setTab] = useState<TaskTab>(!reviewInTranscript && item.kind === 'workflow' ? 'steps' : 'transcript');
  const panelId = useId();
  const { held, decide } = useDecisionHold();
  const live = isLive(item.status);
  const items = useChatBackground();
  // The duration ticks while the work is live, as it does on the list row.
  const now = useNowTicker(live);
  // One trace segment per run (a retry, a workflow step), oldest first, labelled
  // only when several; "run N" not "attempt N" — a span-less attempt leaves no segment.
  const { traceSegments, spanTotal } = useMemo(() => {
    const entries = Object.entries(view?.traceRuns || {});
    const segments = entries.map(([runId, events], i) => ({
      runId,
      events: events as TraceEventData[],
      label: entries.length > 1 ? `run ${i + 1}` : undefined,
    }));
    return { traceSegments: segments, spanTotal: segments.reduce((n, s) => n + s.events.length, 0) };
  }, [view?.traceRuns]);
  // The launch log joined with each run's trace: which step ran, how it
  // ended, what it cost. Empty for a task.
  const steps = useMemo(
    () => (item.kind === 'workflow' ? stepRows(item.state, item.status, view?.traceRuns as Record<string, TraceEventData[]> | undefined) : []),
    [item.kind, item.state, item.status, view?.traceRuns],
  );
  const transcript = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (matched && tab === 'transcript') {
      transcript.current?.querySelector('.ToolCallCard--pending')?.scrollIntoView({ block: 'nearest' });
    }
  }, [matched, tab, decision?.approval_id]);
  const failure = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (item.status === 'failed' && tab === 'steps') {
      failure.current?.scrollIntoView({ block: 'nearest' });
    }
  }, [item.id, item.status, tab, steps.length]);
  // The task's checklist as its run last wrote it (checklist.md, invariant 91),
  // re-read as the transcript grows; absent when the run keeps none.
  const taskChecklist = useMemo(() => latestChecklist(view?.messages || []), [view?.messages]);
  const taskMarkers = useMemo(() => Object.values(queuedInputMarkers(view?.messages || [])).flat(), [view?.messages]);
  const [checklistMd, setChecklistMd] = useState<string | null>(null);
  const childSessionId = view?.childSessionId;
  const transcriptLen = view?.messages.length || 0;
  useEffect(() => {
    if (!childSessionId) return;
    let alive = true;
    api.sessions.memoryKey(childSessionId, CHECKLIST_KEY)
      .then(m => { if (alive) setChecklistMd(m.content || null); })
      .catch(() => { if (alive) setChecklistMd(null); });
    return () => { alive = false; };
  }, [childSessionId, transcriptLen, item.status]);

  // Keep retry in view. Starting over is a separate, confirmed menu action.
  const dismissible = reportedWorkflowFailure(item);
  const actions = [
    stepGate && tab !== 'steps' && <Button key="step" size="small" onClick={() => setTab('steps')}>Review step</Button>,
    reviewInTranscript && tab !== 'transcript' && <Button key="review" size="small" onClick={() => setTab('transcript')}>Review</Button>,
    approval && tab === 'steps' && !tasksError && onApprove && onReject && (
      <Fragment key={'decide-' + approval.callId}>
        <Button size="small" variant="primary" disabled={held(approval.callId)} onClick={() => decide(approval.callId, () => onApprove(approval.callId, 'once', approval.decision))}>Approve</Button>
        <RejectButton kind="step" disabled={held(approval.callId)} onReject={reason => decide(approval.callId, () => onReject(approval.callId, reason, approval.decision))} />
      </Fragment>
    ),
    live && <StopButton key="stop" label="Stop task" className="task-row-stop" onClick={() => stopTask(item.id)} />,
    item.retryable && <Button key="retry" size="small" onClick={() => retryTask(item.id)}>Retry</Button>,
    (rerunnable || dismissible) && (
      <RowMenu key="again" label="More workflow actions" anchorRef={workflowMenu}>
        {dismissible && <ActionList.Item onSelect={() => void dismissTask(item.id)}>Dismiss workflow notification</ActionList.Item>}
        {rerunnable && <ActionList.Item onSelect={runAgain}>Run again</ActionList.Item>}
      </RowMenu>
    ),
  ].filter(Boolean);
  const tabs: { id: TaskTab; label: string; count?: number }[] = [
    { id: 'transcript', label: 'Transcript' },
    { id: 'trace', label: 'Trace', count: spanTotal },
  ];
  if (item.kind === 'workflow') tabs.unshift({ id: 'steps', label: 'Steps', count: steps.length });
  const tabPanel = { id: panelId, role: 'tabpanel', 'aria-labelledby': panelId + '-' + tab, tabIndex: 0 };
  const viewError = tab === 'transcript' ? view?.transcriptError : view?.tracesError;
  const viewFailure = viewError && <LoadError what={tab === 'transcript' ? 'task transcript' : 'task traces'} error={viewError} onRetry={onRetryView} />;
  const attempt = attemptText(item);
  const notice = item.error
    ? <TaskErrorNotice message={item.error} />
    : item.status === 'cancelled' && item.summary && <div className="task-reason">{item.summary}</div>;
  return (
    <SidePanel icon={StackIcon} title="Tasks" count={items.length} onClose={onClose}>
      <LensHead
        onBack={onBack}
        backLabel="Back to tasks"
        marks={<><StatusIcon status={item.status} />{item.kind === 'workflow' && <WorkflowIcon size={12} className="task-row-kind" />}{item.kind === 'command' && <TerminalIcon size={12} className="task-row-kind" />}</>}
        id={item.id}
        activity={item.activity}
        figures={[itemDuration(item, now)]}
        actions={actions.length > 0 ? actions : undefined}
        separateActions={actions.length > 1}
      >
        {/* A command has no transcript and no trace: its verdict is the body. */}
        {item.kind !== 'command' && (
          <div className="lens-tabs" role="tablist" aria-label="Task views">
            {tabs.map(({ id, label, count }, i) => (
              <button key={id} type="button" role="tab" id={panelId + '-' + id} aria-controls={panelId}
                aria-selected={tab === id} tabIndex={tab === id ? 0 : -1} onClick={() => setTab(id)}
                onKeyDown={e => {
                  let next: number;
                  switch (e.key) {
                    case 'ArrowRight': next = (i + 1) % tabs.length; break;
                    case 'ArrowLeft': next = (i + tabs.length - 1) % tabs.length; break;
                    case 'Home': next = 0; break;
                    case 'End': next = tabs.length - 1; break;
                    default: return;
                  }
                  e.preventDefault();
                  setTab(tabs[next].id);
                  e.currentTarget.parentElement?.querySelectorAll('button')[next]?.focus();
                }}>
                {label}{count ? ` (${count})` : ''}
              </button>
            ))}
          </div>
        )}
      </LensHead>
      {tasksError && <LoadError what="background tasks" error={tasksError} onRetry={retryTasks} />}
      {item.kind !== 'command' && (
        <div className="task-identity">
          <strong>{item.label}</strong>
          {item.status === 'input_required' && item.requestedBy &&
            <span>Requested by <bdi>{agentNames?.[item.requestedBy] || item.requestedBy.slice(0, 8)}</bdi></span>}
          {attempt && <span>{attempt}</span>}
        </div>
      )}
      {item.kind === 'task' && notice}
      {item.kind === 'command' ? (
        <div className="task-view">
          <pre className="task-view-command">{item.label}</pre>
          {item.summary
            ? (item.error ? notice : <pre className="task-view-result">{item.summary}</pre>)
            : <div className="trace-empty">{live ? 'Running — the output is in the sandbox, under .agents/exec.' : 'No output was recorded.'}</div>}
        </div>
      ) : tab === 'steps' ? (
        <div className="task-view" {...tabPanel}>
          {viewFailure}
          {stepGate && !tasksError && !approval &&
            <LoadError what="pending step" error="Refresh the task to review the current step." onRetry={retryTasks} />}
          {stepGate && <strong>{item.activity}</strong>}
          {expires && <span className="FormControl-caption">Approval expires <time dateTime={expires}>{formatTime(expires, 'long')}</time>.</span>}
          {stepGate?.input && <pre className="task-view-result">{stepGate.input}</pre>}
          {steps.length === 0 ? (
            !notice && !viewError && <div className="trace-empty">No step has started yet.</div>
          ) : (
            <table className="wf-steps" aria-label="Workflow steps">
              <thead>
                <tr>
                  <th scope="col" className="wf-steps-index" aria-label="Step number">#</th>
                  <th scope="col">Step</th>
                  <th scope="col">Status</th>
                  <th scope="col">Verdict</th>
                  <th scope="col" className="wf-steps-num">Duration</th>
                  <th scope="col" className="wf-steps-num">Tokens</th>
                </tr>
              </thead>
              <tbody>
                {steps.map(row => (
                  <tr key={row.runId} className={row.outcome === 'running' ? 'wf-steps-live' : undefined}>
                    <td className="wf-steps-index">{row.index}</td>
                    <td className="wf-steps-name"><span>{row.name}</span>{row.retry && <span className="wf-steps-retry">Retry</span>}</td>
                    <td className="wf-steps-outcome">{row.outcome && <span className={'wf-outcome wf-outcome-' + row.outcome}>{statusText(row.outcome)}</span>}</td>
                    <td className="wf-steps-verdict">{row.verdict && <span className={'wf-outcome wf-outcome-' + row.verdict}>{row.verdict}</span>}</td>
                    <td className="wf-steps-num">{row.durationMs !== undefined ? fmtDuration(row.durationMs) : ''}</td>
                    <td className="wf-steps-num">{row.tokens && <>
                      <span><span className="sr-only">Input tokens </span>↑{row.tokens.input.toLocaleString()}</span>{' '}
                      <span><span className="sr-only">Output tokens </span>↓{row.tokens.output.toLocaleString()}</span>
                    </>}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
          {notice && <div ref={failure}>{notice}</div>}
          {item.state?.input && <div className="wf-steps-brief"><span className="wf-steps-brief-label">Brief</span>{item.state.input}</div>}
        </div>
      ) : !view && !item.childSessionId ? (
        <div {...tabPanel} className="trace-empty">This task has no child session.</div>
      ) : !view || !view.loaded ? (
        <div {...tabPanel}><Loading kind="panel" /></div>
      ) : tab === 'transcript' ? (
        <div ref={transcript} className="task-view" {...tabPanel}>
          {viewFailure}
          {reviewInTranscript && !matched && !viewError &&
            <LoadError what="pending call" error="Refresh the task to review the current request." onRetry={onRetryView} />}
          {checklistMd && (
            <div className="task-view-checklist">
              <div className="task-view-checklist-title">Checklist</div>
              <MdBlock text={checklistMd} />
            </div>
          )}
          {view.messages.map((m, i) => {
            if (m.role === 'user') {
              return <div key={i} className="task-view-user">{m.content}</div>;
            }
            if (m.role !== 'turn') return null;
            return (
              <div key={i} className="task-view-turn">
                {(m.parts as TurnPart[] | undefined)?.map((part, j) => {
                  switch (part.type) {
                    case 'text':
                      return <MdBlock key={j} text={part.content} />;
                    case 'thinking':
                      return (
                        <details key={j} className="task-view-thinking">
                          <summary>Thinking</summary>
                          <MdBlock text={part.content} />
                        </details>
                      );
                    case 'tools':
                      // A foreign transcript: approvals still route by call id, but the
                      // task offers (inspect/retry) belong to the parent's cards only.
                      return part.toolCalls.map((tc, index) => (
                        <ToolCallCard key={tc.tool_call_id + '/' + index} toolCall={tc} live={live}
                          reviewBlocked={!!tasksError || !!viewError || !reviewInTranscript || !decision || tc.approvalRunId !== decision.run_id || tc.approval_id !== decision.approval_id}
                          stale={tc.tool_name === CHECKLIST_TOOL && !!taskChecklist && tc.tool_call_id !== taskChecklist.callId} />
                      ));
                    case 'error':
                      return <TaskErrorNotice key={j} message={part.content} />;
                    case 'cancelled':
                      return <div key={j} className="task-view-error">Cancelled</div>;
                    case 'handoff':
                      return <TaskViewHandoff key={j} part={part} />;
                    default:
                      return null;
                  }
                })}
              </div>
            );
          })}
          {view.reasoning && (
            <details className="task-view-thinking" open>
              <summary>Thinking…</summary>
              <StreamingMarkdown text={view.reasoning} />
            </details>
          )}
          {view.streaming && <div className="task-view-turn"><StreamingMarkdown text={view.streaming} /></div>}
          {!viewError && view.messages.length === 0 && !view.streaming && !view.reasoning && (
            <div className="trace-empty">No transcript yet.</div>
          )}
        </div>
      ) : (
        <div className="task-view" {...tabPanel}>
          {viewFailure}
          {(!viewError || spanTotal > 0) && <TraceDetail segments={traceSegments} isLive={live} payloadSessionId={view.childSessionId} markers={taskMarkers} />}
        </div>
      )}
    </SidePanel>
  );
}

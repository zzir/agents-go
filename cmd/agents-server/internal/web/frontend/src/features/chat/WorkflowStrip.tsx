import { useState } from 'react';
import { Button, IconButton, Tooltip } from '@primer/react';
import { ChevronRightIcon, WorkflowIcon, XIcon } from '@primer/octicons-react';
import { StopButton } from '@/components/StopButton';
import { useChatActions, useChatBackground, useChatSession } from '@/features/chat/ChatSessionContext';
import { itemDuration, reportedWorkflowFailure, requestedBy } from '@/lib/background';
import { useDecisionHold } from '@/features/chat/useDecisionHold';
import { STEP_APPROVAL_TOOL } from '@/lib/protocol';
import { useNowTicker } from '@/lib/hooks';
import { StatusIcon, StatusLabel } from '@/lib/status';
import { errorSummary } from './errorSummary';
import './workflow.css';

// Only failures share a notification. Every live step keeps its own controls.
export function WorkflowStrip({ onShowFailures }: { onShowFailures: () => void }) {
  const items = useChatBackground();
  const { approve, reject, inspectTask, stopTask, retryTask, dismissTask } = useChatActions();
  const { agentNames, im } = useChatSession();
  // One flag per execution with a request in flight: two bars worked at once
  // must not free each other's buttons.
  const [busy, setBusy] = useState<Set<string>>(() => new Set());
  const { held, decide } = useDecisionHold();
  const failures = items.filter(reportedWorkflowFailure);
  const active = items.filter(it => it.kind === 'workflow' && (it.status === 'working' || it.status === 'input_required'));
  const now = useNowTicker(active.some(it => it.status === 'working'));
  if (!active.length && !failures.length) return null;

  const act = async (id: string, fn: () => Promise<void>) => {
    setBusy(prev => new Set(prev).add(id));
    try {
      await fn();
    } finally {
      setBusy(prev => { const next = new Set(prev); next.delete(id); return next; });
    }
  };

  return (
    <>
      {active.map(it => (
        <div key={it.id} className="wf-bar wf-bar-live">
          <button type="button" className="wf-bar-open" onClick={() => inspectTask(it.id)}>
            <span className="wf-bar-name" title={it.label}><WorkflowIcon size={14} />{it.label}</span>
            {it.status === 'input_required' ? (
              <span className="wf-bar-decision" title={requestedBy(it, agentNames)}>
                {it.pendingToolName === STEP_APPROVAL_TOOL
                  ? <>{it.activity || 'Step'} is waiting to start — run it?</>
                  : <>{it.activity || 'Workflow'} needs your decision{it.pendingToolName && <>: <code>{it.pendingToolName}</code></>}</>}
                {it.requestedBy && <> (requested by <bdi>{agentNames?.[it.requestedBy] || it.requestedBy.slice(0, 8)}</bdi>)</>}
              </span>
            ) : (
              <>
                <span className="wf-bar-step" title={it.activity}>{it.activity || 'Running'}</span>
                {it.progress !== undefined && (
                  <span className="wf-bar-track">
                    <span className="wf-bar-fill" style={{ width: `${it.progress * 100}%` }} />
                  </span>
                )}
                <span className="wf-bar-elapsed" title="Elapsed since this sequence started">{itemDuration(it, now)}</span>
              </>
            )}
          </button>
          <span className="wf-bar-actions mobile-actions">
            {it.status === 'input_required' && it.pendingCallId ? (
              im || !it.pendingDecision ? <Button size="small" onClick={() => inspectTask(it.id)}>Review</Button> : (
                <>
                  <Button size="small" variant="primary" disabled={busy.has(it.id) || held(it.pendingCallId)}
                    onClick={() => decide(it.pendingCallId!, () => approve?.(it.pendingCallId!, 'once', it.pendingDecision))}>Approve</Button>
                  <Button size="small" variant="danger" disabled={busy.has(it.id) || held(it.pendingCallId)}
                    onClick={() => decide(it.pendingCallId!, () => reject?.(it.pendingCallId!, undefined, it.pendingDecision))}>Reject</Button>
                </>
              )
            ) : (
              <StopButton label="Stop workflow" disabled={busy.has(it.id)} onClick={() => act(it.id, () => stopTask(it.id))} />
            )}
          </span>
        </div>
      ))}
      {failures.length > 1 ? (
        <div className="wf-bar">
          <button type="button" className="wf-bar-open" onClick={onShowFailures}>
            <StatusIcon status="failed" decorative />
            <span className="wf-bar-name">{failures.length} workflows failed</span>
            <span className="wf-bar-link">View tasks <ChevronRightIcon /></span>
          </button>
        </div>
      ) : failures.map(it => (
        <div key={it.id} className="wf-bar">
          <Tooltip text={it.error ? errorSummary(it.error) : ''} type="description" direction="n">
            <button type="button" className="wf-bar-open" onClick={() => inspectTask(it.id)}>
              <WorkflowIcon size={16} />
              <span className="wf-bar-name">{it.label}</span>
              <span className="wf-bar-status"><StatusLabel status="failed" size="small" /></span>
              <ChevronRightIcon />
            </button>
          </Tooltip>
          <span className="wf-bar-actions mobile-actions">
            {it.retryable && (
              <Button size="small" variant="invisible" className="wf-bar-retry" disabled={busy.has(it.id)} onClick={() => act(it.id, () => retryTask(it.id))}>
                Retry from here
              </Button>
            )}
            <IconButton icon={XIcon} aria-label="Dismiss workflow notification" tooltipDirection="nw"
              size="small" variant="invisible" disabled={busy.has(it.id)} onClick={() => act(it.id, () => dismissTask(it.id))} />
          </span>
        </div>
      ))}
    </>
  );
}

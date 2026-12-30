import { useEffect, useMemo, useState } from 'react';
import type { imMessages } from '@/lib/imMessages';
import { queuedInputMarkers } from '@/lib/queuedInputs';
import type { RunLabels } from '@/lib/runLabels';
import { groupTraceRuns, lastGenerationSpan } from '@/lib/traceGroups';
import type { SessionState } from '@/lib/useSessionState';
import type { ChatViewActions, InspectorPanel } from './ChatView';
import { TraceDrawer, TraceRunMissingPanel, TraceRunPanel } from './TracePanel';

interface Props {
  panel: Extract<InspectorPanel, { kind: 'trace' | 'run' }>;
  state: Pick<SessionState, 'messages' | 'traceRuns' | 'liveRunId' | 'traceBefore' | 'tracesLoaded' | 'tracesError' |
    'traceRetry' | 'before' | 'loadingEarlier' | 'earlierError'>;
  actions: Pick<ChatViewActions, 'onLoadTraces' | 'onLoadEarlier' | 'onPanelChange'>;
  labels: RunLabels;
  imView?: ReturnType<typeof imMessages>;
  focusRun: string | null;
  onOpen: (id: string) => void;
  onJump: (id: string) => void;
}

// Trace pages resolve an exchange. Message pages locate its anchor on the active branch.
export function TraceInspector({ panel, state, actions, labels, imView, focusRun, onOpen, onJump }: Props) {
  const { traceRuns, traceBefore, tracesLoaded, tracesError, liveRunId, messages, before, loadingEarlier, earlierError } = state;
  const { onLoadTraces, onLoadEarlier, onPanelChange } = actions;
  const { groups, byRun, missingParent } = useMemo(() => groupTraceRuns(traceRuns), [traceRuns]);
  const group = panel.kind === 'run' ? byRun.get(panel.runId) : undefined;
  const needsHistory = !!traceBefore && (missingParent || (panel.kind === 'run' && !group));
  useEffect(() => {
    if (needsHistory && tracesLoaded && !tracesError) onLoadTraces('all');
  }, [needsHistory, tracesLoaded, tracesError, onLoadTraces]);

  const root = group?.rootId;
  const selected = panel.kind === 'run' ? panel.runId : null;
  const anchors = useMemo(() => new Set([...Object.values(labels.userRunMap), ...Object.values(labels.turnRunMap)]), [labels]);
  const [jump, setJump] = useState<string | null>(null);
  useEffect(() => {
    if (!jump) return;
    if (jump !== selected || !root) { setJump(null); return; }
    if (loadingEarlier) return;
    if (anchors.has(root)) onJump(root);
    else if (before && !labels.staleRuns.has(root)) {
      if (!earlierError) onLoadEarlier();
      return;
    }
    setJump(null);
  }, [jump, selected, root, earlierError, loadingEarlier, anchors, onJump, before, onLoadEarlier, labels.staleRuns]);

  const markers = useMemo(() => queuedInputMarkers(messages, imView?.preview), [messages, imView]);
  const focus = useMemo(() => focusRun ? lastGenerationSpan(traceRuns[focusRun])?.span_id : undefined, [focusRun, traceRuns]);
  const shared = {
    error: tracesError, onRetry: () => onLoadTraces(state.traceRetry ?? 'latest'), onClose: () => onPanelChange(null),
  };
  const loading = !tracesLoaded || needsHistory;
  const exchange = { liveRunId, markers, staleRuns: labels.staleRuns, imRuns: imView?.runs };
  if (panel.kind === 'trace') return (
    <TraceDrawer {...shared} {...exchange} loading={loading} groups={needsHistory ? [] : groups}
      loadOlder={traceBefore ? () => onLoadTraces('older') : undefined}
      runLabels={labels.runLabels} imLabels={imView?.labels} onOpen={onOpen} />
  );

  const detail = {
    ...shared, total: traceBefore ? groups.length + '+' : groups.length, onBack: () => onPanelChange({ kind: 'trace' }),
  };
  if (!group || needsHistory) return <TraceRunMissingPanel {...detail} runId={panel.runId} loading={loading} />;
  const { rootId } = group;
  const jumpToMessage = () => {
    if (anchors.has(rootId)) return onJump(rootId);
    setJump(selected);
    if (earlierError) onLoadEarlier();
  };
  return (
    <TraceRunPanel key={rootId} {...detail} {...exchange} group={group}
      question={imView?.labels[rootId]?.title || labels.runLabels[rootId]}
      focusSpanId={focusRun && byRun.get(focusRun) === group ? focus : undefined}
      onJump={anchors.has(rootId) || (before && !labels.staleRuns.has(rootId)) ? jumpToMessage : undefined}
      jumping={!!jump && jump === selected} jumpError={earlierError} />
  );
}

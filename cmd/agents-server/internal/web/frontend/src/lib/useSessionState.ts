import { useLayoutEffect, useState, useSyncExternalStore } from 'react';
import type { TraceEventData as TraceEvent } from '@/features/chat/TracePanel';
import type { IMRun } from './im';
import { ERR, type InjectQueue, type RunDiagnostic } from './protocol';
import { isLive } from './streamReducer';
import type { TaskState, TaskViewState } from './taskEvents';
import type { EntryView, TimelineEntry } from './timeline';

// QueuedInput is a message this tab queued on a live run (POST
// /runs/:id/inject) and has not yet seen the run read.
export interface QueuedInput {
  clientMsgId: string;
  runId: string;
  text: string;
  queue: InjectQueue;
}

export interface SessionState {
  messages: TimelineEntry[];
  streaming: string;
  reasoning: string;
  running: boolean;
  compacting: boolean;
  // Trouble the current run survived (retries, a fallback model, a failed
  // compaction); cleared when a new run starts.
  diagnostics: RunDiagnostic[];
  traceRuns: Record<string, TraceEvent[]>;
  // tracesLoaded is set once the stored spans have been asked for — what
  // tells a run deep link "not here yet" from "not here".
  tracesLoaded: boolean;
  traceBefore?: string;
  traceRetry?: 'older' | 'all' | 'latest';
  tracesError?: string;
  liveRunId: string | null;
  liveIM?: IMRun;
  loaded: boolean;
  // Keep the draft mounted while moving the tip and until the new path is readable.
  branchPending?: { leaf: string; moving?: boolean };
  // Why the persisted timeline could not be loaded; cleared by the next attempt.
  loadError?: string;
  // The raw rows messages was built from, off-path attempts included: what
  // the trace panel labels a branched-away run from.
  entries: EntryView[];
  before?: string;
  after?: string;
  loadingEarlier?: boolean;
  earlierError?: string;
  tasks: Record<string, TaskState>;
  // tasksLoaded is set once the durable task rows have been asked for — what
  // tells a task deep link "not here yet" from "not here".
  tasksLoaded: boolean;
  // Set when that fetch failed, so an empty list reads as "could not load";
  // cleared by a successful load.
  tasksError?: string;
  // The task currently inspected in the side panel, or null.
  taskView: TaskViewState | null;
  // What this tab queued on the live run and the run has not read yet, in the
  // order sent.
  queued: QueuedInput[];
}

export type UpdateSSFn = (sid: string, updater: (s: SessionState) => SessionState) => void;

export function defaultSS(): SessionState {
  return {
    messages: [], streaming: '', reasoning: '', running: false, compacting: false, diagnostics: [],
    traceRuns: {}, tracesLoaded: false, liveRunId: null, loaded: false,
    entries: [], tasks: {}, tasksLoaded: false, taskView: null, queued: [],
  };
}

const IDLE_SESSIONS = 8;

function canEvict(s: SessionState) {
  if (s.running || s.liveRunId || s.queued.length || s.branchPending) return false;
  if (Object.values(s.tasks).some(task => isLive(task.status))) return false;
  const last = s.messages[s.messages.length - 1];
  if (last?.role === 'turn' && last.parts.some(p => p.type === 'error' && p.code === ERR.guardrailTripwire)) return false;
  return !s.messages.some(m => m.role === 'turn' && m.parts.some(p =>
    p.type === 'tools' && p.toolCalls.some(tc => tc.needs_approval && !tc.status)));
}

// Private to one workbench. A background delta replaces one map entry
// without copying every conversation or changing the visible snapshot.
export function useSessionState(activeId: string | null) {
  const [store] = useState(() => {
    const sessions = new Map<string, SessionState>();
    const idle = new Set<string>();
    let visible: string | null = null;
    let forgetReads: ((sid: string) => void) | undefined;
    const empty = defaultSS();
    const listeners = new Set<() => void>();
    const notify = () => listeners.forEach(fn => fn());
    const getSession = (sid: string | null) => (sid && sessions.get(sid)) || empty;
    // Set order tracks when each session went idle. A late page does not
    // promote it. Include sessions left before their first read returned.
    const track = (sid: string, s: SessionState) => {
      if (sid === visible) return;
      if (!canEvict(s)) {
        idle.delete(sid);
        return;
      }
      idle.add(sid);
      if (idle.size <= IDLE_SESSIONS) return;
      const oldest = idle.values().next().value!;
      idle.delete(oldest);
      sessions.delete(oldest);
      forgetReads?.(oldest);
    };
    const updateSS: UpdateSSFn = (sid, apply) => {
      const prev = getSession(sid);
      const next = apply(prev);
      if (next === prev) return;
      sessions.set(sid, next);
      track(sid, next);
      notify();
    };
    return {
      getSession, updateSS,
      select(sid: string | null) {
        const previous = visible;
        visible = sid;
        if (sid) idle.delete(sid);
        if (previous) track(previous, getSession(previous));
      },
      onEvict(fn: (sid: string) => void) {
        forgetReads = fn;
        return () => { forgetReads = undefined; };
      },
      removeSession(sid: string) {
        idle.delete(sid);
        if (sessions.delete(sid)) notify();
      },
      subscribe(fn: () => void) {
        listeners.add(fn);
        return () => { listeners.delete(fn); };
      },
    };
  });
  useLayoutEffect(() => store.select(activeId), [store, activeId]);
  const currentSS = useSyncExternalStore(store.subscribe, () => store.getSession(activeId));
  return { ...store, currentSS };
}

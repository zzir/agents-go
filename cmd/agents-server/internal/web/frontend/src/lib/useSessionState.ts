import { useState, useSyncExternalStore } from 'react';
import type { TraceEventData as TraceEvent } from '@/features/chat/TracePanel';
import type { IMRun } from './im';
import type { InjectQueue, RunDiagnostic } from './protocol';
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

// Private to one workbench. A background delta replaces one map entry
// without copying every conversation or changing the visible snapshot.
export function useSessionState(activeId: string | null) {
  const [store] = useState(() => {
    const sessions = new Map<string, SessionState>();
    const empty = defaultSS();
    const listeners = new Set<() => void>();
    const notify = () => listeners.forEach(fn => fn());
    const getSession = (sid: string | null) => (sid && sessions.get(sid)) || empty;
    const updateSS: UpdateSSFn = (sid, apply) => {
      const prev = getSession(sid);
      const next = apply(prev);
      if (next === prev) return;
      sessions.set(sid, next);
      notify();
    };
    return {
      getSession, updateSS,
      removeSession(sid: string) { if (sessions.delete(sid)) notify(); },
      subscribe(fn: () => void) {
        listeners.add(fn);
        return () => { listeners.delete(fn); };
      },
    };
  });
  const currentSS = useSyncExternalStore(store.subscribe, () => store.getSession(activeId));
  return { ...store, currentSS };
}

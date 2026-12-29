import type { AttachmentMeta } from '@/lib/attachments';
import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from 'react';
import type { IMRun } from './im';
import { WSClient } from '@/lib/ws';
import { EV, ERR, TASK_KIND_WORKFLOW, type ChatRunRequest, type InjectQueue, type PendingCall, type RunDiagnostic, type RunStartedEvent, type SessionStatusEvent, type TaskRow } from '@/lib/protocol';
import { buildTimeline, type DisplayExtra, type EntryView, type TimelineEntry, type ToolCall } from '@/lib/timeline';
import {
  ensureLiveTurn, mergeLiveTail, appendInjected, appendMessageItem, appendReasoningItem, finalizeTurn,
  appendErrorPart, appendCancelledPart, appendToolCall, applyToolResult, syncTaskCard, appendToolProgress, appendHandoffPart, resolvePendingApprovals, supersedePendingApprovals,
  TERMINAL_TASK_STATUSES,
} from '@/lib/streamReducer';
import { api, clearToken } from '@/lib/api';
import { invalidate } from '@/lib/apiCache';
import { SESSION_LISTS } from '@/lib/sessionPages';
import { resyncAfterGap, type GapResync } from '@/lib/gapResync';
import { mergeSpan, upsertSpan } from '@/lib/traceGroups';
import { toast } from '@/lib/toast';
import { putBackInComposer } from '@/lib/composer';
import type { Drafts } from '@/lib/drafts';
import { ME_RELOAD } from '@/lib/me';
import {
  createTaskRouter, mergeTaskRows, withPendingTaskApprovals,
  type TaskPendingApproval, type TaskState, type TaskViewState, type TaskRouter, type TaskWatch, type ToolProgress,
} from '@/lib/taskEvents';

import type { TraceEventData as TraceEvent } from '@/features/chat/TracePanel';

export { taskStateFromRow, taskRetryable } from '@/lib/taskEvents';
export type { TaskState, TaskViewState } from '@/lib/taskEvents';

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
  tracesError?: string;
  liveRunId: string | null;
  liveIM?: IMRun;
  loaded: boolean;
  // Why the persisted timeline could not be loaded; cleared by the next attempt.
  loadError?: string;
  // The raw rows messages was built from, off-path attempts included: what
  // the trace panel labels a branched-away run from.
  entries: EntryView[];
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

// A fetched timeline: the assembled messages and the raw entries they came from.
interface FetchedTimeline {
  timeline: SessionState['messages'];
  entries: EntryView[];
  taskPending: TaskPendingApproval[];
  pausedRunId?: string;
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

// TraceRow is a stored span as GET /sessions/:id/traces returns it.
export interface TraceRow {
  run_id?: string; parent_run_id?: string; kind?: string; name?: string; data?: string; detail?: string;
  error?: string; span_id?: string; parent_id?: string; started_at?: string; ended_at?: string; payload_omitted?: boolean;
  attachments?: AttachmentMeta[];
}

// The fields a stored row and a live event carry alike, in the panel's shape.
function spanFields(p: Pick<TraceRow, 'span_id' | 'parent_id' | 'parent_run_id' | 'error' | 'started_at' | 'ended_at' | 'attachments' | 'payload_omitted'>) {
  return {
    span_id: p.span_id, parent_id: p.parent_id, parent_run_id: p.parent_run_id,
    error: p.error, started_at: p.started_at, ended_at: p.ended_at, attachments: p.attachments,
    duration: spanDuration(p.started_at, p.ended_at), payloadOmitted: !!p.payload_omitted,
  };
}

function spanDuration(startedAt?: string, endedAt?: string): string {
  if (!startedAt || !endedAt) return '';
  const ms = new Date(endedAt).getTime() - new Date(startedAt).getTime();
  return ms < 1000 ? ms + 'ms' : (ms / 1000).toFixed(1) + 's';
}

// traceEventFromRow is a stored span in the panel's shape: data parsed
// (pre-JSON rows read as none), the duration computed once.
export function traceEventFromRow(ev: TraceRow): TraceEvent {
  let parsed: Record<string, unknown> = {};
  if (ev.data) {
    try { parsed = JSON.parse(ev.data); } catch (_e) { /* pre-JSON rows */ }
  }
  return { name: ev.name || '', type: ev.detail || '', data: Object.keys(parsed).length > 0 ? parsed : null, ...spanFields(ev) };
}

// groupTraceRows is a session's stored spans by run, in row (= time) order;
// spans are the sole trace source, so rows of another kind are left out.
function groupTraceRows(rows: TraceRow[] | null): Record<string, TraceEvent[]> {
  const runs: Record<string, TraceEvent[]> = {};
  for (const row of rows || []) {
    if (row.kind !== 'span') continue;
    (runs[row.run_id || 'unknown'] ||= []).push(traceEventFromRow(row));
  }
  return runs;
}

// A refresh may finish a pending span. Keep expanded payloads and spans
// received on the socket while the summary was in flight.
function refreshTraces(previous: SessionState['traceRuns'], stored: SessionState['traceRuns']) {
  const runs = { ...stored };
  for (const [id, prior] of Object.entries(previous)) {
    const spans = stored[id];
    if (!spans) { runs[id] = prior; continue; }
    const byId = new Map(prior.map(ev => [ev.span_id, ev]));
    const refreshed = spans.map(ev => {
      const existing = ev.span_id ? byId.get(ev.span_id) : undefined;
      byId.delete(ev.span_id);
      return mergeSpan(existing, ev);
    });
    runs[id] = refreshed.concat(Array.from(byId.values()));
  }
  return runs;
}

// A live trace.span event in the panel's shape.
interface TraceSpanEvent {
  run_id: string; parent_run_id?: string; name: string; type?: string; span_id?: string; parent_id?: string;
  error?: string; started_at?: string; ended_at?: string; data?: Record<string, unknown>; payload_omitted?: boolean;
  attachments?: AttachmentMeta[];
}

function traceEventFromLive(p: TraceSpanEvent): TraceEvent {
  return { name: p.name, type: p.type || '', data: p.data || null, ...spanFields(p) };
}

// withSpanPayload puts one span's whole row into every trace group that holds
// it — the chat's and the inspected task's — replacing the summary.
export function withSpanPayload(runs: Record<string, TraceEvent[]>, runId: string, spanId: string, full: TraceEvent): Record<string, TraceEvent[]> {
  const events = runs[runId];
  if (!events) return runs;
  const idx = events.findIndex(e => e.span_id === spanId);
  if (idx < 0) return runs;
  const cur = events[idx];
  const next = { ...cur, data: full.data ?? cur.data, attachments: full.attachments ?? cur.attachments, payloadOmitted: false };
  return { ...runs, [runId]: [...events.slice(0, idx), next, ...events.slice(idx + 1)] };
}

// Storage omits a retracted answer. Keep its live parts on the matching
// turn, including when a first history read predates the run (invariant 17).
function reconcileTimeline(s: SessionState, stored: TimelineEntry[], entries: EntryView[]): TimelineEntry[] {
  if (s.running) return mergeLiveTail(stored, s.messages, s.liveRunId);
  const last = s.messages[s.messages.length - 1];
  if (!s.loaded || last?.role !== 'turn' || !last.runId ||
      !last.parts.some(p => p.type === 'error' && p.code === ERR.guardrailTripwire) ||
      entries.some(e => e.run_id === last.runId && e.on_path === false)) return stored;
  const end = stored[stored.length - 1];
  if (end?.role === 'turn' && end.runId === last.runId) {
    return [...stored.slice(0, -1), { ...end, parts: last.parts }];
  }
  return mergeLiveTail(stored, s.messages, last.runId);
}

// SessionEvents is what the socket tells the app about a session beyond its run state;
// read through a ref per event, so the socket is not rebuilt when a callback changes.
export interface SessionEvents {
  // The conversation on screen: what a reconnect re-reads at once.
  activeSession: () => string | null;
  onTitleUpdated: (sessionId: string, title: string) => void;
  onWorkspaceBound: (sessionId: string, workspaceId: string) => void;
  onDetailsChanged?: (imOnly?: boolean) => void;
  // The server's word on a session's status; null drops every one heard so far
  // (the refetched list answers).
  onStatus: (status: SessionStatusEvent | null) => void;
}

export function useAgentSocket(updateSSRaw: UpdateSSFn, events: SessionEvents, drafts: Drafts) {
  const wsRef = useRef<WSClient | null>(null);
  // Sends leave the draft in place until this tab's exact input starts.
  // Another tab or Slack can start a run in the meantime.
  const acknowledgements = useRef(new Map<string, (started: boolean, sessionId?: string) => void>());
  const sendRun = useCallback((payload: ChatRunRequest) => {
    return new Promise<boolean>(resolve => {
      const pending = acknowledgements.current;
      const timeout = window.setTimeout(() => {
        toast.error('No confirmation yet. Check the conversation before sending again.');
        finish(false);
      }, 15000);
      function finish(started: boolean, sessionId?: string) {
        if (sessionId !== undefined && sessionId !== payload.session_id) return;
        window.clearTimeout(timeout);
        pending.delete(payload.input_id);
        resolve(started);
      }
      pending.set(payload.input_id, finish);
      if (!wsRef.current?.send(EV.runCreate, payload)) {
        toast.error('Connection lost — message not sent');
        finish(false);
      }
    });
  }, []);
  const eventsRef = useRef(events);
  eventsRef.current = events;
  // Optimistic true: the indicator marks a LOST connection, not a pending one.
  const [connected, setConnected] = useState(true);
  // Sessions deleted in this page: a late event of the delete cascade, or a
  // fetch in flight when the session went, must not rebuild one — every write
  // goes through updateSS.
  const deletedRef = useRef<Set<string>>(new Set());
  const updateSS = useCallback<UpdateSSFn>((sid, fn) => {
    if (deletedRef.current.has(sid)) return;
    updateSSRaw(sid, fn);
  }, [updateSSRaw]);
  const runMapRef = useRef<Record<string, string>>({});
  const sessionRunRef = useRef<Record<string, string>>({});
  const streamBufsRef = useRef<Record<string, string>>({});
  const reasoningBufsRef = useRef<Record<string, string>>({});
  // Runs whose delta preview was dropped for a replay (gap resync, reconnect):
  // deltas are ignored until the next complete item, since the envelope carries
  // no sequence number to tell a replayed delta from a fresh one.
  const mutedRunsRef = useRef<Set<string>>(new Set());
  // Per-run ids of completed message/reasoning items already folded in: hub replays
  // re-deliver them, and deduping by id (not text) keeps a genuinely repeated message.
  const appendedItemsRef = useRef<Record<string, Set<string>>>({});
  // Each run's last resync after a gap (see the run.gap handler): when, and
  // from which cursor, so a range the ring has evicted is asked for once.
  const gapResyncRef = useRef<Record<string, GapResync>>({});
  // A key marks a loaded or in-flight read. Removing it also fences late
  // responses. During a read, remember the task IDs the socket has advanced.
  const reads = useRef({
    timeline: new Map<string, { changed: Set<string>; resolved: boolean } | null>(),
    tasks: new Map<string, { changed: Set<string>; pending: TaskPendingApproval[] } | null>(),
    traces: new Map<string, symbol>(),
    restoredPauses: new Set<string>(),
  }).current;
  const forgetReads = useCallback((sid?: string) => {
    for (const records of Object.values(reads)) {
      if (sid) records.delete(sid);
      else records.clear();
    }
  }, [reads]);
  // Selection itself can change while hidden, even with no socket traffic.
  const selected = events.activeSession();
  const deferred = useRef(false);
  useEffect(() => {
    if (selected && document.visibilityState === 'hidden') deferred.current = true;
  }, [selected]);
  const deferDetails = useCallback((sid: string) => {
    if (eventsRef.current.activeSession() === sid) {
      if (document.visibilityState !== 'hidden') return false;
      deferred.current = true;
    }
    forgetReads(sid);
    return true;
  }, [forgetReads]);

  // The queued inputs per session: the ref is what the event handlers read
  // and write at once; SessionState.queued mirrors it for the view.
  const queuedRef = useRef<Record<string, QueuedInput[]>>({});
  const setQueued = useCallback((sid: string, next: QueuedInput[]) => {
    queuedRef.current[sid] = next;
    updateSS(sid, s => ({ ...s, queued: next }));
  }, [updateSS]);
  const queueInput = useCallback((sid: string, item: QueuedInput) => {
    setQueued(sid, [...(queuedRef.current[sid] || []), item]);
  }, [setQueued]);
  // dropQueued withdraws one queued input; false when the run already read it
  // or its end already returned it.
  const dropQueued = useCallback((sid: string, clientMsgId: string): boolean => {
    const cur = queuedRef.current[sid] || [];
    const next = cur.filter(q => q.clientMsgId !== clientMsgId);
    if (next.length === cur.length) return false;
    setQueued(sid, next);
    return true;
  }, [setQueued]);

  // Coalesce streaming updates to one render per animation frame. Each
  // handler buffers its deltas before scheduling the flush.
  const rafPendingRef = useRef<Map<string, () => void>>(new Map());
  const rafIdRef = useRef(0);
  const scheduleFrame = useCallback((key: string, flush: () => void) => {
    rafPendingRef.current.set(key, flush);
    if (!rafIdRef.current) {
      rafIdRef.current = requestAnimationFrame(() => {
        rafIdRef.current = 0;
        const fns = Array.from(rafPendingRef.current.values());
        rafPendingRef.current.clear();
        for (const fn of fns) fn();
      });
    }
  }, []);

  // fetchTimeline is the single authority for a session's persisted timeline:
  // the stored entries, with a durable pending approval's tool calls merged
  // into the turn they belong to.
  const fetchTimeline = useCallback(async (sid: string): Promise<FetchedTimeline> => {
    type PendingApproval = { run_id: string; user_input?: string; task_id?: string; tool_calls?: PendingCall[] };
    const [msgs, pendingAll] = await Promise.all([
      api.sessions.messages(sid) as Promise<EntryView[]>,
      api.sessions.approvals(sid) as Promise<PendingApproval[]>,
    ]);
    // A background task's approval surfaces on its chip, never in the chat timeline.
    const taskPending = (pendingAll || []).filter(p => p.task_id);
    const entries = msgs || [];
    // A pending approval whose run has off-path entries belongs to a
    // branched-away attempt: kept server-side, not rebuilt here (switching back
    // re-admits it) — invariant 19.
    const offPathRuns = new Set(entries.filter(e => e.run_id && e.on_path === false).map(e => e.run_id));
    const pending = (pendingAll || []).filter(p => !p.task_id && !offPathRuns.has(p.run_id));
    const timeline = buildTimeline(entries);
    if (pending.length === 0) return { entries, timeline, taskPending };
    const toolCalls: ToolCall[] = pending.flatMap(p => (p.tool_calls || []).map(tc => ({
      ...tc, approvalRunId: p.run_id,
      output: null, status: null, needs_approval: true,
    })));
    if (toolCalls.length === 0) return { entries, timeline, taskPending };
    const runId = pending[0].run_id;
    const userInput = pending[0].user_input || '';
    // The synthesized rows have no row id: a pending approval was never persisted.
    const out = [...timeline];

    // Merge the pending calls into the run's turn when the timeline already holds it;
    // only when nothing for this run is persisted is the paused turn rebuilt whole.
    let lastTurnIdx = -1;
    for (let i = out.length - 1; i >= 0; i--) {
      const m = out[i];
      if (m.role === 'turn') { if (m.runId === runId) lastTurnIdx = i; break; }
      if (m.role === 'user') break;
    }
    const turn = lastTurnIdx >= 0 ? out[lastTurnIdx] : null;
    if (turn && turn.role === 'turn') {
      const parts = [...turn.parts];
      const lastPart = parts[parts.length - 1];
      if (lastPart?.type === 'tools') parts[parts.length - 1] = { ...lastPart, toolCalls: [...lastPart.toolCalls, ...toolCalls] };
      else parts.push({ type: 'tools', toolCalls });
      out[lastTurnIdx] = { ...turn, parts };
      return { entries, timeline: out, taskPending, pausedRunId: runId };
    }
    const hasUser = out.some(m => m.role === 'user' && (m.runId === runId || (userInput && m.content === userInput)));
    if (userInput && !hasUser) out.push({ role: 'user', content: userInput, runId, messageId: undefined });
    out.push({ role: 'turn', parts: [{ type: 'tools', toolCalls }], runId, messageId: undefined });
    return { entries, timeline: out, taskPending, pausedRunId: runId };
  }, []);

  // Terminal events refresh the transcript alone. Opening, retrying and
  // reconnecting also read traces, which can finish independently.
  const tasksRef = useRef<TaskRouter | null>(null);
  const refreshTask = useCallback((watch: TaskWatch, includeTraces = false) => {
    const read = watch.transcript = Symbol();
    if (includeTraces) watch.traces = read;
    if (deferDetails(watch.sid)) return;
    const apply = (key: 'transcript' | 'traces', patch: (view: TaskViewState) => TaskViewState) => {
      if (tasksRef.current?.watching() !== watch || watch[key] !== read) return;
      updateSS(watch.sid, s => s.taskView ? { ...s, taskView: patch(s.taskView) } : s);
    };
    fetchTimeline(watch.childSessionId).then(({ timeline }) => {
      apply('transcript', view => ({
        ...view, loaded: true, transcriptError: undefined,
        messages: watch.liveRunId ? mergeLiveTail(timeline, view.messages, watch.liveRunId) : timeline,
      }));
    }).catch((e: Error) => {
      apply('transcript', view => ({ ...view, loaded: true, transcriptError: e?.message || 'request failed' }));
    });
    if (!includeTraces) return;
    (api.sessions.traces(watch.childSessionId, { summary: true }) as Promise<TraceRow[] | null>).then(rows => {
      apply('traces', view => ({ ...view, traceRuns: refreshTraces(view.traceRuns, groupTraceRows(rows)), tracesError: undefined }));
    }).catch((e: Error) => {
      apply('traces', view => ({ ...view, tracesError: e?.message || 'request failed' }));
    });
  }, [deferDetails, fetchTimeline, updateSS]);

  // The task router lives for the hook's lifetime; it reads the latest
  // callbacks through the ref on every call.
  const routerDepsRef = useRef({ updateSS, refreshTranscript: refreshTask, scheduleFrame });
  routerDepsRef.current = { updateSS, refreshTranscript: refreshTask, scheduleFrame };
  if (!tasksRef.current) {
    tasksRef.current = createTaskRouter(() => ({
      ...routerDepsRef.current,
      sessionOfRun: runId => runMapRef.current[runId],
      isDeleted: sid => deletedRef.current.has(sid),
    }));
  }
  const tasks = tasksRef.current;

  const loadTimeline = useCallback(async (sid: string, refresh = false): Promise<void> => {
    if (!refresh && reads.timeline.has(sid)) return;
    const read = { changed: new Set<string>(), resolved: false };
    reads.timeline.set(sid, read);
    reads.restoredPauses.delete(sid);
    updateSS(sid, s => (s.loadError ? { ...s, loadError: undefined } : s));
    try {
      const { timeline, entries, taskPending, pausedRunId } = await fetchTimeline(sid);
      if (reads.timeline.get(sid) !== read) return;
      // Expiry may have arrived before a restored card was even on screen.
      if (read.resolved && (pausedRunId || taskPending.length)) {
        if (deferDetails(sid)) return;
        return loadTimeline(sid, true);
      }
      reads.timeline.set(sid, null);
      if (pausedRunId && !runMapRef.current[pausedRunId]) reads.restoredPauses.add(sid);
      // A new decision may arrive before the task row identifies its retry.
      const pending = taskPending.filter(p => p.task_id && !read.changed.has(p.task_id));
      const listing = reads.tasks.get(sid);
      if (listing) listing.pending = pending;
      updateSS(sid, s => {
        const next = withPendingTaskApprovals(s, pending);
        // A terminal refresh may race a resume, whose turn is temporarily
        // absent from both history and approvals.
        if (refresh && s.running) return next;
        let messages = reconcileTimeline(s, timeline, entries);
        for (const id of read.changed) {
          const t = next.tasks[id];
          if (t?.toolCallId) messages = syncTaskCard(messages, t.toolCallId, { id, label: t.label, status: t.status, summary: t.summary, attempt: t.attempt }) ?? messages;
        }
        return { ...next, messages, entries, loaded: true };
      });
    } catch (err) {
      if (reads.timeline.get(sid) !== read) return;
      reads.timeline.delete(sid);
      updateSS(sid, s => ({ ...s, loadError: (err as Error)?.message || 'Could not load the session' }));
      throw err;
    }
  }, [deferDetails, fetchTimeline, reads, updateSS]);

  // Live changes after a request started win for their task alone. Other
  // rows may have advanced while the conversation was in the background.
  const loadTasks = useCallback((sid: string) => {
    if (reads.tasks.has(sid)) return;
    const read = { changed: new Set<string>(), pending: [] as TaskPendingApproval[] };
    reads.tasks.set(sid, read);
    (api.sessions.tasks(sid) as Promise<TaskRow[]>).then(rows => {
      if (reads.tasks.get(sid) !== read) return;
      reads.tasks.set(sid, null);
      updateSS(sid, s => {
        const next = rows?.length ? mergeTaskRows(s, rows, read.changed) : s;
        return { ...withPendingTaskApprovals(next, read.pending, read.changed), tasksLoaded: true, tasksError: undefined };
      });
    }).catch((e: Error) => {
      if (reads.tasks.get(sid) !== read) return;
      reads.tasks.delete(sid);
      updateSS(sid, s => ({ ...s, tasksLoaded: true, tasksError: e?.message || 'request failed' }));
    });
  }, [reads, updateSS]);

  // Turn durations need span summaries. Payloads stay lazy (invariant 22).
  const loadTraces = useCallback((sid: string) => {
    if (!sid || reads.traces.has(sid)) return;
    const read = Symbol();
    reads.traces.set(sid, read);
    (api.sessions.traces(sid, { summary: true }) as Promise<TraceRow[] | null>).then(rows => {
      if (reads.traces.get(sid) !== read) return;
      const runs = groupTraceRows(rows);
      updateSS(sid, s => ({ ...s, tracesLoaded: true, tracesError: undefined, traceRuns: refreshTraces(s.traceRuns, runs) }));
    }).catch((e: Error) => {
      if (reads.traces.get(sid) !== read) return;
      reads.traces.delete(sid);
      updateSS(sid, s => ({ ...s, tracesLoaded: true, tracesError: e?.message || 'request failed' }));
    });
  }, [reads, updateSS]);

  const loadSession = useCallback((sid: string): Promise<void> => {
    if (!sid) return Promise.resolve();
    if (document.visibilityState === 'hidden') {
      deferred.current = true;
      return Promise.resolve();
    }
    // A session transferred away and back takes writes again.
    deletedRef.current.delete(sid);
    loadTasks(sid);
    loadTraces(sid);
    return loadTimeline(sid);
  }, [loadTimeline, loadTasks, loadTraces]);

  // loadSpanPayload fetches one span whole and folds it into the chat's trace
  // groups and the inspected task's; spanSessionId is the session whose stored
  // rows hold it. Rejects while the span is still live.
  const loadSpanPayload = useCallback(async (sid: string, spanSessionId: string, runId: string, spanId: string): Promise<void> => {
    const row = await (api.sessions.traceSpan(spanSessionId, spanId) as Promise<TraceRow>);
    const full = traceEventFromRow(row);
    updateSS(sid, s => {
      const traceRuns = withSpanPayload(s.traceRuns, runId, spanId, full);
      const viewRuns = s.taskView ? withSpanPayload(s.taskView.traceRuns, runId, spanId, full) : null;
      const taskView = s.taskView && viewRuns && viewRuns !== s.taskView.traceRuns ? { ...s.taskView, traceRuns: viewRuns } : s.taskView;
      return traceRuns === s.traceRuns && taskView === s.taskView ? s : { ...s, traceRuns, taskView };
    });
  }, [updateSS]);

  // deleteSession forgets a session the server deleted: its load marks and
  // every run still routed to it, so the cascade's own late terminal events
  // cannot rebuild it as a ghost.
  const deleteSession = useCallback((deletedId: string) => {
    deletedRef.current.add(deletedId);
    forgetReads(deletedId);
    for (const [runId, sid] of Object.entries(runMapRef.current)) {
      if (sid !== deletedId) continue;
      delete runMapRef.current[runId];
      delete streamBufsRef.current[runId];
      delete reasoningBufsRef.current[runId];
      delete appendedItemsRef.current[runId];
      delete gapResyncRef.current[runId];
      mutedRunsRef.current.delete(runId);
    }
    delete sessionRunRef.current[deletedId];
    delete queuedRef.current[deletedId];
    tasks.forgetSession(deletedId);
  }, [forgetReads, tasks]);

  useEffect(() => {
    const ws = new WSClient();
    wsRef.current = ws;

    const refreshFailed = (err: { status?: number }) => {
      if (err?.status !== 404) toast.error('Could not refresh the session — reopen it to retry');
    };
    const reloadMessages = (sid: string) => {
      if (!deletedRef.current.has(sid) && !deferDetails(sid)) loadTimeline(sid, true).catch(refreshFailed);
    };
    const taskChanged = (sid?: string, taskId?: string) => {
      if (!sid || !taskId || deferDetails(sid)) return;
      reads.timeline.get(sid)?.changed.add(taskId);
      reads.tasks.get(sid)?.changed.add(taskId);
    };

    // The socket kept closing before authenticating: the token is rejected.
    // Clear it and drop to the login screen (as the REST 401 path does) instead
    // of reconnecting forever.
    ws.onAuthFail = () => {
      clearToken();
      window.dispatchEvent(new Event('auth:logout'));
      toast.error('Session expired — please sign in again');
    };

    // Keep only this frame's deltas. A closed or replaced Inspector watch
    // must never receive progress queued for the previous view.
    const progress = new Map<string, { watch: TaskWatch | null; calls: Map<string, ToolProgress> }>();
    const flushProgress = () => {
      for (const [runId, batch] of progress) {
        if (batch.watch !== tasks.watching(runId)) continue;
        for (const p of batch.calls.values()) {
          if (tasks.toolProgress(p)) continue;
          const sid = runMapRef.current[runId];
          if (!sid) continue;
          updateSS(sid, s => {
            if (s.liveRunId !== runId) return s;
            const msgs = appendToolProgress(s.messages, p.call_id, p.delta, p.renderer);
            return msgs ? { ...s, messages: msgs } : s;
          });
        }
      }
      progress.clear();
    };

    const pending = acknowledgements.current;
    ws.onStatus = connected => {
      setConnected(connected);
      if (!connected) flushProgress();
      if (!connected && pending.size) {
        toast.error('Connection lost. Check the conversation before sending again.');
        pending.forEach(finish => finish(false));
      }
    };

    // dropRunRefs clears a terminal run's routing bookkeeping (safe no-ops for
    // refs it never acquired).
    const dropRunRefs = (runId: string) => {
      const sid = runMapRef.current[runId];
      progress.delete(runId);
      delete streamBufsRef.current[runId];
      delete reasoningBufsRef.current[runId];
      delete appendedItemsRef.current[runId];
      delete gapResyncRef.current[runId];
      delete runMapRef.current[runId];
      mutedRunsRef.current.delete(runId);
      if (sid && sessionRunRef.current[sid] === runId) delete sessionRunRef.current[sid];
    };

    // putBackUnread returns what was queued on an ended run and never read to
    // the box it was typed in — nothing a person typed is dropped silently.
    const putBackUnread = (sid: string, runId: string) => {
      const all = queuedRef.current[sid] || [];
      const unread = all.filter(q => q.runId === runId);
      if (unread.length === 0) return;
      setQueued(sid, all.filter(q => q.runId !== runId));
      putBackInComposer(drafts, sid, unread.map(q => q.text).join('\n'));
      toast.info('Unread queued messages were put back');
    };

    // A reconnect attaches to the current run and can replay its predecessor
    // concurrently. The older subscription only settles its own queued input.
    const currentSession = (runId: string) => {
      const sid = runMapRef.current[runId];
      return sid && sessionRunRef.current[sid] === runId ? sid : undefined;
    };
    const finishPrevious = (runId: string) => {
      const sid = runMapRef.current[runId];
      if (!sid || currentSession(runId)) return false;
      dropRunRefs(runId);
      putBackUnread(sid, runId);
      return true;
    };

    // resubscribe asks the hub to replay a chat run from `fromSeq` and clears
    // its delta preview. Over a live socket the old subscription still pushes
    // until the hub swaps it, so a gap resync also mutes deltas.
    const resubscribe = (runId: string, fromSeq?: number, mute = true) => {
      ws.send(EV.runSubscribe, fromSeq === undefined ? { run_id: runId } : { run_id: runId, from_seq: fromSeq });
      streamBufsRef.current[runId] = '';
      reasoningBufsRef.current[runId] = '';
      if (mute) mutedRunsRef.current.add(runId);
      const sid = runMapRef.current[runId];
      if (sid) updateSS(sid, s => (s.streaming || s.reasoning ? { ...s, streaming: '', reasoning: '' } : s));
    };

    ws.on(EV.runStarted, (p: RunStartedEvent) => {
      // A background task run (a sub-agent's, a workflow step's) is the router's alone.
      if (tasks.runStarted(p)) { taskChanged(p.parent_session_id, p.task_id); return; }
      if (p.origin === 'im') changed({ session_id: p.session_id });
      const sid = p.session_id;
      if (!sid || deletedRef.current.has(sid)) return;
      if (runMapRef.current[p.run_id] && !currentSession(p.run_id)) return;
      if (p.input_id && (p.origin !== 'im' || p.source === 'workbench')) pending.get(p.input_id)?.(true, sid);
      reads.restoredPauses.delete(sid);
      runMapRef.current[p.run_id] = sid;
      sessionRunRef.current[sid] = p.run_id;
      streamBufsRef.current[p.run_id] = '';
      reasoningBufsRef.current[p.run_id] = '';
      // Keep the dedup set across a replay/resume of the same run id.
      if (!appendedItemsRef.current[p.run_id]) appendedItemsRef.current[p.run_id] = new Set();
      // A live turn can precede the first history read on a watching tab.
      updateSS(sid, s => {
        // A hub replay re-delivers run.started (the reducer returns null); a
        // newer run's start also settles an older run's pending approval cards
        // — invariant 19.
        const appended = ensureLiveTurn(s.messages, p.run_id, p.input, p.attachments) || s.messages;
        return {
          ...s, running: true, compacting: false, diagnostics: [], liveRunId: p.run_id,
          streaming: '', reasoning: '',
          liveIM: p.origin === 'im' ? { id: p.run_id, input: p.input, source: p.source, proactive: p.proactive, destination: p.destination,
            channel_id: p.channel_id, initiator: p.initiator, status: 'running' } : undefined,
          loaded: true,
          messages: supersedePendingApprovals(appended, p.run_id) || appended,
          traceRuns: { ...s.traceRuns, [p.run_id]: s.traceRuns[p.run_id] || [] },
        };
      });
    });

    ws.on(EV.taskUpdated, (p: TaskRow) => {
      tasks.taskUpdated(p);
      taskChanged(p.parent_session_id, p.task_id);
      if (p.kind === TASK_KIND_WORKFLOW) scheduleFrame('workflow-runs', () => invalidate('workflow-runs'));
    });

    ws.on(EV.runStep, (p: { run_id: string; delta: string }) => {
      if (tasks.step(p)) return;
      const sid = currentSession(p.run_id);
      if (!sid || mutedRunsRef.current.has(p.run_id)) return;
      streamBufsRef.current[p.run_id] = (streamBufsRef.current[p.run_id] || '') + p.delta;
      scheduleFrame('step:' + p.run_id, () => {
        const buf = streamBufsRef.current[p.run_id];
        if (buf !== undefined && currentSession(p.run_id)) updateSS(sid, s => ({ ...s, streaming: buf }));
      });
    });

    ws.on(EV.runReasoning, (p: { run_id: string; delta: string }) => {
      if (tasks.reasoning(p)) return;
      const sid = currentSession(p.run_id);
      if (!sid || mutedRunsRef.current.has(p.run_id)) return;
      reasoningBufsRef.current[p.run_id] = (reasoningBufsRef.current[p.run_id] || '') + p.delta;
      scheduleFrame('reasoning:' + p.run_id, () => {
        const buf = reasoningBufsRef.current[p.run_id];
        if (buf !== undefined && currentSession(p.run_id)) updateSS(sid, s => ({ ...s, reasoning: buf }));
      });
    });

    // One completed assistant message, authoritative over the run.step deltas that
    // previewed it: the delta buffer is dropped so nothing appends the same text again.
    ws.on(EV.runMessage, (p: { run_id: string; text: string; item_id?: string }) => {
      if (tasks.message(p)) return;
      const sid = currentSession(p.run_id);
      if (!sid || !p.text) return;
      mutedRunsRef.current.delete(p.run_id);
      streamBufsRef.current[p.run_id] = '';
      const seen = appendedItemsRef.current[p.run_id] || (appendedItemsRef.current[p.run_id] = new Set());
      // Hub replays re-deliver run.message: dedup by item id, by text only for
      // backends that send none.
      if (p.item_id && seen.has(p.item_id)) { updateSS(sid, s => ({ ...s, streaming: '' })); return; }
      updateSS(sid, s => {
        const msgs = appendMessageItem(s.messages, p.text, !p.item_id);
        return msgs ? { ...s, messages: msgs, streaming: '' } : { ...s, streaming: '' };
      });
      if (p.item_id) seen.add(p.item_id);
    });

    // One completed reasoning block, authoritative over the run.reasoning
    // deltas: freezing it as a part scopes the live preview to the current
    // turn, and is the only signal on backends that stream no deltas.
    ws.on(EV.runReasoningItem, (p: { run_id: string; text: string; item_id?: string }) => {
      if (tasks.reasoningItem(p)) return;
      const sid = currentSession(p.run_id);
      if (!sid || !p.text) return;
      mutedRunsRef.current.delete(p.run_id);
      reasoningBufsRef.current[p.run_id] = '';
      const seen = appendedItemsRef.current[p.run_id] || (appendedItemsRef.current[p.run_id] = new Set());
      // Hub replays re-deliver run.reasoning_item: dedup by item id, by text
      // only when the backend sends none.
      if (p.item_id && seen.has(p.item_id)) { updateSS(sid, s => ({ ...s, reasoning: '' })); return; }
      updateSS(sid, s => {
        const msgs = appendReasoningItem(s.messages, p.text, !p.item_id);
        return msgs ? { ...s, messages: msgs, reasoning: '' } : { ...s, reasoning: '' };
      });
      if (p.item_id) seen.add(p.item_id);
    });

    ws.on(EV.runOutput, (p: { run_id: string; final_output?: string }) => {
      if (tasks.output(p)) { dropRunRefs(p.run_id); return; }
      if (finishPrevious(p.run_id)) return;
      const sid = runMapRef.current[p.run_id];
      if (!sid) return;
      const text = p.final_output || streamBufsRef.current[p.run_id] || '';
      const thinking = reasoningBufsRef.current[p.run_id] || '';
      dropRunRefs(p.run_id);
      updateSS(sid, s => {
        const msgs = finalizeTurn(s.messages, text, thinking);
        return { ...s, messages: msgs || s.messages, streaming: '', reasoning: '', running: false, compacting: false, liveRunId: null };
      });
      putBackUnread(sid, p.run_id);
      reloadMessages(sid);
    });

    // The run read a queued input: the turn so far ends, the input shows as a
    // user message, a new turn follows (invariant 16). This tab's oldest queued
    // input with that text leaves the queue. IM inputs match their unique ID.
    ws.on(EV.runInjected, (p: { input_id?: string; run_id: string; input: string; index: number }) => {
      const sid = runMapRef.current[p.run_id];
      if (!sid) return;
      const seen = appendedItemsRef.current[p.run_id] || (appendedItemsRef.current[p.run_id] = new Set());
      if (seen.has('inj:' + p.index)) return;
      seen.add('inj:' + p.index);
      if (p.input_id) invalidate('im:history:' + sid);
      streamBufsRef.current[p.run_id] = '';
      reasoningBufsRef.current[p.run_id] = '';
      const all = queuedRef.current[sid] || [];
      const at = all.findIndex(q => q.runId === p.run_id && (p.input_id ? q.clientMsgId === p.input_id : q.text === p.input));
      if (at >= 0) queuedRef.current[sid] = [...all.slice(0, at), ...all.slice(at + 1)];
      const queued = queuedRef.current[sid] || [];
      updateSS(sid, s => {
        if (s.liveRunId !== p.run_id) return { ...s, queued };
        const msgs = appendInjected(s.messages, p.run_id, p.input, p.index);
        return { ...s, messages: msgs || s.messages, queued, streaming: '', reasoning: '' };
      });
    });

    ws.on(EV.runError, (p: { input_id?: string; run_id?: string; session_id?: string; code?: string; message: string; guardrail?: string; stage?: string }) => {
      // A refused start may name the competing run. Leave that run intact.
      if (p.input_id || p.code === ERR.sessionBusy) {
        if (p.input_id) pending.get(p.input_id)?.(false, p.session_id);
        toast.error(p.message || 'Message not sent');
        return;
      }
      if (p.run_id && tasks.error({ run_id: p.run_id, message: p.message })) { dropRunRefs(p.run_id); return; }
      // An approve/reject the server refused: the optimistic card status was
      // never rolled back, so rebuild the paused turn from the durable approval
      // row. A refusal with no ids means the session on screen.
      if (p.code === ERR.approvalFailed) {
        toast.error(p.message || 'Approval failed');
        const sid = p.session_id || (p.run_id ? runMapRef.current[p.run_id] : undefined) || eventsRef.current.activeSession();
        if (sid) reloadMessages(sid);
        return;
      }
      if (p.run_id && finishPrevious(p.run_id)) return;
      // The run we tried to resubscribe expired server-side: drop the stale
      // mapping, fall back to persisted history.
      if (p.code === ERR.runNotFound) {
        const staleSid = p.run_id ? runMapRef.current[p.run_id] : undefined;
        if (p.run_id) dropRunRefs(p.run_id);
        if (staleSid) {
          updateSS(staleSid, s => ({ ...s, streaming: '', reasoning: '', running: false, compacting: false, liveRunId: null }));
          if (p.run_id) putBackUnread(staleSid, p.run_id);
          reloadMessages(staleSid);
        }
        return;
      }
      // Failures before run.started carry session_id instead of a mapped run id.
      const sid = (p.run_id && runMapRef.current[p.run_id]) || p.session_id;
      if (!sid) {
        toast.error(p.message || 'Run failed');
        return;
      }
      const rid = p.run_id || '';
      const remaining = streamBufsRef.current[rid] || '';
      const thinking = reasoningBufsRef.current[rid] || '';
      dropRunRefs(rid);
      delete sessionRunRef.current[sid];
      // A guardrail block carries the guardrail name + stage, for a distinct
      // "blocked" card.
      const errPart = p.code === ERR.guardrailTripwire
        ? { type: 'error' as const, content: p.message, code: p.code, guardrail: p.guardrail, stage: p.stage }
        : { type: 'error' as const, content: p.message, code: p.code };
      updateSS(sid, s => ({
        ...s, messages: appendErrorPart(s.messages, errPart, thinking, remaining),
        streaming: '', reasoning: '', running: false, compacting: false, liveRunId: null,
      }));
      if (rid) putBackUnread(sid, rid);
      // A guardrail block keeps its optimistic retracted-answer view, which a
      // reload would drop — invariant 17.
      if (p.code !== ERR.guardrailTripwire) reloadMessages(sid);
    });

    ws.on(EV.runCancelled, (p: { run_id?: string; reason?: string }) => {
      if (p?.run_id && tasks.cancelled({ run_id: p.run_id })) { dropRunRefs(p.run_id); return; }
      const rid = p?.run_id;
      if (!rid || finishPrevious(rid)) return;
      const sid = runMapRef.current[rid];
      if (!sid) return;
      const remaining = streamBufsRef.current[rid] || '';
      const thinking = reasoningBufsRef.current[rid] || '';
      dropRunRefs(rid);
      const reason = p.reason || 'stopped';
      // The marker shows at once rather than waiting on the reload (which the
      // next run's start can skip). A paused run's pending cards resolve to not
      // run; superseded, they say so and no marker follows.
      updateSS(sid, s => {
        let msgs = resolvePendingApprovals(s.messages, rid, reason) || s.messages;
        if (reason !== 'superseded') msgs = appendCancelledPart(msgs, thinking, remaining) || msgs;
        return { ...s, messages: msgs, streaming: '', reasoning: '', running: false, compacting: false, liveRunId: null };
      });
      putBackUnread(sid, rid);
      reloadMessages(sid);
    });

    ws.on(EV.runToolCall, (p: PendingCall & { run_id: string; needs_approval?: boolean }) => {
      if (tasks.toolCall(p)) return;
      const sid = currentSession(p.run_id);
      if (!sid) return;
      // A hub replay delivers the call again: it patches the existing card, and must
      // neither flush the streamed text twice nor blank the in-flight preview.
      const seen = appendedItemsRef.current[p.run_id] || (appendedItemsRef.current[p.run_id] = new Set());
      const replayed = seen.has('tc:' + p.tool_call_id);
      seen.add('tc:' + p.tool_call_id);
      const flushed = replayed ? '' : (streamBufsRef.current[p.run_id] || '');
      if (!replayed) streamBufsRef.current[p.run_id] = '';
      // needs_approval is undefined, not false: a reload only marks pending
      // calls — invariant 16.
      const tc: ToolCall = {
        approvalRunId: p.run_id, ...(p.approval_id && { approval_id: p.approval_id }),
        tool_call_id: p.tool_call_id, tool_name: p.tool_name, arguments: p.arguments,
        command_review: p.command_review, once_only: p.once_only, requester_confirmation: p.requester_confirmation, memory_preview: p.memory_preview, needs_approval: p.needs_approval || undefined, status: null, output: null,
      };
      updateSS(sid, s => {
        let msgs = appendToolCall(s.messages, tc, flushed);
        // The task's terminal fold may have run before this card existed
        // (parent and task runs have no cross-run ordering): fold the outcome
        // held in s.tasks onto the card — invariant 21.
        if (msgs) {
          for (const t of Object.values(s.tasks)) {
            if (t.toolCallId === p.tool_call_id && TERMINAL_TASK_STATUSES.has(t.status)) {
              msgs = syncTaskCard(msgs, p.tool_call_id, { id: t.taskId, label: t.label, status: t.status, summary: t.summary, attempt: t.attempt }) ?? msgs;
              break;
            }
          }
        }
        return msgs ? { ...s, messages: msgs, streaming: replayed ? s.streaming : '' } : s;
      });
    });

    ws.on(EV.runToolProgress, (p: ToolProgress) => {
      const watch = tasks.watching(p.run_id);
      if (!p.delta || (!watch && !currentSession(p.run_id))) return;
      let batch = progress.get(p.run_id);
      if (!batch || batch.watch !== watch) {
        batch = { watch, calls: new Map() };
        progress.set(p.run_id, batch);
      }
      const call = batch.calls.get(p.call_id);
      if (call) {
        call.delta += p.delta;
        if (p.renderer) call.renderer = p.renderer;
        return;
      }
      batch.calls.set(p.call_id, { ...p });
      scheduleFrame('tool-progress', flushProgress);
    });

    ws.on(EV.runToolResult, (p: { run_id: string; tool_call_id: string; output: string; title?: string; summary?: string; renderer?: string; is_error?: boolean; extra?: DisplayExtra }) => {
      // The result replaces the text, but inherits the last renderer hint
      // even if it beats the progress frame.
      const batch = progress.get(p.run_id);
      if (batch && batch.watch === tasks.watching(p.run_id)) {
        const renderer = batch.calls.get(p.tool_call_id)?.renderer;
        if (renderer && !p.renderer) p = { ...p, renderer };
        batch.calls.delete(p.tool_call_id);
      }
      if (tasks.toolResult(p)) return;
      const sid = currentSession(p.run_id);
      if (!sid) return;
      updateSS(sid, s => {
        const msgs = applyToolResult(s.messages, p.tool_call_id, p.output, p);
        return msgs ? { ...s, messages: msgs } : s;
      });
    });

    // The run paused for approval: indicators come down and `running` is false
    // (reloads merge the paused turn from the durable approvals). The mappings
    // stay: the decision resumes the SAME run id.
    ws.on(EV.runInterrupted, (p: { run_id: string }) => {
      progress.delete(p.run_id);
      if (tasks.interrupted(p)) return;
      const sid = currentSession(p.run_id);
      if (!sid) return;
      if (!deferDetails(sid) && reads.timeline.get(sid)) reloadMessages(sid);
      delete streamBufsRef.current[p.run_id];
      delete reasoningBufsRef.current[p.run_id];
      mutedRunsRef.current.delete(p.run_id);
      updateSS(sid, s => ({
        ...s, streaming: '', reasoning: '', running: false, compacting: false,
        liveRunId: null,
      }));
    });

    // This connection fell behind: re-subscribe from the last good cursor and
    // the hub replays — invariant 14. Chat runs only; a task run's inspector
    // view keeps no item ids to dedup by.
    ws.on(EV.runGap, (p: { run_id: string; dropped: number; last_good: number }) => {
      if (!currentSession(p.run_id)) return;
      const now = Date.now();
      if (!resyncAfterGap(gapResyncRef.current[p.run_id], p.last_good, now)) return;
      gapResyncRef.current[p.run_id] = { at: now, cursor: p.last_good };
      console.warn(`dropped ${p.dropped} event(s) after seq ${p.last_good}; resyncing from the hub's replay`);
      resubscribe(p.run_id, p.last_good);
    });

    // Trouble the run survived; it arrives with the terminal event, so it is
    // recorded, not animated.
    ws.on(EV.runDiagnostic, (p: RunDiagnostic & { run_id: string }) => {
      const sid = currentSession(p.run_id);
      if (!sid) return;
      // A hub replay delivers it again: the same record twice is one record.
      updateSS(sid, s => s.diagnostics.some(d => d.type === p.type && d.code === p.code && d.message === p.message)
        ? s
        : { ...s, diagnostics: [...s.diagnostics, p] });
    });

    ws.on(EV.runCompaction, (p: { run_id: string; phase: string }) => {
      const sid = currentSession(p.run_id);
      if (!sid) return;
      updateSS(sid, s => ({ ...s, compacting: p.phase === 'started' }));
    });

    // The completed agent switch becomes a part INSIDE the live turn, which
    // must stay the last message (every stream handler and ChatView's isLive
    // anchor on it). handoff_requested events (no `to`) are skipped.
    ws.on(EV.runHandoff, (p: { run_id: string; from: string; to?: string; from_id?: string; to_id?: string }) => {
      const handoff = { from: p.from, to: p.to || '', fromId: p.from_id, toId: p.to_id };
      if (tasks.handoff(p, handoff)) return;
      const sid = currentSession(p.run_id);
      if (!sid || !p.to) return;
      // A hub replay re-delivers run.handoff; the reducer drops a part already
      // on the turn.
      updateSS(sid, s => {
        const msgs = appendHandoffPart(s.messages, handoff);
        return msgs ? { ...s, messages: msgs } : s;
      });
    });

    ws.on(EV.traceSpan, (p: TraceSpanEvent) => {
      const ev = traceEventFromLive(p);
      if (tasks.traceSpan(p.run_id, ev)) return;
      const sid = currentSession(p.run_id);
      if (!sid) return;
      updateSS(sid, s => ({ ...s, traceRuns: { ...s.traceRuns, [p.run_id]: upsertSpan(s.traceRuns[p.run_id] || [], ev) } }));
    });

    // A single transition can announce a run, a session and several receipts.
    // Coalesce those invalidations without losing a second conversation's ID.
    const sessions = new Set<string>();
    const accounts = new Set<string>();
    let accountChanged = false;
    let changedTimer: number | undefined;
    function changed(event: { session_id?: string; account_id?: string }) {
      if (event.session_id) sessions.add(event.session_id);
      else accountChanged = true;
      if (event.account_id) accounts.add(event.account_id);
      if (changedTimer !== undefined) return;
      changedTimer = window.setTimeout(() => {
        changedTimer = undefined;
        invalidate('im:accounts');
        invalidate('im:approvals');
        invalidate('im:memory-proposals');
        invalidate('im:schedules');
        invalidate(/^im:schedule-runs:/);
        invalidate(SESSION_LISTS);
        if (accountChanged) invalidate(/^im:history:/);
        else sessions.forEach(id => invalidate('im:history:' + id));
        if (accountChanged && !accounts.size) invalidate(/^im:deliveries:/);
        else accounts.forEach(id => invalidate('im:deliveries:' + id));
        const active = eventsRef.current.activeSession();
        if (active && (accountChanged || sessions.has(active)) && !deferDetails(active)) eventsRef.current.onDetailsChanged?.(true);
        sessions.clear();
        accounts.clear();
        accountChanged = false;
      }, 100);
    }
    ws.on(EV.imChanged, changed);

    ws.on(EV.sessionTitleUpdated, (p: { session_id?: string; title?: string }) => {
      invalidate(SESSION_LISTS);
      if (p?.session_id && typeof p.title === 'string') eventsRef.current.onTitleUpdated(p.session_id, p.title);
    });

    ws.on(EV.sessionWorkspaceBound, (p: { session_id?: string; workspace_id?: string }) => {
      if (p?.session_id && p.workspace_id) eventsRef.current.onWorkspaceBound(p.session_id, p.workspace_id);
    });

    ws.on(EV.sessionStatus, (p: SessionStatusEvent) => {
      if (!p?.session_id || !p.status) return;
      eventsRef.current.onStatus(p);
      if (deferDetails(p.session_id)) return;
      if (p.pending_count || p.live_run_id) return;
      const read = reads.timeline.get(p.session_id);
      if (read) read.resolved = true;
      else if (reads.restoredPauses.has(p.session_id)) reloadMessages(p.session_id);
    });

    // Status counts and live subscriptions recover even while hidden.
    // Only the visible conversation reads details (invariant 73).
    let relist = false;
    const refreshVisible = () => {
      deferred.current = document.visibilityState === 'hidden';
      if (deferred.current) return;
      if (relist) {
        relist = false;
        invalidate(/^im:/);
        invalidate('workflow-runs');
      }
      const sid = eventsRef.current.activeSession();
      if (!sid || deletedRef.current.has(sid)) return;
      eventsRef.current.onDetailsChanged?.();
      loadSession(sid).catch(refreshFailed);
      const watch = tasks.watching();
      if (watch?.sid === sid) refreshTask(watch, true);
    };
    ws.onReconnect = () => {
      window.dispatchEvent(new Event(ME_RELOAD));
      for (const runId of Object.keys(runMapRef.current)) {
        if (!finishPrevious(runId)) resubscribe(runId, undefined, false);
      }
      const watch = tasks.watching();
      if (watch) {
        tasks.watch(watch.sid, watch.taskId, watch.childSessionId);
        updateSS(watch.sid, s => s.taskView ? { ...s, taskView: { ...s.taskView, streaming: '', reasoning: '' } } : s);
      }
      forgetReads();
      eventsRef.current.onStatus(null);
      invalidate(SESSION_LISTS);
      relist = true;
      refreshVisible();
    };
    const onVisibilityChange = () => {
      // REST can recover before the socket, including on a cold open.
      if (deferred.current && document.visibilityState === 'visible') refreshVisible();
    };
    document.addEventListener('visibilitychange', onVisibilityChange);

    ws.connect();
    // The pending-frame map lives for the hook's lifetime; the cleanup clears
    // what is queued at unmount.
    const rafPending = rafPendingRef.current;
    return () => {
      document.removeEventListener('visibilitychange', onVisibilityChange);
      window.clearTimeout(changedTimer);
      pending.forEach(finish => finish(false));
      ws.close();
      if (rafIdRef.current) {
        cancelAnimationFrame(rafIdRef.current);
        rafIdRef.current = 0;
      }
      rafPending.clear();
    };
  }, [updateSS, scheduleFrame, tasks, loadTimeline, loadSession, refreshTask, setQueued, drafts, deferDetails, forgetReads, reads]);

  const watchTask = useCallback((sid: string, taskId: string, childSessionId: string) => {
    let watch = tasks.watching();
    if (watch?.sid !== sid || watch.taskId !== taskId || watch.childSessionId !== childSessionId) {
      watch = tasks.watch(sid, taskId, childSessionId);
      updateSS(sid, s => ({ ...s, taskView: { taskId, childSessionId, messages: [], streaming: '', reasoning: '', traceRuns: {}, loaded: false } }));
    }
    refreshTask(watch, true);
  }, [updateSS, refreshTask, tasks]);

  const unwatchTask = useCallback((sid: string) => tasks.unwatch(sid), [tasks]);

  // A branch move, compaction or workflow note changed the stored path.
  const reloadSession = useCallback(async (sid: string) => {
    if (deletedRef.current.has(sid)) return;
    updateSS(sid, s => ({ ...s, loaded: false, entries: [] }));
    if (deferDetails(sid)) return;
    forgetReads(sid);
    await loadSession(sid).catch(() => toast.error('Could not reload the session'));
  }, [deferDetails, forgetReads, loadSession, updateSS]);

  return { wsRef, sendRun, sessionRunRef, connected, loadSession, loadTasks, loadTraces, loadSpanPayload, deleteSession, reloadSession, watchTask, unwatchTask, queueInput, dropQueued };
}

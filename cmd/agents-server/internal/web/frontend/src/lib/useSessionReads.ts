import { useCallback, useEffect, useMemo, useRef, type RefObject } from 'react';
import { api } from './api';
import type { TaskRow } from './protocol';
import { fetchTimeline, reconcileTimeline } from './sessionTimeline';
import { syncTaskCard } from './streamReducer';
import { mergeTaskRows, withPendingTaskApprovals, type TaskPendingApproval } from './taskEvents';
import { TRACE_RUNS, tracePage, refreshTraces, traceEventFromRow, withSpanPayload, type TraceRow } from './traceRows';
import { toast } from './toast';
import { buildTimeline, type EntryView } from './timeline';
import type { SessionState, UpdateSSFn } from './useSessionState';

export function useSessionReads(
  updateSS: UpdateSSFn, getSession: (sid: string) => SessionState, selected: string | null,
  eventsRef: RefObject<{ activeSession: () => string | null }>,
  runMapRef: RefObject<Record<string, string>>, deletedRef: RefObject<Set<string>>,
) {
  // A key marks a loaded or in-flight read. Removing it also fences late
  // responses. During a read, remember the task IDs the socket has advanced.
  const reads = useRef({
    timeline: new Map<string, { changed: Set<string>; resolved: boolean } | null>(),
    tasks: new Map<string, { changed: Set<string>; pending: TaskPendingApproval[] } | null>(),
    earlier: new Map<string, symbol>(),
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
  }, [eventsRef, forgetReads]);

  const loadTimeline = useCallback(async (sid: string, refresh = false): Promise<void> => {
    if (!refresh && reads.timeline.has(sid)) return;
    const read = { changed: new Set<string>(), resolved: false };
    reads.timeline.set(sid, read);
    reads.restoredPauses.delete(sid);
    const current = () => getSession(sid);
    const after = refresh ? current().after : undefined;
    if (!after) reads.earlier.delete(sid);
    updateSS(sid, s => s.loadError || (!after && s.loadingEarlier)
      ? { ...s, loadError: undefined, loadingEarlier: after ? s.loadingEarlier : false } : s);
    try {
      const { timeline, entries, taskPending, pausedRunId, before, after: nextAfter, reset } = await fetchTimeline(sid, { current, after });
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
        if (refresh && s.running && !s.branchPending) return next;
        // An amendment can change an older page without moving its boundary.
        if (reset) reads.earlier.delete(sid);
        let messages = reconcileTimeline(s, timeline, entries);
        for (const id of read.changed) {
          const t = next.tasks[id];
          if (t?.toolCallId) messages = syncTaskCard(messages, t.toolCallId, { id, label: t.label, status: t.status, summary: t.summary, attempt: t.attempt }) ?? messages;
        }
        return { ...next, messages, entries, loaded: true, before, after: nextAfter,
          branchPending: s.branchPending?.moving ? s.branchPending : undefined,
          loadingEarlier: !reset && before === s.before && s.loadingEarlier, earlierError: undefined };
      });
    } catch (err) {
      if (reads.timeline.get(sid) !== read) return;
      reads.timeline.delete(sid);
      updateSS(sid, s => ({ ...s, loadError: (err as Error)?.message || 'Could not load the session' }));
      throw err;
    }
  }, [deferDetails, getSession, reads, runMapRef, updateSS]);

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

  // Whole runs keep totals and timings meaningful. Live spans arrive on the
  // socket, so ordinary terminal events need no additional trace read.
  const loadTraces = useCallback((sid: string, mode: 'latest' | 'older' | 'all' = 'latest') => {
    const initial = getSession(sid);
    if (!sid || (reads.traces.has(sid) && (mode === 'latest' || !initial.tracesLoaded))) return;
    const before = mode === 'older' ? initial.traceBefore : undefined;
    if (mode === 'older' && !before) return;
    const read = Symbol();
    reads.traces.set(sid, read);
    if (initial.tracesLoaded) updateSS(sid, s => ({ ...s, tracesLoaded: false, tracesError: undefined }));
    const opts = mode === 'all' ? { summary: true } : { summary: true, runLimit: TRACE_RUNS + 1, before };
    (api.sessions.traces(sid, opts) as Promise<TraceRow[] | null>).then(rows => {
      if (reads.traces.get(sid) !== read) return;
      const page = mode === 'all' ? { rows, before: undefined } : tracePage(rows || []);
      updateSS(sid, s => {
        const runs = refreshTraces(s.traceRuns, page.rows);
        // A fresh window replaces older pages. Keep concurrent live events.
        if (mode === 'latest' && page.before) {
          for (const [id, old] of Object.entries(initial.traceRuns)) {
            if (old === runs[id] && id !== s.liveRunId) delete runs[id];
          }
        }
        return { ...s, tracesLoaded: true, tracesError: undefined, traceRetry: undefined, traceRuns: runs, traceBefore: page.before };
      });
    }).catch((e: Error) => {
      if (reads.traces.get(sid) !== read) return;
      reads.traces.delete(sid);
      updateSS(sid, s => ({ ...s, tracesLoaded: true, traceRetry: mode, tracesError: e?.message || 'request failed' }));
    });
  }, [getSession, reads, updateSS]);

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
  }, [deletedRef, loadTimeline, loadTasks, loadTraces]);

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

  // A branch move, compaction or workflow note changed the stored path.
  const reloadSession = useCallback(async (sid: string, branchLeaf?: string) => {
    if (deletedRef.current.has(sid)) return;
    updateSS(sid, s => ({ ...s, loaded: false, entries: [], before: undefined, after: undefined, loadingEarlier: false,
      branchPending: branchLeaf ? { leaf: branchLeaf } : s.branchPending }));
    if (deferDetails(sid)) return;
    if (branchLeaf) {
      // A branch changes the path and its approvals. Tasks and trace runs span all attempts.
      reads.timeline.delete(sid);
      await loadTimeline(sid).catch(() => undefined);
      return;
    }
    forgetReads(sid);
    await loadSession(sid).catch(() => toast.error('Could not reload the session'));
  }, [deferDetails, deletedRef, forgetReads, loadSession, loadTimeline, reads, updateSS]);

  const loadEarlier = useCallback(async (sid: string) => {
    const { before } = getSession(sid);
    if (!before || reads.earlier.has(sid) || deferDetails(sid)) return;
    const read = Symbol();
    reads.earlier.set(sid, read);
    updateSS(sid, s => ({ ...s, loadingEarlier: true, earlierError: undefined }));
    try {
      const page = await api.sessions.messagePage(sid, { before });
      if (reads.earlier.get(sid) !== read || getSession(sid).before !== before) return;
      if (page.reset) return reloadSession(sid);
      const entries = (page.entries || []) as EntryView[];
      const messages = buildTimeline(entries);
      // Preserve the live tail, including unsaved decisions and task progress.
      updateSS(sid, s => ({ ...s, loadingEarlier: false, before: page.before,
        entries: entries.concat(s.entries), messages: messages.concat(s.messages) }));
    } catch (error) {
      if (reads.earlier.get(sid) !== read) return;
      updateSS(sid, s => ({ ...s, loadingEarlier: false, earlierError: (error as Error).message || 'Could not load earlier messages' }));
    } finally {
      if (reads.earlier.get(sid) === read) reads.earlier.delete(sid);
    }
  }, [deferDetails, getSession, reads, reloadSession, updateSS]);

  // Socket events invalidate only the reads whose snapshots they can predate.
  const changes = useMemo(() => ({
    task(sid?: string, taskId?: string) {
      if (!sid || !taskId || deferDetails(sid)) return;
      reads.timeline.get(sid)?.changed.add(taskId);
      reads.tasks.get(sid)?.changed.add(taskId);
    },
    started(sid: string) { reads.restoredPauses.delete(sid); },
    interrupted(sid: string) { return !deferDetails(sid) && !!reads.timeline.get(sid); },
    idle(sid: string) {
      const read = reads.timeline.get(sid);
      if (read) read.resolved = true;
      return !read && reads.restoredPauses.has(sid);
    },
  }), [deferDetails, reads]);

  return { changes, loadEarlier, deferred, deferDetails, forgetReads, loadTimeline, loadSession, reloadSession, loadTasks, loadTraces, loadSpanPayload };
}

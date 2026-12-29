import { useCallback, useRef } from 'react';
import { api } from './api';
import { fetchTimeline } from './sessionTimeline';
import { mergeLiveTail } from './streamReducer';
import { createTaskRouter, type TaskRouter, type TaskRouterDeps, type TaskViewState, type TaskWatch } from './taskEvents';
import { refreshTraces, type TraceRow } from './traceRows';

export function useTaskRouter(
  { updateSS, sessionOfRun, isDeleted, scheduleFrame }: Omit<TaskRouterDeps, 'refreshTranscript'>,
  deferDetails: (sid: string) => boolean,
) {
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
      apply('traces', view => ({ ...view, traceRuns: refreshTraces(view.traceRuns, rows), tracesError: undefined }));
    }).catch((e: Error) => {
      apply('traces', view => ({ ...view, tracesError: e?.message || 'request failed' }));
    });
  }, [deferDetails, updateSS]);

  // The task router lives for the hook's lifetime; it reads the latest
  // callbacks through the ref on every call.
  const deps = { updateSS, refreshTranscript: refreshTask, scheduleFrame, sessionOfRun, isDeleted };
  const routerDepsRef = useRef(deps);
  routerDepsRef.current = deps;
  tasksRef.current ??= createTaskRouter(() => routerDepsRef.current);
  const tasks = tasksRef.current;

  const watchTask = useCallback((sid: string, taskId: string, childSessionId: string) => {
    let watch = tasks.watching();
    if (watch?.sid !== sid || watch.taskId !== taskId || watch.childSessionId !== childSessionId) {
      watch = tasks.watch(sid, taskId, childSessionId);
      updateSS(sid, s => ({ ...s, taskView: { taskId, childSessionId, messages: [], streaming: '', reasoning: '', traceRuns: {}, loaded: false } }));
    }
    refreshTask(watch, true);
  }, [updateSS, refreshTask, tasks]);

  const unwatchTask = useCallback((sid: string) => tasks.unwatch(sid), [tasks]);

  return { tasks, refreshTask, watchTask, unwatchTask };
}

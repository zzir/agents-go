import { useCallback, useEffect, useRef, useState } from 'react';
import { WSClient } from '@/lib/ws';
import { EV, ERR, TASK_KIND_WORKFLOW, type ChatRunRequest, type PendingCall, type RunDiagnostic, type RunStartedEvent, type SessionStatusEvent, type TaskRow } from '@/lib/protocol';
import { type DisplayExtra, type ToolCall } from '@/lib/timeline';
import {
  ensureLiveTurn, appendInjected, appendMessageItem, appendReasoningItem, finalizeTurn,
  appendErrorPart, appendCancelledPart, appendToolCall, applyToolResult, appendToolProgress, appendHandoffPart, resolvePendingApprovals, supersedePendingApprovals,
  TERMINAL_TASK_STATUSES,
} from '@/lib/streamReducer';
import { clearToken } from '@/lib/api';
import { invalidate } from '@/lib/apiCache';
import { SESSION_LISTS } from '@/lib/sessionPages';
import { resyncAfterGap, type GapResync } from '@/lib/gapResync';
import { upsertSpan } from '@/lib/traceGroups';
import { toast } from '@/lib/toast';
import { putBackInComposer } from '@/lib/composer';
import type { Drafts } from '@/lib/drafts';
import { ME_RELOAD } from '@/lib/me';
import { syncTaskMessages, type TaskWatch, type ToolProgress } from './taskEvents';
import { traceEventFromLive, type TraceSpanEvent } from './traceRows';
import type { QueuedInput, UpdateSSFn, useSessionState } from './useSessionState';
import { useTaskRouter } from './useTaskRouter';
import { useSessionReads } from './useSessionReads';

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

// Replay and resume retain the run's item IDs and gap cursor until it ends.
interface ChatRun {
  sid: string;
  streaming: string;
  reasoning: string;
  muted: boolean;
  seen: Set<string>;
  gap?: GapResync;
}

export function useAgentSocket(
  { updateSS: updateSSRaw, getSession, onEvict }: Pick<ReturnType<typeof useSessionState>, 'updateSS' | 'getSession' | 'onEvict'>,
  events: SessionEvents, drafts: Drafts,
) {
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
  const runs = useRef(new Map<string, ChatRun>()).current;
  const sessionRunRef = useRef<Record<string, string>>({});
  const {
    changes, deferred, deferDetails, forgetReads, loadTimeline, loadSession, reloadSession, loadTasks, loadTraces, loadSpanPayload, loadEarlier,
  } = useSessionReads(updateSS, getSession, events.activeSession(), eventsRef, runs, deletedRef);
  useEffect(() => onEvict(forgetReads), [onEvict, forgetReads]);

  const queueInput = useCallback((sid: string, item: QueuedInput) => {
    updateSS(sid, s => ({ ...s, queued: [...s.queued, item] }));
  }, [updateSS]);
  const dropQueued = useCallback((sid: string, clientMsgId: string): boolean => {
    const current = getSession(sid).queued;
    const queued = current.filter(q => q.clientMsgId !== clientMsgId);
    if (queued.length === current.length) return false;
    updateSS(sid, s => ({ ...s, queued }));
    return true;
  }, [getSession, updateSS]);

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

  const { tasks, refreshTask, watchTask, unwatchTask } = useTaskRouter({
    updateSS, scheduleFrame,
    sessionOfRun: runId => runs.get(runId)?.sid,
    isDeleted: sid => deletedRef.current.has(sid),
  }, deferDetails);

  const forgetRun = useCallback((runId: string) => {
    const run = runs.get(runId);
    runs.delete(runId);
    if (run && sessionRunRef.current[run.sid] === runId) delete sessionRunRef.current[run.sid];
    return run;
  }, [runs]);

  // deleteSession forgets a session the server deleted: its load marks and
  // every run still routed to it, so the cascade's own late terminal events
  // cannot rebuild it as a ghost.
  const deleteSession = useCallback((deletedId: string) => {
    deletedRef.current.add(deletedId);
    forgetReads(deletedId);
    for (const [runId, run] of runs) {
      if (run.sid === deletedId) forgetRun(runId);
    }
    tasks.forgetSession(deletedId);
  }, [forgetReads, forgetRun, runs, tasks]);

  useEffect(() => {
    const ws = new WSClient();
    wsRef.current = ws;

    const refreshFailed = (err: { status?: number }) => {
      if (err?.status !== 404) toast.error('Could not refresh the session — reopen it to retry');
    };
    const reloadMessages = (sid: string) => {
      if (!deletedRef.current.has(sid) && !deferDetails(sid)) loadTimeline(sid, true).catch(refreshFailed);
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
          const sid = runs.get(runId)?.sid;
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

    const finishRun = (runId: string) => {
      progress.delete(runId);
      return forgetRun(runId);
    };

    // putBackUnread returns what was queued on an ended run and never read to
    // the box it was typed in — nothing a person typed is dropped silently.
    const putBackUnread = (sid: string, runId: string) => {
      const all = getSession(sid).queued;
      const unread = all.filter(q => q.runId === runId);
      if (unread.length === 0) return;
      updateSS(sid, s => ({ ...s, queued: all.filter(q => q.runId !== runId) }));
      putBackInComposer(drafts, sid, unread.map(q => q.text).join('\n'));
      toast.info('Unread queued messages were put back');
    };

    // A reconnect attaches to the current run and can replay its predecessor
    // concurrently. The older subscription only settles its own queued input.
    const currentRun = (runId: string) => {
      const run = runs.get(runId);
      return run && sessionRunRef.current[run.sid] === runId ? run : undefined;
    };
    const finishPrevious = (runId: string) => {
      const run = runs.get(runId);
      if (!run || currentRun(runId)) return false;
      finishRun(runId);
      putBackUnread(run.sid, runId);
      return true;
    };

    // resubscribe asks the hub to replay a chat run from `fromSeq` and clears
    // its delta preview. Over a live socket the old subscription still pushes
    // until the hub swaps it, so a gap resync also mutes deltas.
    const resubscribe = (runId: string, fromSeq?: number, mute = true) => {
      ws.send(EV.runSubscribe, fromSeq === undefined ? { run_id: runId } : { run_id: runId, from_seq: fromSeq });
      const run = runs.get(runId);
      if (!run) return;
      run.streaming = run.reasoning = '';
      if (mute) run.muted = true;
      updateSS(run.sid, s => (s.streaming || s.reasoning ? { ...s, streaming: '', reasoning: '' } : s));
    };

    ws.on(EV.runStarted, (p: RunStartedEvent) => {
      // A background task run (a sub-agent's, a workflow step's) is the router's alone.
      if (tasks.runStarted(p)) { changes.task(p.parent_session_id, p.task_id); return; }
      if (p.origin === 'im') changed({ session_id: p.session_id });
      const sid = p.session_id;
      if (!sid || deletedRef.current.has(sid)) return;
      const previous = currentRun(p.run_id);
      if (!previous && runs.has(p.run_id)) return;
      if (p.input_id && (p.origin !== 'im' || p.source === 'workbench')) pending.get(p.input_id)?.(true, sid);
      changes.started(sid);
      runs.set(p.run_id, { ...(previous ?? { sid, muted: false, seen: new Set<string>() }), streaming: '', reasoning: '' });
      sessionRunRef.current[sid] = p.run_id;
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
      changes.task(p.parent_session_id, p.task_id);
      if (p.kind === TASK_KIND_WORKFLOW) scheduleFrame('workflow-runs', () => invalidate('workflow-runs'));
    });

    // A complete item replaces its preview. Replay dedupes by id, falling back
    // to text only for providers that send no item id.
    function stream(field: 'streaming' | 'reasoning') {
      const step = field === 'streaming' ? tasks.step : tasks.reasoning;
      const complete = field === 'streaming' ? tasks.message : tasks.reasoningItem;
      const append = field === 'streaming' ? appendMessageItem : appendReasoningItem;
      ws.on(field === 'streaming' ? EV.runStep : EV.runReasoning, (p: { run_id: string; delta: string }) => {
        if (step(p)) return;
        const run = currentRun(p.run_id);
        if (!run || run.muted) return;
        run[field] += p.delta;
        scheduleFrame(field + ':' + p.run_id, () => {
          if (!run[field] || currentRun(p.run_id) !== run) return;
          updateSS(run.sid, s => s.liveRunId === p.run_id && s[field] !== run[field] ? { ...s, [field]: run[field] } : s);
        });
      });
      ws.on(field === 'streaming' ? EV.runMessage : EV.runReasoningItem, (p: { run_id: string; text: string; item_id?: string }) => {
        if (complete(p)) return;
        const run = currentRun(p.run_id);
        if (!run || !p.text) return;
        run.muted = false;
        run[field] = '';
        const replayed = p.item_id && run.seen.has(p.item_id);
        if (p.item_id) run.seen.add(p.item_id);
        updateSS(run.sid, s => ({
          ...s, [field]: '',
          messages: replayed ? s.messages : append(s.messages, p.text, !p.item_id) ?? s.messages,
        }));
      });
    }
    stream('streaming');
    stream('reasoning');

    ws.on(EV.runOutput, (p: { run_id: string; final_output?: string }) => {
      if (tasks.output(p)) { finishRun(p.run_id); return; }
      if (finishPrevious(p.run_id)) return;
      const run = finishRun(p.run_id);
      if (!run) return;
      const { sid, reasoning: thinking } = run;
      const text = p.final_output || run.streaming;
      updateSS(sid, s => {
        // IM settlement can replace or withhold a terminal answer. Its committed
        // text arrives with im.changed, after run.output and the tool events.
        const im = s.liveIM?.id === p.run_id ? s.liveIM : undefined;
        const last = s.messages[s.messages.length - 1];
        const tail = last?.role === 'turn' ? last.parts[last.parts.length - 1] : undefined;
        const reply = (im?.destination === 'thread' || im?.destination === 'root') &&
          tail?.type === 'tools' && tail.toolCalls.some(tc => tc.tool_name === 'reply_to_chat');
        const msgs = finalizeTurn(s.messages, reply ? '' : text, thinking);
        return { ...s, messages: msgs || s.messages, streaming: '', reasoning: '', running: false, compacting: false, liveRunId: null };
      });
      putBackUnread(sid, p.run_id);
      reloadMessages(sid);
    });

    // The run read a queued input: the turn so far ends, the input shows as a
    // user message, a new turn follows (invariant 16). This tab's oldest queued
    // input with that text leaves the queue. IM inputs match their unique ID.
    ws.on(EV.runInjected, (p: { input_id?: string; run_id: string; input: string; index: number }) => {
      const run = runs.get(p.run_id);
      if (!run || run.seen.has('inj:' + p.index)) return;
      run.seen.add('inj:' + p.index);
      if (p.input_id) invalidate('im:history:' + run.sid);
      run.streaming = run.reasoning = '';
      updateSS(run.sid, s => {
        const at = s.queued.findIndex(q => q.runId === p.run_id && (p.input_id ? q.clientMsgId === p.input_id : q.text === p.input));
        const queued = at < 0 ? s.queued : [...s.queued.slice(0, at), ...s.queued.slice(at + 1)];
        if (s.liveRunId !== p.run_id) return at < 0 ? s : { ...s, queued };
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
      if (p.run_id && tasks.error({ run_id: p.run_id, message: p.message })) { finishRun(p.run_id); return; }
      // An approve/reject the server refused: the optimistic card status was
      // never rolled back, so rebuild the paused turn from the durable approval
      // row. A refusal with no ids means the session on screen.
      if (p.code === ERR.approvalFailed) {
        toast.error(p.message || 'Approval failed');
        const sid = p.session_id || (p.run_id ? runs.get(p.run_id)?.sid : undefined) || eventsRef.current.activeSession();
        if (sid) reloadMessages(sid);
        return;
      }
      if (p.run_id && finishPrevious(p.run_id)) return;
      // The run we tried to resubscribe expired server-side: drop the stale
      // mapping, fall back to persisted history.
      if (p.code === ERR.runNotFound) {
        const staleSid = p.run_id ? finishRun(p.run_id)?.sid : undefined;
        if (staleSid) {
          updateSS(staleSid, s => ({ ...s, streaming: '', reasoning: '', running: false, compacting: false, liveRunId: null }));
          if (p.run_id) putBackUnread(staleSid, p.run_id);
          reloadMessages(staleSid);
        }
        return;
      }
      // Failures before run.started carry session_id instead of a mapped run id.
      const run = p.run_id ? finishRun(p.run_id) : undefined;
      const sid = run?.sid || p.session_id;
      if (!sid) {
        toast.error(p.message || 'Run failed');
        return;
      }
      // A guardrail block carries the guardrail name + stage, for a distinct
      // "blocked" card.
      const errPart = p.code === ERR.guardrailTripwire
        ? { type: 'error' as const, content: p.message, code: p.code, guardrail: p.guardrail, stage: p.stage }
        : { type: 'error' as const, content: p.message, code: p.code };
      updateSS(sid, s => ({
        ...s, messages: appendErrorPart(s.messages, errPart, run?.reasoning || '', run?.streaming || ''),
        streaming: '', reasoning: '', running: false, compacting: false, liveRunId: null,
      }));
      if (p.run_id) putBackUnread(sid, p.run_id);
      // A guardrail block keeps its optimistic retracted-answer view, which a
      // reload would drop — invariant 17.
      if (p.code !== ERR.guardrailTripwire) reloadMessages(sid);
    });

    ws.on(EV.runCancelled, (p: { run_id?: string; reason?: string }) => {
      if (p?.run_id && tasks.cancelled({ run_id: p.run_id })) { finishRun(p.run_id); return; }
      const rid = p?.run_id;
      if (!rid || finishPrevious(rid)) return;
      const run = finishRun(rid);
      if (!run) return;
      const { sid, streaming: remaining, reasoning: thinking } = run;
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
      const run = currentRun(p.run_id);
      if (!run) return;
      // A replay patches the card without flushing another item's preview.
      const replayed = run.seen.has('tc:' + p.tool_call_id);
      run.seen.add('tc:' + p.tool_call_id);
      const flushed = replayed ? '' : run.streaming;
      if (!replayed) run.streaming = '';
      // needs_approval is undefined, not false: a reload only marks pending
      // calls — invariant 16.
      const tc: ToolCall = {
        approvalRunId: p.run_id, ...(p.approval_id && { approval_id: p.approval_id }),
        tool_call_id: p.tool_call_id, tool_name: p.tool_name, arguments: p.arguments,
        command_review: p.command_review, once_only: p.once_only, requester_confirmation: p.requester_confirmation, memory_preview: p.memory_preview, needs_approval: p.needs_approval || undefined, status: null, output: null,
      };
      updateSS(run.sid, s => {
        let msgs = appendToolCall(s.messages, tc, flushed);
        // The task's terminal fold may have run before this card existed
        // (parent and task runs have no cross-run ordering): fold the outcome
        // held in s.tasks onto the card — invariant 21.
        if (msgs) {
          for (const t of Object.values(s.tasks)) {
            if (t.toolCallId === p.tool_call_id && TERMINAL_TASK_STATUSES.has(t.status)) {
              msgs = syncTaskMessages(msgs, t);
              break;
            }
          }
        }
        return msgs ? { ...s, messages: msgs, streaming: replayed ? s.streaming : '' } : s;
      });
    });

    ws.on(EV.runToolProgress, (p: ToolProgress) => {
      const watch = tasks.watching(p.run_id);
      if (!p.delta || (!watch && !currentRun(p.run_id))) return;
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
      const sid = currentRun(p.run_id)?.sid;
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
      const run = currentRun(p.run_id);
      if (!run) return;
      const { sid } = run;
      if (changes.interrupted(sid)) reloadMessages(sid);
      run.streaming = run.reasoning = '';
      run.muted = false;
      updateSS(sid, s => ({
        ...s, streaming: '', reasoning: '', running: false, compacting: false,
        liveRunId: null,
      }));
    });

    // This connection fell behind: re-subscribe from the last good cursor and
    // the hub replays — invariant 14. Chat runs only; a task run's inspector
    // view keeps no item ids to dedup by.
    ws.on(EV.runGap, (p: { run_id: string; dropped: number; last_good: number }) => {
      const run = currentRun(p.run_id);
      if (!run) return;
      const now = Date.now();
      if (!resyncAfterGap(run.gap, p.last_good, now)) return;
      run.gap = { at: now, cursor: p.last_good };
      console.warn(`dropped ${p.dropped} event(s) after seq ${p.last_good}; resyncing from the hub's replay`);
      resubscribe(p.run_id, p.last_good);
    });

    // Trouble the run survived; it arrives with the terminal event, so it is
    // recorded, not animated.
    ws.on(EV.runDiagnostic, (p: RunDiagnostic & { run_id: string }) => {
      const sid = currentRun(p.run_id)?.sid;
      if (!sid) return;
      // A hub replay delivers it again: the same record twice is one record.
      updateSS(sid, s => s.diagnostics.some(d => d.type === p.type && d.code === p.code && d.message === p.message)
        ? s
        : { ...s, diagnostics: [...s.diagnostics, p] });
    });

    ws.on(EV.runCompaction, (p: { run_id: string; phase: string }) => {
      const sid = currentRun(p.run_id)?.sid;
      if (!sid) return;
      updateSS(sid, s => ({ ...s, compacting: p.phase === 'started' }));
    });

    // The completed agent switch becomes a part INSIDE the live turn, which
    // must stay the last message (every stream handler and ChatView's isLive
    // anchor on it). handoff_requested events (no `to`) are skipped.
    ws.on(EV.runHandoff, (p: { run_id: string; from: string; to?: string; from_id?: string; to_id?: string }) => {
      const handoff = { from: p.from, to: p.to || '', fromId: p.from_id, toId: p.to_id };
      if (tasks.handoff(p, handoff)) return;
      const sid = currentRun(p.run_id)?.sid;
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
      const sid = currentRun(p.run_id)?.sid;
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
      if (p.branch_leaf) {
        // Our POST also fetches the new path. Its echo can arrive before or during that read.
        const pending = getSession(p.session_id).branchPending;
        if (!pending?.moving && pending?.leaf !== p.branch_leaf) void reloadSession(p.session_id, p.branch_leaf);
        return;
      }
      if (deferDetails(p.session_id)) return;
      if (p.pending_count || p.live_run_id) return;
      if (changes.idle(p.session_id)) reloadMessages(p.session_id);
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
      for (const runId of runs.keys()) {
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
  }, [updateSS, scheduleFrame, tasks, loadTimeline, loadSession, reloadSession, getSession, refreshTask, runs, drafts, deferDetails, forgetReads, forgetRun, changes, deferred]);

  return { wsRef, sendRun, sessionRunRef, connected, loadSession, loadEarlier, loadTasks, loadTraces, loadSpanPayload, deleteSession, reloadSession, watchTask, unwatchTask, queueInput, dropQueued };
}

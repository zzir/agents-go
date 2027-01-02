import type { StoreMessagePage } from '@/lib/api/types';
import { api } from './api';
import { ERR, type PendingCall } from './protocol';
import type { SessionState } from './useSessionState';
import { mergeLiveTail } from './streamReducer';
import type { TaskPendingApproval } from './taskEvents';
import { buildTimeline, type EntryView, type TimelineEntry, type ToolCall } from './timeline';

// A fetched timeline: the assembled messages and the raw entries they came from.
interface FetchedTimeline {
  reset?: boolean;
  after?: string;
  before?: string;
  timeline: SessionState['messages'];
  entries: EntryView[];
  taskPending: TaskPendingApproval[];
  pausedRunId?: string;
}

// Storage omits a retracted answer. Keep its live parts on the matching
// turn, including when a first history read predates the run (invariant 17).
export function reconcileTimeline(s: SessionState, stored: TimelineEntry[], entries: EntryView[]): TimelineEntry[] {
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

type PendingApproval = { run_id: string; user_input?: string; task_id?: string; tool_calls?: PendingCall[] };

// fetchTimeline is the single authority for a session's persisted timeline:
// the stored entries, with a durable pending approval's tool calls merged
// into the turn they belong to.
export async function fetchTimeline(sid: string, window?: { after?: string; current: () => SessionState }): Promise<FetchedTimeline> {
  const [page, pendingAll] = await Promise.all([
    window ? api.sessions.messagePage(sid, window.after ? { after: window.after } : undefined)
      : api.sessions.messages(sid).then(entries => ({ entries } as StoreMessagePage)),
    api.sessions.approvals(sid) as Promise<PendingApproval[]>,
  ]);
  // A prepend may have completed during the read. Always join the current window.
  const previous = window?.after && !page.reset ? window.current() : undefined;
  const rows = (page.entries || []) as EntryView[];
  const entries = previous ? previous.entries.concat(rows) : rows;
  const before = previous ? previous.before : page.before;
  const prefix = previous && !pendingAll?.length && completedPrefix(previous, rows);
  if (prefix) return { entries, timeline: prefix.concat(buildTimeline(rows)), taskPending: [], before, after: page.after };
  return { ...projectTimeline(entries, pendingAll), before, after: page.after, reset: page.reset };
}

// An ordinary new turn replaces its optimistic copy. Only reuse the prefix
// when the final persisted reply still anchors it. Resumes need the full fold.
function completedPrefix(s: SessionState, delta: EntryView[]) {
  const last = s.entries[s.entries.length - 1];
  if (last?.role !== 'assistant' || !last.id || !last.content || delta[0]?.role !== 'user' ||
      !delta[0].run_id || last.run_id === delta[0].run_id) return;
  for (let i = s.messages.length - 1; i >= 0; i--) {
    const row = s.messages[i];
    if (row.role === 'turn' && row.messageId === last.id && row.parts[row.parts.length - 1]?.type === 'text') {
      return s.messages.slice(0, i + 1);
    }
    if (row.messageId) return;
  }
}

function projectTimeline(entries: EntryView[], pendingAll: PendingApproval[]): FetchedTimeline {
  // A background task's approval surfaces on its chip, never in the chat timeline.
  const taskPending = (pendingAll || []).filter(p => p.task_id);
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
}

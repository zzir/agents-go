import type { TraceEventData, TraceGroupView } from '@/features/chat/TracePanel';
import type { ToolCall, TurnPart } from '@/lib/timeline';

// lastGenerationSpan is a run's newest model call: what a replay reopens and
// what the trace lands on when opened from the run's turn.
export function lastGenerationSpan(events?: TraceEventData[]): TraceEventData | undefined {
  if (!events) return undefined;
  for (let i = events.length - 1; i >= 0; i--) {
    if (events[i].type === 'generation') return events[i];
  }
  return undefined;
}

// A call and its result can share one append timestamp. Only completed
// function spans in this run measure execution, both live and on replay.
export function withToolTimings(parts: TurnPart[], spans?: TraceEventData[]): TurnPart[] {
  if (!spans?.length) return parts;
  const timings = new Map<string, ToolCall['timing']>();
  for (const span of spans) {
    const id = span.data?.call_id;
    if (span.type !== 'function' || typeof id !== 'string' || !id || !span.started_at || !span.ended_at) continue;
    const start = Date.parse(span.started_at);
    const end = Date.parse(span.ended_at);
    if (end > start) timings.set(id, { start, end });
  }
  if (!timings.size) return parts;
  return parts.map(part => {
    if (part.type !== 'tools') return part;
    const toolCalls = part.toolCalls.map(call => {
      const timing = timings.get(call.tool_call_id);
      return timing && call.status === 'completed' ? { ...call, timing } : call;
    });
    return { ...part, toolCalls };
  });
}

// Reconnect can replay both the start and the summary of an expanded span.
export function mergeSpan(previous: TraceEventData | undefined, incoming: TraceEventData): TraceEventData {
  if (previous?.ended_at && (!incoming.ended_at || (incoming.payloadOmitted && !previous.payloadOmitted))) return previous;
  return incoming;
}

export function upsertSpan(events: TraceEventData[], ev: TraceEventData): TraceEventData[] {
  const idx = ev.span_id ? events.findIndex(e => e.span_id === ev.span_id) : -1;
  if (idx < 0) return [...events, ev];
  if (mergeSpan(events[idx], ev) === events[idx]) return events;
  const next = events.slice();
  next[idx] = ev;
  return next;
}

// A missing parent may be on an older page. After retention, the child
// remains a root in its own right (invariant 22).
export function groupTraceRuns(runs: Record<string, TraceEventData[]>) {
  const children: Record<string, string[]> = {};
  const roots: string[] = [];
  let missingParent = false;
  for (const [rid, events] of Object.entries(runs)) {
    const parent = events.find(e => e.parent_run_id && e.parent_run_id !== rid)?.parent_run_id;
    if (parent && runs[parent]) {
      (children[parent] ||= []).push(rid);
    } else {
      if (parent) missingParent = true;
      roots.push(rid);
    }
  }
  const byRun = new Map<string, TraceGroupView>();
  const groups = roots.map(rootId => {
    const group: TraceGroupView = { rootId, segments: [] };
    const visit = (runId: string) => {
      if (byRun.has(runId)) return;
      byRun.set(runId, group);
      group.segments.push({ runId, events: runs[runId] });
      for (const child of children[runId] || []) visit(child);
    };
    visit(rootId);
    return group;
  });
  return { groups, byRun, missingParent };
}

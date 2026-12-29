import type { TraceEventData } from '@/features/chat/TracePanel';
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

// A Traces lens entry: a run with the wake-up runs its tasks triggered chained
// under it, in insertion order — one exchange. rootOf routes any run in a
// chain to its root; a wake-up run whose parent is absent (retention) is a
// root of its own.
export interface TraceGroup { rootId: string; runIds: string[] }

export function groupTraceRuns(runIds: string[], runParents?: Record<string, string>): { groups: TraceGroup[]; rootOf: Record<string, string> } {
  const present = new Set(runIds);
  const children: Record<string, string[]> = {};
  const roots: string[] = [];
  for (const rid of runIds) {
    const parent = runParents?.[rid];
    if (parent && parent !== rid && present.has(parent)) {
      (children[parent] ||= []).push(rid);
    } else {
      roots.push(rid);
    }
  }
  const groups: TraceGroup[] = [];
  const rootOf: Record<string, string> = {};
  const seen = new Set<string>();
  for (const root of roots) {
    const ids: string[] = [];
    const visit = (rid: string) => {
      if (seen.has(rid)) return;
      seen.add(rid);
      rootOf[rid] = root;
      ids.push(rid);
      for (const c of children[rid] || []) visit(c);
    };
    visit(root);
    groups.push({ rootId: root, runIds: ids });
  }
  return { groups, rootOf };
}

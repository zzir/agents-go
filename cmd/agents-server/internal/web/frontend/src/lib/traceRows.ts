import type { AttachmentMeta } from './attachments';
import type { TraceEventData as TraceEvent } from '@/features/chat/TracePanel';
import { mergeSpan } from './traceGroups';

// TraceRow is a stored span as GET /sessions/:id/traces returns it.
export interface TraceRow {
  id?: string;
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

export const TRACE_RUNS = 20;

// One extra run proves there is another page. Its spans may be interleaved
// with later runs if it resumed after an approval.
export function tracePage(rows: TraceRow[]) {
  const ids = new Set(rows.map(row => row.run_id));
  if (ids.size <= TRACE_RUNS) return { rows, before: undefined };
  const oldest = rows[0].run_id;
  const visible = rows.filter(row => row.run_id !== oldest);
  return { rows: visible, before: visible[0].id };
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
export function refreshTraces(previous: Record<string, TraceEvent[]>, rows: TraceRow[] | null) {
  const runs = groupTraceRows(rows);
  for (const [id, prior] of Object.entries(previous)) {
    const spans = runs[id];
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
export interface TraceSpanEvent {
  run_id: string; parent_run_id?: string; name: string; type?: string; span_id?: string; parent_id?: string;
  error?: string; started_at?: string; ended_at?: string; data?: Record<string, unknown>; payload_omitted?: boolean;
  attachments?: AttachmentMeta[];
}

export function traceEventFromLive(p: TraceSpanEvent): TraceEvent {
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
  // A stored span resolves attachments afresh. A missing URL may have expired.
  const next = { ...cur, data: full.data ?? cur.data, attachments: full.attachments, payloadOmitted: false };
  return { ...runs, [runId]: [...events.slice(0, idx), next, ...events.slice(idx + 1)] };
}

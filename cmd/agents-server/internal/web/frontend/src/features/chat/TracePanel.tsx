import './trace.css';
import { useState, useEffect, useMemo, useRef, type CSSProperties } from 'react';
import { Button, IconButton, Tooltip } from '@primer/react';
import {
  AlertIcon, ChevronRightIcon, CircleSlashIcon, ClockIcon, XCircleFillIcon, XCircleIcon,
  PulseIcon, ToolsIcon, ArrowSwitchIcon, DiamondIcon,
  DependabotIcon, CpuIcon, ShieldCheckIcon,
  CommentIcon, PlayIcon, PlugIcon, TerminalIcon, SyncIcon,
} from '@primer/octicons-react';
import type { Icon } from '@primer/octicons-react';
import { SidePanel } from '@/layout/SidePanel';
import { LensHead } from '@/layout/LensHead';
import { StatusIcon } from '@/lib/status';
import { Disclosure } from '@/components/Disclosure';
import { InlineMeta } from '@/components/InlineMeta';
import { CompactEmpty } from '@/components/CompactEmpty';
import { Loading } from '@/components/Loading';
import { LoadError } from '@/components/LoadError';
import { activates } from '@/lib/activation';
import { MessageCopyButton } from './MessageCopyButton';
import { useChatActions, useChatSession, useReplay } from '@/features/chat/ChatSessionContext';
import { diagnosticTooltip } from './errorSummary';
import { ReplayDialog } from '@/features/chat/ReplayDialog';
import { PayloadItem, TraceMetrics, isPayloadRecord, payloadEntry, payloadItems, prettyMaybeJSON, replayAvailability, toolOutputEntry, type PayloadRecord } from '@/features/chat/TracePayload';
import { fmtDuration } from '@/lib/time';
import type { AttachmentMeta } from '@/lib/attachments';
import type { IMRun } from '@/lib/im';
import { messageTime, messageTimestamp, type IMTraceLabel } from '@/lib/imMessages';
import type { TraceMarker } from '@/lib/queuedInputs';

export interface TraceEventData {
  name: string;
  type?: string;
  span_id?: string;
  parent_id?: string;
  // The run's lineage (a wake-up run's spawning run), carried by the trace
  // itself — what the drawer's run grouping reads.
  parent_run_id?: string;
  error?: string;
  started_at?: string;
  ended_at?: string;
  data?: Record<string, unknown> | null;
  duration?: string;
  // The payload fields (input, output, …) left out of data by the summary
  // listing or the live cap; they load on open from the stored row
  // (ChatActions.loadSpan).
  payloadOmitted?: boolean;
  // The image attachments the span's input items reference, resolved by the
  // server (the items themselves keep the stored reference).
  attachments?: AttachmentMeta[];
}

// Span type → icon + color, mirroring the SDK's typed span constructors.
const SPAN_META: Record<string, { color: string; icon: Icon }> = {
  agent:      { color: 'var(--fgColor-open)',      icon: DependabotIcon },
  generation: { color: 'var(--fgColor-accent)',    icon: CpuIcon },
  function:   { color: 'var(--fgColor-done)',      icon: ToolsIcon },
  handoff:    { color: 'var(--fgColor-severe)',    icon: ArrowSwitchIcon },
  guardrail:  { color: 'var(--fgColor-attention)', icon: ShieldCheckIcon },
  compaction: { color: 'var(--fgColor-attention)', icon: DiamondIcon },
  mcp:        { color: 'var(--fgColor-muted)',     icon: PlugIcon },
  sandbox:    { color: 'var(--fgColor-muted)',     icon: TerminalIcon },
  model_retry: { color: 'var(--fgColor-attention)', icon: SyncIcon },
};
const FALLBACK_META = { color: 'var(--fgColor-muted)', icon: DiamondIcon };

// spanColor is a span's color on the waterfall: its type's, or danger once it failed.
function spanColor(s: TraceEventData): string {
  return s.error ? 'var(--fgColor-danger)' : (SPAN_META[s.type || ''] || FALLBACK_META).color;
}

// Structured view of a function span's data: the tool call's arguments and
// its stringified result — a multimodal result as its text and pictures.
function FunctionPayload({ data, indent }: { data: PayloadRecord; indent: number }) {
  const out = typeof data.output === 'string' ? toolOutputEntry(data.output) : null;
  return (
    <div className="trace-payload" style={{ marginLeft: indent }}>
      <div className="trace-payload-list">
        {data.input !== undefined && (
          <PayloadItem tag="input" text={typeof data.input === 'string' ? data.input : JSON.stringify(data.input)} full={prettyMaybeJSON(data.input)} />
        )}
        {data.output !== undefined && (out
          ? <PayloadItem tag="output" text={out.text} full={out.images.length > 0 ? out.text : prettyMaybeJSON(data.output)} images={out.images} />
          : <PayloadItem tag="output" text={JSON.stringify(data.output)} full={prettyMaybeJSON(data.output)} />)}
      </div>
    </div>
  );
}

// Show what was recorded even if a missing field makes replay unavailable.
function GenerationPayload({ data, attachments, indent }: { data: PayloadRecord; attachments?: AttachmentMeta[]; indent: number }) {
  const replay = useReplay();
  const unavailable = replayAvailability(data, attachments);
  const input = payloadItems(data.input);
  const output = payloadItems(data.output);
  const tools = payloadItems(data.tools);
  const handoffs = payloadItems(data.handoffs);
  const settingsRaw = isPayloadRecord(data.model_settings) ? data.model_settings : null;
  const settings = settingsRaw && Object.keys(settingsRaw).length > 0 ? settingsRaw : null;
  const outputSchema = isPayloadRecord(data.output_schema) ? data.output_schema : null;
  const instructions = typeof data.system_instructions === 'string' ? data.system_instructions : '';
  const prompt = isPayloadRecord(data.prompt) ? data.prompt : null;
  const promptID = prompt ? String(prompt.id ?? prompt.ID ?? '') : '';
  const promptVersion = prompt ? String(prompt.version ?? prompt.Version ?? '') : '';
  const partial = typeof data.partial_text === 'string' ? data.partial_text : '';
  const str = (k: string) => (typeof data[k] === 'string' ? data[k] as string : '');
  // The model that answered when it is not the one asked for: an alias
  // resolved, or a fallback taken.
  const model = str('model'), used = str('model_used'), status = str('status');
  const modelLabel = model && used && model !== used ? model + ' → ' + used : used || model;
  const reason = str('incomplete_reason');
  const ids = [
    ['Request ID', str('request_id')],
    ['Previous response ID', str('previous_response_id')],
    ['Conversation ID', str('conversation_id')],
  ].filter(([, value]) => value);

  return (
    <div className="trace-payload" style={{ marginLeft: indent }}>
      <div className="trace-payload-meta">
        <InlineMeta className="trace-payload-heading">
          {modelLabel && <strong>{modelLabel}</strong>}
          {status && status !== 'completed' && (
            <span className="trace-outcome-attention">{status}{reason && ' (' + reason + ')'}</span>
          )}
          {typeof data.fallback_index === 'number' && <span>Fallback #{data.fallback_index}</span>}
        </InlineMeta>
        {!unavailable.request && <IconButton icon={PlayIcon} variant="invisible" size="small" aria-label="Replay generation"
          aria-haspopup="dialog" tooltipDirection="sw" onClick={replay.show} />}
      </div>
      {(unavailable.request || unavailable.output) && (
        <div className="trace-span-note">{unavailable.request} {unavailable.output}</div>
      )}
      <TraceMetrics values={[
        ['TTFT', data.time_to_first_token_ms, 'ms'],
        ['Cached', data.cached_tokens],
        ['Cache write', data.cache_write_tokens],
        ['Reasoning', data.reasoning_tokens],
      ]} />
      {ids.length > 0 && (
        <Disclosure variant="plain" className="trace-identifiers" label={`Identifiers (${ids.length})`}>
          <dl>
            {ids.map(([label, value]) => (
              <div key={label}><dt>{label}</dt><dd><code>{value}</code></dd></div>
            ))}
          </dl>
        </Disclosure>
      )}
      {replay.open && <ReplayDialog data={data} attachments={attachments} onClose={replay.close} />}
      {/* One shared grid for both sections so the tag column width (and thus
          the preview start) is identical across Request and Response. */}
      <div className="trace-payload-list">
        <div className="trace-section-label">Request</div>
        {instructions && <PayloadItem tag="system" text={instructions} full={instructions} />}
        {prompt && <PayloadItem tag="prompt" text={promptID + (promptVersion ? '@' + promptVersion : '')} full={JSON.stringify(prompt, null, 2)} />}
        {tools.length > 0 && (
          <PayloadItem
            tag={'tools (' + tools.length + ')'}
            text={tools.map(t => String(t.name || '')).join(', ')}
            full={JSON.stringify(tools, null, 2)}
          />
        )}
        {typeof data.model_settings === 'string' && <div className="trace-payload-preview">Model settings {data.model_settings}</div>}
        {settings && (
          <PayloadItem tag="settings" text={JSON.stringify(settings)} full={JSON.stringify(settings, null, 2)} />
        )}
        {handoffs.length > 0 && (
          <PayloadItem
            tag={'handoffs (' + handoffs.length + ')'}
            text={handoffs.map(h => String(h.agent_name || h.tool_name || '')).join(', ')}
            full={JSON.stringify(handoffs, null, 2)}
          />
        )}
        {outputSchema && (
          <PayloadItem tag="output_schema" text={String(outputSchema.name || 'schema')} full={JSON.stringify(outputSchema, null, 2)} />
        )}
        {input.map((item, i) => <PayloadItem key={'in-' + i} {...payloadEntry(item, attachments)} />)}
        {typeof data.input === 'string' && <PayloadItem tag="input" text={data.input} full={data.input} />}
        <div className="trace-section-label">Response</div>
        {output.map((item, i) => <PayloadItem key={'out-' + i} {...payloadEntry(item)} />)}
        {partial && <PayloadItem tag="partial" text={partial} full={partial} />}
        {typeof data.output === 'string' && <PayloadItem tag="output" text={data.output} full={data.output} />}
      </div>
    </div>
  );
}

interface SpanNode {
  span: TraceEventData;
  children: SpanNode[];
}

function buildSpanTree(spans: TraceEventData[]): SpanNode[] {
  const byId = new Map<string, SpanNode>();
  for (const s of spans) {
    if (s.span_id) byId.set(s.span_id, { span: s, children: [] });
  }
  const roots: SpanNode[] = [];
  for (const s of spans) {
    const node = s.span_id ? byId.get(s.span_id) : undefined;
    if (!node) continue;
    const parent = s.parent_id ? byId.get(s.parent_id) : undefined;
    if (parent) parent.children.push(node);
    else roots.push(node);
  }
  return roots;
}

// splitEpisodes cuts a run's roots where it stopped and went on (a root agent
// span no handoff led to); a non-agent root (a before-run compaction) goes with
// the agent after it.
function splitEpisodes(roots: SpanNode[]): SpanNode[][] {
  const episodes: SpanNode[][] = [];
  let pending: SpanNode[] = [];
  let lastAgent: SpanNode | undefined;
  for (const root of roots) {
    if (root.span.type !== 'agent') { pending.push(root); continue; }
    if (!lastAgent?.children.some(c => c.span.type === 'handoff')) episodes.push([]);
    episodes[episodes.length - 1].push(...pending, root);
    pending = [];
    lastAgent = root;
  }
  if (pending.length) {
    if (episodes.length === 0) episodes.push([]);
    episodes[episodes.length - 1].push(...pending);
  }
  return episodes;
}

function episodeSpans(roots: SpanNode[]): TraceEventData[] {
  const out: TraceEventData[] = [];
  const walk = (n: SpanNode) => { out.push(n.span); n.children.forEach(walk); };
  roots.forEach(walk);
  return out;
}

interface TimeRange {
  t0: number;
  total: number;
}

// spanExtent is a span's [start, end] in ms; a span still running ends where it
// started.
function spanExtent(s: TraceEventData): [number, number] | null {
  if (!s.started_at) return null;
  const a = new Date(s.started_at).getTime();
  return [a, s.ended_at ? new Date(s.ended_at).getTime() : a];
}

function spanTimeRange(spans: TraceEventData[]): TimeRange | null {
  let t0 = Infinity, t1 = -Infinity;
  for (const s of spans) {
    const e = spanExtent(s);
    if (!e) continue;
    if (e[0] < t0) t0 = e[0];
    if (e[1] > t1) t1 = e[1];
  }
  if (!isFinite(t0)) return null;
  return { t0, total: Math.max(t1 - t0, 1) };
}

// barGeometry places an extent on the track: a bar in CSS percentages, or a
// tick (CSS-sized) when the extent is under 1% of the range.
function barGeometry(range: TimeRange, [a, b]: [number, number]): { left: string; width?: string; tick: boolean } {
  const left = (((a - range.t0) / range.total) * 100).toFixed(2) + '%';
  const w = ((b - a) / range.total) * 100;
  return w < 1 ? { left, tick: true } : { left, width: w.toFixed(2) + '%', tick: false };
}

// tickStep is the interval of the time column's faint lines: the smallest
// round step that fits the range in six or fewer.
const TICK_STEPS = [100, 200, 500, 1000, 2000, 5000, 10000, 20000, 30000, 60000, 120000, 300000, 600000, 900000, 1800000, 3600000];
function tickStep(total: number): number {
  return TICK_STEPS.find(step => total / step <= 6) ?? TICK_STEPS[TICK_STEPS.length - 1];
}

// A span without a payload can still have a long name. Only make it
// interactive when opening the row would actually reveal more text.
function useClippedLabel(measure: boolean, name: string) {
  const labelRef = useRef<HTMLSpanElement>(null);
  const [clipped, setClipped] = useState(false);
  useEffect(() => {
    const label = labelRef.current;
    if (!measure || !label || typeof ResizeObserver === 'undefined') return;
    const title = label.querySelector<HTMLElement>('.trace-span-name')!;
    const observer = new ResizeObserver(() => {
      setClipped(title.scrollWidth > title.clientWidth || label.scrollHeight > label.clientHeight);
    });
    observer.observe(label);
    return () => observer.disconnect();
  }, [measure, name]);
  return { labelRef, clipped };
}

function spanHasDetails(s: TraceEventData): boolean {
  return !!s.error || !!s.payloadOmitted || (s.type === 'generation' && !!s.ended_at) || !!(s.data && Object.keys(s.data).length > 0);
}

function SpanRow({ node, depth, range, loadSpan, focusSpanId, markers }: { node: SpanNode; depth: number; range: TimeRange | null; loadSpan?: (spanId: string) => Promise<void>; focusSpanId?: string; markers?: TraceMarker[] }) {
  // The span the trace was opened on starts open and marked.
  const focused = !!focusSpanId && node.span.span_id === focusSpanId;
  const [open, setOpen] = useState(focused);
  const rowRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!focused) return;
    setOpen(true);
    rowRef.current?.scrollIntoView({ block: 'nearest' });
  }, [focused]);
  // Load once per opening unless the user requests a retry.
  const [payload, setPayload] = useState<'idle' | 'loading' | 'loaded' | { error: string }>('idle');
  // Cap visual indentation while preserving arbitrarily deep span trees.
  const level = Math.min(depth, 3);
  const indent = 14 + level * 12;
  const s = node.span;
  const failed = !!s.error;
  const running = !s.ended_at;
  const SpanIcon = (SPAN_META[s.type || ''] || FALLBACK_META).icon;
  const iconColor = spanColor(s);
  const displayName = s.name.includes(':') ? s.name.slice(s.name.indexOf(':') + 1) : s.name;
  const extraData = !!s.data && Object.keys(s.data).length > 0;
  // A function's mcp child is its transport, the same call over the wire: it
  // folds under the row until opened, and never overlays the bar.
  const transport = (c: SpanNode) => s.type === 'function' && c.span.type === 'mcp';
  const folded = node.children.filter(transport);
  const shown = open ? node.children : node.children.filter(c => !transport(c));
  const hasData = spanHasDetails(s) || folded.length > 0;
  const { labelRef, clipped } = useClippedLabel(!hasData && !open, s.name);
  const expandable = hasData || clipped;

  const spanId = s.span_id;
  const omitted = !!s.payloadOmitted;
  useEffect(() => {
    if (!open || !omitted || !loadSpan || !spanId || payload !== 'idle') return;
    setPayload('loading');
    loadSpan(spanId).then(() => setPayload('loaded'), e => setPayload({ error: e?.message || 'request failed' }));
  }, [open, omitted, spanId, loadSpan, payload]);
  const toggle = () => { setOpen(o => !o); setPayload('idle'); };

  const d = s.data || {};
  const num = (k: string) => (typeof d[k] === 'number' ? d[k] as number : null);
  const input = num('input_tokens'), output = num('output_tokens');
  const cached = num('cached_tokens') ?? 0;
  const str = (k: string) => (typeof d[k] === 'string' ? d[k] as string : '');
  // A guardrail span's verdicts: the names it consulted, and the one that ruled.
  const verdicts = s.type === 'guardrail' ? payloadItems(d.guardrails) : [];
  const ruled = verdicts.find(v => v.action === 'replace' || v.action === 'trip');
  const pendingTools = Array.isArray(d.pending_tools) ? d.pending_tools.map(String).join(', ') : '';

  const own = spanExtent(s);
  const bar = range && own ? barGeometry(range, own) : null;
  // The children's extents overlay the parent's bar in their own colors, so a
  // collapsed row still shows the run's shape; a gap is time no child explains.
  const segments = range
    ? node.children.filter(c => !transport(c)).flatMap((c, i) => {
        const e = spanExtent(c.span);
        return e ? [{ key: c.span.span_id || i, color: spanColor(c.span), ...barGeometry(range, e) }] : [];
      })
    : [];

  const row = (
    <div
      ref={rowRef}
      className={'trace-span' + (expandable ? ' trace-span-clickable' : '') + (focused ? ' trace-span-focus' : '')}
      style={{ '--d': level } as CSSProperties}
      role={expandable ? 'button' : undefined}
      tabIndex={expandable ? 0 : undefined}
      aria-expanded={expandable ? open : undefined}
      onClick={expandable ? toggle : undefined}
      onKeyDown={expandable ? e => { if (activates(e)) { e.preventDefault(); toggle(); } } : undefined}
    >
      <span className="trace-span-label" ref={labelRef}>
        <span className="trace-ev-icon" style={{ color: iconColor }}><SpanIcon size={12} /></span>
        <span className="trace-span-title">
          <span className="trace-span-name" title={failed ? undefined : s.name}>{displayName}</span>
          {failed && <span className="trace-span-failure"><XCircleFillIcon size={14} /><span className="sr-only">Error</span></span>}
          {running && <span className="trace-span-live-dot" />}
          {s.type === 'generation' && str('status') === 'incomplete' && (
            <span className="trace-ev-tag trace-ev-tag-attention" title={str('incomplete_reason')}>incomplete</span>
          )}
          {s.type === 'generation' && num('fallback_index') !== null && <span className="trace-ev-tag trace-ev-tag-attention">fallback</span>}
          {s.type === 'compaction' && d.reset === true && <span className="trace-ev-tag trace-ev-tag-attention">reset</span>}
          {ruled && <span className="trace-ev-tag trace-ev-tag-attention">{ruled.action === 'trip' ? 'tripped' : 'replaced'}</span>}
          {s.type === 'agent' && str('ended_by') === 'interruption' && (
            <span className="trace-ev-tag trace-ev-tag-attention" title={'awaiting approval' + (pendingTools ? ': ' + pendingTools : '')}>paused</span>
          )}
          {s.type === 'agent' && (str('ended_by') === 'stop' || d.stopped_early === true) && <span className="trace-ev-tag">stopped</span>}
          {folded.length > 0 && <span className="trace-span-hint">mcp</span>}
        </span>
        {s.type && (s.type === 'agent' || !SPAN_META[s.type]) && <span className="trace-ev-tag trace-ev-tag-span">{s.type}</span>}
        {s.type === 'generation' && (input !== null || output !== null) && (
          <span className="trace-ev-tokens">
            {input !== null && <span className={cached > 0 ? 'trace-ev-tokens-cached' : undefined}
              title={cached > 0 && (!failed || open) ? cached + ' cached input tokens' : undefined}>
              <span className="sr-only">Input tokens </span>↑{input.toLocaleString()}
            </span>}
            {output !== null && <span><span className="sr-only">Output tokens </span>↓{output.toLocaleString()}</span>}
          </span>
        )}
        {s.type === 'compaction' && d.before_items !== undefined && (
          <span className="trace-ev-detail">{Number(d.before_items) + '→' + Number(d.after_items) + ' items'}</span>
        )}
        {s.type === 'handoff' && str('to_agent') && <span className="trace-ev-detail">{'→ ' + str('to_agent')}</span>}
        {s.type === 'sandbox' && num('exit_code') !== null && (
          <span className={'trace-ev-detail' + (num('exit_code') ? ' trace-ev-detail-danger' : '')}>{'exit ' + num('exit_code')}</span>
        )}
        {s.type === 'model_retry' && num('attempt') !== null && (
          <span className="trace-ev-detail">{'attempt ' + num('attempt') + (num('max_attempts') !== null ? '/' + num('max_attempts') : '')}</span>
        )}
        {verdicts.length > 0 && <span className="trace-ev-detail">{verdicts.map(v => String(v.name || '')).join(', ')}</span>}
      </span>
      <span className="trace-span-track">
        {bar && <span className={'trace-span-bar' + (running ? ' live' : '') + (segments.length ? ' covered' : '') + (bar.tick ? ' tick' : '')} style={{ left: bar.left, width: bar.width, background: iconColor }} />}
        {bar && segments.map(g => <span key={g.key} className={'trace-span-seg' + (g.tick ? ' tick' : '')} style={{ left: g.left, width: g.width, background: g.color }} />)}
      </span>
      <span className="trace-span-duration">{s.duration}</span>
    </div>
  );
  return (
    <>
      {s.error
        ? <Tooltip {...diagnosticTooltip(open ? undefined : s.error)}>{row}</Tooltip>
        : row}
      {open && failed && (
        <div className="trace-span-error" style={{ marginLeft: indent }}>{s.error}</div>
      )}
      {open && omitted && payload === 'loading' && (
        <div className="trace-span-note" role="status" style={{ marginLeft: indent }}>Loading the payload…</div>
      )}
      {open && omitted && typeof payload === 'object' && (
        <LoadError what="the payload" error={running ? 'A running span is not stored yet. Retry when it ends.' : payload.error}
          onRetry={() => setPayload('idle')} />
      )}
      {open && !(omitted && payload === 'loading') && (
        s.type === 'generation' && !omitted && (!running || d.input !== undefined || d.output !== undefined)
          ? <GenerationPayload data={d} attachments={s.attachments} indent={indent} />
          : extraData && (s.type === 'function' && (d.input !== undefined || d.output !== undefined)
            ? <FunctionPayload data={d} indent={indent} />
            : <pre className="trace-span-data" style={{ marginLeft: indent }}>
                {JSON.stringify(d, null, 2)}
              </pre>)
      )}
      {withMarkers(shown, markers || []).map((row, i) => row.marker
        ? <MarkerRow key={'m' + i} marker={row.marker} range={range} depth={depth + 1} />
        : <SpanRow key={row.node!.span.span_id || i} node={row.node!} depth={depth + 1} range={range} loadSpan={loadSpan} focusSpanId={focusSpanId} />)}
    </>
  );
}

// One run's events inside a trace detail. A detail usually holds a single run,
// but an exchange that spawned background tasks also pulls in the wake-up runs
// their results triggered; each segment keeps its own waterfall (the runs are minutes apart).
export interface TraceRunSegment {
  runId: string;
  events: TraceEventData[];
  // label, when set, renders a small heading above the segment — the task
  // panel names each run of a retried task with it; absent, segments are unlabeled.
  label?: string;
}

// A row of the waterfall: a span node, or a queued-input marker between spans.
interface WaterfallRow { node?: SpanNode; marker?: TraceMarker }

// markersForPart gives each marker to the first stretch that ends after it;
// one past every stretch, or without a time, goes to the last.
function markersForPart(markers: TraceMarker[], parts: { range: TimeRange | null }[], index: number): TraceMarker[] {
  return markers.filter(m => {
    let home = parts.length - 1;
    if (m.at !== undefined) {
      const hit = parts.findIndex(p => p.range && m.at! <= p.range.t0 + p.range.total);
      if (hit >= 0) home = hit;
    }
    return home === index;
  });
}

// withMarkers interleaves markers with the root spans by start time, so a
// queued input reads where the run picked it up.
function withMarkers(roots: SpanNode[], markers: TraceMarker[]): WaterfallRow[] {
  if (markers.length === 0) return roots.map(node => ({ node }));
  const rows: WaterfallRow[] = [];
  const pending = [...markers].sort((a, b) => (a.at ?? Infinity) - (b.at ?? Infinity));
  for (const node of roots) {
    const start = spanExtent(node.span)?.[0];
    while (pending.length && pending[0].at !== undefined && start !== undefined && pending[0].at <= start) {
      rows.push({ marker: pending.shift()! });
    }
    rows.push({ node });
  }
  for (const marker of pending) rows.push({ marker });
  return rows;
}

// MarkerRow is a queued input on the waterfall, shaped like a span row: the
// text, like a payload, shows once the row is opened.
function MarkerRow({ marker, range, depth = 0 }: { marker: TraceMarker; range: TimeRange | null; depth?: number }) {
  const [open, setOpen] = useState(false);
  const left = range && marker.at !== undefined
    ? Math.min(100, Math.max(0, ((marker.at - range.t0) / range.total) * 100)).toFixed(2) + '%'
    : '100%';
  return (
    <>
      <div
        className="trace-span trace-span-clickable trace-marker"
        style={{ '--d': depth } as CSSProperties}
        role="button"
        tabIndex={0}
        aria-expanded={open}
        onClick={() => setOpen(v => !v)}
        onKeyDown={e => { if (activates(e)) { e.preventDefault(); setOpen(v => !v); } }}
      >
        <span className="trace-span-label">
          <span className="trace-ev-icon trace-marker-icon"><CommentIcon size={12} /></span>
          <span className="trace-span-name">Queued input</span>
          <span className="trace-ev-tag trace-ev-tag-span">input</span>
        </span>
        <span className="trace-span-track"><span className="trace-marker-tick" style={{ left }} /></span>
        <span className="trace-span-duration" />
      </div>
      {open && <div className="trace-span-data" style={{ marginLeft: 14 + depth * 12 }}>{marker.text}</div>}
    </>
  );
}

type IMRuns = Record<string, IMRun>;

const runError = { status: 'failed', text: 'Failed', variant: 'danger', icon: XCircleFillIcon } as const;
const spanWarning = { text: 'Span error', variant: 'attention', icon: AlertIcon };
const imTags = [
  { status: 'paused', text: 'Awaiting approval', variant: 'attention', icon: ClockIcon },
  runError,
  { status: 'interrupted', text: 'Interrupted', variant: 'danger', icon: XCircleIcon },
  { status: 'expired', text: 'Approval expired', variant: 'attention', icon: AlertIcon },
  { status: 'cancelled', text: 'Cancelled', variant: 'secondary', icon: CircleSlashIcon },
] as const;

interface TraceSummary {
  tokens: { input: number; output: number } | null;
  spanCount: number;
  duration?: string;
  failed: boolean;
  spanError: boolean;
  imTag?: typeof imTags[number];
}

function traceSummary(segments: TraceRunSegment[], imRuns?: IMRuns): TraceSummary {
  let inp = 0, out = 0, count = 0, failed = false, spanError = false;
  let start = Infinity, end = -Infinity;
  const outcomes = imRuns && new Set<string>();
  for (const seg of segments) {
    const status = imRuns?.[seg.runId]?.status;
    if (status === 'failed') failed = true;
    if (status) outcomes?.add(status);
    for (const ev of seg.events) {
      count++;
      if (ev.ended_at) {
        const range = spanExtent(ev);
        if (range && range[1] >= range[0]) {
          start = Math.min(start, range[0]);
          end = Math.max(end, range[1]);
        }
      }
      if (ev.type === 'generation' && ev.data) {
        inp += Number(ev.data.input_tokens) || 0;
        out += Number(ev.data.output_tokens) || 0;
      }
      // A cancelled IM run can leave an agent error span. Use the recorded
      // outcome per segment, so a failed wake-up still marks the exchange.
      if (!status && ev.type === 'agent' && ev.error) failed = true;
      if (ev.type !== 'agent' && ev.error) spanError = true;
    }
  }
  if (failed) outcomes?.add('failed');
  const imTag = outcomes && imTags.find(tag => outcomes.has(tag.status));
  return { tokens: inp > 0 || out > 0 ? { input: inp, output: out } : null, spanCount: count, duration: fmtDuration(end - start), failed, spanError, imTag };
}

function tokenText(tokens: { input: number; output: number }): string {
  const n = tokens.input + tokens.output;
  return n.toLocaleString() + (n === 1 ? ' token' : ' tokens');
}

function spanText(n: number): string {
  return n + (n === 1 ? ' span' : ' spans');
}

// A tool or model call can fail and the run can still succeed.
function traceOutcome(summary: TraceSummary) {
  return summary.imTag ?? (summary.failed ? runError : summary.spanError ? spanWarning : null);
}

function traceTags(summary: TraceSummary, markers: TraceMarker[], stale: boolean, showIcon = true) {
  const tags = [];
  const outcome = traceOutcome(summary);
  if (outcome) tags.push(
    <span key="status" className={'trace-outcome trace-outcome-' + outcome.variant}>
      {showIcon && <outcome.icon size={16} />}{outcome.text}
    </span>,
  );
  if (markers.length) tags.push(<span key="queue" title="Inputs the run read from its queue">{markers.length + ' queued'}</span>);
  if (stale) tags.push(<span key="stale" className="trace-run-stale" title="This answer was regenerated; the session is on another attempt">replaced</span>);
  return tags;
}

interface TraceDetailProps {
  segments: TraceRunSegment[];
  isLive: boolean;
  // payloadSessionId is the session whose stored rows hold these spans' payload:
  // the chat's own by default, an inspected task's child session in the task lens.
  payloadSessionId?: string;
  // The span to open and mark, when the trace was opened on one.
  focusSpanId?: string;
  // The inputs the run read from its queue, placed on the waterfall by time
  // (lib/queuedInputs.ts); they are the transcript's, not spans.
  markers: TraceMarker[];
}

// The waterfall has one timeline for each uninterrupted stretch of the run.
export function TraceDetail({ segments, isLive, payloadSessionId, focusSpanId, markers }: TraceDetailProps) {
  const { loadSpan } = useChatActions();
  const { sessionId } = useChatSession();
  const payloadSession = payloadSessionId || sessionId;
  const parts = useMemo(() => segments.flatMap(seg => {
    const load = loadSpan && payloadSession ? (spanId: string) => loadSpan(payloadSession, seg.runId, spanId) : undefined;
    let prevEnd: number | undefined;
    let prevPaused = false;
    return splitEpisodes(buildSpanTree(seg.events)).map((roots, i) => {
      const range = spanTimeRange(episodeSpans(roots));
      // A later stretch is headed by how long the run had been stopped — as
      // a wait for approval when the stretch before it paused for one.
      const gap = range && prevEnd !== undefined ? fmtDuration(range.t0 - prevEnd) : '';
      const label = i === 0 ? seg.label : !gap ? undefined : prevPaused ? 'waited ' + gap + ' for approval' : gap + ' later';
      if (range) prevEnd = range.t0 + range.total;
      prevPaused = roots.some(r => r.span.type === 'agent' && r.span.data?.ended_by === 'interruption');
      return { key: seg.runId + ':' + i, label, spanRoots: roots, range, loadSpan: load };
    });
  }), [segments, loadSpan, payloadSession]);

  if (parts.length === 0) return <div className="trace-empty">{isLive ? 'No trace events yet.' : 'No trace events.'}</div>;
  return (
    <div className="trace-detail">
      {parts.map((p, pi) => {
        // The loop's steps are the agent root's children, so a stretch under
        // one agent span hands its markers down to sit among them.
        const partMarkers = markersForPart(markers, parts, pi);
        const underAgent = p.spanRoots.length === 1 && p.spanRoots[0].span.type === 'agent';
        const rows: WaterfallRow[] = underAgent ? p.spanRoots.map(node => ({ node })) : withMarkers(p.spanRoots, partMarkers);
        return (
          <div key={p.key} className="trace-run-segment" style={p.range ? { '--trace-step': ((tickStep(p.range.total) / p.range.total) * 100).toFixed(2) + '%' } as CSSProperties : undefined}>
            {p.label && <div className="trace-segment-label">{p.label}</div>}
            {rows.map((row, i) => row.marker
              ? <MarkerRow key={'m' + i} marker={row.marker} range={p.range} />
              : <SpanRow key={row.node!.span.span_id || i} node={row.node!} depth={0} range={p.range} loadSpan={p.loadSpan} focusSpanId={focusSpanId} markers={underAgent ? partMarkers : undefined} />)}
          </div>
        );
      })}
    </div>
  );
}

// TraceGroupView is one entry of the Traces lens: a run with the wake-up runs
// its tasks triggered chained under it (lib/traceGroups.ts), each a segment.
export interface TraceGroupView { rootId: string; segments: TraceRunSegment[] }

function runLabel(labels: Record<string, string>, rootId: string): string {
  return labels[rootId] || rootId.slice(0, 8);
}

function groupMarkers(markers: Record<string, TraceMarker[]>, group: TraceGroupView) {
  return group.segments.flatMap(s => markers[s.runId] || []);
}

interface TraceLoadState {
  error?: string;
  onRetry: () => void;
}

// Both lenses read the same live run, labels, branch and queue markers.
interface TraceLensContext extends TraceLoadState {
  liveRunId: string | null;
  imRuns?: IMRuns;
  runLabels: Record<string, string>;
  staleRuns: Set<string>;
  markers: Record<string, TraceMarker[]>;
}

function groupLive(group: TraceGroupView, liveRunId: string | null, imRuns?: IMRuns) {
  return group.segments.some(s => {
    const status = imRuns?.[s.runId]?.status;
    return status ? status === 'running' : s.runId === liveRunId;
  });
}

interface TraceRowProps {
  group: TraceGroupView;
  label: string;
  imLabel?: IMTraceLabel;
  imRuns?: IMRuns;
  stale: boolean;
  isLive: boolean;
  markers: TraceMarker[];
  onOpen: (rootId: string) => void;
}

function TraceRow({ group, label, imLabel, imRuns, stale, isLive, markers, onOpen }: TraceRowProps) {
  const summary = useMemo(() => traceSummary(group.segments, imRuns), [group.segments, imRuns]);
  const question = imLabel?.title || label;
  const time = messageTime(imLabel?.at);
  const outcome = traceOutcome(summary);
  const tags = traceTags(summary, markers, stale, false);
  return (
    <div className={'lens-row trace-row' + (imLabel ? ' trace-row-im' : '')} data-lens-item={group.rootId}
      role="button" tabIndex={0} onClick={() => onOpen(group.rootId)}
      onKeyDown={e => { if (activates(e)) { e.preventDefault(); onOpen(group.rootId); } }}>
      <div className="trace-row-question">
        {isLive ? <StatusIcon status="working" decorative />
          : outcome ? <outcome.icon size={16} className={'trace-outcome-' + outcome.variant} />
          : <PulseIcon size={16} className="task-row-kind" />}
        <span className="lens-row-name trace-row-label" title={question}>{question}</span>
        <span className="lens-row-duration">{!isLive && summary.duration}</span>
        <ChevronRightIcon className="lens-row-chevron" />
      </div>
      <div className="trace-row-meta">
        <InlineMeta mode="dot" className="trace-row-counts">
          {summary.tokens && <span className="trace-row-tokens">{tokenText(summary.tokens)}</span>}
          <span>{spanText(summary.spanCount)}</span>
        </InlineMeta>
        {(isLive || tags.length > 0) && (
          <span className="trace-row-tags">{isLive && <span>Running</span>}{tags}</span>
        )}
      </div>
      {imLabel && (
        <InlineMeta className="trace-row-source">
          {imLabel.author && <bdi title={imLabel.author}>{imLabel.author}</bdi>}
          <span title={imLabel.source}>{imLabel.source}</span>
          {imLabel.at && time && <time dateTime={imLabel.at} title={messageTimestamp(imLabel.at)}>{time}</time>}
        </InlineMeta>
      )}
    </div>
  );
}

interface TraceDrawerProps extends TraceLensContext {
  loadOlder?: () => void;
  groups: TraceGroupView[];
  loading: boolean;
  imLabels?: Record<string, IMTraceLabel>;
  onOpen: (rootId: string) => void;
  onClose: () => void;
}

// TraceDrawer is the Inspector's "trace" lens: one row per exchange, oldest
// first, with what it cost and how many spans it left; a row opens the run lens.
export function TraceDrawer({ groups, loadOlder, liveRunId, runLabels, imRuns, imLabels, staleRuns, markers, loading, error, onRetry, onOpen, onClose }: TraceDrawerProps) {
  return (
    <SidePanel icon={PulseIcon} title="Traces" count={loadOlder ? groups.length + '+' : groups.length} onClose={onClose}>
      {error && <LoadError what="traces" error={error} onRetry={onRetry} />}
      {!error && groups.length === 0 && (loading ? <Loading kind="list" /> : <CompactEmpty icon={PulseIcon} title="No traces yet.">Traces appear here when an agent runs.</CompactEmpty>)}
      {groups.length > 0 && (
        <div className="lens-list">
          {loadOlder && <Button variant="invisible" disabled={loading} onClick={loadOlder}>
            {loading ? 'Loading…' : 'Load earlier traces'}
          </Button>}
          {groups.map(group => (
            <TraceRow
              key={group.rootId}
              group={group}
              label={runLabel(runLabels, group.rootId)}
              imLabel={imLabels?.[group.rootId]}
              imRuns={imRuns}
              stale={staleRuns.has(group.rootId)}
              isLive={groupLive(group, liveRunId, imRuns)}
              markers={groupMarkers(markers, group)}
              onOpen={onOpen}
            />
          ))}
        </div>
      )}
    </SidePanel>
  );
}

interface TraceRunPanelProps extends Omit<TraceLensContext, 'runLabels'> {
  question?: string;
  group: TraceGroupView;
  // The list's count: the panel header stays the Traces lens's.
  total: number | string;
  // The span to open and mark: the run's last model call when opened from its turn.
  focusSpanId?: string;
  // onJump scrolls the chat to the run's user message; absent when the
  // conversation has no message for the run.
  onJump?: () => void;
  jumping?: boolean;
  jumpError?: string;
  onBack: () => void;
  onClose: () => void;
}

export function TraceRunPanel({ group, question, total, liveRunId, imRuns, staleRuns, markers, focusSpanId, error, onRetry, onJump, jumping, jumpError, onBack, onClose }: TraceRunPanelProps) {
  const isLive = groupLive(group, liveRunId, imRuns);
  const summary = useMemo(() => traceSummary(group.segments, imRuns), [group.segments, imRuns]);
  const stale = staleRuns.has(group.rootId);
  const runMarkers = groupMarkers(markers, group);
  const tags = traceTags(summary, runMarkers, stale);
  return (
    <SidePanel icon={PulseIcon} title="Traces" count={total} onClose={onClose}>
      <LensHead
        onBack={onBack}
        backLabel="Back to traces"
        marks={isLive && <StatusIcon status="working" />}
        id={group.rootId}
        subject={question}
        idAction={<MessageCopyButton text={group.rootId} label="Copy run ID" />}
        tags={tags.length ? tags : undefined}
        separateTags={tags.length > 1}
        actions={onJump && <IconButton icon={CommentIcon} variant="invisible" size="small" aria-label="Jump to message" tooltipDirection="sw" onClick={onJump} />}
      />
      {error && <LoadError what="traces" error={error} onRetry={onRetry} />}
      {jumping && (jumpError
        ? <LoadError what="earlier messages" error={jumpError} onRetry={onJump} />
        : <Loading kind="inline" />)}
      <TraceDetail
        segments={group.segments}
        isLive={isLive}
        focusSpanId={focusSpanId}
        markers={runMarkers}
      />
    </SidePanel>
  );
}

interface TraceRunMissingPanelProps extends TraceLoadState {
  runId: string;
  total: number | string;
  loading: boolean;
  onBack: () => void;
  onClose: () => void;
}

// Keep the way back available while resolving a deep link or retrying a read.
export function TraceRunMissingPanel({ runId, total, loading, error, onRetry, onBack, onClose }: TraceRunMissingPanelProps) {
  return (
    <SidePanel icon={PulseIcon} title="Traces" count={total} onClose={onClose}>
      <LensHead onBack={onBack} backLabel="Back to traces" id={runId} />
      {error ? <LoadError what="traces" error={error} onRetry={onRetry} /> : loading
        ? <Loading kind="inline" />
        : <div className="trace-empty">This run has no trace in this session — it may belong to another session, or its trace was removed.</div>}
    </SidePanel>
  );
}

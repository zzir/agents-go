import { memo, useState } from 'react';
import { Flash, SegmentedControl, Select } from '@primer/react';
import { DiffLines } from '@/components/DiffLines';
import { diffLines } from '@/lib/diff';
import { itemText, payloadEntry, PayloadItem, TraceMetrics, type PayloadRecord } from './TracePayload';
import './replayResponse.css';

interface ReplayRequest {
  agent_config_id: string;
  model?: string;
  system_instructions: string;
  input_items: unknown[];
  model_settings?: object;
  tools?: PayloadRecord[];
  output_schema?: object;
}

export interface ReplayAttempt {
  request: ReplayRequest;
  output: PayloadRecord[];
  usage?: PayloadRecord;
  durationMs?: number;
  ttftMs?: number;
  model?: string;
}

const ResponseBody = memo(function ResponseBody({ items }: { items: PayloadRecord[] }) {
  return (
    <div className="replay-response-items trace-payload-list">
      {items.map((item, index) => {
        const entry = payloadEntry(item);
        if ((item.role === 'assistant' || item.type === 'message') && !entry.images.length) {
          return <div key={index} className="replay-response-text">{entry.full}</div>;
        }
        return <PayloadItem key={index} {...entry} />;
      })}
    </div>
  );
});

// Compare messages and tool calls. Reasoning varies from one run to the next.
function comparableText(items: PayloadRecord[]) {
  return items.filter(item => item.type !== 'reasoning').map(itemText).filter(Boolean).join('\n');
}

// Schemas are fixed for this dialog. Only their inclusion can change.
function options(request: ReplayRequest) {
  return JSON.stringify({
    agent_config_id: request.agent_config_id,
    model: request.model || undefined,
    model_settings: request.model_settings ?? 'Agent defaults',
    tools: request.tools?.map(t => t.name) ?? [],
    output_schema: !!request.output_schema,
  }, null, 2);
}

export const RequestChanges = memo(function RequestChanges({ original, request, fromAttempt }: {
  original: ReplayRequest; request: ReplayRequest; fromAttempt?: boolean;
}) {
  const changes = [
    ['System instructions', original.system_instructions, request.system_instructions],
    ['Input items', JSON.stringify(original.input_items, null, 2), JSON.stringify(request.input_items, null, 2)],
    ['Options', options(original), options(request)],
  ].filter(([, before, after]) => before !== after);
  if (!changes.length) return <div className="trace-empty">{fromAttempt ? 'No request changes.' : 'No changes to the original request.'}</div>;
  return changes.map(([label, before, after]) => (
    <div className="replay-request-change" key={label}>
      <div>{label}</div>
      <div className="replay-response-diff">
        <DiffLines lines={diffLines(before, after).filter(line => line.type !== 'same')} />
      </div>
    </div>
  ));
});

function tokenChange(before: unknown, after: unknown) {
  const a = typeof before === 'number' && before >= 0 ? before : undefined;
  const b = typeof after === 'number' && after >= 0 ? after : undefined;
  if (a === undefined && b === undefined) return 'Unavailable';
  const counts = (a?.toLocaleString() ?? '—') + ' → ' + (b?.toLocaleString() ?? '—');
  if (a === undefined || b === undefined) return counts;
  return counts + ' (' + (b > a ? '+' : '') + (b - a).toLocaleString() + ')';
}

function baselineLabel(index: number) {
  return index < 0 ? 'Original' : 'Attempt ' + (index + 1);
}

function ResponseDiff({ original, attempt, number, baseline }: {
  original: ReplayAttempt; attempt: ReplayAttempt; number: number; baseline: number;
}) {
  const before = comparableText(original.output);
  const after = comparableText(attempt.output);
  const complete = (a: ReplayAttempt) => !a.output.some(item => item.status === 'incomplete');
  const lines = before && after && complete(original) && complete(attempt) ? diffLines(before, after) : null;
  return (
    <>
      <div className="replay-response-comparison">{baselineLabel(baseline)} → <strong>Attempt {number}</strong></div>
      <dl className="trace-metrics replay-token-changes">
        <div><dt>Input tokens</dt><dd>{tokenChange(original.usage?.input_tokens, attempt.usage?.input_tokens)}</dd></div>
        <div><dt>Output tokens</dt><dd>{tokenChange(original.usage?.output_tokens, attempt.usage?.output_tokens)}</dd></div>
      </dl>
      <h3>Request changes</h3>
      <RequestChanges original={original.request} request={attempt.request} fromAttempt={baseline >= 0} />
      <h3>Response changes</h3>
      {!lines ? <div className="trace-empty">One or both responses have no complete output to compare.</div>
        : lines.every(line => line.type === 'same')
          ? <div className="trace-empty">{baseline < 0 ? 'Identical to the original response.' : 'The responses match.'}</div>
          : <div className="replay-response-diff"><DiffLines lines={lines} /></div>}
    </>
  );
}

type View = 'Original' | 'Replay' | 'Diff';

export const ReplayResponse = memo(function ReplayResponse({ original, outputUnavailable, attempts, busy, streamReasoning, streamText, error }: {
  original: ReplayAttempt;
  outputUnavailable?: boolean;
  attempts: ReplayAttempt[];
  busy: boolean;
  streamReasoning: string;
  streamText: string;
  error: string;
}) {
  // Attempts are append-only. A new success supersedes the selection, while a
  // failed or cancelled retry leaves the previous attempt and view intact.
  const count = attempts.length;
  const [choice, setChoice] = useState<{ count: number; index: number; view: View; baseline?: number }>();
  const current = choice?.count === count ? choice : undefined;
  const index = current?.index ?? count - 1;
  const attempt = attempts[index];
  const baselines = attempts.map((_, i) => i).filter(i => i !== index);
  if (original.output.length && !outputUnavailable) baselines.unshift(-1);
  const baseline = current?.baseline !== undefined && baselines.includes(current.baseline) ? current.baseline : baselines[0];
  // Partial originals are readable but cannot serve as a comparison baseline.
  const views: View[] = ['Replay'];
  if (original.output.length) views.unshift('Original');
  if (baselines.length) views.push('Diff');
  const view = busy ? 'Replay' : current && views.includes(current.view) ? current.view : attempt ? 'Replay' : 'Original';
  const selected = view === 'Original' ? original : attempt;
  return (
    <>
      <div className="replay-response-header">
        <h2>Response</h2>
        {!busy && attempt && view !== 'Original' && (
          <Select aria-label="Replay attempt" value={String(index)}
            onChange={event => setChoice({ count, index: Number(event.target.value), view, baseline })}>
            {attempts.map((a, i) => (
              <Select.Option key={i} value={String(i)}
                title={[
                  a.model && 'Model: ' + a.model,
                  a.request.model_settings && 'Settings: ' + JSON.stringify(a.request.model_settings),
                ].filter(Boolean).join('\n') || undefined}>
                Attempt {i + 1}
              </Select.Option>
            )).reverse()}
          </Select>
        )}
        {!busy && attempt && views.length > 1 ? (
          <SegmentedControl className="replay-response-views" aria-label="Response view"
            onChange={i => setChoice({ count, index, view: views[i], baseline })}>
            {views.map(label => (
              <SegmentedControl.Button key={label} selected={label === view}>{label}</SegmentedControl.Button>
            ))}
          </SegmentedControl>
        ) : (
          <span className="replay-response-views replay-response-label">{view}</span>
        )}
        {view === 'Diff' && baselines.length > 1 && (
          <label className="replay-baseline">
            Compare with
            <Select aria-label="Compare with" value={String(baseline)}
              onChange={event => setChoice({ count, index, view, baseline: Number(event.target.value) })}>
              {baselines.map(i => <Select.Option key={i} value={String(i)}>{baselineLabel(i)}</Select.Option>)}
            </Select>
          </label>
        )}
      </div>
      {error && <Flash variant="danger" role="alert" className="replay-response-error">{error}</Flash>}
      <span className="sr-only" role="status">{busy ? 'Generating replay…' : ''}</span>
      <div className="replay-response-body" role="region" tabIndex={0} aria-label={view + ' response'}
        key={busy ? 'stream' : view + index} aria-busy={busy}>
        {busy ? (
          <>
            {!streamReasoning && !streamText && <div className="trace-empty">Waiting for the first token…</div>}
            {streamReasoning && <div className="replay-response-text replay-response-reasoning">{streamReasoning}</div>}
            {streamText && <div className="replay-response-text">{streamText}</div>}
          </>
        ) : view === 'Diff' ? (
          <ResponseDiff original={baseline < 0 ? original : attempts[baseline]} baseline={baseline} attempt={attempt} number={index + 1} />
        ) : selected?.output.length ? (
          <ResponseBody items={selected.output} />
        ) : (
          <div className="trace-empty">{view === 'Original' ? 'No output recorded for this generation.' : 'No output returned.'}</div>
        )}
      </div>
      {!busy && selected && view !== 'Diff' && <TraceMetrics values={[
        ['Duration', selected.durationMs, 'ms'],
        ['TTFT', selected.ttftMs, 'ms'],
        ['Input tokens', selected.usage?.input_tokens],
        ['Output tokens', selected.usage?.output_tokens],
      ]} />}
    </>
  );
});

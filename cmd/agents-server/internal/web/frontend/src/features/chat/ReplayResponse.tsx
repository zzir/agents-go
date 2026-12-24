import { memo, useMemo, useState } from 'react';
import { Flash, SegmentedControl, Select } from '@primer/react';
import { DiffLines } from '@/components/DiffLines';
import { diffLines } from '@/lib/diff';
import { itemText, payloadEntry, PayloadItem, TraceMetrics, type PayloadRecord } from './TracePayload';
import './replayResponse.css';

export interface ReplayAttempt {
  output: PayloadRecord[];
  usage?: PayloadRecord;
  durationMs?: number;
  ttftMs?: number;
  model: string;
  settings: string;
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

function ResponseDiff({ original, output, number }: { original: PayloadRecord[]; output: PayloadRecord[]; number: number }) {
  const lines = useMemo(() => diffLines(comparableText(original), comparableText(output)), [original, output]);
  return (
    <>
      <div className="replay-response-comparison">Original → <strong>Attempt {number}</strong></div>
      {lines.every(line => line.type === 'same')
        ? <div className="trace-empty">Identical to the original response.</div>
        : <div className="replay-response-diff"><DiffLines lines={lines} /></div>}
    </>
  );
}

const views = ['Original', 'Replay', 'Diff'] as const;
type View = typeof views[number];

export function ReplayResponse({ original, attempts, busy, streamReasoning, streamText, error }: {
  original: PayloadRecord[];
  attempts: ReplayAttempt[];
  busy: boolean;
  streamReasoning: string;
  streamText: string;
  error: string;
}) {
  // Attempts are append-only. A new success supersedes the selection, while a
  // failed or cancelled retry leaves the previous attempt and view intact.
  const count = attempts.length;
  const [choice, setChoice] = useState<{ count: number; index: number; view: View }>();
  const current = choice?.count === count ? choice : undefined;
  const index = current?.index ?? count - 1;
  const attempt = attempts[index];
  const view = busy ? 'Replay' : current?.view ?? (attempt ? 'Replay' : 'Original');
  const items = view === 'Original' ? original : attempt?.output;
  return (
    <>
      <div className="replay-response-header">
        <h2>Response</h2>
        {!busy && attempt && view !== 'Original' && (
          <Select size="small" aria-label="Replay attempt" value={String(index)}
            onChange={event => setChoice({ count, index: Number(event.target.value), view })}>
            {attempts.map((a, i) => (
              <Select.Option key={i} value={String(i)}
                title={[a.model && 'Model: ' + a.model, a.settings && 'Settings: ' + a.settings].filter(Boolean).join('\n') || undefined}>
                Attempt {i + 1}
              </Select.Option>
            )).reverse()}
          </Select>
        )}
        {!busy && attempt && original.length > 0 ? (
          <SegmentedControl className="replay-response-views" aria-label="Response view" size="small"
            onChange={i => setChoice({ count, index, view: views[i] })}>
            {views.map(label => (
              <SegmentedControl.Button key={label} selected={label === view}>{label}</SegmentedControl.Button>
            ))}
          </SegmentedControl>
        ) : (
          <span className="replay-response-views replay-response-label">{view}</span>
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
          <ResponseDiff original={original} output={attempt.output} number={index + 1} />
        ) : items?.length ? (
          <ResponseBody items={items} />
        ) : (
          <div className="trace-empty">{view === 'Original' ? 'No output recorded for this generation.' : 'No output returned.'}</div>
        )}
      </div>
      {!busy && attempt && view === 'Replay' && <TraceMetrics values={[
        ['Duration', attempt.durationMs, 'ms'],
        ['TTFT', attempt.ttftMs, 'ms'],
        ['Input tokens', attempt.usage?.input_tokens],
        ['Output tokens', attempt.usage?.output_tokens],
      ]} />}
    </>
  );
}

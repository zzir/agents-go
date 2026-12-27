import { useState } from 'react';
import { Button, Select, Stack } from '@primer/react';
import { api } from '@/lib/api';
import { useApi } from '@/lib/hooks';
import { fc } from '@/lib/form';
import { SettingsGroup } from './SettingsGroup';

type Samples = Awaited<ReturnType<typeof api.agents.decisionTest>>;

function tokens(total?: number, missing?: number, requests?: number) {
  if (total == null || (missing && missing === requests)) return '—';
  return missing ? total + ' (' + missing + ' missing)' : total;
}

function LiveUsage({ id, label }: { id: string; label: string }) {
  const { data, error, reload, loading } = useApi(() => api.agents.decisionUsage(id), [id]);
  return <Stack gap="condensed">
    <strong>{label}</strong>
    <Stack direction="horizontal" align="center" gap="condensed">
      <span className="FormControl-caption">Live since startup</span>
      <Button size="small" aria-label={`Refresh usage for ${label}`} disabled={loading} onClick={() => reload()}>Refresh</Button>
    </Stack>
    {error && <div role="alert">{error}</div>}
    {Object.entries(data ?? {}).map(([role, u]) =>
      <div key={role}>{role} · {u.requests} request{u.requests === 1 ? '' : 's'} · {u.unavailable} unavailable
        {!!u.requests && <> · {Math.round((u.elapsed_ms ?? 0) / u.requests)} ms avg · Tokens in/out {tokens(u.input_tokens, u.missing_input, u.requests)}/{tokens(u.output_tokens, u.missing_output, u.requests)}</>}
      </div>)}
  </Stack>;
}

function Score({ samples, label }: { samples: Samples; label: string }) {
  const total = (key: 'input_tokens' | 'output_tokens') =>
    tokens(samples.reduce((sum, s) => sum + (s.result?.[key] ?? 0), 0), samples.filter(s => s.result?.[key] == null).length, samples.length);
  const ms = samples.reduce((sum, s) => sum + (s.elapsed_ms ?? 0), 0);
  return <div>
    <strong>{label}</strong>
    <div>{samples.filter(s => s.expected === s.result?.choice).length}/{samples.length} correct
      {' · '}{Math.round(ms / samples.length)} ms avg · Tokens in/out {total('input_tokens')}/{total('output_tokens')}</div>
    {samples.map(({ name, expected, result, elapsed_ms }) => <p key={name}>
      {name}<br />
      <strong>{result?.choice}</strong>{result?.choice !== expected && <> (expected {expected})</>}
      {result?.confidence != null && <> · {(result.confidence * 100).toFixed(1)}%</>}
      {' · '}{elapsed_ms} ms · {tokens(result?.input_tokens)}/{tokens(result?.output_tokens)}
    </p>)}
  </div>;
}

export function DecisionEvaluation() {
  const { data, error } = useApi(api.agents.list, [], 'agents');
  const agents = (data ?? []).filter(a => a.scope === 'global' && a.provider_id);
  const [first, setFirst] = useState('');
  const [second, setSecond] = useState('');
  const [busy, setBusy] = useState(false);
  const [results, setResults] = useState<{ label: string; samples: Samples }[]>([]);
  const [failure, setFailure] = useState('');
  const label = (id: string) => {
    const a = agents.find(a => a.id === id);
    return a ? a.name + (a.behavior?.purpose === 'decision' ? ' · Decision · ' : ' · ') + a.model : '';
  };
  const select = (compare: boolean) =>
    fc(compare ? 'Compare with' : 'Reviewer', <Select block disabled={busy || (compare && !first)} value={compare ? second : first} onChange={e => {
      setResults([]);
      setFailure('');
      if (compare) setSecond(e.target.value);
      else {
        setFirst(e.target.value);
        if (!e.target.value) setSecond('');
      }
    }}>
      <Select.Option value="">{compare ? 'None' : 'Choose a global agent'}</Select.Option>
      {agents.filter(a => a.id !== (compare ? first : second)).map(a => <Select.Option key={a.id} value={a.id!}>{label(a.id!)}</Select.Option>)}
    </Select>);
  const run = async () => {
    setBusy(true);
    setFailure('');
    setResults([]);
    const ids = [first, second].filter(Boolean);
    const rows = await Promise.allSettled(ids.map(async id =>
      ({ label: label(id), samples: await api.agents.decisionTest(id) })));
    setResults(rows.flatMap(row => row.status === 'fulfilled' ? [row.value] : []));
    setFailure(rows.flatMap((row, i) => row.status === 'rejected' ? [label(ids[i]) + ' · ' + String(row.reason instanceof Error ? row.reason.message : row.reason)] : []).join(' '));
    setBusy(false);
  };
  return <SettingsGroup title="Usage and model comparison" summary={second ? '2 reviewers' : label(first)}>
    <Stack gap="normal">
      <div className="settings-field-pair">
        {select(false)}
        {select(true)}
      </div>
      {!!first && <div className="settings-field-pair">
        {[first, second].filter(Boolean).map(id => <LiveUsage key={id} id={id} label={label(id)} />)}
      </div>}
      <div className="FormControl-caption">
        Sends {second ? 10 : 5} synthetic requests. Charges may apply. No session data is read and no commands run.
      </div>
      <div><Button disabled={busy || !label(first) || (!!second && !label(second))} onClick={run}>
        {busy ? 'Testing…' : 'Run reviewer test'}
      </Button></div>
      {(failure || error) && <div role="alert">{failure || error}</div>}
      <div className="settings-field-pair" aria-live="polite">
        {results.map(({ label, samples }, i) => <Score key={i} label={label} samples={samples} />)}
      </div>
    </Stack>
  </SettingsGroup>;
}

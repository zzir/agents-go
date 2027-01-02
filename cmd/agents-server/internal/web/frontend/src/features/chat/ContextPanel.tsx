import { Fragment, type ReactNode, useMemo, useState } from 'react';
import { ActionList, Button, IconButton, Link } from '@primer/react';
import { Blankslate } from '@primer/react/experimental';
import { AlertIcon, ChevronRightIcon, FoldIcon, InfoIcon, MeterIcon, NoteIcon, PersonIcon, SparkleIcon, SyncIcon, UndoIcon } from '@primer/octicons-react';
import { SidePanel } from '@/layout/SidePanel';
import { InlineMeta } from '@/components/InlineMeta';
import { LoadError } from '@/components/LoadError';
import { SessionMemoryTree, formatBytes, useDeleteMemory, type MemoryFile } from '@/features/memory/MemoryTree';
import { MemoryChange } from '@/features/chat/MemoryChange';
import { Loading } from '@/components/Loading';
import { api, type MemoryScopeRef } from '@/lib/api';
import { useApi } from '@/lib/hooks';
import { slackPlace, type IMHistory } from '@/lib/im';
import './context.css';

// One origin's share of the tool surface. unavailable marks a server that
// could not be asked — reported as unknown, never as zero.
interface ToolBucket {
  source: string;
  count: number;
  chars: number;
  unavailable?: boolean;
}

// What the last build put in front of the conversation, in characters.
interface PromptProfile {
  instructions_chars?: number;
  im_chars?: number;
  global_prompt_chars?: number;
  memory_chars?: number;
  memory_layers?: { scope: string; chars: number; omitted: number; indexed: boolean }[];
  sandbox_prompt_chars?: number;
  context_guidance_chars?: number;
  skills_index_chars?: number;
  background_chars?: number;
  tools?: ToolBucket[];
}

interface ContextReport {
  model?: string;
  context_window?: number;
  input_tokens: number;
  output_tokens: number;
  cached_tokens: number;
  cache_write_tokens: number;
  session_input_tokens: number;
  session_output_tokens: number;
  growth?: number[];
  compaction_enabled: boolean;
  compaction_threshold?: number;
  compaction_tokens: number;
  compaction_mode?: string;
  conversation_tokens?: number;
  prompt?: PromptProfile;
}

// Characters → tokens at the estimator's ratio (compaction.CharEstimator): the
// server reports the prompt profile in characters, the panel shows tokens.
const CHARS_PER_TOKEN = 4;
const est = (chars: number) => Math.round(chars / CHARS_PER_TOKEN);

// One layer of the window, on the estimate ruler.
interface Layer { label: string; detail?: string; tokens: number; unavailable?: boolean }
// The window's composition in four groups — the prompt layers, the skills
// index, the tool surface, the messages — on the one estimate ruler so the
// shares add up (invariant 28). A group of one layer is shown as that layer.
interface Group { label: string; tokens: number; unavailable?: boolean; layers: Layer[] }

function compositionGroups(data: ContextReport): Group[] {
  const p = data.prompt || {};
  const layer = (label: string, chars?: number): Layer[] => est(chars || 0) > 0 ? [{ label, tokens: est(chars || 0) }] : [];
  const prompt = [
    ...layer('Instructions', p.instructions_chars),
    ...layer('System prompt', p.global_prompt_chars),
    ...layer('Slack instructions', p.im_chars),
    ...(p.memory_layers?.length
      ? p.memory_layers.map(m => ({
        label: `Memory ${m.scope}/`,
        detail: `${m.indexed ? 'Index + paths' : 'Contents'}${m.omitted ? ', ' + m.omitted + ' omitted' : ''}`,
        tokens: est(m.chars),
      }))
      : layer('Memory', p.memory_chars)),
    ...layer('Sandbox prompt', p.sandbox_prompt_chars),
    ...layer('Context guidance', p.context_guidance_chars),
    ...layer('Background suffix', p.background_chars),
  ];
  const tools = (p.tools || []).map(b => ({
    label: b.source,
    detail: b.unavailable || b.count == null ? undefined : `${b.count} ${b.count === 1 ? 'tool' : 'tools'}`,
    tokens: est(b.chars),
    unavailable: b.unavailable,
  }));
  const messages: Layer[] = (data.conversation_tokens || 0) > 0 ? [{ label: 'Messages', tokens: data.conversation_tokens! }] : [];
  const all: { label: string; layers: Layer[] }[] = [
    { label: 'Prompt', layers: prompt },
    { label: 'Skills', layers: layer('Skills index', p.skills_index_chars) },
    { label: 'Tools', layers: tools },
    { label: 'Messages', layers: messages },
  ];
  return all.filter(g => g.layers.length > 0).map(g => ({
    ...g,
    tokens: g.layers.reduce((n, l) => n + (l.unavailable ? 0 : l.tokens), 0),
    unavailable: g.layers.some(l => l.unavailable),
  }));
}

interface ContextPanelProps {
  sessionId: string;
  // Summary and curation need a known, visible, non-IM session.
  personalSession: boolean;
  imPlace?: IMHistory['place'];
  imAgentName?: string;
  // running refetches when a run ends: the report is computed from stored
  // entries, so it only moves at turn boundaries.
  running: boolean;
  // reloadKey refetches when its identity changes: the caller passes what a
  // timeline re-read replaces, so a branch switch (no run ends) updates the report too.
  reloadKey?: unknown;
  onClose: () => void;
  // onCompact forces one compaction pass now; it owns the API call, the
  // toasts and the timeline reload — the panel only shows the pending state.
  onCompact?: () => Promise<void>;
  // Opens the Settings dialog on a tab — the hint to set a context window
  // links to Agents through it.
  onSettingsOpen: (tab: string) => void;
}

const fmt = (n: number) => n.toLocaleString();

// approx renders an estimate at the precision it has: two significant figures
// behind a ~, while provider figures keep every digit — invariant 28.
function approx(n: number): string {
  if (n <= 0) return '0';
  const step = Math.pow(10, Math.max(0, Math.floor(Math.log10(n)) - 1));
  return '~' + (Math.round(n / step) * step).toLocaleString();
}

// A share of a same-ruler total. Whole percents; a sliver reads "<1%" rather
// than rounding to an untruthful 0%.
function pctOf(n: number, total: number): string {
  if (total <= 0 || n <= 0) return '0%';
  const p = (n / total) * 100;
  return p < 1 ? '<1%' : `${Math.round(p)}%`;
}

// Sparkline over the per-call input tokens. Absolute values are on the meter
// above; this shape answers "how fast is it filling".
function Growth({ points }: { points: number[] }) {
  const { path, lastY } = useMemo(() => {
    const max = Math.max(...points, 1);
    const stepX = 392 / (points.length - 1);
    const y = (v: number) => 40 - v / max * 32;
    return {
      path: points.map((v, i) => `${(4 + i * stepX).toFixed(1)},${y(v).toFixed(1)}`).join(' '),
      lastY: y(points[points.length - 1]) / 46 * 100,
    };
  }, [points]);
  return (
    <div className="ctx-spark" role="img"
      aria-label={`Input tokens per model call, from ${fmt(points[0])} to ${fmt(points[points.length - 1])}`}>
      <svg viewBox="0 0 400 46" preserveAspectRatio="none" width="100%" height="100%" aria-hidden="true">
        <polygon className="ctx-spark-area" points={`${path} 396,46 4,46`} />
        <polyline className="ctx-spark-line" points={path} />
      </svg>
      <span className="ctx-spark-dot" style={{ top: `${lastY}%` }} />
    </div>
  );
}

// Composition lists the groups as rows; a group of several layers opens them
// under it. Closed layers stay in the DOM (hidden), so the list reads whole.
function Composition({ groups, total }: { groups: Group[]; total: number }) {
  const partial = groups.some(g => g.unavailable);
  const [open, setOpen] = useState<Record<string, boolean>>({});
  const toggle = (label: string) => setOpen(o => ({ ...o, [label]: !o[label] }));
  const cells = ({ label, detail, tokens, unavailable }: Layer, expandable = false) => {
    const unknown = unavailable && (!expandable || !tokens);
    return (
      <>
        <span className="ctx-row-name">
          {expandable && <ChevronRightIcon size={14} />}
          {detail ? <InlineMeta mode="stack"><bdi>{label}</bdi>{detail}</InlineMeta> : label}
        </span>
        {!unknown && <span className="ctx-row-bar"><span style={{ width: `${total ? tokens / total * 100 : 0}%` }} /></span>}
        <span className="ctx-mono ctx-row-value">{unknown ? 'unknown' : approx(tokens)}</span>
        {!unknown && <span className="ctx-mono ctx-row-pct">{pctOf(tokens, total)}</span>}
      </>
    );
  };
  return (
    <section className="ctx-sec">
      <div className="ctx-cap">
        <h3>Next request</h3>
        {partial ? <span className="ctx-incomplete">Estimate incomplete</span>
          : <span className="ctx-mono">{approx(total)} tokens</span>}
      </div>
      {partial && <p className="ctx-line">Only known sources contribute to the estimates and percentages.</p>}
      {total > 0 && (
        <div className="ctx-composition" aria-hidden="true">
          {groups.filter(g => g.tokens > 0).map(g => (
            <span key={g.label} data-source={g.label} title={g.label + ' · ' + pctOf(g.tokens, total)}
              style={{ flexGrow: g.tokens }} />
          ))}
        </div>
      )}
      <ul className="ctx-rows">
        {groups.map(g => {
          const isOpen = !!open[g.label];
          if (g.layers.length === 1) return <li key={g.label} className="ctx-row" data-source={g.label}>{cells(g.layers[0])}</li>;
          return (
            <Fragment key={g.label}>
              <li data-source={g.label}>
                <button type="button" className="ctx-row ctx-row-group" aria-expanded={isOpen} onClick={() => toggle(g.label)}>
                  {cells(g, true)}
                </button>
              </li>
              {g.layers.map((l, i) => (
                // Keyed by position too: two MCP servers may share a display name.
                <li key={`${i}-${l.label}`} className="ctx-row ctx-row-sub" hidden={!isOpen}>
                  {cells(l)}
                </li>
              ))}
            </Fragment>
          );
        })}
      </ul>
    </section>
  );
}

function ContextFile({ scope, file }: { scope: MemoryScopeRef; file: MemoryFile }) {
  const { data, error, reload } = useApi(() => api.memories.get(file.id), [file.id]);
  if (error) return <LoadError what="file" error={error} onRetry={reload} />;
  // An archive can move a shared file to a different root while it is opening.
  if (data && (data.scope_kind !== scope.scope_kind || data.scope_id !== scope.scope_id || data.revision !== file.revision)) {
    return <p className="ctx-line">This file changed. Refresh the file list to view it.</p>;
  }
  return data ? <pre className="ctx-mem-text" role="region" tabIndex={0} aria-label={file.key}>{data.content}</pre> : <Loading kind="inline" />;
}

function useContextFiles(scope: MemoryScopeRef, running: boolean, reloadKey: unknown) {
  const list = useApi(() => api.memories.files(scope), [scope.scope_kind, scope.scope_id, running, reloadKey]);
  return { ...list, scope };
}

function MemorySection({ title, audience, list, onRefresh, onDelete, children }: {
  title: string;
  audience?: ReactNode;
  list: ReturnType<typeof useContextFiles>;
  onRefresh?: () => void;
  onDelete?: (path: string) => void;
  children?: ReactNode;
}) {
  const { scope, data, loading, error, reload } = list;
  const refreshLabel = title === 'DM memory' || title === 'IM agent memory' ? title : title.toLowerCase();
  const [open, setOpen] = useState('');
  const files = data?.files || [];
  const file = files.find(f => f.id === open);
  const total = files.reduce((n, r) => n + r.bytes, 0);
  return (
    <section className="ctx-sec" aria-label={title}>
      <div className="ctx-cap ctx-memory-cap">
        <h3>{title}</h3>
        {data && <InlineMeta mode="dot"><span>{files.length} {files.length === 1 ? 'file' : 'files'}</span>{formatBytes(total)}</InlineMeta>}
        {!error && <IconButton icon={SyncIcon} size="small" variant="invisible" aria-label={`Refresh ${refreshLabel}`}
          disabled={loading} onClick={() => { void reload(); onRefresh?.(); }} />}
      </div>
      {audience && <div className="ctx-memory-audience">{audience}</div>}
      {loading && !data && <Loading kind="inline" />}
      {error && <LoadError what="files" error={error} onRetry={reload} />}
      {children}
      <SessionMemoryTree files={files} selected={open} onOpen={f => setOpen(f.id === open ? '' : f.id)} onDelete={onDelete}>
        {file && <ContextFile key={file.id + ':' + file.revision} scope={scope} file={file} />}
      </SessionMemoryTree>
    </section>
  );
}

function SharedMemory({ scope, title, audience, running, reloadKey }: {
  scope: MemoryScopeRef; title: string; audience: ReactNode;
} & Pick<ContextPanelProps, 'running' | 'reloadKey'>) {
  const list = useContextFiles(scope, running, reloadKey);
  return <MemorySection title={title} audience={audience} list={list} />;
}

function SessionMemory({ sessionId, personalSession, running, reloadKey, im }:
  Pick<ContextPanelProps, 'sessionId' | 'personalSession' | 'running' | 'reloadKey'> & { im: boolean }) {
  const list = useContextFiles({ scope_kind: 'session', scope_id: sessionId }, running, reloadKey);
  const { data, error, reload } = list;
  const remove = useDeleteMemory(list.scope, data?.files || [], () => void reload());
  const notes = useApi(() => personalSession ? api.sessions.notes(sessionId) : Promise.resolve(null),
    [personalSession, sessionId, running, reloadKey]);
  const [working, setWorking] = useState(false);
  const [notice, setNotice] = useState('');
  const proposal = notes.data?.proposal;
  const preview = proposal?.preview;
  const enabled = notes.data?.enabled;
  const personal = preview?.path === 'user/MEMORY.md';
  const target = personal ? 'user' : 'session';
  const available = enabled && (!personal || notes.data?.personal);
  const busy = running || working;
  async function review(action: 'session' | 'user' | 'save' | 'discard') {
    if (working) return;
    setWorking(true);
    setNotice('');
    try {
      if (action === 'session' || action === 'user') {
        const result = await api.sessions.notes(sessionId, action);
        if (result.up_to_date) setNotice('No new messages to review.');
        else if (result.no_change) setNotice(result.more ? 'No changes in this batch. Review the next batch to continue.' : 'No changes suggested.');
      } else if (proposal?.id) {
        const approve = action === 'save';
        await api.sessions.decideNotes(sessionId, proposal.id, approve, target);
        if (approve && !personal) await reload();
        const saved = personal ? 'Personal memory saved.' : 'Session notes saved.';
        setNotice(approve ? saved + (preview?.more ? ' More messages remain to review.' : '') : 'Suggestion discarded.');
      }
    } catch (err) {
      setNotice(err instanceof Error && 'status' in err && [400, 403, 409].includes(Number(err.status))
        ? err.message
        : 'Could not complete the review. Check the session and request a fresh suggestion.');
    } finally {
      await notes.reload();
      setWorking(false);
    }
  }
  if (!im && !error && !notes.error && !data?.files.length && !enabled && !proposal) return null;
  return (
    <MemorySection title="Session memory" audience={im && 'Only this conversation'} list={list}
      onRefresh={personalSession ? notes.reload : undefined} onDelete={data?.can_delete && !error ? remove : undefined}>
      {notes.error && <LoadError what="memory suggestions" error={notes.error} onRetry={notes.reload} />}
      {enabled && !proposal && (
        <>
          <ActionList variant="full" aria-label="Memory suggestions">
            <ActionList.Item disabled={busy} onSelect={() => void review('session')}>
              <ActionList.LeadingVisual><NoteIcon /></ActionList.LeadingVisual>
              Organize session notes
              <ActionList.Description variant="block">Sends new messages and session notes.</ActionList.Description>
            </ActionList.Item>
            {notes.data?.personal && (
              <ActionList.Item disabled={busy} onSelect={() => void review('user')}>
                <ActionList.LeadingVisual><PersonIcon /></ActionList.LeadingVisual>
                Suggest personal preferences
                <ActionList.Description variant="block">Sends your new messages and personal memory.</ActionList.Description>
              </ActionList.Item>
            )}
          </ActionList>
          <p className="ctx-line">Review the curator’s suggestions before saving.</p>
        </>
      )}
      {proposal && preview?.path && (
        <div>
          <MemoryChange tool="memory_write" preview={{ ...preview, path: preview.path }} label={personal ? 'Personal preferences' : 'Session notes'} />
          <p className="ctx-line">{personal ? 'Your agents can use these preferences across chats.' : 'Only this session’s notes will change.'} Review expires after 30 minutes.</p>
          {preview.more && <p>More messages remain after this batch.</p>}
          {preview.replaces && <p>Check the replacement of an existing preference. Discard to keep your current choice.</p>}
          {!available && <p>Saving is disabled. You can still discard this suggestion.</p>}
          {proposal.stale && <p role="alert">The file changed after this suggestion. Review a fresh diff before saving.</p>}
          <div className="ctx-cap" role="group" aria-label={personal ? 'Personal memory review' : 'Session notes review'}>
            {proposal.stale ? (
              <Button size="small" disabled={!available || busy} onClick={() => void review(target)}>Refresh proposal</Button>
            ) : (
              <Button size="small" variant="primary" disabled={!available || busy} onClick={() => void review('save')}>
                {personal ? (preview.replaces ? 'Replace preference' : 'Save personal memory') : 'Save notes'}
              </Button>
            )}
            <Button size="small" disabled={working} onClick={() => void review('discard')}>Discard</Button>
          </div>
        </div>
      )}
      {working && <p role="status">Preparing review…</p>}
      {notice && <p role="status">{notice}</p>}
    </MemorySection>
  );
}

function Overview({ data, measured, running, onCompact, onSettingsOpen }: {
  data: ContextReport; measured: boolean;
} & Pick<ContextPanelProps, 'running' | 'onCompact' | 'onSettingsOpen'>) {
  const [compacting, setCompacting] = useState(false);
  const compact = async () => {
    if (!onCompact || compacting) return;
    setCompacting(true);
    try {
      await onCompact();
    } finally {
      setCompacting(false);
    }
  };

  const windowSize = data.context_window || 0;
  const used = data.input_tokens || 0;
  const cached = Math.min(data.cached_tokens || 0, used);
  const threshold = (data.compaction_enabled && data.compaction_threshold) || 0;
  const reset = data.compaction_mode === 'reset' || data.compaction_mode === 'hybrid';
  const near = threshold > 0 && data.compaction_tokens >= threshold * 0.9;

  // The tick only approximates the compaction point on the provider's scale.
  // Without a window the bar instead uses the pass's own numerator and threshold.
  const scale = windowSize || threshold;
  const filled = windowSize ? used : data.compaction_tokens;
  const pct = pctOf(Math.min(filled, scale), scale);
  const tick = measured && threshold > 0 && threshold <= windowSize ? threshold / windowSize * 100 : 0;
  const marker = tick ? `Approximate auto-compaction marker at ${Math.round(tick)}% of the window` : '';
  return (
    <section className="ctx-sec">
      <div className="ctx-cap">
        <h3>{measured ? 'Last request' : 'Context usage'}</h3>
        {data.model && <bdi className="ctx-mono">{data.model}</bdi>}
        {data.compaction_enabled && onCompact && (
          <IconButton icon={reset ? UndoIcon : FoldIcon} size="small" variant="invisible" tooltipDirection="sw"
            aria-label={reset ? 'Reset context' : 'Compact context'}
            description={reset ? 'Restart with memory and the latest message. History stays searchable.'
              : 'Summarize older messages and keep recent ones.'}
            loading={compacting} loadingAnnouncement={reset ? 'Resetting context' : 'Compacting context'}
            disabled={running || compacting} onClick={compact} />
        )}
      </div>
      {measured ? (
        <div className="ctx-usage">
          <strong className="ctx-num">{windowSize ? pct : fmt(used)}</strong>
          <span>{windowSize > 0 && <>of {fmt(windowSize)} </>}input tokens</span>
          {windowSize > 0 && <span className="ctx-free">{fmt(Math.max(0, windowSize - used))} free</span>}
        </div>
      ) : <div className="ctx-line">No measured input yet</div>}
      {scale > 0 && (!windowSize || measured) && (
        <div className={'ctx-meter' + (windowSize ? '' : ' ctx-meter-fold')} role="img"
          aria-label={windowSize ? `${pct} of the context window used. ${marker}` : `${pct} of the way to a compaction pass`}>
          <span className="ctx-meter-fill" style={{ width: `${Math.min(100, filled / scale * 100)}%` }}>
            {windowSize > 0 && <span className="ctx-meter-cached" style={{ width: `${used ? cached / used * 100 : 0}%` }} />}
          </span>
          {tick > 0 && <span className="ctx-tick" style={{ left: `${tick}%` }} title={marker} />}
        </div>
      )}
      {measured && windowSize > 0 && (
        <dl className="ctx-stats">
          <div><dt><i className="ctx-sw" />Cached</dt><dd className="ctx-mono">{fmt(cached)}</dd></div>
          <div><dt><i className="ctx-sw ctx-sw-fresh" />Fresh</dt><dd className="ctx-mono">{fmt(used - cached)}</dd></div>
          <div><dt>Used</dt><dd className="ctx-mono">{fmt(used)}</dd></div>
        </dl>
      )}
      {!windowSize && (
        <div className="ctx-line">
          <span>No context window</span>
          <Link as="button" type="button" onClick={() => onSettingsOpen('agents')}>Settings → Agents</Link>
        </div>
      )}
      {data.cache_write_tokens > 0 && <div className="ctx-line"><span>Cache writes</span><span className="ctx-mono">{fmt(data.cache_write_tokens)}</span></div>}
      {threshold > 0 && (
        <div className="ctx-threshold" data-near={near || undefined}>
          {near ? <AlertIcon size={16} /> : <InfoIcon size={16} />}
          <div>
            <strong>{near ? 'Near auto-compaction' : 'Auto-compaction'}</strong>
            <div>{fmt(data.compaction_tokens)} / {fmt(threshold)} estimated tokens</div>
          </div>
        </div>
      )}
    </section>
  );
}

function SessionUsage({ data }: { data: ContextReport }) {
  const growth = data.growth && data.growth.length > 1 ? data.growth : null;
  const delta = growth ? growth[growth.length - 1] - growth[growth.length - 2] : 0;
  return (
    <details className="ctx-sec ctx-session">
      <summary>
        <strong>Session usage</strong>
        {growth && <span>{growth.length} calls · {delta > 0 ? '+' : ''}{fmt(delta)} last call</span>}
        <ChevronRightIcon size={14} />
      </summary>
      <div className="ctx-line">
        <span>Session totals</span>
        <span className="ctx-totals ctx-mono">
          <span>{fmt(data.session_input_tokens)} in</span>
          <span>{fmt(data.session_output_tokens)} out</span>
        </span>
      </div>
      {growth && <Growth points={growth} />}
    </details>
  );
}

// Only a refresh of the same session may retain its report and memory files.
export function ContextPanel(props: ContextPanelProps) {
  return <SessionContext key={props.sessionId} {...props} />;
}

function SessionContext({ sessionId, personalSession, imPlace, imAgentName, running, reloadKey, onClose, onCompact, onSettingsOpen }: ContextPanelProps) {
  const { data, loading, error, reload } = useApi(() => api.sessions.context(sessionId) as Promise<ContextReport>, [sessionId, running, reloadKey]);
  const place = !personalSession && imPlace?.channel_id && imPlace.id && imPlace.account_id
    && typeof imPlace.dm === 'boolean' ? imPlace : undefined;
  const windowSize = data?.context_window || 0;
  const used = data?.input_tokens || 0;
  const measured = used > 0 || !!data?.growth?.length;
  const groups = data ? compositionGroups(data) : [];
  const total = groups.reduce((n, g) => n + g.tokens, 0);
  const empty = !measured && !data?.compaction_tokens && !groups.length;

  return (
    <SidePanel icon={MeterIcon} title="Context" onClose={onClose}
      count={windowSize > 0 && measured ? pctOf(Math.min(used, windowSize), windowSize) : undefined}>
      {loading && !data ? <Loading kind="panel" /> : (
        <div className="ctx-body">
          {error && <LoadError what="context" error={error} onRetry={() => void reload()} />}
          {empty && !error && <Blankslate><Blankslate.Description>Nothing in context yet.</Blankslate.Description></Blankslate>}
          {data && !empty && (
            <>
              {error && <div className="ctx-line">Showing the last available report.</div>}
              <Overview data={data} measured={measured}
                running={running} onCompact={error ? undefined : onCompact} onSettingsOpen={onSettingsOpen} />
              {groups.length > 0 && <Composition groups={groups} total={total} />}
              <SessionUsage data={data} />
            </>
          )}
          {personalSession && <SessionSummary sessionId={sessionId} running={running} reloadKey={reloadKey} />}
          {place?.id && (
            <SharedMemory key={'chat:' + place.id} scope={{ scope_kind: 'chat', scope_id: place.id }}
              title={place.dm ? 'DM memory' : 'Channel memory'} running={running} reloadKey={place}
              audience={<><bdi>{slackPlace(place)}</bdi> · All threads</>} />
          )}
          {place?.account_id && !place.dm && (
            <SharedMemory key={'im_agent:' + place.account_id} scope={{ scope_kind: 'im_agent', scope_id: place.account_id }}
              title="IM agent memory" running={running} reloadKey={place}
              audience={<><bdi title={`Connection ${place.account_id}`}>{imAgentName || place.account_id.slice(0, 8)}</bdi> · All authorized channels on this connection</>} />
          )}
          <SessionMemory key={personalSession ? 'personal' : 'files'} sessionId={sessionId} personalSession={personalSession}
            im={!!place} running={running} reloadKey={reloadKey} />
        </div>
      )}
    </SidePanel>
  );
}

function SessionSummary({ sessionId, running, reloadKey }: Pick<ContextPanelProps, 'sessionId' | 'running' | 'reloadKey'>) {
  const { data, error, reload } = useApi(() => api.sessions.summary(sessionId), [sessionId, running, reloadKey]);
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  if (!error && !data?.enabled && !data?.summary) return null;
  async function refresh() {
    setBusy(true);
    setFailed(false);
    try {
      await api.sessions.summary(sessionId, true);
      await reload();
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
  }
  return (
    <section className="ctx-sec">
      <div className="ctx-cap"><h3>Session summary</h3>
        {data?.enabled && <IconButton icon={data.summary ? SyncIcon : SparkleIcon} size="small" variant="invisible"
          aria-label={data.summary ? 'Refresh summary' : 'Summarize'} tooltipDirection="sw"
          loading={busy} loadingAnnouncement="Summarizing" disabled={running || busy} onClick={() => void refresh()} />}
      </div>
      {error && <LoadError what="session summary" error={error} onRetry={reload} />}
      {data?.summary?.stale && <div className="ctx-line">New messages since this summary</div>}
      {data?.summary && <div style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}>{data.summary.text}</div>}
      {data?.enabled && <p className="ctx-line">Sends recent messages to the model.</p>}
      {failed && <div role="alert">Could not summarize. Check the model and retry when idle.</div>}
    </section>
  );
}

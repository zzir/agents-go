import { useRunnableAgents } from '@/lib/useRunnableAgents';
import { memo, useState, useEffect, useMemo, useRef, useCallback, useId, type RefObject } from 'react';
import { Banner, Button, CounterLabel, Dialog, SegmentedControl, Textarea, type SelectPanelItemInput } from '@primer/react';
import { ChevronDownIcon, ChevronUpIcon, PlayIcon } from '@primer/octicons-react';
import { AgentPicker } from '@/components/AgentPicker';
import { Disclosure } from '@/components/Disclosure';
import { useExpandableDialog } from '@/components/useExpandableDialog';
import { api } from '@/lib/api';
import { useApi, useNarrow } from '@/lib/hooks';
import { extraBodyError, providerMeta } from '@/lib/providers';
import type { AttachmentMeta } from '@/lib/attachments';
import { PayloadItem, inputIssue, instructionMissing, isPayloadRecord, payloadEntry, payloadItems, replayAvailability, type PayloadRecord } from './TracePayload';
import { ReplayOptions } from './ReplayOptions';
import { ReplayResponse, RequestChanges, type ReplayAttempt } from './ReplayResponse';
import './trace.css';
import './replayDialog.css';

interface AgentOption {
  id: string | number;
  name: string;
  avatar?: string;
  scope?: string;
  model?: string;
  model_settings?: string;
  provider_id?: string;
}

const BUILTIN_TOOL_NAMES = new Set([
  'exec_command', 'read_file', 'list_files', 'apply_patch',
  'spawn_task', 'task_status', 'task_stop',
  'todo_write',
]);

// toolGroup buckets a traced tool by provenance for the tools picker.
function toolGroup(name: string): string {
  if (name === 'read_skill') return 'Skills';
  if (BUILTIN_TOOL_NAMES.has(name)) return 'Built-in';
  const sep = name.indexOf('__');
  if (sep > 0) return 'MCP: ' + name.slice(0, sep);
  return 'Other';
}

function recordedGeneration(data: PayloadRecord) {
  const tools = payloadItems(data.tools).map(t => ({
    name: typeof t.name === 'string' ? t.name : '',
    description: typeof t.description === 'string' ? t.description : undefined,
    parameters: isPayloadRecord(t.parameters) ? t.parameters : undefined,
    strict: t.strict === true,
  })).filter(t => t.name);
  // Handoffs are part of the tool surface the model saw, replayed as schema-only
  // tools; a trace that recorded only names replays them with an empty schema.
  const handoffs = payloadItems(data.handoffs);
  const handoffTools = handoffs.map(h => ({
    name: String(h.tool_name || ''),
    description: typeof h.description === 'string' && h.description
      ? h.description
      : 'Handoff to ' + String(h.agent_name || 'agent'),
    parameters: isPayloadRecord(h.parameters) ? h.parameters : undefined,
    strict: h.strict === true,
  })).filter(t => t.name);
  const s = data.output_schema;
  const outputSchema = isPayloadRecord(s) && isPayloadRecord(s.schema) ? {
    name: typeof s.name === 'string' ? s.name : undefined,
    schema: s.schema,
    strict: s.strict === true,
  } : undefined;
  return {
    tools, handoffTools,
    request: {
      agent_config_id: typeof data.agent_config_id === 'string' ? data.agent_config_id : '',
      model: typeof data.model === 'string' ? data.model : '',
      system_instructions: typeof data.system_instructions === 'string' ? data.system_instructions : '',
      input_items: Array.isArray(data.input) ? data.input : [],
      model_settings: isPayloadRecord(data.model_settings) ? data.model_settings : undefined,
      tools: [...tools, ...handoffTools],
      output_schema: outputSchema,
    },
    output: payloadItems(data.output),
    usage: data,
    ttftMs: typeof data.time_to_first_token_ms === 'number' ? data.time_to_first_token_ms : undefined,
  };
}

// Replay sends one model call without creating a session or executing tools.
export function ReplayDialog({ data, attachments, onClose, returnFocusRef }: {
  data: PayloadRecord;
  attachments?: AttachmentMeta[];
  onClose: () => void;
  returnFocusRef?: RefObject<HTMLButtonElement | null>;
}) {
  const { data: agentList, error: agentsError } = useRunnableAgents<AgentOption>();
  const { data: providers } = useApi(api.providers.list, [], 'providers');
  const agents = useMemo(() => agentList || [], [agentList]);
  const original = useMemo(() => recordedGeneration(data), [data]);
  const unavailable = useMemo(() => replayAvailability(data, attachments), [data, attachments]);
  const { request, tools, handoffTools } = original;
  const [selectedId, setSelectedId] = useState(request.agent_config_id);
  const selectedAgent = agents.find(a => String(a.id) === selectedId);
  const agentId = selectedAgent ? String(selectedAgent.id) : '';
  const [model, setModel] = useState(request.model);
  const [instructions, setInstructions] = useState(request.system_instructions);
  const [settingsText, setSettingsText] = useState(() => JSON.stringify(request.model_settings, null, 2) || '');
  const [items, setItems] = useState(() => JSON.stringify(request.input_items, null, 2));
  const [review, setReview] = useState(false);
  // Which tools go into the replay, keyed by name — the traced set by default,
  // toggleable from the grouped picker (which also offers the agent's current tools).
  const tracedNames = useMemo(() => new Set(tools.map(t => String(t.name || '')).filter(Boolean)), [tools]);
  const [enabledTools, setEnabledTools] = useState(tracedNames);
  const [includeHandoffs, setIncludeHandoffs] = useState(true);
  const [includeSchema, setIncludeSchema] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [attempts, setAttempts] = useState<ReplayAttempt[]>([]);
  const [itemsView, setItemsView] = useState<'list' | 'json'>('list');
  const narrow = useNarrow();
  const { dialogProps } = useExpandableDialog({
    title: 'Replay generation', label: 'replay', narrow,
    size: { width: 'min(1440px, calc(100dvw - 48px))', height: 'min(900px, calc(100dvh - 96px))' },
  });
  const optionsId = useId();
  const inputErrorId = useId();
  const [pane, setPane] = useState<'request' | 'response'>('request');
  const [optsOpen, setOptsOpen] = useState(false);
  const [streamText, setStreamText] = useState('');
  const [streamReasoning, setStreamReasoning] = useState('');
  const abortRef = useRef<AbortController | null>(null);
  // Closing the dialog mid-run tears the model call down with it.
  useEffect(() => () => abortRef.current?.abort(), []);

  // The agent's CURRENT tool surface, offered by the picker beyond the traced
  // set for what-if replays; a failed fetch offers nothing, not the previous agent's.
  const { data: agentToolList, error: agentToolsError } = useApi(
    () => agentId ? api.agents.tools(agentId) : Promise.resolve([]),
    [agentId],
  );
  const agentTools = useMemo(
    () => (agentToolsError ? [] : agentToolList || []),
    [agentToolList, agentToolsError],
  );
  // Traced tools first (their traced schema wins on a name collision), then
  // the agent's extras.
  const allTools = useMemo(() => {
    const out: typeof agentTools = [...tools];
    for (const t of agentTools) {
      const n = String(t.name || '');
      if (n && !tracedNames.has(n)) out.push(t);
    }
    return out;
  }, [tools, agentTools, tracedNames]);
  // Per-category rows for the three pickers, name only; MCP keeps a group per
  // server inside its panel.
  const pickerData = useMemo(() => {
    const builtin: SelectPanelItemInput[] = [];
    const mcp: SelectPanelItemInput[] = [];
    const skills: SelectPanelItemInput[] = [];
    for (const t of allTools) {
      const n = String(t.name || '');
      if (!n) continue;
      const item: SelectPanelItemInput = {
        id: n,
        text: n,
        trailingVisual: tracedNames.has(n) ? undefined : <span className="trace-replay-nottraced">not traced</span>,
      };
      const g = toolGroup(n);
      if (g === 'Skills') skills.push(item);
      else if (g.startsWith('MCP: ')) { item.groupId = g.slice(5); mcp.push(item); }
      else builtin.push(item);
    }
    const mcpGroups = [...new Set(mcp.map(i => String(i.groupId)))].sort()
      .map(g => ({ groupId: g, header: { title: g, variant: 'filled' as const } }));
    return { builtin, mcp, skills, mcpGroups };
  }, [allTools, tracedNames]);
  // A panel reports its own full selection; swap exactly that slice of the
  // shared enabled-set so the other panels' choices survive.
  const applyPanelSelection = useCallback((panelItems: SelectPanelItemInput[], sel: SelectPanelItemInput[]) => {
    setEnabledTools(prev => {
      const next = new Set(prev);
      for (const i of panelItems) next.delete(String(i.id));
      for (const i of sel) next.add(String(i.id));
      return next;
    });
  }, []);
  // Both editors validate as you type; Run stays disabled while either is broken.
  const itemsParsed = useMemo((): { value?: unknown[]; error?: string } => {
    try {
      const v: unknown = JSON.parse(items);
      if (!Array.isArray(v)) return { error: 'must be a JSON array' };
      const issue = inputIssue(v, attachments);
      if (issue) return { error: issue + ' missing or invalid.' };
      return { value: v };
    } catch (e) {
      return { error: (e as Error).message };
    }
  }, [items, attachments]);
  const settingsParsed = useMemo((): { value?: Record<string, unknown>; error?: string } => {
    const t = settingsText.trim();
    if (!t) return {};
    try {
      const v: unknown = JSON.parse(t);
      if (!isPayloadRecord(v)) return { error: 'must be a JSON object' };
      const error = extraBodyError(v.extra_body);
      return error ? { error } : { value: v };
    } catch (e) {
      return { error: (e as Error).message };
    }
  }, [settingsText]);

  const modelName = model.trim() || selectedAgent?.model || 'Agent default';
  const provider = providers?.find(p => p.id === selectedAgent?.provider_id);
  const retiredProvider = !!provider && !providerMeta(provider.type);
  const blocked = unavailable.request || (instructionMissing(instructions) ? 'System instructions contain an omission marker.' : undefined);
  // Review and Run share one immutable request. Later edits cannot change an attempt's diff.
  const draft = useMemo(() => {
    if (blocked || !itemsParsed.value || settingsParsed.error) return;
    const sentTools = [
      ...allTools.filter(t => enabledTools.has(String(t.name || ''))),
      ...(includeHandoffs ? handoffTools : []),
    ];
    return {
      agent_config_id: selectedId,
      model: model.trim() || undefined,
      system_instructions: instructions,
      input_items: itemsParsed.value,
      model_settings: settingsParsed.value,
      tools: sentTools.length ? sentTools : undefined,
      output_schema: includeSchema ? request.output_schema : undefined,
    };
  }, [blocked, selectedId, model, instructions, itemsParsed, settingsParsed, allTools, enabledTools,
    includeHandoffs, handoffTools, includeSchema, request.output_schema]);
  const canRun = !!agentId && !retiredProvider && !!draft;
  // The first selection keeps the traced request, including explicit {}.
  // Switching agents after that loads the new agent's defaults.
  const applyAgent = (id: string) => {
    setSelectedId(id);
    if (!agentId || agentId === id) return;
    const a = agents.find(x => String(x.id) === id);
    if (!a) return;
    setModel(a.model || '');
    const ms = (a.model_settings || '').trim();
    if (!ms) { setSettingsText(''); return; }
    try { setSettingsText(JSON.stringify(JSON.parse(ms), null, 2)); } catch { setSettingsText(ms); }
  };

  const run = async () => {
    if (busy || !canRun) return;
    setPane('response');
    setOptsOpen(false);
    setError('');
    setStreamText('');
    setStreamReasoning('');
    setBusy(true);
    const ac = new AbortController();
    abortRef.current = ac;
    try {
      const res = await api.playground.generateStream(draft, {
        onDelta: t => setStreamText(prev => prev + t),
        onReasoning: t => setStreamReasoning(prev => prev + t),
      }, ac.signal);
      if (ac.signal.aborted) return;
      setAttempts(prev => [...prev, {
        output: payloadItems(res.output),
        usage: res.usage,
        durationMs: res.duration_ms,
        ttftMs: res.ttft_ms,
        model: modelName,
        request: draft,
      }]);
    } catch (e) {
      // A user cancel is not an error worth flashing.
      if (!ac.signal.aborted) setError((e as Error).message);
    } finally {
      abortRef.current = null;
      setStreamText('');
      setStreamReasoning('');
      setBusy(false);
    }
  };

  const requestHidden = narrow && pane !== 'request';

  return (
    <Dialog
      {...dialogProps}
      returnFocusRef={returnFocusRef}
      onClose={onClose}
      renderBody={({ children }) => (
        <Dialog.Body className="trace-replay" style={{ padding: 0 }}>{children}</Dialog.Body>
      )}
    >
      <div className="trace-replay-toolbar">
        <AgentPicker className="trace-replay-agent" agents={agents} value={agentId} onChange={applyAgent} />
        <span className="trace-replay-model" title={modelName}>{modelName}</span>
        <Button
          trailingVisual={optsOpen ? ChevronUpIcon : ChevronDownIcon}
          aria-expanded={optsOpen}
          aria-controls={optionsId}
          onClick={() => setOptsOpen(o => !o)}
        >
          Options
        </Button>
        <Button
          variant={busy ? 'danger' : 'primary'}
          leadingVisual={busy ? undefined : PlayIcon}
          onClick={() => busy ? abortRef.current?.abort() : void run()}
          disabled={!busy && !canRun}
        >
          {busy ? 'Cancel' : 'Run'}
        </Button>
      </div>
      {blocked ? <Banner variant="warning" layout="compact" flush role="alert" title={blocked} /> : (
        <div className="trace-replay-notice">
          One model call. No tool execution or session changes.
          {typeof data.model_used === 'string' && data.model_used !== request.model && <> The original call used <strong>{data.model_used}</strong>.</>}
          {unavailable.output && <> {unavailable.output}</>}
        </div>
      )}
      {agentsError && !agents.length && <div className="trace-replay-warning" role="alert">{agentsError}</div>}
      {selectedId !== undefined && !agentId && !agentsError && (
        <div className="trace-replay-warning" role="alert">The original agent is unavailable or its name is ambiguous. Select an agent to replay this request.</div>
      )}
      {retiredProvider && (
        <div className="trace-replay-warning" role="alert">Choose another agent or reconfigure the unsupported backend in Model connections.</div>
      )}
      {settingsParsed.error && !optsOpen && (
        <div className="trace-replay-warning" role="alert">Invalid model settings JSON. Open Options to fix it.</div>
      )}
      <div className="trace-replay-options" id={optionsId} hidden={!optsOpen}>
        <ReplayOptions
          settingsText={settingsText} onSettingsChange={setSettingsText}
          settings={settingsParsed.value} settingsError={settingsParsed.error}
          pickerData={pickerData} enabledTools={enabledTools} onSelect={applyPanelSelection}
          handoffCount={handoffTools.length} includeHandoffs={includeHandoffs} onHandoffsChange={setIncludeHandoffs}
          hasSchema={!!request.output_schema} includeSchema={includeSchema} onSchemaChange={setIncludeSchema}
        />
      </div>
      {narrow && (
        <div className="trace-replay-paneseg">
          <SegmentedControl aria-label="Pane" fullWidth onChange={i => {
            setPane(i === 0 ? 'request' : 'response');
            setOptsOpen(false);
          }}>
            <SegmentedControl.Button selected={pane === 'request'}>Request</SegmentedControl.Button>
            <SegmentedControl.Button selected={pane === 'response'}>Response</SegmentedControl.Button>
          </SegmentedControl>
          {requestHidden && itemsParsed.error && (
            <div className="trace-replay-warning" role="alert">Invalid input JSON. Open Request to fix it.</div>
          )}
        </div>
      )}
      <div className="trace-replay-cols">
        <div className="trace-replay-col trace-replay-col-request" hidden={requestHidden}>
          <div className="trace-replay-inputbar">
            {!narrow && <h2>Request</h2>}
            <SegmentedControl aria-label="Request view" onChange={i => setReview(i === 1)}>
              <SegmentedControl.Button selected={!review}>Edit</SegmentedControl.Button>
              <SegmentedControl.Button selected={review}>Review changes</SegmentedControl.Button>
            </SegmentedControl>
          </div>
          {review && (
            <div className="replay-request-review" role="region" aria-label="Draft review" tabIndex={0}>
              {!blocked && <h3>Original → Draft</h3>}
              {draft ? <RequestChanges original={request} request={draft} /> : !blocked && (
                <div className="trace-replay-warning">Fix invalid JSON in Edit or Options to compare the draft.</div>
              )}
              <h3>Original input</h3>
              {request.system_instructions && <pre className="trace-span-data">{request.system_instructions}</pre>}
              <InputList items={request.input_items} attachments={attachments} />
            </div>
          )}
          <div className="trace-replay-editor" hidden={review}>
            <Disclosure className="trace-replay-instructions" variant="plain" label="System instructions" defaultOpen>
              <Textarea aria-label="System instructions" value={instructions} onChange={e => setInstructions(e.target.value)}
                rows={4} block resize="vertical" placeholder="System instructions" />
            </Disclosure>
            <div className="trace-replay-inputbar">
              <h3>Input {itemsParsed.value && <CounterLabel>{itemsParsed.value.length}</CounterLabel>}</h3>
              <SegmentedControl aria-label="Input items view" onChange={i => setItemsView(i === 0 ? 'list' : 'json')}>
                <SegmentedControl.Button selected={itemsView === 'list'}>List</SegmentedControl.Button>
                <SegmentedControl.Button selected={itemsView === 'json'}>JSON</SegmentedControl.Button>
              </SegmentedControl>
              {itemsView === 'json' && (
                <Button variant="invisible" disabled={!!itemsParsed.error}
                  onClick={() => setItems(JSON.stringify(itemsParsed.value, null, 2))}>Format</Button>
              )}
            </div>
            {itemsParsed.error && (
              <div className="trace-replay-warning" role="alert" id={inputErrorId}>
                {itemsView === 'json' ? itemsParsed.error : 'Invalid input. Switch to JSON to fix it.'}
              </div>
            )}
            {itemsView === 'json' ? (
              <Textarea
                aria-label="Input items JSON" aria-invalid={!!itemsParsed.error}
                aria-describedby={itemsParsed.error ? inputErrorId : undefined}
                validationStatus={itemsParsed.error ? 'error' : undefined}
                className="trace-replay-json" spellCheck={false} block resize="none"
                value={items} onChange={e => setItems(e.target.value)}
              />
            ) : itemsParsed.value && <InputList items={itemsParsed.value} attachments={attachments} />}
          </div>
        </div>
        <div className="trace-replay-col trace-replay-col-response" hidden={narrow && pane !== 'response'}>
          <ReplayResponse original={original} outputUnavailable={!!unavailable.output} attempts={attempts} busy={busy}
            streamText={streamText} streamReasoning={streamReasoning} error={error} />
        </div>
      </div>
    </Dialog>
  );
}

// Large traces need not reformat every input item on each streamed token.
const InputList = memo(function InputList({ items, attachments }: { items: unknown[]; attachments?: AttachmentMeta[] }) {
  if (!items.length) return <div className="trace-empty">No input items.</div>;
  return (
    <div className="trace-replay-inputs">
      {items.map((it, i) => {
        const item = isPayloadRecord(it) ? it : { value: it };
        const entry = payloadEntry(item, attachments);
        return <PayloadItem key={i} tag={entry.tag} text={entry.text} images={entry.images} full={JSON.stringify(item, null, 2)} />;
      })}
    </div>
  );
});

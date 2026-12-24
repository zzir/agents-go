import { memo, useEffect, useId, useMemo, useRef, useState, type ChangeEvent } from 'react';
import { Button, Checkbox, Select, SelectPanel, Textarea, TextInput, type SelectPanelItemInput } from '@primer/react';
import { TriangleDownIcon } from '@primer/octicons-react';
import { Disclosure } from '@/components/Disclosure';
import { InlineMeta } from '@/components/InlineMeta';
import type { ProviderMeta } from '@/lib/providers';
import './replayOptions.css';

type ToolGroup = { groupId: string; header: { title: string; variant: 'filled' } };
type ToolSelection = (items: SelectPanelItemInput[], selected: SelectPanelItemInput[]) => void;

interface ReplayOptionsProps {
  settingsText: string;
  onSettingsChange: (value: string) => void;
  settings?: Record<string, unknown>;
  settingsError?: string;
  effortOptions: ProviderMeta['effortOptions'];
  pickerData: {
    builtin: SelectPanelItemInput[];
    mcp: SelectPanelItemInput[];
    mcpGroups: ToolGroup[];
    skills: SelectPanelItemInput[];
  };
  enabledTools: Set<string>;
  onSelect: ToolSelection;
  handoffCount: number;
  includeHandoffs: boolean;
  onHandoffsChange: (value: boolean) => void;
  hasSchema: boolean;
  includeSchema: boolean;
  onSchemaChange: (value: boolean) => void;
}

export const ReplayOptions = memo(function ReplayOptions({
  settingsText, onSettingsChange, settings = {}, settingsError, effortOptions,
  pickerData, enabledTools, onSelect, handoffCount, includeHandoffs, onHandoffsChange,
  hasSchema, includeSchema, onSchemaChange,
}: ReplayOptionsProps) {
  const [advanced, setAdvanced] = useState(false);
  const advancedSection = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (advanced) advancedSection.current?.scrollIntoView?.({ block: 'nearest' });
  }, [advanced]);
  const hintId = useId();
  const invalid = !!settingsError;
  const reasoning = settings.reasoning && typeof settings.reasoning === 'object'
    ? settings.reasoning as Record<string, unknown> : {};
  const effort = typeof reasoning.effort === 'string' ? reasoning.effort : '';
  const choices = effortOptions.some(([v]) => v === effort) ? effortOptions : [...effortOptions, [effort, effort] as const];
  const number = (v: unknown) => typeof v === 'number' ? v : '';
  // An explicit {} clears all overrides. A blank editor would reapply agent settings.
  const update = (key: string, value: unknown) => {
    const next = { ...settings };
    if (value === undefined) delete next[key];
    else next[key] = value;
    onSettingsChange(JSON.stringify(next, null, 2));
  };
  const setNumber = (key: string) => (event: ChangeEvent<HTMLInputElement>) => {
    const input = event.target;
    update(key, input.value === '' ? undefined : input.valueAsNumber);
  };
  const setEffort = (event: ChangeEvent<HTMLSelectElement>) => {
    const next = { ...reasoning };
    if (event.target.value) next.effort = event.target.value;
    else delete next.effort;
    update('reasoning', Object.keys(next).length ? next : undefined);
  };
  const { builtin, mcp, mcpGroups, skills } = pickerData;
  const hasTools = builtin.length + mcp.length + skills.length + handoffCount > 0;
  return (
    <div className="replay-options">
      <div className="replay-options-main">
        <div className="replay-options-pair">
          <label>Reasoning effort
            <Select block aria-label="reasoning effort" value={effort} onChange={setEffort} disabled={invalid}>
              {choices.map(([v, label]) => <Select.Option key={v} value={v}>{label}</Select.Option>)}
            </Select>
          </label>
          <label>Max output tokens
            <TextInput block type="number" min={1} step={1} placeholder="Not set" aria-label="Max output tokens"
              value={number(settings.max_tokens)} onChange={setNumber('max_tokens')} disabled={invalid} />
          </label>
        </div>
        {(hasTools || hasSchema) && (
          <div className="replay-options-context">
            <div className="replay-options-label">
              Include
              {hasTools && <span className="replay-options-hint">Tools and handoffs are never executed.</span>}
            </div>
            <div className="replay-options-tools">
              <ToolPicker label="Built-in" items={builtin} enabled={enabledTools} onSelect={onSelect} />
              <ToolPicker label="MCP" items={mcp} groupMetadata={mcpGroups} enabled={enabledTools} onSelect={onSelect} />
              <ToolPicker label="Skills" items={skills} enabled={enabledTools} onSelect={onSelect} />
              {handoffCount > 0 && (
                <label>
                  <Checkbox checked={includeHandoffs} onChange={e => onHandoffsChange(e.target.checked)} />
                  Handoffs ({handoffCount})
                </label>
              )}
              {hasSchema && (
                <label>
                  <Checkbox checked={includeSchema} onChange={e => onSchemaChange(e.target.checked)} />
                  Output schema
                </label>
              )}
            </div>
          </div>
        )}
      </div>
      <Disclosure ref={advancedSection} className="replay-options-advanced" variant="plain" open={advanced} forceOpen={invalid}
        onToggle={() => setAdvanced(open => !open)}
        label={<>
          Advanced
          <InlineMeta className="replay-options-hint">
            {typeof settings.temperature === 'number' && `Temperature ${settings.temperature}`}
            {typeof settings.top_p === 'number' && `Top P ${settings.top_p}`}
            {!invalid && typeof settings.temperature !== 'number' && typeof settings.top_p !== 'number' && 'Sampling and model settings JSON'}
          </InlineMeta>
        </>}>
        <div className="replay-options-detail">
          <div className="replay-options-pair">
            <label>Temperature
              <TextInput block type="number" min={0} max={2} step={0.1} placeholder="Not set"
                value={number(settings.temperature)} onChange={setNumber('temperature')} disabled={invalid} />
            </label>
            <label>Top P
              <TextInput block type="number" min={0} max={1} step={0.05} placeholder="Not set"
                value={number(settings.top_p)} onChange={setNumber('top_p')} disabled={invalid} />
            </label>
          </div>
          <div className="replay-options-json">
            <div className="replay-options-label">
              Model settings JSON
              {invalid
                ? <span id={hintId} role="alert">{settingsError}</span>
                : <span id={hintId} className="replay-options-hint">Leave blank to use agent settings. Use {'{}'} to clear them.</span>}
            </div>
            <Textarea block rows={4} resize="vertical" spellCheck={false} aria-label="Model settings JSON"
              aria-describedby={hintId} validationStatus={invalid ? 'error' : undefined}
              value={settingsText} onChange={e => {
                setAdvanced(true);
                onSettingsChange(e.target.value);
              }} />
          </div>
        </div>
      </Disclosure>
    </div>
  );
});

function ToolPicker({ label, items, groupMetadata, enabled, onSelect }: {
  label: string;
  items: SelectPanelItemInput[];
  groupMetadata?: ToolGroup[];
  enabled: Set<string>;
  onSelect: ToolSelection;
}) {
  const [open, setOpen] = useState(false);
  const [filter, setFilter] = useState('');
  const selected = useMemo(() => items.filter(i => enabled.has(String(i.id))), [items, enabled]);
  const filtered = useMemo(() => {
    const f = filter.trim().toLowerCase();
    return f ? items.filter(i => String(i.text).toLowerCase().includes(f)) : items;
  }, [items, filter]);
  if (items.length === 0) return null;
  return (
    <SelectPanel
      title={label + ' tools'}
      subtitle="Schema-only — never executed."
      renderAnchor={({ children: _children, ...anchorProps }) => (
        <Button trailingAction={TriangleDownIcon} {...anchorProps}>
          {label + ' ' + selected.length + '/' + items.length}
        </Button>
      )}
      open={open}
      onOpenChange={setOpen}
      items={filtered}
      selected={selected}
      onSelectedChange={(sel: SelectPanelItemInput[]) => onSelect(items, sel)}
      onFilterChange={setFilter}
      groupMetadata={groupMetadata}
      showSelectAll
      placeholderText="Filter"
      overlayProps={{ width: 'medium' }}
    />
  );
}

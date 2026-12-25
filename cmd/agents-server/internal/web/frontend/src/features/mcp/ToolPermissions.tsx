import { useState } from 'react';
import { Button, Checkbox, Flash, TextInput } from '@primer/react';
import './toolPermissions.css';

export interface McpTool {
  name: string;
  original_name: string;
  description?: string;
  read_only_hint?: boolean;
  blocked_in_im?: boolean;
  enabled?: boolean;
  write_tool?: boolean;
}

export function readOnlyHinted(tools: McpTool[]): string[] {
  return tools.filter(t => t.read_only_hint && !t.write_tool).map(t => t.original_name);
}

interface Props {
  existing: boolean;
  connected: boolean;
  tools?: McpTool[] | null;
  emptyMessage?: string;
  enabled?: string[];
  trusted: string[];
  onChange: (enabled: string[] | undefined, trusted: string[]) => void;
}

// The catalog stays complete even when the agent's tool list is empty.
// Missing enabled_tools means a legacy server still follows its live catalog.
export function ToolPermissions({ existing, connected, tools, emptyMessage, enabled, trusted, onChange }: Props) {
  const [query, setQuery] = useState('');
  const selected = new Set(enabled ?? tools?.map(t => t.original_name));
  const active = tools?.filter(tool => selected.has(tool.original_name)) ?? [];
  const hints = readOnlyHinted(active);
  const filter = query.toLowerCase().trim();
  const visible = tools?.filter(t => t.original_name.toLowerCase().includes(filter) || t.description?.toLowerCase().includes(filter));
  const toggle = (name: string, on: boolean) => {
    if (on) selected.add(name);
    else selected.delete(name);
    onChange([...selected], trusted.filter(n => n !== name && selected.has(n)));
  };

  return (
    <div className="form-group mcp-permissions">
      <div className="form-group-title">Tool permissions</div>
      {!existing ? <p className="FormControl-caption">Tools start disabled. After connecting, edit this server to enable individual tools.</p>
        : !connected || !tools?.length ? <div className="FormControl-caption">
          {!connected ? 'Connect this server to edit its tools.'
            : tools === undefined ? 'Loading tools…'
            : tools === null ? 'Could not load tools. Reopen this editor to try again.'
            : emptyMessage ? <Flash variant="warning">{emptyMessage}</Flash> : 'The server lists no tools.'}
          <div>Enabled tools: {enabled === undefined ? 'All, including new tools' : enabled.join(', ') || 'None'}</div>
          <div>Trusted as read-only: {trusted.join(', ') || 'None'}</div>
        </div> : <>
          <p className="FormControl-caption">{enabled === undefined
            ? 'All tools are enabled. Changing which tools are enabled keeps future tools off until you select them.'
            : 'Only selected tools are available to agents using this server. New tools stay off.'}</p>
          <p className="FormControl-caption">Trust allows planning and skips review under “Ask before changes”. “Always ask” still requires approval. IM also requires an explicit server grant.</p>
          <div className="Box">
            <div className="Box-header mcp-tools-bar">
              <strong aria-live="polite">{active.length} of {tools.length} enabled</strong>
              <Button size="small" disabled={hints.length === 0} onClick={() => onChange(enabled, hints)}>Trust suggested reads</Button>
            </div>
            {tools.length > 8 && <div className="Box-row">
              <TextInput block aria-label="Filter tools" placeholder="Filter tools" value={query} onChange={e => setQuery(e.target.value)} />
            </div>}
            <div className="Box-row mcp-tool-line mcp-tool-head" aria-hidden="true">
              <span>Tool</span><span>Enabled</span><span>Trust as read-only</span><span>IM access</span>
            </div>
            {!visible?.length && <div className="Box-row">No matching tools.</div>}
            {visible?.map(tool => {
              const name = tool.original_name;
              const on = selected.has(name);
              const read = on && !tool.write_tool && trusted.includes(name);
              return (
                <div key={name} className="Box-row mcp-tool-line">
                  <div>
                    <code>{name}</code>
                    {tool.write_tool ? <span className="mcp-tool-hint">Writes</span>
                      : tool.read_only_hint && <span className="mcp-tool-hint">Suggested read</span>}
                    {tool.description && <div className="list-clip FormControl-caption" title={tool.description}>{tool.description}</div>}
                  </div>
                  <label>
                    <Checkbox aria-label={'Enable ' + name} checked={on} onChange={e => toggle(name, e.target.checked)} />
                    <span>Enabled</span>
                  </label>
                  <label>
                    <Checkbox aria-label={'Trust ' + name + ' as read-only'} checked={read} disabled={!on || tool.write_tool}
                      onChange={e => onChange(enabled, e.target.checked ? [...trusted, name] : trusted.filter(n => n !== name))} />
                    <span>Trust as read-only</span>
                  </label>
                  <span className="mcp-tool-status" data-trusted={on && !tool.blocked_in_im && read || undefined}>
                    <span>IM: </span>{tool.blocked_in_im ? 'Excluded' : !on ? 'Off' : read ? 'Trusted' : 'Ask first'}
                  </span>
                </div>
              );
            })}
          </div>
        </>}
    </div>
  );
}

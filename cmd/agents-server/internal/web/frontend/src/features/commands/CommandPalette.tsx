import { useEffect, useId, useRef, useState, type KeyboardEvent } from 'react';
import { Button, Dialog, IconButton, Select, TextInput } from '@primer/react';
import { KeybindingHint } from '@primer/react/experimental';
import {
  ArrowDownLeftIcon, ClockIcon, CommentDiscussionIcon, DependabotIcon, FileDirectoryIcon, GearIcon,
  HistoryIcon, PlusIcon, QuestionIcon, SearchIcon, WorkflowIcon, XCircleFillIcon, XIcon, ZapIcon,
} from '@primer/octicons-react';
import type { DialogTab } from '@/layout/PanelDialog';
import { isComposing, paletteShortcut } from '@/lib/keyboard';
import { SESSION_PAGE } from '@/lib/sessionPages';
import { filters, resultKey, type Filter, type Result } from './commands';
import { useResults } from './useResults';
import './commands.css';

const pageIcons = { definitions: WorkflowIcon, runs: HistoryIcon, triggers: ZapIcon, im: CommentDiscussionIcon, 'im/scheduled': ClockIcon };
const actionIcons = { new: PlusIcon, help: QuestionIcon, settings: GearIcon };
const itemIcons = { session: CommentDiscussionIcon, agent: DependabotIcon, workspace: FileDirectoryIcon, workflow: WorkflowIcon };

function resultIcon(item: Result, settings: DialogTab[]) {
  if (item.kind === 'page') return pageIcons[item.id];
  if (item.kind === 'action') return actionIcons[item.id];
  if (item.kind === 'settings' || item.kind === 'resource') {
    return settings.find(t => t.key === (item.kind === 'resource' ? item.tab : item.id))?.icon || GearIcon;
  }
  return itemIcons[item.kind];
}

function verb(item: Result) {
  if (item.kind === 'agent' || item.kind === 'workspace') return 'Use in new session';
  if (item.kind === 'workflow') return 'Review run';
  if (item.kind === 'resource') return 'Find in Settings';
  return 'Open';
}

const shortcuts = [
  ['Workbench', [['Open command palette', paletteShortcut], ['Show keyboard shortcuts', '?'], ['Close a dialog or menu', 'Escape']]],
  ['Command palette', [['Move between results', 'ArrowUp', 'ArrowDown'], ['Open selected result', 'Enter']]],
  ['Conversation', [['Browse commands in an empty message', '/'], ['Send message', 'Enter'], ['Start a new line', 'Shift+Enter']]],
  ['Editors', [['Save or review a missing field', 'Mod+Enter']]],
] as const;

export function ShortcutHelp({ close }: { close: () => void }) {
  const body = useRef<HTMLDivElement>(null);
  return (
    <Dialog title="Keyboard shortcuts" width="large" initialFocusRef={body} onClose={close}>
      <div className="shortcut-help" tabIndex={-1} ref={body}>
        {shortcuts.map(([section, rows]) => <section key={section}>
          <h3>{section}</h3>
          <dl>{rows.map(([label, ...keys]) => <div key={label}>
            <dt>{label}</dt><dd>{keys.map(key => <KeybindingHint key={key} keys={key} />)}</dd>
          </div>)}</dl>
        </section>)}
      </div>
    </Dialog>
  );
}

export function CommandPalette({ userId, settings, admin, close, choose }: {
  userId: string;
  settings: DialogTab[];
  admin: boolean;
  close: () => void;
  choose: (result: Result) => void;
}) {
  const input = useRef<HTMLInputElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const id = useId();
  const [text, setText] = useState('');
  const [filter, setFilter] = useState<Filter>('All');
  const [selected, setSelected] = useState('');
  const [limit, setLimit] = useState(SESSION_PAGE);
  const { groups, busy, retry, more } = useResults(userId, settings, admin, text.trim(), filter, limit);
  const rows = groups.flatMap(g => g.rows);
  const index = Math.max(0, rows.findIndex(item => resultKey(item) === selected));
  const active = rows[index];
  const activeId = active && id + resultKey(active);

  useEffect(() => {
    if (activeId) document.getElementById(activeId)?.scrollIntoView({ block: 'nearest' });
  }, [activeId, index]);

  function reset() {
    setSelected('');
    setLimit(SESSION_PAGE);
    if (list.current) list.current.scrollTop = 0;
    input.current?.focus();
  }
  function onKey(event: KeyboardEvent<HTMLInputElement>) {
    if (isComposing(event.nativeEvent)) {
      event.stopPropagation();
      return;
    }
    if (!active) return;
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault();
      const next = index + (event.key === 'ArrowDown' ? 1 : -1);
      setSelected(resultKey(rows[(next + rows.length) % rows.length]));
    } else if (event.key === 'Enter' && !event.repeat) {
      event.preventDefault();
      choose(active);
    }
  }

  return (
    <Dialog title="Command palette" className="command-dialog" width="xlarge" align="top"
      initialFocusRef={input} onClose={close}
      renderHeader={({ dialogLabelId }) => <div className="command-search">
        <h2 id={dialogLabelId} className="sr-only">Command palette</h2>
        <TextInput ref={input} leadingVisual={SearchIcon} role="combobox" aria-label="Search workbench" autoComplete="off"
          aria-expanded="true" aria-controls={id} aria-activedescendant={activeId}
          aria-autocomplete="list" placeholder="Search or jump to…" value={text} onKeyDown={onKey}
          onChange={event => { setText(event.target.value); reset(); }}
          trailingAction={text ? <TextInput.Action icon={XCircleFillIcon} aria-label="Clear search field"
            onClick={() => { setText(''); reset(); }} /> : undefined} />
        <IconButton icon={XIcon} variant="invisible" aria-label="Close command palette" onClick={close} />
      </div>}
      renderFooter={() => null}
      renderBody={({ children }) => <div className="command-body">{children}</div>}>
      <div className="command-filters" role="group" aria-label="Search in">
        {filters.map(f => <button key={f} type="button" aria-pressed={filter === f}
          onClick={event => {
            event.currentTarget.scrollIntoView({ block: 'nearest', inline: 'nearest' });
            setFilter(f);
            reset();
          }}>{f}</button>)}
      </div>
      <label className="command-scope">
        Search in
        <Select aria-label="Search in" value={filter} onChange={event => { setFilter(event.target.value as Filter); reset(); }}>
          {filters.map(f => <Select.Option key={f} value={f}>{f === 'All' ? 'All categories' : f}</Select.Option>)}
        </Select>
      </label>
      {retry && <div className="command-warning" role="alert">Some results are unavailable.
        <Button size="small" onClick={retry}>Retry</Button>
      </div>}
      <div className="command-results" ref={list} id={id} role="listbox" aria-label="Results" aria-busy={busy}>
        {groups.map(group => <div key={group.label} role="group" aria-label={group.label}>
          <h3>{group.label}</h3>
          {group.rows.map(item => {
            const Icon = resultIcon(item, settings);
            const key = resultKey(item);
            return <div key={key} id={id + key} role="option" aria-selected={active === item} aria-description={verb(item)}
              className="command-item" onMouseDown={e => e.preventDefault()} onClick={() => choose(item)}>
              <Icon size={16} />
              <span className="command-name"><bdi className="list-clip" title={item.name}>{item.name}</bdi>
                {item.detail && <small className="list-clip" title={item.detail}>{item.detail}</small>}
              </span>
              <span className="command-type">{item.type}</span>
              <ArrowDownLeftIcon size={16} className="command-enter" />
            </div>;
          })}
        </div>)}
      </div>
      <div role="status" className={active ? 'sr-only' : 'command-empty'}>
        {busy ? 'Searching…' : active ? rows.length + ' results' : retry ? 'No results available' : 'No matches found'}
        {!busy && !active && !retry && <small>Try a different name or search in All.</small>}
      </div>
      {more && <Button variant="invisible" disabled={busy} onClick={() => setLimit(n => n + SESSION_PAGE)}>More sessions</Button>}
      <div className="command-footer">
        <span><KeybindingHint keys="ArrowUp" /><KeybindingHint keys="ArrowDown" /> Navigate</span>
        {active && <span><KeybindingHint keys="Enter" /> {verb(active)}</span>}
        <Button size="small" variant="invisible" leadingVisual={<KeybindingHint keys="?" />}
          onClick={() => choose({ kind: 'action', id: 'help', name: 'Keyboard shortcuts', type: 'Help' })}>
          Shortcuts
        </Button>
      </div>
    </Dialog>
  );
}

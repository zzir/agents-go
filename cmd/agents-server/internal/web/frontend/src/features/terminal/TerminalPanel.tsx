import './terminal.css';
import { useEffect, useRef, useState, type KeyboardEvent, type PointerEvent } from 'react';
import { ActionMenu, ActionList, Button, IconButton, useConfirm } from '@primer/react';
import {
  ChevronDownIcon, ChevronUpIcon, EyeClosedIcon, KebabHorizontalIcon, PlusIcon, QuoteIcon, SyncIcon, TerminalIcon, XIcon,
} from '@primer/octicons-react';
import { useCompactTable } from '@/components/useCompactTable';
import { readStoredSize, saveStoredSize, useNarrow } from '@/lib/hooks';
import { insertIntoComposer, quoteAsCodeBlock } from '@/lib/composer';
import { useSandboxes, useWorkspaces } from '@/lib/useWorkspaces';
import { toast } from '@/lib/toast';
import { TerminalView, type TerminalViewHandle } from './TerminalView';
import { TerminalTabs, terminalName, type TerminalTab } from './TerminalTabs';

interface TerminalPanelProps {
  open: boolean;
  onClose: () => void;
  // One-shot request to start (or focus) a terminal for a workspace, issued when
  // the top-bar button opens a closed panel; the nonce marks each request as new.
  openRequest?: { workspaceId: string; workspaceName?: string; targetName?: string; nonce: number } | null;
}

// Dragging the top edge below this height collapses the panel to just its
// header bar (sessions keep running); dragging back up past it re-expands.
const COLLAPSE_AT = 80;
const MIN_HEIGHT = 120;
const DEFAULT_HEIGHT = 300;
const HEIGHT_KEY = 'terminalHeight';
const HEIGHT_ARROW_KEY_STEP = 10;
const maxHeight = () => Math.round(window.innerHeight * 0.8);
const clampHeight = (height: number) => Math.min(Math.max(height, MIN_HEIGHT), maxHeight());

// TerminalPanel is the global bottom panel hosting sandbox terminals in tabs;
// Hiding or collapsing it keeps shells alive. Close and restart end a shell (invariant 81).
export function TerminalPanel({ open, onClose, openRequest }: TerminalPanelProps) {
  const [tabs, setTabs] = useState<TerminalTab[]>([]);
  const [activeId, setActiveId] = useState<number | null>(null);
  const nextId = useRef(1);
  const panelRef = useRef<HTMLDivElement>(null);
  const [height, setHeight] = useState(() => readStoredSize(HEIGHT_KEY, DEFAULT_HEIGHT));
  const [drag, setDrag] = useState<{ y: number; height: number; restore: number } | null>(null);
  // A pointer release can arrive before React renders the last move.
  const heightRef = useRef(height);
  // Collapsed = header-only strip, aligned with the left sidebar's footer.
  const [collapsed, setCollapsed] = useState(false);
  const active = tabs.find(t => t.id === activeId);
  const activeView = useRef<TerminalViewHandle>(null);
  const confirm = useConfirm();
  const { container, compact } = useCompactTable(480);
  const showSwitcher = useNarrow() || compact;

  const { data: targets } = useSandboxes();
  const { data: workspaces, error: workspacesError } = useWorkspaces();

  const activateTab = (id: number) => {
    setActiveId(id);
    setCollapsed(false);
  };

  const addTab = (targetName: string, workspace: { id: string; name: string }) => {
    const id = nextId.current++;
    setTabs(t => {
      // Keep existing numbers stable when a sibling closes.
      const number = 1 + t.reduce((max, tab) => tab.workspaceId === workspace.id ? Math.max(max, tab.number) : max, 0);
      return [...t, {
        id, workspaceId: workspace.id, workspaceName: workspace.name, targetName,
        number, gen: 0, status: 'connecting', hasSelection: false,
      }];
    });
    activateTab(id);
  };

  const changeShell = async (tab: TerminalTab, action: 'restart' | 'close') => {
    const restart = action === 'restart';
    const running = tab.status === 'connected' || tab.status === 'connecting';
    if (running && !(await confirm({
      title: restart ? 'Restart terminal?' : 'Close terminal?',
      className: 'mobile-actions',
      content: <>This ends the shell in <strong><bdi className="terminal-confirm-name">{terminalName(tab)}</bdi></strong> and may interrupt running commands.
        {restart ? ' A new shell will open in the same workspace.' : ' Hide the panel to keep it running.'}</>,
      confirmButtonContent: restart ? 'Restart terminal' : 'Close terminal',
      confirmButtonType: 'danger',
    }))) return;

    if (restart) {
      setCollapsed(false);
      setTabs(t => t.map(item => item.id === tab.id
        ? { ...item, gen: item.gen + 1, status: 'connecting', hasSelection: false } : item));
      return;
    }
    const index = tabs.indexOf(tab);
    setTabs(t => t.filter(item => item.id !== tab.id));
    if (activeId === tab.id) setActiveId(tabs[index + 1]?.id ?? tabs[index - 1]?.id ?? null);
    if (tabs.length === 1) onClose();
  };

  // Quote the active tab's selection into the chat composer as a code block.
  const quoteSelection = () => {
    const sel = activeView.current?.getSelection();
    if (!sel?.trim()) {
      // hasSelection can be true for pure-whitespace cells; say so instead of
      // silently doing nothing.
      toast.info('Select some terminal output first');
      return;
    }
    if (!insertIntoComposer(quoteAsCodeBlock(sel))) {
      toast.warn('Open a session to quote into');
    }
  };

  const updateTab = (id: number, patch: Partial<Pick<TerminalTab, 'status' | 'hasSelection'>>) => {
    setTabs(t => {
      if (patch.hasSelection !== undefined && t.find(tab => tab.id === id)?.hasSelection === patch.hasSelection) return t;
      return t.map(tab => tab.id === id ? { ...tab, ...patch } : tab);
    });
  };

  // Consume the composer's one-shot open request: focus the most recent tab
  // already running on that workspace, or start a fresh terminal for it.
  const consumedRequestNonce = useRef(0);
  useEffect(() => {
    if (!openRequest || openRequest.nonce === consumedRequestNonce.current) return;
    consumedRequestNonce.current = openRequest.nonce;
    const matching = tabs.filter(t => t.workspaceId === openRequest.workspaceId);
    const existing = matching[matching.length - 1];
    if (existing) {
      activateTab(existing.id);
    } else {
      // The requester (ChatView) knows the workspace's name even before this
      // panel's workspaces fetch lands, so a tab never opens nameless.
      const workspace = (workspaces || []).find(p => p.id === openRequest.workspaceId);
      const name = workspace?.name || openRequest.workspaceName || '';
      const targetName = (targets || []).find(t => t.id === workspace?.sandbox_id)?.name || openRequest.targetName || '';
      addTab(targetName, { id: openRequest.workspaceId, name });
    }
    // activateTab/addTab close over current state; nonce guards re-runs.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [openRequest]);

  const resize = (next: number) => {
    heightRef.current = next;
    setHeight(next);
  };

  const startResize = (e: PointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return;
    e.preventDefault();
    try { e.currentTarget.setPointerCapture(e.pointerId); } catch { return; }
    setDrag({ y: e.clientY, height: panelRef.current?.offsetHeight ?? height, restore: heightRef.current });
  };

  const dragResize = (e: PointerEvent<HTMLDivElement>) => {
    if (!drag || !e.currentTarget.hasPointerCapture(e.pointerId)) return;
    const raw = drag.height + (drag.y - e.clientY);
    // Reopening a collapsed panel restores its height from before the drag.
    const collapse = raw < COLLAPSE_AT;
    setCollapsed(collapse);
    resize(collapse ? drag.restore : clampHeight(raw));
  };

  const finishResize = () => {
    if (!drag) return;
    setDrag(null);
    saveStoredSize(HEIGHT_KEY, heightRef.current);
  };

  const onResizeKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key !== 'ArrowUp' && e.key !== 'ArrowDown') return;
    e.preventDefault();
    const step = e.key === 'ArrowUp' ? HEIGHT_ARROW_KEY_STEP : -HEIGHT_ARROW_KEY_STEP;
    if (collapsed) {
      if (step > 0) setCollapsed(false);
      return;
    }
    if (step < 0 && heightRef.current <= MIN_HEIGHT) {
      setCollapsed(true);
      return;
    }
    const next = clampHeight(heightRef.current + step);
    if (next === heightRef.current) return;
    resize(next);
    saveStoredSize(HEIGHT_KEY, next);
  };

  return (
    <div
      ref={panelRef}
      className={'terminal-panel' + (collapsed ? ' terminal-panel-collapsed' : '')}
      style={{ height: collapsed ? undefined : height, display: open ? undefined : 'none' }}
    >
      <div
        className={'terminal-panel-resize pane-resize-handle' + (drag ? ' dragging' : '')}
        role="slider"
        aria-orientation="vertical"
        aria-label="Resize terminal panel"
        aria-valuemin={0}
        aria-valuemax={maxHeight()}
        aria-valuenow={collapsed ? 0 : height}
        aria-valuetext={collapsed ? 'Terminal panel collapsed to its header' : `Terminal panel height ${height} pixels`}
        tabIndex={0}
        onPointerDown={startResize}
        onPointerMove={dragResize}
        onPointerUp={finishResize}
        onLostPointerCapture={finishResize}
        onKeyDown={onResizeKeyDown}
      />
      <div ref={container} className="terminal-panel-header">
        {active && <TerminalTabs tabs={tabs} active={active} compact={showSwitcher}
          onActivate={activateTab} onClose={tab => void changeShell(tab, 'close')} />}
        <div className="terminal-panel-actions">
          {!collapsed && active?.hasSelection && (showSwitcher ? (
            <IconButton icon={QuoteIcon} size="small" variant="invisible" aria-label="Quote in chat"
              tooltipDirection="n" onMouseDown={e => e.preventDefault()} onClick={quoteSelection} />
          ) : (
            <Button leadingVisual={QuoteIcon} size="small" variant="invisible"
              onMouseDown={e => e.preventDefault()} onClick={quoteSelection}>Quote in chat</Button>
          ))}
          <ActionMenu>
            <ActionMenu.Anchor>
              <IconButton icon={PlusIcon} variant="invisible" size="small" aria-label="New terminal" tooltipDirection="n" />
            </ActionMenu.Anchor>
            <ActionMenu.Overlay align="end">
              <ActionList>
                {(targets || []).length === 0 ? (
                  <ActionList.Item disabled>No sandbox targets configured</ActionList.Item>
                ) : (
                  (targets || []).map(tg => {
                    const items = (workspaces || []).filter(p => p.sandbox_id === tg.id);
                    return (
                      <ActionList.Group key={tg.id}>
                        {/* Menu-role ActionList: the heading is presentational,
                            a heading level (`as`) is invalid here and throws. */}
                        <ActionList.GroupHeading>{tg.name}</ActionList.GroupHeading>
                        {items.length === 0 ? (
                          // A failed fetch must not read as an empty account.
                          <ActionList.Item disabled>{workspacesError ? 'workspaces failed to load' : 'no workspaces yet'}</ActionList.Item>
                        ) : (
                          items.map(p => (
                            <ActionList.Item
                              key={p.id}
                              onSelect={() => addTab(tg.name, { id: p.id, name: p.name })}
                            >
                              {p.name}
                            </ActionList.Item>
                          ))
                        )}
                      </ActionList.Group>
                    );
                  })
                )}
              </ActionList>
            </ActionMenu.Overlay>
          </ActionMenu>
          <ActionMenu>
            <ActionMenu.Anchor>
              <IconButton icon={KebabHorizontalIcon} size="small" variant="invisible" aria-label="More terminal actions" tooltipDirection="n" />
            </ActionMenu.Anchor>
            <ActionMenu.Overlay align="end">
              <ActionList>
                {active && <ActionList.Item onSelect={() => void changeShell(active, 'restart')}>
                  <ActionList.LeadingVisual><SyncIcon /></ActionList.LeadingVisual>
                  Restart terminal
                </ActionList.Item>}
                <ActionList.Item onSelect={onClose}>
                  <ActionList.LeadingVisual><EyeClosedIcon /></ActionList.LeadingVisual>
                  Hide terminal panel
                  <ActionList.Description variant="block">Keep sessions running</ActionList.Description>
                </ActionList.Item>
                {active && <ActionList.Divider />}
                {active && <ActionList.Item variant="danger" onSelect={() => void changeShell(active, 'close')}>
                  <ActionList.LeadingVisual><XIcon /></ActionList.LeadingVisual>
                  Close terminal
                </ActionList.Item>}
              </ActionList>
            </ActionMenu.Overlay>
          </ActionMenu>
          <span className="terminal-divider" aria-hidden="true" />
          <IconButton icon={collapsed ? ChevronUpIcon : ChevronDownIcon} variant="invisible" size="small"
            className="terminal-toggle" aria-expanded={!collapsed} aria-controls="terminal-content"
            aria-label={collapsed ? 'Expand terminal panel' : 'Collapse terminal panel'}
            tooltipDirection="nw" onClick={() => setCollapsed(c => !c)} />
        </div>
      </div>
      {tabs.length === 0 ? (
        <div id="terminal-content" className="terminal-panel-empty">
          <TerminalIcon size={20} />
          <span>Open a terminal with <PlusIcon size={14} /> — sessions keep running while the panel is hidden.</span>
        </div>
      ) : (
        <div id="terminal-content" className="terminal-panel-body">
          {tabs.map(tab => (
            <TerminalView
              key={`${tab.id}:${tab.gen}`}
              ref={tab.id === activeId ? activeView : null}
              tabId={tab.id}
              name={terminalName(tab)}
              connecting={tab.status === 'connecting'}
              workspaceId={tab.workspaceId}
              hidden={tab.id !== activeId}
              onStatus={status => updateTab(tab.id, { status })}
              onSelection={hasSelection => updateTab(tab.id, { hasSelection })}
            />
          ))}
        </div>
      )}
    </div>
  );
}

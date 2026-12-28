import { useLayoutEffect, useRef, type KeyboardEvent } from 'react';
import { ActionList, ActionMenu, CounterLabel, IconButton, Tooltip } from '@primer/react';
import { TerminalIcon, TriangleDownIcon, XIcon } from '@primer/octicons-react';
import type { TermStatus } from './TerminalView';

export interface TerminalTab {
  id: number;
  workspaceId: string;
  workspaceName: string;
  targetName: string;
  number: number;
  // A new generation remounts only this tab's shell.
  gen: number;
  status: TermStatus;
  hasSelection: boolean;
}

export function terminalName(tab: TerminalTab) {
  return tab.workspaceName + (tab.number > 1 ? ' #' + tab.number : '');
}

function TabLabel({ tab }: { tab: TerminalTab }) {
  return <>
    <TerminalIcon size={14} />
    <bdi className="list-clip">{tab.workspaceName}</bdi>
    {tab.number > 1 && <span>#{tab.number}</span>}
    {(tab.status === 'exited' || tab.status === 'error') && (
      <span className="terminal-tab-status">{tab.status === 'exited' ? 'Exited' : 'Lost'}</span>
    )}
  </>;
}

interface TabsProps {
  tabs: TerminalTab[];
  active: TerminalTab;
  compact: boolean;
  onActivate: (id: number) => void;
  onClose: (tab: TerminalTab) => void;
}

export function TerminalTabs({ tabs, active, compact, onActivate, onClose }: TabsProps) {
  const strip = useRef<HTMLDivElement>(null);
  const current = useRef<HTMLDivElement>(null);

  // A sidebar resize or the appearance of the quote action changes the available width.
  useLayoutEffect(() => {
    const list = strip.current;
    const tab = current.current;
    if (!list || !tab) return;
    const reveal = () => {
      if (tab.offsetLeft < list.scrollLeft) list.scrollLeft = tab.offsetLeft;
      else if (tab.offsetLeft + tab.offsetWidth > list.scrollLeft + list.clientWidth) {
        list.scrollLeft = tab.offsetLeft + tab.offsetWidth - list.clientWidth;
      }
    };
    reveal();
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(reveal);
    observer.observe(list);
    observer.observe(tab);
    return () => observer.disconnect();
  }, [active.id, compact]);

  if (compact) return (
    <ActionMenu>
      <ActionMenu.Anchor>
        <button className="terminal-switch" type="button" aria-label={`Switch terminal, ${terminalName(active)}, ${tabs.length} open`}>
          <TabLabel tab={active} />
          <CounterLabel>{tabs.length}</CounterLabel>
          <TriangleDownIcon size={12} />
        </button>
      </ActionMenu.Anchor>
      <ActionMenu.Overlay align="start">
        <ActionList selectionVariant="single" aria-label="Terminals">
          {tabs.map(tab => (
            <ActionList.Item key={tab.id} selected={tab.id === active.id} onSelect={() => onActivate(tab.id)}>
              {terminalName(tab)}
              <ActionList.Description variant="block">
                {[tab.targetName, tab.status === 'connected' ? '' : tab.status].filter(Boolean).join(' · ')}
              </ActionList.Description>
            </ActionList.Item>
          ))}
        </ActionList>
      </ActionMenu.Overlay>
    </ActionMenu>
  );

  function onKeyDown(e: KeyboardEvent, index: number) {
    let next: number;
    switch (e.key) {
      case 'ArrowLeft': next = (index + tabs.length - 1) % tabs.length; break;
      case 'ArrowRight': next = (index + 1) % tabs.length; break;
      case 'Home': next = 0; break;
      case 'End': next = tabs.length - 1; break;
      case 'Delete': e.preventDefault(); onClose(tabs[index]); return;
      default: return;
    }
    e.preventDefault();
    onActivate(tabs[next].id);
    strip.current?.querySelectorAll<HTMLButtonElement>('[role="tab"]')[next]?.focus();
  }

  return (
    <div className="terminal-panel-tabs" ref={strip} role="tablist" aria-label="Terminals">
      {tabs.map((tab, index) => {
        const selected = tab.id === active.id;
        const name = terminalName(tab);
        return (
          <div key={tab.id} className={'terminal-tab' + (selected ? ' terminal-tab-active' : '')}
            ref={selected ? current : null} role="presentation">
            <Tooltip type="description" direction="n" text={[name, tab.targetName].filter(Boolean).join(' · ')}>
              <button type="button" className="terminal-tab-button" role="tab" aria-selected={selected}
                aria-controls={`terminal-session-${tab.id}`}
                tabIndex={selected ? 0 : -1} onClick={() => onActivate(tab.id)} onKeyDown={e => onKeyDown(e, index)}>
                <TabLabel tab={tab} />
              </button>
            </Tooltip>
            <IconButton icon={XIcon} variant="invisible" size="small" className="terminal-tab-close"
              tabIndex={selected ? 0 : -1} aria-label={`Close ${name} terminal`} tooltipDirection="n"
              description="End this terminal session" onClick={() => onClose(tab)} />
          </div>
        );
      })}
    </div>
  );
}

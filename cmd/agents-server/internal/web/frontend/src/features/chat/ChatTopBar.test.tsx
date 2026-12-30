// @vitest-environment jsdom
import { describe, it, expect, beforeAll, afterAll, vi } from 'vitest';
import { act, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';

/* Primer ships CSS the node loader cannot import, and its ActionMenu renders
   through a portal. Both are replaced by the plain elements this test is
   actually about: what the menu offers, in what order. */
vi.mock('@primer/react', () => {
  const Item = ({ children, disabled, variant }: { children?: ReactNode; disabled?: boolean; variant?: string }) => (
    <li aria-disabled={disabled ? 'true' : undefined} data-variant={variant}>{children}</li>
  );
  Item.LeadingVisual = ({ children }: { children?: ReactNode }) => <span>{children}</span>;
  Item.Description = ({ children }: { children?: ReactNode }) => <span>{children}</span>;
  const ActionList = ({ children }: { children?: ReactNode }) => <ul>{children}</ul>;
  ActionList.Item = Item;
  ActionList.LeadingVisual = Item.LeadingVisual;
  ActionList.Description = Item.Description;
  ActionList.Divider = () => <hr />;
  const ActionMenu = ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  ActionMenu.Anchor = ({ children }: { children?: ReactNode }) => <>{children}</>;
  ActionMenu.Overlay = ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  return {
    ActionList,
    ActionMenu,
    IconButton: ({ 'aria-label': label, 'aria-expanded': expanded, size = 'medium', onClick }: {
      'aria-label': string; 'aria-expanded'?: boolean; size?: string; onClick?: () => void;
    }) => (
      <button aria-label={label} aria-expanded={expanded} data-size={size} onClick={onClick} />
    ),
  };
});
vi.mock('@primer/octicons-react', () => ({ default: {}, ...Object.fromEntries(
  ['FileDirectoryIcon', 'GlobeIcon', 'KeyAsteriskIcon', 'KebabHorizontalIcon', 'DownloadIcon', 'MeterIcon', 'PlayIcon', 'PulseIcon', 'SquareFillIcon', 'StackIcon', 'SyncIcon', 'TerminalIcon']
    .map(n => [n, () => null]),
) }));
vi.mock('@/features/chat/ChatSessionContext', () => ({ useChatSession: () => ({ sessionId: 's1' }) }));

import { ChatTopBar } from '@/features/chat/ChatTopBar';

const g = globalThis as Record<string, unknown>;
let savedActEnv: unknown;
beforeAll(() => { savedActEnv = g.IS_REACT_ACT_ENVIRONMENT; g.IS_REACT_ACT_ENVIRONMENT = true; });
afterAll(() => { if (savedActEnv === undefined) delete g.IS_REACT_ACT_ENVIRONMENT; else g.IS_REACT_ACT_ENVIRONMENT = savedActEnv; });

const noop = () => {};

function render(props: Partial<Parameters<typeof ChatTopBar>[0]> = {}): HTMLElement {
  const host = document.createElement('div');
  document.body.appendChild(host);
  act(() => {
    createRoot(host).render(
      <ChatTopBar
        sessionName="s"
        panel={null}
        onPanelChange={noop}
        terminalEnabled
        onTerminalOpen={noop}
        binding={{ title: 'sb — ws', workspaceName: 'ws' }}
        workspaceMenu={{ busy: false, state: 'running', rebuildable: true, hostable: false, stateLoading: false, onEnv: noop, onHost: noop, onStart: noop, onStop: noop, onExport: noop, onRebuild: noop, onOpen: noop }}
        {...props}
      />,
    );
  });
  return host;
}

describe('ChatTopBar', () => {
  it('offers the terminal, the environment, the export, the compute switch and the rebuild, in that order', () => {
    const host = render();
    const items = [...host.querySelectorAll('li')].map(li => li.textContent);
    expect(items).toEqual(['Terminal panel', 'Environment…', 'Export as tar…', 'Stop sandbox', 'Rebuild container']);
  });

  // The public address is offered only where the sandbox row declares it.
  it('offers the public URL where the sandbox declares public ports', () => {
    const host = render({ workspaceMenu: { busy: false, state: 'running', rebuildable: false, hostable: true, stateLoading: false, onEnv: noop, onHost: noop, onStart: noop, onStop: noop, onExport: noop, onRebuild: noop, onOpen: noop } });
    const items = [...host.querySelectorAll('li')].map(li => li.textContent);
    expect(items).toEqual(['Terminal panel', 'Environment…', 'Export as tar…', 'Public URL…', 'Stop sandbox']);
    // Nothing to address yet: the item is withheld rather than opening onto an error.
    const absent = render({ workspaceMenu: { busy: false, state: 'absent', rebuildable: false, hostable: true, stateLoading: false, onEnv: noop, onHost: noop, onStart: noop, onStop: noop, onExport: noop, onRebuild: noop, onOpen: noop } });
    expect([...absent.querySelectorAll('li')].map(li => li.textContent)).not.toContain('Public URL…');
  });

  // A running sandbox offers Stop; anything else offers Start, and says why.
  it('offers Start when the sandbox is not running', () => {
    const host = render({ workspaceMenu: { busy: false, state: 'absent', rebuildable: true, hostable: false, stateLoading: false, onEnv: noop, onHost: noop, onStart: noop, onStop: noop, onExport: noop, onRebuild: noop, onOpen: noop } });
    const items = [...host.querySelectorAll('li')].map(li => li.textContent);
    expect(items[3]).toBe('Start sandbox');
  });

  // On a backend where the sandbox IS the storage there is nothing to rebuild
  // into: offering it would be offering to delete the working tree.
  it('drops the rebuild on a backend that cannot rebuild', () => {
    const host = render({ workspaceMenu: { busy: false, state: 'running', rebuildable: false, stateLoading: false, hostable: false, onEnv: noop, onHost: noop, onStart: noop, onStop: noop, onExport: noop, onRebuild: noop, onOpen: noop } });
    const items = [...host.querySelectorAll('li')].map(li => li.textContent);
    expect(items).not.toContain('Rebuild container');
  });

  it('marks only the rebuild as destructive', () => {
    const host = render();
    const variants = [...host.querySelectorAll('li')].map(li => li.getAttribute('data-variant'));
    expect(variants).toEqual([null, null, null, null, 'danger']);
  });

  /* The terminal left the top bar for the workspace menu: the three buttons
     there are inspector lenses, and what the terminal opens belongs to the
     workspace. A button that comes back would put it in both places. */
  it('uses standard icon buttons for the three collapsed inspector panels', () => {
    const host = render();
    const labels = [...host.querySelectorAll('button[aria-label]')].map(b => b.getAttribute('aria-label'));
    expect(labels).toEqual(['Actions for ws', 'Tasks', 'Traces', 'Context']);
    const triggers = host.querySelectorAll('.chat-topbar-actions button[data-size="medium"][aria-expanded="false"]');
    expect([...triggers].map(b => b.getAttribute('aria-label'))).toEqual(['Tasks', 'Traces', 'Context']);
  });

  it.each([
    [{ kind: 'task', taskId: 't' }, 'Tasks'],
    [{ kind: 'run', runId: 'r' }, 'Traces'],
    [{ kind: 'context' }, 'Context'],
  ] as const)('keeps the parent panel expanded for %o', (panel, label) => {
    const onPanelChange = vi.fn();
    const host = render({ panel, onPanelChange, attention: 3 });
    const expanded = host.querySelectorAll<HTMLButtonElement>('.chat-topbar-actions [aria-expanded="true"]');
    expect(expanded).toHaveLength(1);
    expect(expanded[0].getAttribute('aria-label')).toBe(label);
    expect(host.querySelector('.inspector-count')?.textContent).toBe('3');
    act(() => expanded[0].click());
    expect(onPanelChange).toHaveBeenCalledExactlyOnceWith(null);
  });

  it('disables the terminal item when no sandbox can serve one', () => {
    const host = render({ terminalEnabled: false });
    expect(host.querySelector('li')?.getAttribute('aria-disabled')).toBe('true');
  });

  /* An unbound session has no workspace, so no menu — and therefore no way to
     the terminal until its first message binds it. */
  it('shows no menu while the session is unbound', () => {
    const host = render({ binding: null, workspaceMenu: null });
    expect(host.querySelectorAll('li')).toHaveLength(0);
  });

// Only the very FIRST read shows "Checking…": state '' with a read in flight.
  it('shows Checking while the first read is in flight', () => {
    const host = render({ workspaceMenu: { busy: false, state: '', stateLoading: true, rebuildable: true, hostable: false, onEnv: noop, onHost: noop, onStart: noop, onStop: noop, onExport: noop, onRebuild: noop, onOpen: noop } });
    const items = [...host.querySelectorAll('li')].map(li => li.textContent);
    expect(items).toContain('Checking the sandbox…');
    expect(items).not.toContain('Start sandbox');
    expect(items).not.toContain('Stop sandbox');
  });

// A read that FAILED (state '' but no read in flight) falls through to Start —
// the harmless choice — never a permanent "Checking…".
  it('offers Start after a failed read rather than Checking forever', () => {
    const host = render({ workspaceMenu: { busy: false, state: '', stateLoading: false, rebuildable: true, hostable: false, onEnv: noop, onHost: noop, onStart: noop, onStop: noop, onExport: noop, onRebuild: noop, onOpen: noop } });
    const items = [...host.querySelectorAll('li')].map(li => li.textContent);
    expect(items).toContain('Start sandbox');
    expect(items).not.toContain('Checking the sandbox…');
  });
});

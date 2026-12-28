import { ActionList, ActionMenu, IconButton } from '@primer/react';
import { DownloadIcon, FileDirectoryIcon, GlobeIcon, KeyAsteriskIcon, KebabHorizontalIcon, MeterIcon, PlayIcon, PulseIcon, SquareFillIcon, StackIcon, SyncIcon, TerminalIcon } from '@primer/octicons-react';
import type { ReactElement } from 'react';
import type { InspectorPanel } from '@/features/chat/ChatView';
import { useChatSession } from '@/features/chat/ChatSessionContext';

interface ChatTopBarProps {
  sessionName: string;
  attention?: number;
  panel: InspectorPanel;
  onPanelChange: (panel: InspectorPanel) => void;
  /* The terminal opens from the workspace menu (it is the BOUND workspace's
     terminal), never from a lens button; an unbound session has no way in. */
  terminalEnabled: boolean;
  onTerminalOpen?: () => void;
  /* The session's sandbox binding, a read-only label beside the title: the
     workspace name, the sandbox name in the hover title. WHICH tree is permanent,
     the container's configuration (what the menu beside it edits) is not — invariant 27. */
  binding?: { title: string; workspaceName: string } | null;
  /* The bound workspace's own actions. Absent while unbound: there is no
     container to act on yet. */
  workspaceMenu?: WorkspaceMenu | null;
}

/* What the bound workspace offers: its terminal, the environment its container
   is created with, starting and stopping the compute, and the way back from a
   container someone broke. */
export interface WorkspaceMenu {
  busy: boolean;
  /* absent | stopped | running, or '' while unknown. */
  state: string;
  /* True while the state is being re-read; the compute item is disabled
     meanwhile, or a slow remote read would offer Start on a running sandbox. */
  stateLoading: boolean;
  /* False on a backend where the sandbox IS the storage, and replacing it
     would take the working tree with it. */
  rebuildable: boolean;
  /* True where every port inside the sandbox is public (supports.public_host);
     the item is withheld while no sandbox exists to address. */
  hostable: boolean;
  onEnv: () => void;
  onHost: () => void;
  onStart: () => void;
  onStop: () => void;
  onExport: () => void;
  onRebuild: () => void;
  /* Re-read the compute state as the menu opens: a run that started the
     sandbox did not tell this component. */
  onOpen: () => void;
}

const lenses = [
  { kind: 'tasks', label: 'Tasks', icon: StackIcon },
  { kind: 'trace', label: 'Traces', icon: PulseIcon },
  { kind: 'context', label: 'Context', icon: MeterIcon },
] as const;

function activeLens(panel: InspectorPanel) {
  return panel?.kind === 'task' ? 'tasks' : panel?.kind === 'run' ? 'trace' : panel?.kind;
}

function AttentionCount({ count }: { count: number }) {
  return count > 0 ? <span className="inspector-count" aria-hidden="true">{count > 99 ? '99+' : count}</span> : null;
}

export function MobileInspector({ panel, onPanelChange, attention = 0 }: Pick<ChatTopBarProps, 'panel' | 'onPanelChange' | 'attention'>) {
  return (
    <span className="inspector-trigger">
      <ActionMenu>
        <ActionMenu.Anchor>
          <IconButton icon={StackIcon} variant="invisible"
            aria-label={attention ? `Inspector, ${attention} ${attention === 1 ? 'task' : 'tasks'} needing attention` : 'Inspector'} unsafeDisableTooltip
            data-lens-trigger="mobile" data-active={!!panel} />
        </ActionMenu.Anchor>
        <ActionMenu.Overlay align="end">
          <ActionList className="inspector-menu">
            {lenses.map(({ kind, icon: Icon, label }) => (
              <ActionList.Item key={kind} active={activeLens(panel) === kind}
                // Let Primer return focus to the anchor before the panel takes it.
                onSelect={() => requestAnimationFrame(() => onPanelChange(panel?.kind === kind ? null : { kind }))}>
                <ActionList.LeadingVisual><Icon /></ActionList.LeadingVisual>
                {label}
                {kind === 'tasks' && attention > 0 && <ActionList.TrailingVisual>{attention}</ActionList.TrailingVisual>}
              </ActionList.Item>
            ))}
          </ActionList>
        </ActionMenu.Overlay>
      </ActionMenu>
      <AttentionCount count={attention} />
    </span>
  );
}

export function ChatTopBar({
  sessionName,
  attention = 0,
  panel,
  onPanelChange,
  terminalEnabled,
  onTerminalOpen,
  binding,
  workspaceMenu,
}: ChatTopBarProps): ReactElement | null {
  const { sessionId } = useChatSession();
  if (!sessionId && !binding) return null;
  return (
    <div className="chat-topbar chat-session-bar">
      <div className="chat-topbar-info">
        <div className="chat-topbar-title" title={sessionName}>{sessionName}</div>
        {binding && (
          // Quiet metadata next to the title: just the workspace's name — the
          // name a person knows it by — in muted text.
          <span className="chat-topbar-binding" title={binding.title}>
            <FileDirectoryIcon size={12} />
            <span className="chat-topbar-binding-path">
              {binding.workspaceName}
            </span>
          </span>
        )}
        {binding && workspaceMenu && (
          <ActionMenu onOpenChange={open => { if (open) workspaceMenu.onOpen(); }}>
            <ActionMenu.Anchor>
              <IconButton
                icon={KebabHorizontalIcon}
                variant="invisible"
                size="small"
                aria-label={`Actions for ${binding.workspaceName}`}
                disabled={workspaceMenu.busy}
              />
            </ActionMenu.Anchor>
            <ActionMenu.Overlay>
              <ActionList>
                <ActionList.Item disabled={!terminalEnabled} onSelect={() => onTerminalOpen?.()}>
                  <ActionList.LeadingVisual><TerminalIcon /></ActionList.LeadingVisual>
                  Terminal panel
                </ActionList.Item>
                <ActionList.Item onSelect={workspaceMenu.onEnv}>
                  <ActionList.LeadingVisual><KeyAsteriskIcon /></ActionList.LeadingVisual>
                  Environment…
                </ActionList.Item>
                <ActionList.Item onSelect={workspaceMenu.onExport}>
                  <ActionList.LeadingVisual><DownloadIcon /></ActionList.LeadingVisual>
                  Export as tar…
                </ActionList.Item>
                {workspaceMenu.hostable && workspaceMenu.state !== 'absent' && (
                  <ActionList.Item onSelect={workspaceMenu.onHost}>
                    <ActionList.LeadingVisual><GlobeIcon /></ActionList.LeadingVisual>
                    Public URL…
                  </ActionList.Item>
                )}
                <ActionList.Divider />
                {workspaceMenu.stateLoading && workspaceMenu.state === '' ? (
                  // Only the first read shows "Checking…" — invariant 49.
                  <ActionList.Item disabled>
                    <ActionList.LeadingVisual><PlayIcon /></ActionList.LeadingVisual>
                    Checking the sandbox…
                  </ActionList.Item>
                ) : workspaceMenu.state === 'running' ? (
                  <ActionList.Item disabled={workspaceMenu.stateLoading} onSelect={workspaceMenu.onStop}>
                    <ActionList.LeadingVisual><SquareFillIcon /></ActionList.LeadingVisual>
                    Stop sandbox
                  </ActionList.Item>
                ) : (
                  <ActionList.Item disabled={workspaceMenu.stateLoading} onSelect={workspaceMenu.onStart}>
                    <ActionList.LeadingVisual><PlayIcon /></ActionList.LeadingVisual>
                    Start sandbox
                  </ActionList.Item>
                )}
                {workspaceMenu.rebuildable && (
                  <ActionList.Item variant="danger" onSelect={workspaceMenu.onRebuild}>
                    <ActionList.LeadingVisual><SyncIcon /></ActionList.LeadingVisual>
                    Rebuild container
                  </ActionList.Item>
                )}
              </ActionList>
            </ActionMenu.Overlay>
          </ActionMenu>
        )}
      </div>
      {sessionId && (
        <div className="chat-topbar-actions mobile-actions">
          {lenses.map(({ kind, label, icon }) => {
            const active = activeLens(panel) === kind;
            const count = kind === 'tasks' ? attention : 0;
            return (
              <span key={kind} className="inspector-trigger">
                <IconButton icon={icon} variant="invisible" size="small" aria-label={label}
                  description={count ? `Tasks · ${count} needing attention` : undefined}
                  aria-pressed={active} data-lens-trigger={kind}
                  onClick={() => onPanelChange(active ? null : { kind })} />
                <AttentionCount count={count} />
              </span>
            );
          })}
        </div>
      )}
    </div>
  );
}

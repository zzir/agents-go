import { ActionList, ActionMenu, IconButton } from '@primer/react';
import { DownloadIcon, FileDirectoryIcon, GlobeIcon, KeyAsteriskIcon, KebabHorizontalIcon, MeterIcon, PlayIcon, PulseIcon, SquareFillIcon, StackIcon, SyncIcon, TerminalIcon } from '@primer/octicons-react';
import type { ReactElement } from 'react';
import type { InspectorPanel } from '@/features/chat/ChatView';
import { useChatSession } from '@/features/chat/ChatSessionContext';

interface ChatTopBarProps {
  sessionName: string;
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

export function ChatTopBar({
  sessionName,
  panel,
  onPanelChange,
  terminalEnabled,
  onTerminalOpen,
  binding,
  workspaceMenu,
}: ChatTopBarProps): ReactElement {
  const { sessionId } = useChatSession();
  return (
    <div className="chat-topbar">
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
      <div className="chat-topbar-actions mobile-actions">
        <IconButton
          icon={StackIcon}
          variant="invisible"
          size="small"
          aria-label="Tasks"
          data-lens-trigger="tasks"
          // Same gate as the other lenses: an empty session opens to its
          // empty state, not a greyed-out button.
          disabled={!sessionId}
          onClick={() => onPanelChange(panel?.kind === 'tasks' ? null : { kind: 'tasks' })}
        />
        <IconButton
          icon={PulseIcon}
          variant="invisible"
          size="small"
          aria-label="Traces"
          data-lens-trigger="trace"
          // Not gated on spans in memory: they load when this panel first
          // opens, so a count gate would lock the door that loads them.
          disabled={!sessionId}
          onClick={() => onPanelChange(panel?.kind === 'trace' ? null : { kind: 'trace' })}
        />
        <IconButton
          icon={MeterIcon}
          variant="invisible"
          size="small"
          aria-label="Context"
          data-lens-trigger="context"
          disabled={!sessionId}
          onClick={() => onPanelChange(panel?.kind === 'context' ? null : { kind: 'context' })}
        />
      </div>
    </div>
  );
}

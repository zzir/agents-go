import { type ReactNode, useCallback, useId, useMemo, useRef } from 'react';
import { Button, IconButton, useFocusTrap, useOnEscapePress } from '@primer/react';
import { KeybindingHint } from '@primer/react/experimental';
import { CommandPaletteIcon, PlusIcon, SearchIcon, SidebarCollapseIcon, SidebarExpandIcon, ThreeBarsIcon, WorkflowIcon, XIcon } from '@primer/octicons-react';
import { useNarrow, useResizablePane } from '@/lib/hooks';
import { paletteShortcut } from '@/lib/keyboard';
import { IMEntry, IMStatus } from '@/features/im/IMEntry';
import { UserMenu } from '@/layout/UserMenu';

const PANE_WIDTH_KEY = 'paneWidth';
const PANE_MIN = 260;
const PANE_MAX = 400;
const PANE_DEFAULT = 300;
// As wide as the top bars are tall (--topbar-height): the rail's first button
// sits on their line.
const RAIL_WIDTH = 48;

interface AppShellProps {
  mobileTitle: string;
  mobileInspector?: ReactNode;
  onSettingsOpen: () => void;
  sidebarPane: (collapseButton?: ReactNode) => ReactNode;
  waitingCount: number;
  onSidebarSearch: () => void;
  onNewSession: () => void;
  onCommands: () => void;
  onOpenHub: () => void;
  activeHub: 'workflows' | 'im' | null;
  onOpenIM: () => void;
  sidebarOpen: boolean;
  onSidebarToggle: (open: boolean) => void;
  children: ReactNode;
}

export function AppShell({
  mobileTitle, mobileInspector, onSettingsOpen, sidebarPane, waitingCount, onSidebarSearch, onNewSession, onCommands, onOpenHub,
  activeHub, onOpenIM, sidebarOpen, onSidebarToggle, children,
}: AppShellProps) {
  const narrow = useNarrow();
  const sidebarId = useId();
  const commands = <IconButton icon={CommandPaletteIcon} variant="invisible" aria-label="Command palette"
    aria-haspopup="dialog" aria-keyshortcuts="Control+k Meta+k" keybindingHint={paletteShortcut} onClick={onCommands} />;
  const closeSidebar = useCallback(() => onSidebarToggle(false), [onSidebarToggle]);
  const menuButtonRef = useRef<HTMLButtonElement>(null);
  const drawerRef = useRef<HTMLDivElement>(null);
  const drawerOpen = narrow && sidebarOpen;
  // Primer suspends this trap while a nested menu or dialog owns focus.
  useFocusTrap({ containerRef: drawerRef, disabled: !drawerOpen, returnFocusRef: drawerOpen ? menuButtonRef : undefined });
  useOnEscapePress(useCallback((e: KeyboardEvent) => {
    if (!drawerOpen || e.isComposing) return;
    e.preventDefault();
    closeSidebar();
  }, [drawerOpen, closeSidebar]));

  const { width, collapsed, snapping, dragging, collapse, expand, handleProps } = useResizablePane({ storageKey: PANE_WIDTH_KEY, min: PANE_MIN, max: PANE_MAX, defaultWidth: PANE_DEFAULT, edge: 'left', collapsedWidth: RAIL_WIDTH });
  // The rail is a desktop shape; the narrow layout's drawer ignores it.
  const rail = !narrow && collapsed;
  const paneWidth = rail ? RAIL_WIDTH : width;
  // Only the toggle buttons pass focus between shapes. Resizing keeps the handle focused.
  const focusToggle = useRef(false);
  const toggleRef = useCallback((button: HTMLButtonElement | null) => {
    if (!button || !focusToggle.current) return;
    focusToggle.current = false;
    button.focus({ preventScroll: true });
  }, []);
  const collapseButton = useMemo(() => {
    if (rail) return;
    // This button receives initial focus. A tooltip would cover the first row and intercept taps.
    if (narrow) return (
      <IconButton icon={XIcon} variant="invisible" aria-label="Close sidebar" unsafeDisableTooltip onClick={closeSidebar} />
    );
    return (
      <IconButton ref={toggleRef} className="sidebar-collapse" icon={SidebarCollapseIcon} variant="invisible"
        aria-label="Collapse sidebar" aria-controls={sidebarId} aria-expanded={true} tooltipDirection="se"
        onClick={() => { focusToggle.current = true; collapse(); }} />
    );
  }, [narrow, rail, closeSidebar, toggleRef, sidebarId, collapse]);
  const accountMenu = (
    <IMStatus>{notice => (
      <UserMenu onSettingsOpen={onSettingsOpen} compact={narrow}
        hubs={{ active: activeHub, onWorkflows: onOpenHub, onIM: onOpenIM, notice }} />
    )}</IMStatus>
  );

  return (
    <div className={'app-layout' + (sidebarOpen ? ' sidebar-open' : '')}>
      {narrow && (
        <header className="mobile-header mobile-actions" inert={drawerOpen}>
          <IconButton ref={menuButtonRef} icon={ThreeBarsIcon} variant="invisible" aria-label="Open sidebar"
            aria-controls={sidebarId} aria-expanded={drawerOpen} aria-haspopup="dialog" onClick={() => onSidebarToggle(true)} />
          <div className="mobile-header-title" title={mobileTitle}>{mobileTitle}</div>
          <div className="mobile-header-actions">
            {commands}
            {mobileInspector}
            {accountMenu}
          </div>
        </header>
      )}

      {narrow && <div className="sidebar-backdrop" role="presentation" onClick={closeSidebar} />}

      <div className="app-body">
        <div ref={drawerRef} className={'app-sidebar-pane' + (rail ? ' rail' : '') + (snapping && !narrow ? ' snapping' : '')}
          role={drawerOpen ? 'dialog' : undefined} aria-modal={drawerOpen || undefined} aria-label={drawerOpen ? 'Sessions' : undefined}
          inert={narrow && !sidebarOpen} style={narrow ? undefined : { width: paneWidth }}>
          <div className="sidebar-clip">
            {/* Stays mounted under the rail, so expanding shows the list and
                its search as they were. */}
            <div className="sidebar-container" id={sidebarId} style={narrow ? undefined : { minWidth: PANE_MIN }}>
              <div className="sidebar-body">
                {sidebarPane(collapseButton)}
              </div>
              {!narrow && !rail && (
                <div className="sidebar-footer">
                  {accountMenu}
                  <Button size="small" variant="invisible" leadingVisual={CommandPaletteIcon} onClick={onCommands} aria-label="Command palette"
                    aria-haspopup="dialog" aria-keyshortcuts="Control+k Meta+k" title="Command palette">
                    <KeybindingHint keys={paletteShortcut} size="small" />
                  </Button>
                </div>
              )}
            </div>
            {rail && (
              <div className="sidebar-rail">
                <div className="sidebar-rail-head">
                  <IconButton ref={toggleRef} icon={SidebarExpandIcon} variant="invisible" aria-label="Expand sidebar"
                    aria-controls={sidebarId} aria-expanded={false} tooltipDirection="e"
                    description={waitingCount > 0 ? `Expand sidebar · ${waitingCount} ${waitingCount === 1 ? 'session' : 'sessions'} awaiting approval` : undefined}
                    onClick={() => { focusToggle.current = true; expand(); }} />
                  {waitingCount > 0 && <span className="sidebar-rail-waiting" aria-hidden="true" />}
                </div>
                <IconButton icon={SearchIcon} variant="invisible" aria-label="Search" tooltipDirection="e" onClick={() => {
                  expand();
                  requestAnimationFrame(onSidebarSearch);
                }} />
                <IconButton icon={PlusIcon} variant="invisible" aria-label="New" tooltipDirection="e" onClick={onNewSession} />
                {commands}
                <div className="sidebar-rail-foot">
                  <IconButton icon={WorkflowIcon} variant="invisible" aria-label="Workflows" aria-current={activeHub === 'workflows' ? 'page' : undefined}
                    tooltipDirection="e" onClick={onOpenHub} />
                  <IMEntry selected={activeHub === 'im'} onOpen={onOpenIM} />
                  <div className="sidebar-rail-account">
                    <UserMenu onSettingsOpen={onSettingsOpen} compact />
                  </div>
                </div>
              </div>
            )}
          </div>

          {!narrow && (
            <div
              className={'app-sidebar-handle pane-resize-handle' + (dragging ? ' dragging' : '')}
              role="slider"
              aria-orientation="horizontal"
              aria-label="Resize sidebar"
              aria-valuemin={RAIL_WIDTH}
              aria-valuemax={PANE_MAX}
              aria-valuenow={paneWidth}
              aria-valuetext={rail ? 'Sidebar collapsed to a rail' : `Sidebar width ${width} pixels`}
              tabIndex={0}
              {...handleProps}
            />
          )}
        </div>

        <main className="app-content" inert={drawerOpen}>
          {children}
        </main>
      </div>
    </div>
  );
}

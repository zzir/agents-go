import React, { useState, useCallback, useEffect, useRef, useMemo, memo } from 'react';
import { Flash, Button } from '@primer/react';
import {
  DependabotIcon, McpIcon, ShieldCheckIcon, SparkleIcon, CpuIcon,
  ContainerIcon, DatabaseIcon, FileDirectoryIcon, GearIcon, PersonIcon, PeopleIcon, ChatIcon, LogIcon, WorkflowIcon,
} from '@primer/octicons-react';
import { ThemeProvider } from '@/theme/ThemeProvider';
import { useCommands } from '@/features/commands/useCommands';
import type { DraftPick, Result } from '@/features/commands/commands';
import { RunDialog } from '@/features/workflows/WorkflowPanel';
import { remember } from '@/lib/recent';
import { AppShell } from '@/layout/AppShell';
import { GlobalToast } from '@/layout/GlobalToast';
import { LoginPage, exchangeErrorTag } from '@/layout/LoginPage';
import { PanelDialog, type DialogTab } from '@/layout/PanelDialog';
import { SessionList as SessionListImpl } from '@/features/sessions/SessionList';
import { useSessionAttention } from '@/features/sessions/useSessionAttention';
import { ChatView, type ChatViewActions, type InspectorPanel } from '@/features/chat/ChatView';
import { MobileInspector } from '@/features/chat/ChatTopBar';
import { ErrorBoundary } from '@/components/ErrorBoundary';

const CommandPalette = React.lazy(() => import('@/features/commands/CommandPalette').then(m => ({ default: m.CommandPalette })));
const ShortcutHelp = React.lazy(() => import('@/features/commands/CommandPalette').then(m => ({ default: m.ShortcutHelp })));
const IMHub = React.lazy(() => import('@/features/im/IMHub').then(m => ({ default: m.IMHub })));
// Lazy: the xterm chunk loads when the terminal panel first opens; the panel
// then stays mounted while hidden — invariant 81.
const TerminalPanel = React.lazy(() =>
  import('@/features/terminal/TerminalPanel').then(m => ({ default: m.TerminalPanel })),
);
import { checkAuth, getToken, exchangeCode, logout, tokenChanged, TOKEN_KEY } from '@/lib/api';
import { useSessionController } from '@/lib/useSessionController';
import { useRunActions } from '@/lib/useRunActions';
import { useHubNavigation } from '@/lib/useHubNavigation';
import { UnsavedContext } from '@/lib/unsaved';
import { WorkflowsHub } from '@/features/workflows/WorkflowsHub';
import { reportedWorkflowFailure } from '@/lib/background';
import { draftsFor } from '@/lib/drafts';
import { MeContext, useMeLoader, type MeState } from '@/lib/me';
import { useAuthMode } from '@/lib/authMode';
import { useNarrow, invalidate } from '@/lib/hooks';
import { SESSION_LISTS } from '@/lib/sessionPages';
import { type Hub, isIMTab, readHash, writeHash, consumeAuthFragment, restoreReturnHash } from '@/lib/route';
import { installExternalLinkOpener } from '@/lib/externalLinks';

// Keep the URL keys stable for saved links and the composer's shortcuts.
const SETTINGS_TABS: DialogTab[] = [
  { key: 'account',    label: 'Preferences', icon: PersonIcon,      load: () => import('@/features/account/AccountPanel') },
  { key: 'agents',     label: 'Agents',      icon: DependabotIcon,  load: () => import('@/features/agents/AgentConfigPanel'), scoped: true },
  { key: 'providers',  label: 'Providers',   icon: CpuIcon,         load: () => import('@/features/providers/ProviderPanel'), scoped: true },
  { key: 'mcp',        label: 'MCP servers', icon: McpIcon,         load: () => import('@/features/mcp/McpServerPanel'), scoped: true, group: 'resources' },
  { key: 'skills',     label: 'Skills',      icon: SparkleIcon,     load: () => import('@/features/skills/SkillsPanel'), scoped: true, group: 'resources' },
  { key: 'sandbox',    label: 'Sandboxes',   icon: ContainerIcon,   load: () => import('@/features/sandbox/SandboxPanel'), group: 'resources' },
  { key: 'memory',     label: 'Memory',      icon: DatabaseIcon,    load: () => import('@/features/memory/MemoryPanel'), scoped: true, group: 'resources' },
  { key: 'guardrails', label: 'Guardrails',  icon: ShieldCheckIcon, load: () => import('@/features/guardrails/GuardrailPanel'), group: 'resources' },
  { key: 'general',    label: 'Server settings', icon: GearIcon,    load: () => import('@/features/settings/SettingsPanel'), group: 'server' },
];

// Administration: people, then what members own, then the record of it all.
const ADMIN_TABS: DialogTab[] = [
  { key: 'members',   label: 'Members',    icon: PeopleIcon,            load: () => import('@/features/admin/MembersPanel') },
  { key: 'sessions',  label: 'Sessions',   icon: ChatIcon,              load: () => import('@/features/admin/SessionsPanel') },
  { key: 'workspaces',  label: 'Workspaces',   icon: FileDirectoryIcon,     load: () => import('@/features/admin/WorkspacesPanel') },
  { key: 'workflows', label: 'Workflows',  icon: WorkflowIcon,          load: () => import('@/features/admin/AdminWorkflowsPanel') },
  { key: 'audit',     label: 'Audit logs', icon: LogIcon,               load: () => import('@/features/admin/AuditPanel') },
];

// What Settings may have changed, refetched when it closes: the composer's
// pickers, the terminal's targets, and the sidebar (the admin panels delete
// and reassign conversations).
function refetchAfterSettings() {
  invalidate('agents');
  invalidate('sandboxes');
  invalidate(SESSION_LISTS);
}

const MemoizedChatView = memo(ChatView);
// A streaming frame moves no sidebar prop, so the list does not redraw per frame.
const MemoizedSessionList = memo(SessionListImpl);

function panelKey(p: InspectorPanel): string {
  if (!p) return '';
  if (p.kind === 'task') return `task/${p.taskId}`;
  if (p.kind === 'run') return `run/${p.runId}`;
  return p.kind;
}

// Login-callback state, captured (and stripped from the URL) once at module
// load — before any render, so StrictMode's double init cannot consume it twice.
const AUTH_FRAGMENT = consumeAuthFragment();

function App() {
  const [authError, setAuthError] = useState(AUTH_FRAGMENT.error || '');
  const [authed, setAuthed] = useState(() => !AUTH_FRAGMENT.code && !!getToken());
  const meState = useMeLoader(authed);
  const [checking, setChecking] = useState(true);
  // The initial auth check failed at the network level (not "not authenticated"):
  // shown as a retryable error, never a blank screen.
  const [checkError, setCheckError] = useState('');
  const runCheck = useCallback(() => {
    setChecking(true);
    setCheckError('');
    checkAuth()
      .then(ok => { setAuthed(ok); setChecking(false); })
      // A network failure or a non-refusal status (429, 502) rejects here:
      // leave "checking", stay signed in, show the retry screen.
      .catch(e => {
        setChecking(false);
        const status = (e as { status?: number } | null)?.status;
        setCheckError(status === 429
          ? 'Too many requests from your address — wait a minute and retry.'
          : status ? `The server answered HTTP ${status} — try again.`
          : 'Couldn\'t reach the server. Check your connection and try again.');
      });
  }, []);

  useEffect(() => {
    // An OAuth callback landed us here: trade the one-time code for the
    // session token instead of probing a credential that doesn't exist yet.
    if (AUTH_FRAGMENT.code) {
      exchangeCode(AUTH_FRAGMENT.code)
        .then(() => { setAuthed(true); setChecking(false); restoreReturnHash(); })
        .catch(e => {
          setAuthError(exchangeErrorTag(e));
          setChecking(false);
        });
      return;
    }
    runCheck();
  }, [runCheck]);

  useEffect(() => {
    // A logout is a definitive "not authenticated" — clear any lingering
    // network-error state so the login page shows, not the retry screen.
    const handler = () => { setAuthed(false); setCheckError(''); };
    window.addEventListener('auth:logout', handler);
    return () => window.removeEventListener('auth:logout', handler);
  }, []);

  // An OAuth login in another tab can replace a live login directly.
  useEffect(() => {
    const refresh = () => {
      if (!tokenChanged()) return;
      setAuthed(false);
      window.location.reload();
    };
    const handler = (e: StorageEvent) => {
      if (e.storageArea === localStorage && (e.key === TOKEN_KEY || e.key === null)) refresh();
    };
    window.addEventListener('storage', handler);
    window.addEventListener('pageshow', refresh);
    refresh();
    return () => {
      window.removeEventListener('storage', handler);
      window.removeEventListener('pageshow', refresh);
    };
  }, []);

  if (!authed && checkError) return (
    <ThemeProvider>
      <div className="login-page">
        <div style={{ display: 'flex', flexDirection: 'column', gap: 16, alignItems: 'center' }}>
          <Flash variant="danger">{checkError}</Flash>
          <Button onClick={runCheck}>Retry</Button>
        </div>
      </div>
    </ThemeProvider>
  );
  if (!authed && !checking) return <ThemeProvider><LoginPage onLogin={() => setAuthed(true)} authError={authError} /></ThemeProvider>;
  if (!authed) return <ThemeProvider>{null}</ThemeProvider>;

  // Remount the composer, queues and socket together when the verified account changes.
  if (!meState.me?.id) return (
    <ThemeProvider>
      {meState.loading ? null : (
        <Flash variant="danger">
          Could not load the signed-in account. <Button onClick={meState.reload}>Retry</Button>
          <Button onClick={() => void logout()}>Sign out</Button>
        </Flash>
      )}
    </ThemeProvider>
  );
  return <Workbench key={meState.me.id} userId={meState.me.id} meState={meState} />;
}

function Workbench({ userId, meState }: { userId: string; meState: MeState }) {
  const drafts = useMemo(() => draftsFor(userId), [userId]);
  const isAdmin = meState.me?.role === 'admin';
  const authMode = useAuthMode();
  const adminTabs = isAdmin ? (authMode === 'token' ? ADMIN_TABS.filter(t => t.key !== 'members') : ADMIN_TABS) : undefined;
  const { view, setView } = useCommands();
  const [pendingPick, setPendingPick] = useState<DraftPick | null>(null);
  const [runTarget, setRunTarget] = useState<{ id: string; name: string } | null>(null);
  const [panelSearch, setPanelSearch] = useState<{ tab: string; name: string }>();
  const [initialRoute] = useState(readHash);
  const [activeSession, setActiveSession] = useState(initialRoute.sessionId);
  const [activePanel, setActivePanel] = useState(initialRoute.panel);
  // IM or Workflows, when open (null = a conversation).
  const [hubTab, setHubTab] = useState(initialRoute.hub);
  // The hub remembers a workflow target without keeping its chat on screen.
  const visibleSession = hubTab ? null : activeSession;
  // Opening from a control and restoring a URL can both land on Preferences.
  const [settingsOrigin, setSettingsOrigin] = useState<'url' | 'control' | 'setup' | null>(initialRoute.settings != null ? 'url' : null);
  const [settingsTab, setSettingsTab] = useState(initialRoute.settings || undefined);
  const settings = settingsOrigin === null ? null : settingsTab ?? '';
  const settingsOpen = settings !== null;
  const settingsOpenRef = useRef(settingsOpen);
  settingsOpenRef.current = settingsOpen;
  const [sidebarOpen, setSidebarOpen] = useState(false);
  const selectHub = useCallback((tab: Hub) => {
    setHubTab(tab);
    setSidebarOpen(false);
  }, []);
  const narrow = useNarrow();
  const narrowRef = useRef(narrow);
  narrowRef.current = narrow;
  // Global terminal panel, opened from the composer (closing lives on the panel).
  // everOpened defers the mount to first use; then it stays mounted while hidden.
  const [terminalOpen, setTerminalOpen] = useState(false);
  const [terminalEverOpened, setTerminalEverOpened] = useState(false);
  // A one-shot "start a terminal for this workspace" request, set only when the
  // composer opens a CLOSED panel with a workspace selected; the nonce tells
  // repeats apart.
  const [terminalRequest, setTerminalRequest] = useState<{ workspaceId: string; workspaceName?: string; targetName?: string; nonce: number } | null>(null);
  const terminalOpenRef = useRef(false);
  terminalOpenRef.current = terminalOpen;
  const terminalNonceRef = useRef(0);
  const handleTerminalOpen = useCallback((workspace?: { workspaceId: string; workspaceName?: string; targetName?: string }) => {
    if (!terminalOpenRef.current && workspace) {
      setTerminalRequest({ ...workspace, nonce: ++terminalNonceRef.current });
    }
    setTerminalOpen(true);
    setTerminalEverOpened(true);
  }, []);

  // The URL names the view, Settings rides as `?settings=<tab>` (invariant 61).
  // A view move or Settings opening pushes a history entry; a lens or a tab
  // replaces it.
  const writtenViewRef = useRef<string | null>(null);
  const settingsWasOpenRef = useRef(settingsOpen);
  // Whether the entry on screen is the one Settings pushed, so closing it
  // goes Back instead of leaving a dead entry; set when the close is that.
  const settingsPushedRef = useRef(false);
  const closingBackRef = useRef(false);
  useEffect(() => {
    const view = hubTab ? 'hub:' + hubTab : 'session:' + (activeSession || '');
    const viewMoved = writtenViewRef.current !== null && writtenViewRef.current !== view;
    writtenViewRef.current = view;
    const opening = settingsOpen && !settingsWasOpenRef.current;
    settingsWasOpenRef.current = settingsOpen;
    if (closingBackRef.current) {
      // The close went Back: the popped entry is the view already.
      closingBackRef.current = false;
      return;
    }
    if (viewMoved) settingsPushedRef.current = false;
    if (opening) settingsPushedRef.current = true;
    writeHash(activeSession, activePanel, hubTab, settings, viewMoved || opening);
  }, [activeSession, activePanel, hubTab, settingsOpen, settings]);

  const closeSettings = useCallback((source: 'control' | 'url') => {
    if (!settingsOpenRef.current) return;
    setPanelSearch(undefined);
    setSettingsOrigin(null);
    setSettingsTab(undefined);
    settingsOpenRef.current = false;
    refetchAfterSettings();
    if (source === 'control' && settingsPushedRef.current && readHash().settings !== null) {
      closingBackRef.current = true;
      window.history.back();
    }
    settingsPushedRef.current = false;
  }, [setSettingsTab]);

  // A lens belongs to a conversation: none open, none shown.
  useEffect(() => {
    if (!activeSession) setActivePanel(null);
  }, [activeSession]);

  const applyHash = useCallback(({ sessionId, panel, hub, settings }: ReturnType<typeof readHash>) => {
    setView(null);
    if (hub !== hubTab) setRunTarget(null);
    if (settings !== null) {
      setSettingsTab(settings || undefined);
      setSettingsOrigin(prev => prev === 'setup' && !sessionId && !hub ? 'setup' : 'url');
    } else {
      closeSettings('url');
      if (!sessionId && !hub) writeHash(null, null, null, null, false);
    }
    setHubTab(hub);
    if (hub) return; // the conversation beside the hub stays as it was
    setActiveSession(sessionId);
    setActivePanel(prev => panelKey(prev) === panelKey(panel) ? prev : panel);
  }, [setView, hubTab, setRunTarget, setSettingsTab, closeSettings]);
  const { registry: hubEdits, settingsEdits, navigate, selectTab, openWorkflows, openIM } =
    useHubNavigation({ sessionId: activeSession, panel: activePanel, hub: hubTab, settings }, selectHub, applyHash);

  // A link in rendered markdown opens elsewhere; the page stays.
  useEffect(() => installExternalLinkOpener(), []);

  const session = useSessionController({ activeSession, visibleSession, setActiveSession, setActivePanel, drafts });
  const { sessionList, selectSession, meta, imKind, currentSS, actions: sessionActions } = session;
  const { waiting, spoken } = useSessionAttention(session.statuses);
  const runActions = useRunActions(session.run, narrowRef);

  // A menu's onSelect hands over an event, which must not become a tab name;
  // narrow is read through a ref so the callback keeps its identity.
  const handleOpenSettings = useCallback((tab?: string, source?: 'setup') => {
    setSettingsTab(typeof tab === 'string' ? tab : undefined);
    setSettingsOrigin(source ?? 'control');
    if (narrowRef.current) setSidebarOpen(false);
  }, [setSettingsTab]);

  const chatActions = useMemo<ChatViewActions>(() => ({
    ...sessionActions, ...runActions,
    onPanelChange: setActivePanel, onTerminalOpen: handleTerminalOpen, onSettingsOpen: handleOpenSettings,
  }), [sessionActions, runActions, handleTerminalOpen, handleOpenSettings]);

  const focusComposer = useCallback(() => {
    setTimeout(() => {
      document.querySelector<HTMLTextAreaElement>('.chat-input-box textarea')?.focus();
    }, 0);
  }, []);

  // Wait until the picker or Settings dialog has released its focus trap.
  const pickApplied = useCallback(() => {
    setPendingPick(null);
    focusComposer();
  }, [focusComposer]);

  const handleSelectSession = useCallback((id: string | null, reveal?: 'chat' | 'im', pick?: DraftPick) => navigate(null, () => {
    if (pick) setPendingPick(pick);
    if (id) remember(userId, 'session', id);
    selectSession(id, reveal);
    setHubTab(null);
    if (narrow) setSidebarOpen(false);
    if (!id && !pick && reveal === 'chat') focusComposer();
  }), [narrow, navigate, focusComposer, userId, selectSession]);

  const startFirstSession = useCallback((id: string) => navigate(null, () => {
    closeSettings('control');
    setPendingPick({ kind: 'agent', id });
  }, null), [navigate, closeSettings]);

  // New, from the sidebar or the rail: an empty composer and no conversation
  // yet — the first message makes one — invariant 69.
  const handleNewSession = useCallback(() => {
    handleSelectSession(null, 'chat');
  }, [handleSelectSession]);

  // A run in the hub opens its session with the execution's detail in the Inspector.
  const handleOpenRun = useCallback((sessionId: string, taskId: string) => navigate(null, () => {
    selectSession(sessionId, undefined, { kind: 'task', taskId });
    setHubTab(null);
  }), [navigate, selectSession]);

  const taskAttention = useMemo(() => Object.values(currentSS.tasks).filter(t =>
    t.status === 'input_required' || reportedWorkflowFailure(t)
  ).length, [currentSS.tasks]);
  const sessionName = meta?.name ?? '';
  const mobileTitle = hubTab ? (isIMTab(hubTab) ? 'IM' : 'Workflows') : (activeSession ? sessionName : 'New session');

  const targetSession = !imKind && meta ? activeSession : null;
  const chooseCommand = (item: Result) => {
    setView(null);
    switch (item.kind) {
      case 'action':
        if (item.id === 'new') handleNewSession();
        else if (item.id === 'help') setView('help');
        else handleOpenSettings();
        break;
      case 'session': handleSelectSession(item.id); break;
      case 'page': selectTab(item.id); break;
      case 'agent':
      case 'workspace': handleSelectSession(null, 'chat', item); break;
      case 'workflow':
        navigate('definitions', () => {
          selectHub('definitions');
          setRunTarget(item);
          remember(userId, 'workflow', item.id);
        });
        break;
      case 'settings': handleOpenSettings(item.id); break;
      case 'resource':
        setPanelSearch({ tab: item.tab, name: item.name });
        handleOpenSettings(item.tab);
        break;
    }
  };

  const sidebarPane = (collapseButton?: React.ReactNode) => (
    <MemoizedSessionList
      collapseButton={collapseButton}
      userId={userId}
      ref={sessionList}
      activeId={visibleSession}
      onSelect={handleSelectSession}
      onDelete={session.remove}
      onRenamed={session.rename}
      onNew={handleNewSession}
      statuses={session.statuses}
    />
  );

  const main = isIMTab(hubTab) ? (
    <UnsavedContext value={hubEdits}>
      <React.Suspense fallback={null}><IMHub tab={hubTab} onTabChange={selectTab} openSession={id => handleSelectSession(id, 'im')} /></React.Suspense>
    </UnsavedContext>
  ) : hubTab ? (
    <UnsavedContext value={hubEdits}>
      <WorkflowsHub tab={hubTab} onTabChange={selectTab} sessionId={targetSession} onOpenRun={handleOpenRun} />
    </UnsavedContext>
  ) : (
    <MemoizedChatView
      drafts={drafts} pendingPick={pendingPick} onPickApplied={pickApplied}
      sessionId={activeSession}
      personalSession={!!meta && !meta.hidden && !imKind}
      imKind={imKind}
      imSource={meta?.imSource}
      derivedFrom={meta?.derivedFrom}
      approvalExpires={meta?.ownPending?.expires_at}
      sessionName={narrow ? '' : sessionName}
      sessionAgentId={meta?.agentConfigId}
      sessionBinding={session.binding}
      ownPending={!!meta?.ownPending}
      state={currentSS}
      panel={activePanel}
      taskAttention={taskAttention}
      actions={chatActions}
    />
  );

  return (
    <ThemeProvider>
      <MeContext value={meState}>
        <div className="sr-only" role="status" aria-live="polite">{spoken}</div>
        <AppShell mobileTitle={mobileTitle} onCommands={() => setView('search')} waitingCount={waiting}
          mobileInspector={activeSession && !hubTab && <MobileInspector panel={activePanel} attention={taskAttention} onPanelChange={setActivePanel} />}
          activeHub={isIMTab(hubTab) ? 'im' : hubTab ? 'workflows' : null} onOpenIM={openIM}
          onSettingsOpen={() => handleOpenSettings()} sidebarPane={sidebarPane}
          onNewSession={handleNewSession} onOpenHub={openWorkflows}
          onSidebarSearch={() => sessionList.current?.openSearch()} sidebarOpen={sidebarOpen} onSidebarToggle={setSidebarOpen}>
          {/* A bad turn payload must not take the sidebar, composer and socket
              down with it; switching session or hub tab retries. */}
          <ErrorBoundary resetKey={hubTab ?? activeSession}>{main}</ErrorBoundary>
          {terminalEverOpened && (
            <React.Suspense fallback={null}>
              <TerminalPanel
                open={terminalOpen}
                onClose={() => setTerminalOpen(false)}
                openRequest={terminalRequest}
              />
            </React.Suspense>
          )}
        </AppShell>
        {view && <React.Suspense fallback={null}>
          {view === 'search' ? <CommandPalette userId={userId} settings={[...SETTINGS_TABS, ...(adminTabs || [])]}
            admin={isAdmin} close={() => setView(null)} choose={chooseCommand} /> : <ShortcutHelp close={() => setView(null)} />}
        </React.Suspense>}
        {runTarget && <UnsavedContext value={hubEdits}>
          <RunDialog workflow={runTarget} sessionId={targetSession} onClose={() => setRunTarget(null)} />
        </UnsavedContext>}
        {/* The sidebar relists on close: the admin panels delete and reassign
            conversations. */}
        {settingsOpen && (
          <PanelDialog title="Settings" tabs={SETTINGS_TABS} adminTabs={adminTabs} search={panelSearch} readOnly={!isAdmin} activeTab={settingsTab}
            focusPanelOnOpen={settingsOrigin === 'url'} onTabChange={setSettingsTab} edits={settingsEdits}
            onStartSession={settingsOrigin === 'setup' && !activeSession && !hubTab ? startFirstSession : undefined}
            onClose={() => navigate(hubTab, () => closeSettings('control'), null)} />
        )}
        {/* Lost-connection pill: the socket announces a drop here, not only at
            the moment a send fails. */}
        {!session.connected && <div className="conn-indicator" role="status">Reconnecting…</div>}
        <GlobalToast />
      </MeContext>
    </ThemeProvider>
  );
}

// Root catches App itself failing to render: the only offer is a reload,
// styled with bare CSS vars since ThemeProvider died with the tree.
export default function Root() {
  return (
    <ErrorBoundary fallback={(_retry, error) => (
      <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'center', gap: 'var(--base-size-16)', marginTop: '20vh', color: 'var(--fgColor-default)' }}>
        <div>The app crashed while rendering: {String(error.message || error)}</div>
        <button onClick={() => window.location.reload()}>Reload</button>
      </div>
    )}>
      <App />
    </ErrorBoundary>
  );
}

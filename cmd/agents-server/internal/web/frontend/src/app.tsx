import type { AttachmentMeta } from '@/lib/attachments';
import React, { useState, useCallback, useEffect, useRef, useMemo, memo } from 'react';
import { Flash, Button, useConfirm } from '@primer/react';
import {
  DependabotIcon, McpIcon, ShieldCheckIcon, SparkleIcon, CpuIcon,
  ContainerIcon, DatabaseIcon, FileDirectoryIcon, GearIcon, PersonIcon, PeopleIcon, ChatIcon, LogIcon, WorkflowIcon,
} from '@primer/octicons-react';
import { ThemeProvider } from '@/theme/ThemeProvider';
import { CommandPalette, ShortcutHelp } from '@/features/commands/CommandPalette';
import { useCommands } from '@/features/commands/useCommands';
import type { DraftPick, Result } from '@/features/commands/commands';
import { RunDialog } from '@/features/workflows/WorkflowPanel';
import { remember } from '@/lib/recent';
import { AppShell } from '@/layout/AppShell';
import { GlobalToast } from '@/layout/GlobalToast';
import { LoginPage, exchangeErrorTag } from '@/layout/LoginPage';
import { PanelDialog, type DialogTab } from '@/layout/PanelDialog';
import { SessionList as SessionListImpl, type SessionListActions } from '@/features/sessions/SessionList';
import { useSessionAttention } from '@/features/sessions/useSessionAttention';
import { ChatView, type ChatViewActions, type InspectorPanel } from '@/features/chat/ChatView';
import { MobileInspector } from '@/features/chat/ChatTopBar';
import { ErrorBoundary } from '@/components/ErrorBoundary';

const IMHub = React.lazy(() => import('@/features/im/IMHub').then(m => ({ default: m.IMHub })));
// Lazy: the xterm chunk loads when the terminal panel first opens; the panel
// then stays mounted while hidden — invariant 81.
const TerminalPanel = React.lazy(() =>
  import('@/features/terminal/TerminalPanel').then(m => ({ default: m.TerminalPanel })),
);
import { checkAuth, getToken, api, exchangeCode, logout, tokenChanged, TOKEN_KEY } from '@/lib/api';
import { EV, TASK_KIND_WORKFLOW, type InjectQueue, type SessionStatus, type SessionStatusEvent } from '@/lib/protocol';
import { IM_FORK, mayInject, newInputId, type IMSessionSource, type IMTarget } from '@/lib/im';
import type { ApprovalIdentity } from '@/lib/protocol';
import { useHubNavigation } from '@/lib/useHubNavigation';
import { UnsavedContext } from '@/lib/unsaved';
import { WorkflowsHub } from '@/features/workflows/WorkflowsHub';
import { WORKFLOW_COMMAND } from '@/features/chat/SlashMenu';
import { SESSION_REMOVED } from '@/features/sessions/SessionPicker';
import { reportedWorkflowFailure } from '@/lib/background';
import { useAgentSocket, defaultSS, type SessionState } from '@/lib/useAgentSocket';
import { patchToolCall, type ToolCallPatch } from '@/lib/timeline';
import { patchApprovalBatch } from '@/lib/approvalBatch';
import { syncTaskCard } from '@/lib/streamReducer';
import { draftsFor } from '@/lib/drafts';
import { toast } from '@/lib/toast';
import { putBackInComposer } from '@/lib/composer';
import { MeContext, useMeLoader, type MeState } from '@/lib/me';
import { useAuthMode } from '@/lib/authMode';
import { useNarrow, invalidate } from '@/lib/hooks';
import { SESSION_LISTS } from '@/lib/sessionPages';
import { type Hub, isIMTab, readHash, writeHash, consumeAuthFragment, restoreReturnHash } from '@/lib/route';
import { frameTooLarge } from '@/lib/messageSize';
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

const DEFAULT_SS = defaultSS();

// A session id's width, for sizing a message's frame before its session exists.
const PLACEHOLDER_SESSION_ID = '00000000-0000-0000-0000-000000000000';

// What Settings may have changed, refetched when it closes: the composer's
// pickers, the terminal's targets, and the sidebar (the admin panels delete
// and reassign conversations).
function refetchAfterSettings() {
  invalidate('agents');
  invalidate('sandboxes');
  invalidate(SESSION_LISTS);
}

// Monotonic id stamped on each optimistic user bubble: the socket layer rolls
// back one specific un-sent message by it, and the reducer dedups identical sends.
let clientMsgSeq = 0;
function nextClientMsgId(): string { return 'c' + (++clientMsgSeq); }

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
  const pickApplied = useCallback(() => setPendingPick(null), []);
  const [runTarget, setRunTarget] = useState<{ id: string; name: string } | null>(null);
  const [panelSearch, setPanelSearch] = useState<{ tab: string; name: string }>();
  const [initialRoute] = useState(readHash);
  const [activeSession, setActiveSession] = useState(initialRoute.sessionId);
  const activeSessionRef = useRef(activeSession);
  activeSessionRef.current = activeSession;
  const [activePanel, setActivePanel] = useState(initialRoute.panel);
  const confirm = useConfirm();
  // IM or Workflows, when open (null = a conversation).
  const [hubTab, setHubTab] = useState(initialRoute.hub);
  // Opening from a control and restoring a URL can both land on Preferences.
  const [settingsOrigin, setSettingsOrigin] = useState<'url' | 'control' | null>(initialRoute.settings != null ? 'url' : null);
  const settingsOpen = settingsOrigin !== null;
  const [settingsTab, setSettingsTab] = useState(initialRoute.settings || undefined);
  const settingsOpenRef = useRef(settingsOpen);
  settingsOpenRef.current = settingsOpen;
  const [sidebarOpen, setSidebarOpen] = useState(false);
  const selectHub = useCallback((tab: Hub) => {
    setHubTab(tab);
    setSidebarOpen(false);
  }, []);
  const { registry: hubEdits, navigate, selectTab, openWorkflows, openIM } =
    useHubNavigation(hubTab, settingsOpen ? (settingsTab ?? '') : null, selectHub);
  const sessionList = useRef<SessionListActions>(null);
  const narrow = useNarrow();
  const narrowRef = useRef(narrow);
  narrowRef.current = narrow;
  // The active session's name and binding, from the existence-check fetch below
  // and the title_updated / workspace_bound events; the id rejects a response that
  // lands after a session switch.
  const [sessionMeta, setSessionMeta] = useState<{ id: string; name: string; workspaceId: string; agentConfigId: string; hidden?: boolean; origin?: string; imKind?: string; imSource?: IMSessionSource; derivedFrom?: string } | null>(null);
  const [imRevision, setIMRevision] = useState(0);
  // Bindings announced over the socket, per session: the broadcast can land while
  // the session GET is in flight (meta is null then), and an announced binding
  // wins over what the GET returns — invariant 27.
  const announcedBindings = useRef<Record<string, string>>({});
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

  const [ss, setSS] = useState<Record<string, SessionState>>({});
  // The socket may attach to an IM run before the session detail arrives.
  const liveIM = activeSession ? ss[activeSession]?.liveIM : undefined;
  const imKind = sessionMeta?.id === activeSession && sessionMeta?.origin === 'im'
    ? sessionMeta.imKind || 'thread' : liveIM?.destination === 'root' ? 'schedule' : liveIM ? 'thread' : undefined;
  // The latest state for callbacks that read it without depending on it —
  // a callback rebuilt per streaming frame would re-render the memoized view.
  const ssRef = useRef(ss);
  ssRef.current = ss;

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
    writeHash(activeSession, activePanel, hubTab, settingsOpen ? (settingsTab ?? '') : null, viewMoved || opening);
  }, [activeSession, activePanel, hubTab, settingsOpen, settingsTab]);

  const closeSettings = useCallback(() => {
    setPanelSearch(undefined);
    setSettingsOrigin(null);
    setSettingsTab(undefined);
    settingsOpenRef.current = false;
    refetchAfterSettings();
    if (settingsPushedRef.current && readHash().settings != null) {
      settingsPushedRef.current = false;
      closingBackRef.current = true;
      window.history.back();
    }
  }, [setSettingsTab]);

  // A lens belongs to a conversation: none open, none shown.
  useEffect(() => {
    if (!activeSession) setActivePanel(null);
  }, [activeSession]);

  // The URL is read back on every navigation (hashchange and popstate both fire;
  // the handler is idempotent); the settings parameter opens or closes the dialog.
  useEffect(() => {
    const apply = ({ sessionId, panel, hub, settings }: ReturnType<typeof readHash>) => {
      setView(null);
      setRunTarget(null);
      if (settings == null) setPanelSearch(undefined);
      // Normalize an unknown address in place, even when the empty view is already open.
      if (!sessionId && !hub && settings == null) writeHash(null, null, null, null, false);
      if (settings != null) {
        setSettingsTab(settings || undefined);
        setSettingsOrigin('url');
      } else {
        // Both events fire for one navigation: the ref makes the second a no-op.
        if (settingsOpenRef.current) {
          settingsOpenRef.current = false;
          setSettingsTab(undefined);
          refetchAfterSettings();
        }
        setSettingsOrigin(null);
        settingsPushedRef.current = false;
      }
      setHubTab(hub);
      if (hub) return; // the conversation beside the hub stays as it was
      setActiveSession(sessionId);
      setActivePanel(prev => panelKey(prev) === panelKey(panel) ? prev : panel);
    };
    const onHash = () => {
      // Read the current destination again after any pending confirmation.
      navigate(readHash().hub, () => apply(readHash()));
    };
    window.addEventListener('hashchange', onHash);
    window.addEventListener('popstate', onHash);
    return () => {
      window.removeEventListener('hashchange', onHash);
      window.removeEventListener('popstate', onHash);
    };
  }, [navigate, setView]);

  // A link in rendered markdown opens elsewhere; the page stays.
  useEffect(() => installExternalLinkOpener(), []);

  const updateSS = useCallback((sid: string, fn: (s: SessionState) => SessionState) => {
    setSS(prev => {
      const cur = prev[sid] || defaultSS();
      const next = fn(cur);
      return next === cur ? prev : { ...prev, [sid]: next };
    });
  }, []);

  // Whether the open session's OWN run waits on a decision (a task's pause is
  // not that): read off the session detail's pending calls, re-read on each
  // status announcement.
  const [ownPending, setOwnPending] = useState<{ id: string; pending: boolean; runId?: string; expiresAt?: string } | null>(null);
  const ownPendingGen = useRef(0);
  const readOwnPending = useCallback((sid: string, detail: unknown) => {
    const calls = (detail as { pending?: Array<{ task_id?: string; run_id?: string; expires_at?: string }> } | null)?.pending || [];
    const waiting = calls.find(c => !c.task_id);
    setOwnPending({ id: sid, pending: !!waiting, runId: waiting?.run_id, expiresAt: waiting?.expires_at });
  }, []);
  const refreshOwnPending = useCallback((sid: string) => {
    const gen = ++ownPendingGen.current;
    api.sessions.get(sid)
      .then(detail => { if (gen === ownPendingGen.current && activeSessionRef.current === sid) readOwnPending(sid, detail); })
      .catch(() => undefined);
  }, [readOwnPending]);

  // The sidebar's markers: each session's status as last announced
  // (session.status), over the one its list row carries — invariant 86.
  const [sessionStatuses, setSessionStatuses] = useState<Record<string, SessionStatus>>({});
  const { waiting, spoken } = useSessionAttention(sessionStatuses);

  // What the socket says about a session beyond its runs: the auto-title and
  // the workspace binding (recorded in announcedBindings, which outlives a cleared meta).
  const sessionEvents = useMemo(() => ({
    activeSession: () => activeSessionRef.current,
    onIMChanged: () => { if (imKind) setIMRevision(n => n + 1); },
    onTitleUpdated: (sid: string, title: string) => {
      setSessionMeta(prev => (prev && prev.id === sid ? { ...prev, name: title } : prev));
    },
    onWorkspaceBound: (sid: string, workspaceId: string) => {
      announcedBindings.current[sid] = workspaceId;
      setSessionMeta(prev => (prev && prev.id === sid ? { ...prev, workspaceId } : prev));
      // A bind can auto-create its scratch workspace: the workspace pickers refetch.
      invalidate('workspaces');
    },
    onStatus: (st: SessionStatusEvent | null) => {
      setSessionStatuses(prev => {
        if (!st) return Object.keys(prev).length === 0 ? prev : {};
        return prev[st.session_id] === st.status ? prev : { ...prev, [st.session_id]: st.status };
      });
      const sid = st ? st.session_id : activeSessionRef.current;
      if (!sid || sid !== activeSessionRef.current) return;
      // Nothing waited on needs no read; otherwise the detail says whose call it is.
      if (st && st.pending_count === 0) {
        ownPendingGen.current++;
        setOwnPending({ id: sid, pending: false });
      } else {
        refreshOwnPending(sid);
      }
    },
  }), [refreshOwnPending, imKind]);

  const { wsRef, sendLocal, sessionRunRef, connected, loadSession, loadTasks, loadTraces, loadSpanPayload, deleteSession, forgetLoaded, watchTask, unwatchTask, queueInput, dropQueued } = useAgentSocket(updateSS, sessionEvents, drafts);

  // patchTask applies a server-confirmed task state (the stop API's response)
  // directly, for when no hub broadcast will come (a paused task stopped after
  // a restart).
  const patchTask = useCallback((sid: string, taskId: string, patch: Record<string, unknown>) => {
    updateSS(sid, s => {
      const cur = s.tasks[taskId];
      if (!cur) return s;
      // updatedAt is stamped as the live path (updateTask) does: a terminal task's
      // duration is updatedAt - createdAt. A patch carrying its own value wins.
      const next = { ...s, tasks: { ...s.tasks, [taskId]: { ...cur, updatedAt: Date.now(), ...patch } } };
      // The spawn card follows too: the REST caller may have no socket, so the
      // run.started that would re-arm it never comes.
      const merged = next.tasks[taskId];
      if (!cur.toolCallId) return next;
      const msgs = syncTaskCard(next.messages, cur.toolCallId, {
        id: taskId, label: merged.label, status: merged.status,
        summary: merged.summary, attempt: merged.attempt,
      });
      return msgs ? { ...next, messages: msgs } : next;
    });
  }, [updateSS]);

  useEffect(() => {
    setSessionMeta(prev => prev?.id === activeSession ? prev : null);
    if (!activeSession) return;
    let cancelled = false;
    // The id may come from the URL and not exist; the messages endpoint answers
    // [] for an unknown session, so existence is checked here and a 404 drops the
    // id. A failed re-read of a session on screen can only be said here.
    const tryLoad = () => loadSession(activeSession).catch(() => {
      if (ssRef.current[activeSession]?.messages.length) toast.error('Could not refresh the session');
    });
    const pendingGen = ++ownPendingGen.current;
    api.sessions.get(activeSession)
      .then(s => {
        if (cancelled) return;
        // A re-read a status announcement started since is the newer answer.
        if (pendingGen === ownPendingGen.current) readOwnPending(activeSession, s);
        // A binding announced while this fetch was in flight wins — invariant 27.
        const announced = announcedBindings.current[activeSession];
        setSessionMeta({
          id: activeSession,
          name: s?.name || '',
          hidden: s?.hidden, origin: s?.origin, imKind: s?.im_kind, imSource: s?.im_source, derivedFrom: s?.derived_from,
          workspaceId: announced || s?.workspace_id || '',
          // The session's server-side agent: the composer's fallback when this
          // browser holds no draft (a fork, another device).
          agentConfigId: s?.agent_config_id || '',
        });
        tryLoad();
      })
      .catch((e: { status?: number }) => {
        if (cancelled) return;
        if (e?.status === 404) setActiveSession(null);
        else tryLoad(); // transient error — try loading anyway
      });
    return () => { cancelled = true; };
  }, [activeSession, loadSession, readOwnPending, imRevision]);

  // The session's trace summary, once (loadTraces guards): turn labels and the
  // trace/context lenses join to its spans; payloads stay lazy — invariant 22.
  useEffect(() => {
    if (activeSession) loadTraces(activeSession);
  }, [activeSession, loadTraces]);

  // The view's Retry after a failed first load.
  const handleRetryLoad = useCallback(() => {
    if (activeSession) loadSession(activeSession).catch(() => undefined);
  }, [activeSession, loadSession]);
  // The Tasks lens's Retry after its list failed to load.
  const handleRetryTasks = useCallback(() => {
    if (activeSession) loadTasks(activeSession);
  }, [activeSession, loadTasks]);
  const handleRetryTraces = useCallback(() => {
    if (activeSession) loadTraces(activeSession);
  }, [activeSession, loadTraces]);

  // reloadTimeline re-reads a session's history after a server-side change no
  // local patch expresses: a branch move, a compaction, a note the server wrote.
  const reloadTimeline = useCallback(async (sid: string) => {
    forgetLoaded(sid);
    await loadSession(sid).catch(() => toast.error('Could not reload the session'));
  }, [forgetLoaded, loadSession]);

  // The open conversation, or a new one when the composer is empty: the first
  // message or /workflow makes it (invariant 69). Null when the create failed.
  const ensureSession = useCallback(async (agentConfigId?: string): Promise<{ id: string; isNew: boolean } | null> => {
    if (activeSession) return { id: activeSession, isNew: false };
    try {
      const sess = await api.sessions.create(agentConfigId ? { agent_config_id: agentConfigId } : {}) as { id: string };
      invalidate(SESSION_LISTS);
      return { id: sess.id, isNew: true };
    } catch {
      toast.error('Could not start a new session');
      return null;
    }
  }, [activeSession]);

  // Keep New and its draft visible until the socket or workflow accepts the send.
  const openCreatedSession = useCallback((id: string, agent: string, workspace?: string) => {
    drafts.adoptNewSessionPrefs(id, agent, workspace);
    if (activeSessionRef.current) return;
    sessionList.current?.reveal('chat');
    setActiveSession(id);
    setActivePanel(null);
  }, [drafts]);

  // The /workflow command: the name, then the brief; the reload brings in the
  // started note the server writes.
  const runWorkflowCommand = useCallback(async (rest: string, agentConfigId: string, workspaceId?: string) => {
    const token = getToken();
    const spec = rest.trim();
    if (!spec) {
      toast.error('Which workflow? /workflow <name> <brief>');
      return false;
    }
    let workflows: { id: string; name: string }[];
    try {
      workflows = await api.workflows.list() as { id: string; name: string }[];
    } catch (e) {
      toast.error((e as Error).message || 'Could not list workflows');
      return false;
    }
    // The name may hold spaces, so it is matched against the list — the
    // longest name the text starts with — and what follows it is the brief.
    const lower = spec.toLowerCase();
    const wf = workflows
      .filter(w => lower === w.name.toLowerCase() || lower.startsWith(w.name.toLowerCase() + ' '))
      .sort((a, b) => b.name.length - a.name.length)[0];
    if (!wf) {
      toast.error(workflows.length
        ? `No workflow named "${spec.split(/\s+/)[0]}". Available: ${workflows.map(w => w.name).join(', ')}`
        : narrowRef.current ? 'No workflows yet. Tap your avatar and choose Workflows to add one.'
        : 'No workflows yet — the Workflows hub in the sidebar is where to add one');
      return false;
    }
    if (!token || token !== getToken()) return false;
    const brief = spec.slice(wf.name.length).trim();
    const session = await ensureSession(agentConfigId);
    if (!session || token !== getToken()) return false;
    const sid = session.id;
    try {
      // The composer's workspace rides along as on a message: it binds an unbound
      // session before the start — invariant 27.
      const body: { session_id: string; input: string; workspace_id?: string } = { session_id: sid, input: brief };
      if (workspaceId) body.workspace_id = workspaceId;
      await api.workflows.run(wf.id, body);
      if (session.isNew) openCreatedSession(sid, agentConfigId, workspaceId);
      toast.success(`Started "${wf.name}" in the background — the result comes back here`);
      // Not visible from here: with no workspace, bound or picked, the workflow
      // has no file or command tools.
      const bound = (sessionMeta && sessionMeta.id === sid ? !!sessionMeta.workspaceId : false) || !!workspaceId;
      if (!bound) toast.info('This session has no workspace — the workflow has no file or command tools');
      void reloadTimeline(sid);
      return true;
    } catch (e) {
      toast.error((e as Error).message || 'Could not start the workflow');
      return false;
    }
  }, [ensureSession, openCreatedSession, sessionMeta, reloadTimeline]);

  const handleSend = useCallback(async (input: string, agentConfigId: string, workspaceId?: string, attachments?: AttachmentMeta[]) => {
    if (!wsRef.current?.isConnected()) {
      toast.error('Connection lost, reconnecting — message not sent');
      return false;
    }
    // `/workflow <name> <brief>` starts a workflow into this conversation
    // instead of a turn — the composer's way to what the hub's Run… does.
    if (WORKFLOW_COMMAND.test(input)) {
      return runWorkflowCommand(input.replace(WORKFLOW_COMMAND, ''), agentConfigId, workspaceId);
    }
    const payload: Record<string, unknown> = { session_id: activeSession || PLACEHOLDER_SESSION_ID, input, agent_config_id: agentConfigId };
    if (attachments?.length) payload.attachment_ids = attachments.map(a => a.id);
    if (workspaceId) payload.workspace_id = workspaceId;
    // Over the server's frame limit the socket would be closed (1009), with
    // no run.error to say why — measured before a conversation is made for it.
    if (frameTooLarge(EV.runCreate, payload)) {
      toast.error('Message is too large');
      return false;
    }
    // No active session: the first message makes one (invariant 69). It has no
    // history, so it is marked loaded, or the load-session effect would drop
    // the bubble.
    const session = await ensureSession(agentConfigId);
    if (!session) return false;
    const { id: sid, isNew } = session;
    payload.session_id = sid;
    const clientMsgId = nextClientMsgId();
    updateSS(sid, s => ({ ...s, messages: [...s.messages, { role: 'user', content: input, clientMsgId, attachments }], ...(isNew ? { loaded: true } : {}) }));
    if (!wsRef.current?.send(EV.runCreate, payload)) {
      // The socket dropped between the isConnected() check and the send: roll
      // back the optimistic bubble so it isn't left stranded with no run.
      updateSS(sid, s => ({ ...s, messages: s.messages.filter(m => !(m.role === 'user' && m.clientMsgId === clientMsgId)) }));
      toast.error('Connection lost, reconnecting — message not sent');
      return false;
    }
    if (isNew) openCreatedSession(sid, agentConfigId, workspaceId);
    return true;
  }, [activeSession, updateSS, wsRef, runWorkflowCommand, ensureSession, openCreatedSession]);

  // Unlike an ordinary send, an IM send has no optimistic bubble. Keep the
  // draft until the server confirms that *this* local turn has started.
  const handleLocalSend = useCallback(async (input: string) => {
    const sid = activeSession;
    if (!sid || (imKind !== 'thread' && imKind !== 'derived')) return false;
    if (WORKFLOW_COMMAND.test(input)) {
      toast.info('Manual workflow runs are unavailable in Slack conversations');
      return false;
    }
    if (!input.trim()) return false;
    const waiting = ownPending?.id === sid && ownPending.pending;
    const abandon = waiting ? ownPending.runId : undefined;
    if (waiting && !abandon) {
      toast.info('Refresh the conversation before replacing the pending run');
      return false;
    }
    const payload = { session_id: sid, input, intent: 'local', input_id: newInputId(), abandon_run_id: abandon };
    if (frameTooLarge(EV.runCreate, payload)) {
      toast.error('Message is too large');
      return false;
    }
    if (abandon && !await confirm({
      title: 'Abandon the pending run?',
      content: 'Run ' + abandon + ' will stop. Its pending tool calls will be discarded and it cannot finish its reply. Your new reply will appear only in the workbench.',
      confirmButtonContent: 'Abandon and send locally', confirmButtonType: 'danger',
    })) return false;
    if (activeSessionRef.current !== sid) return false;
    return sendLocal(payload);
  }, [activeSession, imKind, ownPending, confirm, sendLocal]);

  // handleInject queues a message on the live run — a steer read at its next
  // step, or a follow-up taken when it finishes; what could not be queued goes
  // back to the box.
  const handleInject = useCallback((text: string, queue: InjectQueue, target?: IMTarget): boolean => {
    const sid = activeSession;
    const runId = sid ? ssRef.current[sid]?.liveRunId : null;
    if (!sid || !runId || !mayInject(runId, queue, !!imKind, target)) {
      toast.info('The run changed — your message is still in the box');
      return false;
    }
    const item = { clientMsgId: target ? newInputId() : nextClientMsgId(), runId, text, queue };
    queueInput(sid, item);
    api.runs.inject(runId, { queue, input: text, ...(target && { intent: target.intent, input_id: item.clientMsgId }) }).catch((e: Error & { status?: number }) => {
      // Only what is still queued comes back here: the run's end returns the rest.
      if (!dropQueued(sid, item.clientMsgId)) return;
      putBackInComposer(drafts, sid, text);
      toast.error(e?.status === 409 ? `Not queued — ${e.message}` : 'Could not queue the message — it is back in the box');
    });
    return true;
  }, [activeSession, imKind, queueInput, dropQueued, drafts]);

  // handleCancel reports whether the stop was SENT: no live run, or a socket
  // that is down, is a stop that did not happen.
  const handleCancel = useCallback((graceful?: boolean): boolean => {
    if (!wsRef.current || !activeSession) return false;
    const runId = sessionRunRef.current[activeSession];
    if (!runId) return false;
    return wsRef.current.send(EV.runCancel, { run_id: runId, mode: graceful ? 'graceful' : '' });
  }, [activeSession, wsRef, sessionRunRef]);

  const updateToolCall = useCallback((toolCallId: string, patch: ToolCallPatch, decision: ApprovalIdentity) => {
    if (!activeSession) return;
    updateSS(activeSession, s => {
      const patched = patchToolCall(s.messages, toolCallId, patch, decision.run_id, decision.approval_id);
      if (patched) return { ...s, messages: patched };
      if (!s.taskView) return s;
      const messages = patchToolCall(s.taskView.messages, toolCallId, patch, decision.run_id, decision.approval_id);
      return messages ? { ...s, taskView: { ...s.taskView, messages } } : s;
    });
  }, [activeSession, updateSS]);

  const handleApprove = useCallback((toolCallId: string, scope?: string, decision?: ApprovalIdentity) => {
    if (!wsRef.current) return;
    if (!decision) {
      toast.error('Missing approval details — refresh before deciding');
      return;
    }
    updateToolCall(toolCallId, { status: 'approved' }, decision);
    if (!wsRef.current.send(EV.toolApprove, { tool_call_id: toolCallId, scope: imKind ? 'once' : scope, ...decision })) {
      // The socket is down: undo the optimistic status so the card stays
      // actionable — a silently dropped approval would strand the paused run.
      updateToolCall(toolCallId, { status: null }, decision);
      toast.error('Not connected — approval not sent, try again');
    }
  }, [updateToolCall, wsRef, imKind]);

  // One decision for a whole pause: the cards show approved at once; a
  // refusal puts them back, since the pause is still there to answer.
  const handleApproveAll = useCallback<ChatViewActions['onApproveAll']>(async (sid, batch) => {
    if (imKind || sid !== activeSessionRef.current) return;
    const mark = (status: 'approved' | null) => updateSS(sid, s => {
      const messages = patchApprovalBatch(s.messages, batch, status);
      return messages === s.messages ? s : { ...s, messages };
    });
    mark('approved');
    try {
      await api.sessions.approveAll(sid, batch);
    } catch (e) {
      mark(null);
      const err = e as Error & { status?: number };
      toast.error(err.status === 409 ? 'Approval changed — refresh and review the pending calls' : err.message || 'Could not approve the pending calls');
    }
  }, [imKind, updateSS]);

  const handleReject = useCallback((toolCallId: string, reason?: string, decision?: ApprovalIdentity) => {
    if (!wsRef.current) return;
    if (!decision) {
      toast.error('Missing approval details — refresh before deciding');
      return;
    }
    updateToolCall(toolCallId, { status: 'rejected' }, decision);
    if (!wsRef.current.send(EV.toolReject, { tool_call_id: toolCallId, reason: reason || undefined, ...decision })) {
      updateToolCall(toolCallId, { status: null }, decision);
      toast.error('Not connected — rejection not sent, try again');
    }
  }, [updateToolCall, wsRef]);

  const handleDeleteSession = useCallback((deletedId: string) => {
    deleteSession(deletedId);
    drafts.clearSessionPrefs(deletedId);
    // The conversation kept beside the hub may be the one deleted: the
    // sidebar only clears the SELECTED one, and the hub shows none as such.
    setActiveSession(prev => (prev === deletedId ? null : prev));
    setSS(prev => {
      if (!prev[deletedId]) return prev;
      const next = { ...prev };
      delete next[deletedId];
      return next;
    });
    // The announced-binding record dies with the session.
    delete announcedBindings.current[deletedId];
    // The deleted session may have carried the last reference to a workspace —
    // the pickers re-aggregate.
    invalidate('workspaces');
  }, [deleteSession, drafts]);

  // The Sessions admin panel deleting or reassigning a conversation away: the
  // same cleanup as the sidebar's delete.
  useEffect(() => {
    const handler = (e: Event) => handleDeleteSession((e as CustomEvent<string>).detail);
    window.addEventListener(SESSION_REMOVED, handler);
    return () => window.removeEventListener(SESSION_REMOVED, handler);
  }, [handleDeleteSession]);

  // A rename from the sidebar: the open conversation's title follows at once
  // (the server announces no rename over the socket).
  const handleRenamed = useCallback((id: string, name: string) => {
    setSessionMeta(prev => (prev && prev.id === id ? { ...prev, name } : prev));
  }, []);

  const handleFork = useCallback(async (messageId: string | number) => {
    if (!activeSession || (imKind && imKind !== 'thread' && imKind !== 'derived')) return;
    if (imKind && !await confirm(IM_FORK)) return;
    try {
      const forked = await api.sessions.fork(activeSession, String(messageId));
      invalidate(SESSION_LISTS);
      sessionList.current?.reveal('chat');
      setActiveSession(forked.id || null);
      setActivePanel(null);
    } catch (e) {
      toast.error((e as Error).message || 'Fork failed');
    }
  }, [activeSession, imKind, confirm]);

  const handleSwitchBranch = useCallback(async (tipEntryId: string) => {
    if (!activeSession) return;
    try {
      await api.sessions.branch(activeSession, tipEntryId);
      await reloadTimeline(activeSession);
    } catch (e) {
      toast.error((e as Error).message || 'Could not switch attempt');
    }
  }, [activeSession, reloadTimeline]);

  // The Context panel's "Compact now": one forced pass, then a timeline reload
  // (the fold appends a checkpoint no local patch expresses — invariant 24).
  // Toasts carry the outcome, a 409's or 400's message included.
  const handleCompact = useCallback(async () => {
    if (!activeSession) return;
    try {
      const res = await api.sessions.compact(activeSession) as { compacted?: boolean; before_items?: number; after_items?: number };
      if (res.compacted) {
        toast.success(`Compacted ${res.before_items} items into ${res.after_items}`);
        await reloadTimeline(activeSession);
      } else {
        toast.info('Nothing to fold — the kept window already covers the history');
      }
    } catch (e) {
      toast.error((e as Error).message || 'Compaction failed');
    }
  }, [activeSession, reloadTimeline]);

  // Regenerating branches back to the user's message and runs again IN PLACE:
  // the attempts live in one session, switchable.
  const handleRegenerate = useCallback(async (userEntryId: string, userContent: string, agentConfigId: string, workspaceId?: string) => {
    if (!activeSession || !wsRef.current) return;
    // Probe before switching: a regen that branches the session and then fails
    // to send would strand the user on a branch with no assistant reply.
    if (!wsRef.current.isConnected()) {
      toast.error('Connection lost, reconnecting — message not sent');
      return;
    }
    try {
      const { previous_leaf } = await api.sessions.branch(activeSession, userEntryId);
      await reloadTimeline(activeSession);
      // The Inspector stays open: an in-place regen keeps its lens valid. Empty
      // input makes the run answer the branch just switched to, adding no user message.
      const payload: Record<string, unknown> = { session_id: activeSession, input: '', agent_config_id: agentConfigId };
      // A regen can be an unbound session's first workspace-carrying run — invariant 27.
      if (workspaceId) payload.workspace_id = workspaceId;
      if (!wsRef.current.send(EV.runCreate, payload)) {
        // The socket dropped between the probe and the send: roll the branch
        // back to where it was so the person keeps the attempt they had.
        try {
          await api.sessions.branch(activeSession, previous_leaf);
          await reloadTimeline(activeSession);
          toast.error('Connection lost, reconnecting — regenerate not started');
        } catch {
          toast.error('Connection lost, reconnecting — the previous attempt is in the attempt switcher');
        }
      }
    } catch (e) {
      toast.error((e as Error).message || 'Regenerate failed');
    }
  }, [activeSession, wsRef, reloadTimeline]);

  // A trace row opening its payload: fetched into the active session's state
  // (the panel showing it), from the session whose rows hold the span.
  const handleLoadSpan = useCallback((spanSessionId: string, runId: string, spanId: string): Promise<void> => {
    if (!activeSession) return Promise.resolve();
    return loadSpanPayload(activeSession, spanSessionId, runId, spanId);
  }, [activeSession, loadSpanPayload]);

  // A menu's onSelect hands over an event, which must not become a tab name;
  // narrow is read through a ref so the callback keeps its identity.
  const handleOpenSettings = useCallback((tab?: string) => {
    setSettingsTab(typeof tab === 'string' ? tab : undefined);
    setSettingsOrigin('control');
    if (narrowRef.current) setSidebarOpen(false);
  }, [setSettingsTab]);

  // One object of callbacks, rebuilt only when one of them is; the memo'd
  // view compares it by reference.
  const chatActions = useMemo<ChatViewActions>(() => ({
    onSend: handleSend, onLocalSend: handleLocalSend, onCancel: handleCancel, onApprove: handleApprove, onApproveAll: handleApproveAll, onReject: handleReject, onInject: handleInject, onFork: handleFork,
    onSwitchBranch: handleSwitchBranch, onCompact: handleCompact, onRegenerate: handleRegenerate,
    onWatchTask: watchTask, onUnwatchTask: unwatchTask, onPatchTask: patchTask, onLoadSpan: handleLoadSpan,
    onPanelChange: setActivePanel, onTerminalOpen: handleTerminalOpen, onSettingsOpen: handleOpenSettings, onRetryLoad: handleRetryLoad, onRetryTasks: handleRetryTasks,
    onRetryTraces: handleRetryTraces,
  }), [handleSend, handleLocalSend, handleCancel, handleApprove, handleApproveAll, handleReject, handleInject, handleFork, handleSwitchBranch, handleCompact,
    handleRegenerate, watchTask, unwatchTask, patchTask, handleLoadSpan, handleTerminalOpen, handleOpenSettings, handleRetryLoad, handleRetryTasks, handleRetryTraces]);

  // A signature that moves with any workflow execution in any session (every
  // connection hears every task.updated), for the hub's Runs view to refetch on.
  const tasksSig = useMemo(() => {
    const sig: string[] = [];
    for (const state of Object.values(ss)) {
      for (const t of Object.values(state.tasks)) {
        if (t.kind !== TASK_KIND_WORKFLOW) continue;
        // What the Runs table shows — not updatedAt, which every tool call
        // of a step moves.
        sig.push(t.taskId + ':' + t.status + ':' + (t.attempt ?? '') + ':' + (t.state?.step_id || '') + ':' + (t.state?.step_runs?.length || 0));
      }
    }
    return sig.join('|');
  }, [ss]);

  // Stable reference so MemoizedChatView's shallow compare isn't defeated by a
  // fresh object literal every render.
  const sessionBinding = useMemo(() =>
    sessionMeta && sessionMeta.id === activeSession && sessionMeta.workspaceId
      ? { workspaceId: sessionMeta.workspaceId }
      : null,
  [sessionMeta, activeSession]);

  const focusComposer = useCallback(() => {
    setTimeout(() => {
      const el = document.querySelector('.chat-input-box textarea') as HTMLTextAreaElement | null;
      if (el) el.focus();
    }, 0);
  }, []);

  const handleSelectSession = useCallback((id: string | null, reveal?: 'chat' | 'im', pick?: DraftPick) => navigate(null, () => {
    if (pick) setPendingPick(pick);
    if (id) remember(userId, 'session', id);
    if (reveal) sessionList.current?.reveal(reveal);
    setActiveSession(id);
    setActivePanel(null);
    setHubTab(null);
    if (narrow) setSidebarOpen(false);
    if (!id && reveal === 'chat') focusComposer();
  }), [narrow, navigate, focusComposer, userId]);

  // New, from the sidebar or the rail: an empty composer and no conversation
  // yet — the first message makes one (handleSend) — invariant 69.
  const handleNewSession = useCallback(() => {
    handleSelectSession(null, 'chat');
  }, [handleSelectSession]);

  // A run in the hub opens its session with the execution's detail in the Inspector.
  const handleOpenRun = useCallback((sessionId: string, taskId: string) => navigate(null, () => {
    setActiveSession(sessionId);
    setActivePanel({ kind: 'task', taskId });
    setHubTab(null);
  }), [navigate]);

  const currentSS = ss[activeSession!] || DEFAULT_SS;
  const taskAttention = useMemo(() => Object.values(currentSS.tasks).filter(t =>
    t.status === 'input_required' || reportedWorkflowFailure(t)
  ).length, [currentSS.tasks]);
  const sessionName = sessionMeta?.id === activeSession ? sessionMeta.name : '';
  const mobileTitle = hubTab ? (isIMTab(hubTab) ? 'IM' : 'Workflows') : (activeSession ? sessionName : 'New session');

  const targetSession = !imKind && sessionMeta?.id === activeSession ? activeSession : null;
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
      activeId={hubTab ? null : activeSession}
      onSelect={handleSelectSession}
      onDelete={handleDeleteSession}
      onRenamed={handleRenamed}
      onNew={handleNewSession}
      statuses={sessionStatuses}
    />
  );

  const main = isIMTab(hubTab) ? (
    <UnsavedContext value={hubEdits}>
      <React.Suspense fallback={null}><IMHub tab={hubTab} onTabChange={selectTab} openSession={id => handleSelectSession(id, 'im')} /></React.Suspense>
    </UnsavedContext>
  ) : hubTab ? (
    <UnsavedContext value={hubEdits}>
      <WorkflowsHub tab={hubTab} onTabChange={selectTab} sessionId={targetSession} tasksSig={tasksSig} onOpenRun={handleOpenRun} />
    </UnsavedContext>
  ) : (
    <MemoizedChatView
      drafts={drafts} pendingPick={pendingPick} onPickApplied={pickApplied}
      sessionId={activeSession}
      personalSession={sessionMeta?.id === activeSession && !sessionMeta.hidden && !imKind}
      imKind={imKind}
      imSource={sessionMeta?.id === activeSession ? sessionMeta.imSource : undefined}
      derivedFrom={sessionMeta?.id === activeSession ? sessionMeta.derivedFrom : undefined}
      approvalExpires={ownPending?.id === activeSession ? ownPending?.expiresAt : undefined}
      sessionName={narrow ? '' : sessionName}
      sessionAgentId={sessionMeta && sessionMeta.id === activeSession ? sessionMeta.agentConfigId : undefined}
      sessionBinding={sessionBinding}
      ownPending={!!ownPending && ownPending.id === activeSession && ownPending.pending}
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
        {view === 'search' && <CommandPalette userId={userId} settings={[...SETTINGS_TABS, ...(adminTabs || [])]}
          admin={isAdmin} close={() => setView(null)} choose={chooseCommand} />}
        {view === 'help' && <ShortcutHelp close={() => setView(null)} />}
        {runTarget && <UnsavedContext value={hubEdits}>
          <RunDialog workflow={runTarget} sessionId={targetSession} onClose={() => setRunTarget(null)} />
        </UnsavedContext>}
        {/* The sidebar relists on close: the admin panels delete and reassign
            conversations. */}
        {settingsOpen && (
          <PanelDialog title="Settings" tabs={SETTINGS_TABS} adminTabs={adminTabs} search={panelSearch} readOnly={!isAdmin} activeTab={settingsTab}
            focusPanelOnOpen={settingsOrigin === 'url'} onTabChange={setSettingsTab} onClose={closeSettings} />
        )}
        {/* Lost-connection pill: the socket announces a drop here, not only at
            the moment a send fails. */}
        {!connected && <div className="conn-indicator" role="status">Reconnecting…</div>}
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

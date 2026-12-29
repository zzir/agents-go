import { useRunnableAgents } from '@/lib/useRunnableAgents';
import './chat.css';
import { useState, useEffect, useCallback, useMemo, useRef, type MouseEvent, type ReactNode } from 'react';
import { ActionMenu, ActionList, Button, Link } from '@primer/react';
import { Blankslate } from '@primer/react/experimental';
import { api } from '@/lib/api';
import { CHECK_ICON } from '@/lib/markdownShared';
import { rowKeys, type TimelineEntry } from '@/lib/timeline';
import { labelRuns } from '@/lib/runLabels';
import { turnSpeed, loadSpeedPref, saveSpeedPref } from '@/lib/turnSpeed';
import { queuedInputMarkers } from '@/lib/queuedInputs';
import { useScrollToBottom, useCopy } from '@/lib/hooks';
import type { DraftPick } from '@/features/commands/commands';
import type { Drafts, WorkflowPick } from '@/lib/drafts';
import { composerWorkspaceRows, composerSandboxView, workspaceLabel, type SessionBinding } from '@/lib/binding';
import { useSandboxes, useWorkspaces } from '@/lib/useWorkspaces';
import { parseTaskNotification, TASK_KIND_WORKFLOW, type InjectQueue, type TaskStatus } from '@/lib/protocol';
import type { SessionState } from '@/lib/useSessionState';
import type { TaskState } from '@/lib/taskEvents';
import { ChatSessionProvider, useDerivedChatTasks, type ChatSessionState, type ChatActions } from '@/features/chat/ChatSessionContext';
import { BackgroundListPanel, BackgroundDetailPanel, BackgroundMissingPanel } from '@/features/chat/BackgroundPanel';
import { InlineMeta } from '@/components/InlineMeta';
import { AgentAvatar } from '@/components/AgentAvatar';
import { ScopeHint, collidingNames } from '@/components/AgentPicker';
import { Loading } from '@/components/Loading';
import { LoadError } from '@/components/LoadError';
import { SystemMessage } from '@/features/chat/SystemMessage';
import { TurnBlock } from '@/features/chat/TurnBlock';
import { UserMessage } from '@/features/chat/UserMessage';
import { WorkflowStartedChip } from '@/features/chat/WorkflowStartedChip';
import { CompactionCard } from '@/features/chat/CompactionCard';
import { Greeting } from '@/features/chat/Greeting';
import { FirstMileCard, composerGate } from '@/features/chat/FirstMile';
import { ChatToc } from '@/features/chat/ChatToc';
import { DerivedSource, IMReplyNotice, IMSession, useIMHistory } from '@/features/im/IMSession';
import { imMessages } from '@/lib/imMessages';
import { imTarget, slackPlace, type IMSessionSource, type IMTarget } from '@/lib/im';
import { MessageInput } from '@/features/chat/MessageInput';
import type { AttachmentMeta } from '@/lib/attachments';
import { WorkflowStrip } from '@/features/chat/WorkflowStrip';
import { ComposerDock } from '@/features/chat/ComposerDock';
import { latestChecklist } from '@/lib/checklist';
import { TraceDrawer, TraceRunPanel, TraceRunMissingPanel, type TraceGroupView } from '@/features/chat/TracePanel';
import { groupTraceRuns, lastGenerationSpan } from '@/lib/traceGroups';
import { ContextPanel } from '@/features/chat/ContextPanel';
import { ChatTopBar } from '@/features/chat/ChatTopBar';
import { useInspectorNavigation } from './useInspectorNavigation';
import { NewWorkspaceDialog, useWorkspaceMenu } from '@/features/chat/WorkspaceControls';
import { FileDirectoryIcon } from '@primer/octicons-react';
import { toast } from '@/lib/toast';

// `run` is the detail lens over ONE exchange's trace — runId is any run of it,
// resolved to the exchange's root. `task` is the detail lens over ONE piece of
// background work — taskId is a task id or a workflow-execution id, whichever
// the list row was.
export type InspectorPanel = null | { kind: 'trace' } | { kind: 'run'; runId: string } | { kind: 'tasks' } | { kind: 'task'; taskId: string } | { kind: 'context' };

interface AgentConfig {
  id: string;
  name: string;
  avatar?: string;
  scope?: string;
  // The behavior group, read for the Vision flag (image input gate).
  behavior?: { vision?: boolean };
}

// Restartable jump-target flash, shared by trace reverse-navigation and the
// TOC rail.
function flashMessage(el: Element) {
  el.classList.remove('msg-jump-flash');
  // Restart the animation even when jumping to the same message twice.
  void (el as HTMLElement).offsetWidth;
  el.classList.add('msg-jump-flash');
  window.setTimeout(() => el.classList.remove('msg-jump-flash'), 1800);
}

// What the composer says while the session's own run waits on a decision: a
// new message wins over the pause (invariant 19), and that should not surprise.
const PENDING_HINT = 'Sending skips the pending call.';

// ChatViewActions is what the view can ask the app to do. Every member is a
// stable callback, so the object is memoized once and the memo'd view holds.
export interface ChatViewActions {
  onLocalSend: (text: string) => Promise<boolean>;
  onSend: (text: string, agentConfigId: string, workspaceId?: string, attachments?: AttachmentMeta[], workflow?: WorkflowPick) => Promise<boolean>;
  onCancel: (graceful?: boolean) => boolean;
  onApprove: NonNullable<ChatActions['approve']>;
  // Approves every listed pending call of the session's pause at once.
  onApproveAll: NonNullable<ChatActions['approveAll']>;
  onReject: NonNullable<ChatActions['reject']>;
  // Queues a message on the session's live run: a steer, or a follow-up.
  // False when there was no run to queue on: the text stays in the box.
  onInject: (text: string, queue: InjectQueue, target?: IMTarget) => boolean;
  onFork: (id: string) => void;
  // Switches the session's active branch to another attempt.
  onSwitchBranch: (tipEntryId: string) => void;
  // Forces one compaction pass now (the Context panel's button); resolves
  // after the timeline reload that follows a fold.
  onCompact: () => Promise<void>;
  onRegenerate: (userEntryId: string, userContent: string, agentConfigId: string, workspaceId?: string) => void;
  onWatchTask: (sid: string, taskId: string, childSessionId: string) => void;
  onUnwatchTask: (sid: string) => void;
  // Applies a server-confirmed task state change (the stop API response) —
  // the fallback when no hub broadcast will come (paused task after restart).
  onPatchTask: (sid: string, taskId: string, patch: Partial<TaskState>) => void;
  // Loads one trace span's payload (left out of the listing) into the panel
  // showing it, from the session whose stored rows hold the span.
  onLoadSpan: (spanSessionId: string, runId: string, spanId: string) => Promise<void>;
  // Opens the Settings dialog, optionally on a named tab (e.g. 'agents').
  onSettingsOpen: (tab?: string, source?: 'setup') => void;
  // Fetches the session's history again after a failed first load.
  onRetryLoad: () => void;
  // Fetches the session's task list again after it failed to load.
  onRetryTasks: () => void;
  onLoadTraces: (mode: 'older' | 'all' | 'latest') => void;
  onLoadEarlier: () => void;
  onPanelChange: (panel: InspectorPanel) => void;
  // Opens the global terminal panel (open-only; it closes on the panel itself)
  // with the bound session's workspace, so a fresh panel starts a terminal in the
  // runs' container.
  onTerminalOpen: (workspace?: { workspaceId: string; workspaceName?: string; targetName?: string }) => void;
}

interface ChatViewProps {
  drafts: Drafts;
  pendingPick?: DraftPick | null;
  onPickApplied?: () => void;
  sessionId: string | null;
  personalSession: boolean;
  // The session's display name for the top bar ('' until known).
  sessionName?: string;
  // The session's server-side agent binding: `undefined` while not loaded (the
  // composer waits for it before the first agent when no local draft exists),
  // '' when none bound.
  sessionAgentId?: string;
  imKind?: string;
  imSource?: IMSessionSource;
  derivedFrom?: string;
  approvalExpires?: string;
  // The session's workspace binding, or null while unbound — invariant 27.
  sessionBinding?: SessionBinding | null;
  // The session's OWN run waits on a decision (the server's word): a message
  // sent now abandons that pause, and the composer says so.
  ownPending?: boolean;
  // The session as the socket layer keeps it: timeline, stream, live run,
  // tasks. One reference per session, replaced on change.
  state: SessionState;
  panel: InspectorPanel;
  taskAttention: number;
  actions: ChatViewActions;
}

export function ChatView({
  drafts, pendingPick, onPickApplied, sessionId, personalSession, sessionName, sessionAgentId, imKind, imSource, derivedFrom, approvalExpires, sessionBinding, ownPending, state, panel, taskAttention, actions,
}: ChatViewProps) {
  // The rendered timeline drops the entries no longer on the active branch;
  // the trace panel still lists their runs, so it reads the raw entries.
  const messages = state.messages;
  const {
    entries, loaded, loadError, branchPending, streaming, reasoning, running, compacting, diagnostics, traceRuns,
    liveRunId, tracesLoaded, tracesError, traceBefore, before, loadingEarlier, earlierError, tasks, tasksLoaded, tasksError, taskView, queued,
  } = state;
  const {
    onSend, onCancel, onApprove, onApproveAll, onReject, onInject, onFork, onSwitchBranch, onCompact, onRegenerate,
    onWatchTask, onUnwatchTask, onPatchTask, onLoadSpan, onPanelChange, onTerminalOpen, onSettingsOpen, onRetryTasks, onLoadTraces, onLoadEarlier,
  } = actions;
  const { chat, remember } = useInspectorNavigation(sessionId, loaded || messages.length > 0 ? panel : null);
  const im = !!imKind;
  const detached = imKind === 'detached';
  const scheduled = imKind === 'schedule';
  const restricted = im && imKind !== 'thread' && imKind !== 'derived';
  const imData = useIMHistory(im && !detached ? sessionId : null);
  const live = running && liveRunId === state.liveIM?.id ? state.liveIM : undefined;
  const imView = useMemo(() => im ? imMessages(imData.history, live, imData.accounts, imData.emoji) : undefined,
    [im, imData.history, live, imData.accounts, imData.emoji]);
  const outcomes = useMemo(() => imView?.outcomes(messages), [imView, messages]);
  const target = useMemo(() => im && running ? imTarget(liveRunId, state.liveIM, imData.history) : undefined,
    [im, running, liveRunId, state.liveIM, imData.history]);
  const { loadSessionAgent, saveSessionAgent, loadLastAgent, saveLastAgent, loadSessionWorkspace, saveSessionWorkspace } = drafts;
  const [draftAgentId, setAgentConfigIdState] = useState(() => loadSessionAgent(sessionId || ''));
  const agentConfigId = im ? sessionAgentId || '' : draftAgentId;
  const [workspaceId, setWorkspaceIdState] = useState(() => loadSessionWorkspace(sessionId || ''));
  // The "New workspace…" dialog, seeded with the machine to offer first.
  const [newWorkspace, setNewWorkspace] = useState<{ sandboxId: string } | null>(null);

  useEffect(() => {
    setAgentConfigIdState(loadSessionAgent(sessionId || ''));
    setWorkspaceIdState(loadSessionWorkspace(sessionId || ''));
  }, [sessionId, loadSessionAgent, loadSessionWorkspace]);

  const setAgentConfigId = useCallback((id: string) => {
    setAgentConfigIdState(id);
    saveSessionAgent(sessionId || '', id);
  }, [sessionId, saveSessionAgent]);
  // A user's explicit pick (not the auto-resolve below) is what a new chat
  // reopens on. Kept separate so merely opening old sessions doesn't move it.
  const pickAgent = useCallback((id: string) => {
    setAgentConfigId(id);
    saveLastAgent(id);
  }, [setAgentConfigId, saveLastAgent]);

  const setWorkspaceId = useCallback((id: string) => {
    setWorkspaceIdState(id);
    saveSessionWorkspace(sessionId || '', id);
  }, [sessionId, saveSessionWorkspace]);

  const [traceActiveRun, setTraceActiveRun] = useState<string | null>(null);
  const { data: agentConfigs, error: agentsError, reload: reloadAgents } = useRunnableAgents<AgentConfig>();
  // Whether the composer can send at all; null agents are a list not yet in
  // hand, never "no agents".
  const gate = composerGate(agentConfigs, agentsError);
  const { data: sandboxDefs } = useSandboxes();
  const { data: workspaces, error: workspacesError, reload: reloadWorkspaces, mutateData: mutateWorkspaces } = useWorkspaces();

  useEffect(() => {
    if (im || !agentConfigs || agentConfigs.length === 0) return;
    if (agentConfigs.some(a => a.id === agentConfigId)) return; // a valid draft wins
    // No local draft (a fork, another device, cleared storage): adopt the
    // session's server-side agent once loaded, and only then the first agent.
    // No session has none to wait for.
    if (sessionId && sessionAgentId === undefined) return;
    if (sessionAgentId && agentConfigs.some(a => a.id === sessionAgentId)) {
      setAgentConfigId(sessionAgentId); // the session's server-side agent
      return;
    }
    // A new, unbound conversation: reopen on the last agent the user picked,
    // then fall back to the first in the list.
    const last = loadLastAgent();
    setAgentConfigId(agentConfigs.some(a => a.id === last) ? last : agentConfigs[0].id);
  }, [im, agentConfigs, agentConfigId, sessionId, sessionAgentId, setAgentConfigId, loadLastAgent]);

  // A persisted workspace may have since been deleted — a send carrying it
  // would be refused, so a now-unknown id drops back to None.
  useEffect(() => {
    if (!workspaceId || !workspaces) return;
    if (!workspaces.some(p => p.id === workspaceId)) setWorkspaceId('');
  }, [workspaces, workspaceId, setWorkspaceId]);

  // The dep changes whenever content ARRIVES (a message, streamed text, a
  // reasoning delta), which tells the hook new content from height that rendered late.
  const { ref: scrollRef, isSticky, scrollToBottom, preservePosition } = useScrollToBottom(
    messages.length + (streaming?.length ?? 0) + (reasoning?.length ?? 0),
    sessionId,
  );
  // Plain element handle alongside the hook's callback ref — the TOC rail
  // needs the scroll container for active-item tracking and jump targets.
  const chatElRef = useRef<HTMLDivElement | null>(null);
  const composedScrollRef = useCallback((node: HTMLDivElement | null) => {
    chatElRef.current = node;
    scrollRef(node);
  }, [scrollRef]);

  const earlier = () => {
    const row = chatElRef.current?.querySelector<HTMLElement>('[data-msg-idx]');
    if (row) preservePosition(row);
    onLoadEarlier();
  };

  // The code-block copy buttons live in rendered markdown, outside React, so
  // the click is caught here and the button's icon flipped by hand.
  const { copy } = useCopy();
  const handleCopyClick = useCallback((e: MouseEvent<HTMLDivElement>) => {
    const expand = (e.target as HTMLElement).closest('.btn-code-expand') as HTMLElement | null;
    if (expand) {
      expand.closest('.code-block-wrapper')?.classList.remove('code-collapsed');
      return;
    }
    const btn = (e.target as HTMLElement).closest('.btn-copy') as HTMLElement | null;
    if (!btn) return;
    // getAttribute returns the decoded value; the renderer escaped it.
    const code = btn.getAttribute('data-code');
    if (!code) return;
    void copy(code).then(ok => {
      if (!ok || btn.classList.contains('copied')) return;
      btn.classList.add('copied');
      const svgContent = btn.innerHTML;
      const label = btn.ariaLabel;
      btn.ariaLabel = 'Copied!';
      btn.innerHTML = CHECK_ICON;
      setTimeout(() => {
        btn.classList.remove('copied');
        btn.ariaLabel = label;
        btn.innerHTML = svgContent;
      }, 1500);
    });
  }, [copy]);

  const selectedWorkspace = workspaces?.find(p => p.id === workspaceId);
  const sandboxName = (id?: string) => sandboxDefs?.find(sb => sb.id === id)?.name || '';
  // The bound pair is what the top-bar menu acts on: a session's container is
  // its binding's, never the composer's current pick.
  const boundWorkspace = sessionBinding?.workspaceId ? workspaces?.find(p => p.id === sessionBinding.workspaceId) || null : null;
  const boundSandbox = sandboxDefs?.find(sb => sb.id === boundWorkspace?.sandbox_id);
  // Capabilities come from the sandbox row the workspace names; Rebuild is
  // withheld until that row declares `rebuild` (a store that IS the compute
  // cannot be rebuilt).
  const { menu: workspaceMenu, dialog: envDialog } = useWorkspaceMenu({
    workspace: boundWorkspace,
    sessionId,
    rebuildable: !!boundWorkspace && !!boundSandbox?.supports?.rebuild,
    hostable: !!boundWorkspace && !!boundSandbox?.supports?.public_host,
    running,
    onWorkspacesChanged: reloadWorkspaces,
  });
  const sandboxView = composerSandboxView(sessionBinding || null, workspaces, sandboxDefs);

  const handleSend = useCallback(async (text: string, attachments?: AttachmentMeta[], workflow?: WorkflowPick) => {
    // No sessionId is fine: sending with no active session starts a new session
    // (app-level onSend auto-creates it). Only an agent is required.
    if (!agentConfigId) return false;
    // Your own send follows the log again, wherever you had scrolled — invariant 18.
    scrollToBottom();
    // Bound: the server uses the binding regardless — send no workspace claim.
    return onSend(text, agentConfigId, sessionBinding ? '' : workspaceId, attachments, workflow);
  }, [agentConfigId, workspaceId, sessionBinding, onSend, scrollToBottom]);

  // A message typed while the run is live is queued on it; like a send, it
  // follows the log again (invariant 18).
  const handleQueue = useCallback((text: string, queue: InjectQueue) => {
    if (!onInject(text, queue, target)) return false;
    scrollToBottom();
    return true;
  }, [onInject, target, scrollToBottom]);
  const handleLocalSend = async (input: string) => {
    const started = await actions.onLocalSend(input);
    if (started) scrollToBottom();
    return started;
  };

  // Image affordances follow the PICKED agent's Vision flag; the server
  // re-checks at run start, so this is presentation, not the gate.
  const allowAttachments = Boolean(agentConfigs?.find(a => a.id === agentConfigId)?.behavior?.vision);


  const handleCancel = useCallback((graceful?: boolean) => {
    if (!onCancel(graceful)) {
      toast.error('Could not send the stop — not connected, or no run to stop');
      return;
    }
    toast.info(graceful ? 'Stopping after the current turn…' : 'Run cancelled');
  }, [onCancel]);

  // A wake run's input is the raw notification text: label it by what it
  // delivers, as the parent's reaction (the task's own trace lives in the
  // Inspector); the task kind picks the word.
  const runLabelFor = useCallback((content: string) => {
    const notif = parseTaskNotification(content);
    if (!notif) return im && !imData.history && !imData.error && !detached ? 'IM message' : content;
    const labels = notif.items.map(it => it.label).filter(Boolean);
    const which = labels.length > 1 ? labels.join(', ') : (labels[0] || notif.taskId || '');
    if (!which) return notif.text.split('\n')[0];
    const workflow = notif.items.length > 0 && notif.items.every(it => it.taskId && tasks?.[it.taskId]?.kind === TASK_KIND_WORKFLOW);
    return (workflow ? 'workflow result: ' : 'task result: ') + which;
  }, [tasks, im, imData.history, imData.error, detached]);

  const { turnRunMap, userRunMap, runLabels, staleRuns } = useMemo(
    () => labelRuns(state.messages, entries, traceRuns, runLabelFor),
    [state.messages, entries, traceRuns, runLabelFor],
  );

  // Wake-up run → the run whose spawn_task started the chain, read off the
  // trace's parent_run_id — invariant 22.
  const traceRunParents = useMemo(() => {
    const parents: Record<string, string> = {};
    for (const [rid, evs] of Object.entries(traceRuns)) {
      for (const ev of evs) {
        if (ev.parent_run_id && ev.parent_run_id !== rid) {
          parents[rid] = ev.parent_run_id;
          break;
        }
      }
    }
    return parents;
  }, [traceRuns]);

  // Each run's output throughput, for the turn footer's duration ↔ speed flip.
  const turnSpeeds = useMemo(() => {
    const speeds: Record<string, string> = {};
    for (const [rid, evs] of Object.entries(traceRuns)) speeds[rid] = turnSpeed(evs);
    return speeds;
  }, [traceRuns]);
  // One flag for every turn, kept by the browser.
  const [showSpeed, setShowSpeed] = useState(loadSpeedPref);
  const toggleSpeed = useCallback(() => {
    const next = !showSpeed;
    saveSpeedPref(next);
    setShowSpeed(next);
  }, [showSpeed]);

  // The Traces lens's entries: a run with its wake-up runs chained under it,
  // each run's events as a segment.
  const { traceGroups, traceRootOf } = useMemo(() => {
    const { groups, rootOf } = groupTraceRuns(Object.keys(traceRuns), traceRunParents);
    const views: TraceGroupView[] = groups.map(g => ({ rootId: g.rootId, segments: g.runIds.map(rid => ({ runId: rid, events: traceRuns[rid] || [] })) }));
    return { traceGroups: views, traceRootOf: rootOf };
  }, [traceRuns, traceRunParents]);

  // A turn's Trace button opens its run's lens, landing on the run's last model call.
  const openTrace = useCallback((runId: string) => {
    onPanelChange({ kind: 'run', runId });
    setTraceActiveRun(runId);
  }, [onPanelChange]);
  // The trace opened from a turn lands on that run's last model call.
  const traceFocusSpan = useMemo(() => traceActiveRun ? lastGenerationSpan(traceRuns[traceActiveRun])?.span_id : undefined, [traceActiveRun, traceRuns]);

  const compact = useCallback(() => { void onCompact(); }, [onCompact]);

  const inspectTask = useCallback((taskId: string) => {
    remember('tasks', taskId);
    onPanelChange({ kind: 'task', taskId });
  }, [onPanelChange, remember]);

  // The task context: the socket's task state (seeded by the durable rows, kept
  // current by task.updated) as the list the strip/panel/top bar read, plus
  // per-call lookups for the cards.
  const chatTasks = useDerivedChatTasks(tasks);
  const backgroundItems = chatTasks.items;
  const inspectedItem = panel?.kind === 'task' ? backgroundItems.find(it => it.id === panel.taskId) : undefined;

  const stopTask = useCallback(async (taskId: string) => {
    try {
      const info = await (api.tasks.stop(taskId) as Promise<{ status?: string }>);
      // Apply the confirmed state directly: after a restart the hub has no
      // record of the run, so no run.cancelled broadcast will arrive.
      if (sessionId && info?.status) {
        onPatchTask(sessionId, taskId, { status: info.status as TaskStatus, pendingCallId: undefined, pendingToolName: undefined });
      }
    } catch (e) {
      toast.error((e as Error).message || 'Stop failed');
    }
  }, [sessionId, onPatchTask]);

  const retryTask = useCallback(async (taskId: string) => {
    try {
      const info = await (api.tasks.retry(taskId) as Promise<{ status?: string; attempt?: number; max_attempts?: number }>);
      // The confirmed state, applied without waiting for the broadcast (as stopTask
      // does): a button left on "failed" invites a second click that will be refused.
      if (sessionId && info?.status) {
        onPatchTask(sessionId, taskId, {
          status: info.status as TaskStatus, attempt: info.attempt,
          maxAttempts: info.max_attempts, summary: undefined, dismissed: false,
        });
      }
    } catch (e) {
      toast.error((e as Error).message || 'Retry failed');
    }
  }, [sessionId, onPatchTask]);

  // Hides a finished bar without giving up the row (the Tasks panel keeps it; a
  // retry un-dismisses server-side). The server broadcasts task.updated; the
  // local patch spares the round trip.
  const dismissTask = useCallback(async (taskId: string) => {
    try {
      await api.tasks.dismiss(taskId);
      if (sessionId) onPatchTask(sessionId, taskId, { dismissed: true });
    } catch (e) {
      toast.error((e as Error).message || 'Dismiss failed');
    }
  }, [sessionId, onPatchTask]);

  // The detail lens is live: tell the socket layer which child session to tail.
  const inspectedChild = inspectedItem?.childSessionId;
  const inspectedId = inspectedItem?.id;
  // A task.updated may be the only event after reconnect. Read the new
  // child snapshot when the persisted pause changes, even on the same task.
  const inspectedApproval = inspectedItem?.pendingDecision?.approval_id;
  useEffect(() => {
    if (!sessionId || !inspectedId || !inspectedChild) return;
    onWatchTask(sessionId, inspectedId, inspectedChild);
    return () => onUnwatchTask(sessionId);
  }, [sessionId, inspectedId, inspectedChild, inspectedApproval, onWatchTask, onUnwatchTask]);

  // Runs the trace panel can offer "jump to message" for: those with an anchor
  // in the RENDERED timeline. A regenerated-away attempt has none, so it gets
  // no button.
  const messageRunIds = useMemo(
    () => new Set([...Object.values(userRunMap), ...Object.values(turnRunMap)]),
    [userRunMap, turnRunMap],
  );

  // Reverse navigation: scroll the chat to the run's user message and flash
  // it, mirroring the message → trace direction of openTrace.
  const jumpToRun = useCallback((runId: string) => {
    const el = document.querySelector(`.chat-messages [data-run-id="${CSS.escape(runId)}"]`);
    if (!el) return;
    if (chat.current?.querySelector('.side-panel-overlay')) onPanelChange(null);
    el.scrollIntoView({ behavior: 'smooth', block: 'center' });
    flashMessage(el);
  }, [chat, onPanelChange]);

  // TOC rail: one entry per user prompt; click scrolls to the message. The upward
  // smooth scroll reads as moved-up intent to the scroll hook, so following pauses.
  const tocItems = useMemo(() =>
    messages.flatMap((m, i) => m.role === 'user' && m.content && !parseTaskNotification(m.content)
      ? [{ idx: i, preview: (imView?.preview(m.runId, m.content) ?? m.content).replace(/\s+/g, ' ').trim().slice(0, 60) }]
      : []),
    [messages, imView]);

  const jumpToMsg = useCallback((idx: number) => {
    const el = chatElRef.current?.querySelector(`[data-msg-idx="${idx}"]`);
    if (!el) return;
    el.scrollIntoView({ behavior: 'smooth', block: 'start' });
    flashMessage(el);
  }, []);

  // Bound sessions claim no workspace (the server uses the binding); unbound ones
  // carry the choice, since a regen can be the first workspace-carrying run.
  const regenWorkspaceId = sessionBinding ? '' : workspaceId;
  const handleRegen = useCallback((messageId: string, content: string) => {
    onRegenerate(messageId, content, agentConfigId, regenWorkspaceId);
  }, [onRegenerate, agentConfigId, regenWorkspaceId]);

  // The session scope every transcript component reads (invariant 38); each value
  // is memoized on its inputs, so a streaming delta re-renders no consumer.
  const agentAvatars = useMemo<Record<string, string>>(() => {
    const m: Record<string, string> = {};
    for (const a of agentConfigs || []) if (a.avatar) m[a.id] = a.avatar;
    return m;
  }, [agentConfigs]);
  const agentNames = useMemo<Record<string, string>>(() => {
    const m: Record<string, string> = {};
    for (const a of agentConfigs || []) m[a.id] = a.name;
    return m;
  }, [agentConfigs]);
  const workspaceBound = !!sessionBinding?.workspaceId;
  const checklist = useMemo(() => latestChecklist(messages), [messages]);
  const traceMarkers = useMemo(() => queuedInputMarkers(messages, imView?.preview), [messages, imView]);
  const session = useMemo<ChatSessionState>(
    () => ({ sessionId, im, running, compacting, diagnostics, agentAvatars, agentNames, tasksError, workspaceBound, checklist }),
    [sessionId, im, running, compacting, agentAvatars, agentNames, diagnostics, tasksError, workspaceBound, checklist],
  );
  const turnActions = useMemo<ChatActions>(() => ({
    approve: detached ? undefined : onApprove, approveAll: im ? undefined : onApproveAll, reject: detached ? undefined : onReject,
    fork: restricted ? undefined : onFork, switchBranch: im ? undefined : onSwitchBranch, regenerate: im ? undefined : handleRegen,
    openTrace, compact: restricted ? undefined : compact, inspectTask, retryTask, stopTask, dismissTask, loadSpan: onLoadSpan, openSettings: onSettingsOpen, retryTasks: onRetryTasks,
  }), [im, detached, restricted, onApprove, onApproveAll, onReject, onFork, onSwitchBranch, handleRegen, openTrace, compact, inspectTask, retryTask, stopTask, dismissTask, onLoadSpan, onSettingsOpen, onRetryTasks]);

  const workflowStrip = <WorkflowStrip onShowFailures={() => {
    onPanelChange({ kind: 'tasks' });
    // Focus the first reported workflow even when Tasks was already open.
    requestAnimationFrame(() => {
      const row = chat.current?.querySelector<HTMLElement>('[data-workflow-failure]');
      row?.focus({ preventScroll: true });
      row?.scrollIntoView({ block: 'nearest' });
    });
  }} />;

  const topBar = (
    <ChatTopBar
      sessionName={sessionName || ''}
      panel={panel}
      attention={taskAttention}
      onPanelChange={onPanelChange}
      terminalEnabled={!!sandboxDefs && sandboxDefs.length > 0}
      // The bound workspace's terminal — the same container the runs use. The
      // menu that offers it renders only once the session is bound.
      onTerminalOpen={boundWorkspace
        ? () => onTerminalOpen({ workspaceId: boundWorkspace.id, workspaceName: boundWorkspace.name, targetName: sandboxName(boundWorkspace.sandbox_id) })
        : undefined}
      binding={sandboxView.bound && sessionBinding
        ? { title: sandboxView.title, workspaceName: workspaces?.find(p => p.id === sessionBinding.workspaceId)?.name || '…' }
        : null}
      workspaceMenu={workspaceMenu}
    />
  );

  // Every branch below renders inside the session scope — the top bar reads it
  // even with no session open. No hooks past this point.
  const scoped = (body: ReactNode) => (
    <ChatSessionProvider session={session} actions={turnActions} tasks={chatTasks}>{body}</ChatSessionProvider>
  );

  // A palette pick targets the unsent draft, even when it is already on screen.
  useEffect(() => {
    if (!pendingPick || sessionId) return;
    if (pendingPick.kind === 'agent') pickAgent(pendingPick.id);
    else setWorkspaceId(pendingPick.id);
    onPickApplied?.();
  }, [pendingPick, sessionId, pickAgent, setWorkspaceId, onPickApplied]);

  const selectedAgent = agentConfigs?.find(a => a.id === agentConfigId);
  const selectedAgentLabel = selectedAgent?.name || 'Agent';
  const agentCollisions = collidingNames(agentConfigs || []);

  // The composer's "+" carries the Workspace submenu until the session binds: the
  // caller's workspaces newest first, then New workspace; picking the checked workspace
  // again clears it. Once bound, the top bar's badge is the binding.
  const workspaceRows = composerWorkspaceRows(workspaces, sandboxDefs);
  const plusItems: ReactNode = !sandboxView.bound && sandboxDefs && sandboxDefs.length > 0 ? (
    <ActionMenu>
      <ActionMenu.Anchor>
        <ActionList.Item>
          <ActionList.LeadingVisual><FileDirectoryIcon /></ActionList.LeadingVisual>
          Workspace
          {selectedWorkspace && <ActionList.Description variant="inline">{selectedWorkspace.name}</ActionList.Description>}
        </ActionList.Item>
      </ActionMenu.Anchor>
      <ActionMenu.Overlay>
        <ActionList selectionVariant="single">
          {/* A failed fetch must not read as an empty account. */}
          {workspacesError ? (
            <ActionList.Item disabled>workspaces failed to load</ActionList.Item>
          ) : workspaceRows.length === 0 ? (
            <ActionList.Item disabled>no workspaces yet</ActionList.Item>
          ) : workspaceRows.map(({ workspace: p, sandboxName: sb }) => (
            <ActionList.Item key={p.id} selected={workspaceId === p.id} onSelect={() => setWorkspaceId(workspaceId === p.id ? '' : p.id)} title={workspaceLabel(p.name, sb)}>
              {p.name}
              <ActionList.Description variant="inline">{sb}</ActionList.Description>
            </ActionList.Item>
          ))}
          <ActionList.Divider />
          <ActionList.Item onSelect={() => setNewWorkspace({ sandboxId: selectedWorkspace?.sandbox_id || sandboxDefs[0].id })}>
            New workspace…
          </ActionList.Item>
        </ActionList>
      </ActionMenu.Overlay>
    </ActionMenu>
  ) : null;

  const inputToolbar: ReactNode = im ? (
    <>
      <AgentAvatar name={selectedAgentLabel} avatar={selectedAgent?.avatar} />
      <InlineMeta className="im-agent"><bdi title={selectedAgentLabel}>{selectedAgentLabel}</bdi><span>Workbench only</span></InlineMeta>
    </>
  ) : (
    <>
      {newWorkspace && sandboxDefs && (
        <NewWorkspaceDialog
          sandboxes={sandboxDefs}
          initialSandboxId={newWorkspace.sandboxId}
          onClose={() => setNewWorkspace(null)}
          onCreated={created => {
            // Seed the cached list before selecting: the stale-id guard above
            // runs against `workspaces` on the next commit, and a fire-and-forget
            // reload would wipe the selection.
            mutateWorkspaces(prev => prev ? [...prev.filter(p => p.id !== created.id), created] : [created]);
            if (created.id) setWorkspaceId(created.id);
            reloadWorkspaces();
            setNewWorkspace(null);
          }}
        />
      )}
      {envDialog}
      <div className="chat-input-agent">
        {agentConfigs && agentConfigs.length > 0 ? (
          <ActionMenu>
            {/* Text-only: at composer size an avatar reads as clutter; the
                dropdown rows carry the avatars. */}
            <ActionMenu.Button size="small" variant="invisible" title={selectedAgentLabel}>
              {selectedAgentLabel}
            </ActionMenu.Button>
            <ActionMenu.Overlay>
              <ActionList selectionVariant="single" className="chat-input-agents">
                {agentConfigs.map(a => (
                  <ActionList.Item key={a.id} selected={agentConfigId === a.id} onSelect={() => pickAgent(a.id)}>
                    <ActionList.LeadingVisual>
                      <AgentAvatar name={a.name} avatar={a.avatar} size={20} />
                    </ActionList.LeadingVisual>
                    {a.name}
                    {agentCollisions.has(a.name) && (
                      <ActionList.TrailingVisual><ScopeHint agent={a} colliding={agentCollisions} /></ActionList.TrailingVisual>
                    )}
                  </ActionList.Item>
                ))}
              </ActionList>
            </ActionMenu.Overlay>
          </ActionMenu>
        ) : gate.state === 'error' ? (
          <span className="chat-input-toolbar-warn">
            Agents could not be loaded — <Link as="button" type="button" onClick={() => reloadAgents()}>retry</Link>
          </span>
        ) : sessionId && gate.state === 'none' ? (
          <span className="chat-input-toolbar-warn">
            No agents — <Link as="button" type="button" onClick={() => onSettingsOpen('agents')}>add one in Settings</Link>
          </span>
        ) : null}
      </div>
      {selectedWorkspace && !sandboxView.bound && (
        <span className="chat-input-workspace" title={workspaceLabel(selectedWorkspace.name, sandboxName(selectedWorkspace.sandbox_id))}>
          <FileDirectoryIcon size={16} />
          <span className="sr-only">Workspace</span>
          <bdi className="list-clip">{selectedWorkspace.name}</bdi>
        </span>
      )}
    </>
  );

  const keys = useMemo(() => rowKeys(messages), [messages]);

  // One transcript row. Extracted from the render so the workflow grouping can
  // wrap a span of them without the map body moving.
  const renderMessage = (m: TimelineEntry, i: number) => {
    if (m.role === 'turn') {
        const isLive = running && i === messages.length - 1;
        // The user message this turn answers — the row object itself, whose
        // identity is stable across deltas, so the memoized block stays put.
        let prompt: Extract<TimelineEntry, { role: 'user' }> | null = null;
        for (let j = i - 1; j >= 0; j--) {
          const prev = messages[j];
          if (prev.role === 'user') { prompt = prev; break; }
        }
        const rid = turnRunMap[i] || (traceBefore ? m.runId : undefined);
        const turnDuration = rid && traceRuns[rid]
          ? traceRuns[rid].find(e => e.duration)?.duration
          : undefined;
        return (
          <TurnBlock
            key={sessionId + '/' + keys[i]}
            parts={m.parts}
            reading={isLive && !isSticky}
            displayText={imView?.reply(m.runId || (isLive ? live?.id : undefined))}
            imOutcome={outcomes?.get(i)}
            streaming={isLive ? streaming : null}
            reasoning={isLive ? reasoning : null}
            isLive={isLive}
            prompt={prompt}
            duration={turnDuration}
            spans={rid ? traceRuns[rid] : undefined}
            speed={rid ? turnSpeeds[rid] : undefined}
            showSpeed={showSpeed}
            onToggleSpeed={toggleSpeed}
            messageId={m.messageId}
            branches={m.branches}
            runId={rid || undefined}
          />
        );
      }
      if (m.role === 'user') {
        const rid = userRunMap[i] || (traceBefore ? m.runId : undefined);
        return (
          <UserMessage
            key={keys[i]}
            content={m.content}
            imMessage={imView?.find(m.runId, m.content)}
            imNames={imView?.names}
            attachments={m.attachments}
            traceRunId={rid || null}
            msgIdx={i}
          />
        );
      }
      if (m.role === 'compaction') {
        return <CompactionCard key={keys[i]} content={m.content} tokensBefore={m.tokensBefore} tokensAfter={m.tokensAfter} reset={m.reset} folded={m.foldedCount} />;
      }
      if (m.note) {
        return <WorkflowStartedChip key={keys[i]} note={m.note} content={m.content} traceRunId={userRunMap[i] || null} msgIdx={i} />;
      }
      return <SystemMessage key={keys[i]} content={m.content} />;
  };

  const isEmpty = loaded && !before && messages.length === 0;

  // The run lens's entry: the exchange holding the run the URL names (a
  // wake-up run resolves to its root's).
  const inspectedGroup = panel?.kind === 'run' ? traceGroups.find(g => g.rootId === (traceRootOf[panel.runId] || panel.runId)) : undefined;

  // The first page can omit a deep link's run or an earlier parent. Resolve
  // lineage before displaying totals, without fetching any span payloads.
  const needsHistory = !!traceBefore && (panel?.kind === 'run' || panel?.kind === 'trace') &&
    ((panel.kind === 'run' && !inspectedGroup) || Object.values(traceRunParents).some(id => !traceRuns[id]));
  useEffect(() => {
    if (needsHistory && tracesLoaded && !tracesError) onLoadTraces('all');
  }, [needsHistory, tracesLoaded, tracesError, onLoadTraces]);

  const traceCount = traceBefore ? traceGroups.length + '+' : traceGroups.length;
  const retryTraces = () => onLoadTraces(state.traceRetry ?? 'latest');
  const [jump, setJump] = useState<string | null>(null);
  useEffect(() => {
    if (!jump) return;
    if (inspectedGroup?.rootId !== jump || earlierError) { setJump(null); return; }
    if (loadingEarlier) return;
    if (messageRunIds.has(jump)) jumpToRun(jump);
    else if (before) { onLoadEarlier(); return; }
    setJump(null);
  }, [jump, inspectedGroup, earlierError, loadingEarlier, messageRunIds, jumpToRun, before, onLoadEarlier]);

  // The Inspector's lenses, rendered by the empty branch too: a session that
  // never spoke can still own background work (a workflow started on it) and
  // open the task lens.
  const sidePanels = (
    <>
      {panel?.kind === 'trace' && (
        <TraceDrawer
          loading={!tracesLoaded || needsHistory}
          error={tracesError}
          onRetry={retryTraces}
          groups={needsHistory ? [] : traceGroups}
          loadOlder={traceBefore ? () => onLoadTraces('older') : undefined}
          liveRunId={liveRunId}
          runLabels={runLabels}
          imLabels={imView?.labels}
          imRuns={imView?.runs}
          staleRuns={staleRuns}
          markers={traceMarkers}
          // Opened from the list, a run has no span to land on.
          onOpen={rid => { remember('trace', rid); setTraceActiveRun(null); onPanelChange({ kind: 'run', runId: rid }); }}
          onClose={() => onPanelChange(null)}
        />
      )}
      {panel?.kind === 'run' && inspectedGroup && !needsHistory && (
        <TraceRunPanel
          key={inspectedGroup.rootId}
          error={tracesError}
          onRetry={retryTraces}
          group={inspectedGroup}
          question={imView?.labels[inspectedGroup.rootId]?.title || runLabels[inspectedGroup.rootId]}
          total={traceCount}
          liveRunId={liveRunId}
          imRuns={imView?.runs}
          staleRuns={staleRuns}
          markers={traceMarkers}
          focusSpanId={inspectedGroup.segments.some(s => s.runId === traceActiveRun) ? traceFocusSpan : undefined}
          onJump={messageRunIds.has(inspectedGroup.rootId) ? () => jumpToRun(inspectedGroup.rootId)
            : before && !staleRuns.has(inspectedGroup.rootId) ? () => setJump(inspectedGroup.rootId) : undefined}
          onBack={() => onPanelChange({ kind: 'trace' })}
          onClose={() => onPanelChange(null)}
        />
      )}
      {panel?.kind === 'run' && (!inspectedGroup || needsHistory) && (
        <TraceRunMissingPanel
          error={tracesError}
          onRetry={retryTraces}
          runId={panel.runId}
          total={traceCount}
          loading={!tracesLoaded || needsHistory}
          onBack={() => onPanelChange({ kind: 'trace' })}
          onClose={() => onPanelChange(null)}
        />
      )}
      {panel?.kind === 'context' && sessionId && (
        <ContextPanel
          sessionId={sessionId}
          personalSession={personalSession}
          imPlace={imData.error ? undefined : imData.history?.place}
          imAgentName={imSource?.agent}
          running={running}
          // entries is replaced by every server re-read of the timeline — a
          // branch switch included, which running alone would miss.
          reloadKey={entries}
          onClose={() => onPanelChange(null)}
          onCompact={restricted ? undefined : onCompact}
          onSettingsOpen={onSettingsOpen}
        />
      )}
      {panel?.kind === 'tasks' && (
        <BackgroundListPanel loading={!tasksLoaded} onClose={() => onPanelChange(null)} />
      )}
      {panel?.kind === 'task' && inspectedItem && (
        <BackgroundDetailPanel
          key={inspectedItem.id}
          onRetryView={sessionId && inspectedChild ? () => onWatchTask(sessionId, inspectedItem.id, inspectedChild) : undefined}
          item={inspectedItem}
          view={taskView && taskView.taskId === inspectedItem.id ? taskView : null}
          onBack={() => onPanelChange({ kind: 'tasks' })}
          onClose={() => onPanelChange(null)}
        />
      )}
      {panel?.kind === 'task' && !inspectedItem && (
        <BackgroundMissingPanel
          taskId={panel.taskId}
          loading={!tasksLoaded}
          onBack={() => onPanelChange({ kind: 'tasks' })}
          onClose={() => onPanelChange(null)}
        />
      )}
    </>
  );


  // A selected session whose timeline is still loading, or could not be. No
  // session has nothing to load, so it falls through to the composer below.
  if (sessionId && !branchPending && !loaded && messages.length === 0) {
    return scoped(
      <div className="chat-main">
        <div className="chat-content">
          {topBar}
          {loadError ? (
            <Blankslate>
              <Blankslate.Heading>Could not load this session</Blankslate.Heading>
              <Blankslate.Description>{loadError}</Blankslate.Description>
              <Blankslate.PrimaryAction onClick={actions.onRetryLoad}>Retry</Blankslate.PrimaryAction>
            </Blankslate>
          ) : <Loading kind="panel" />}
        </div>
      </div>
    );
  }

  // No session yet, or an empty one: the same centered composer. Sending with no
  // session creates one (app-level handleSend).
  if (!sessionId || (isEmpty && !im && !branchPending)) {
    return scoped(
      <div ref={chat} className={'chat-main' + (panel && sessionId ? ' trace-open' : '')}>
        <div className="chat-content">
          {topBar}
          <div className="chat-content chat-content-centered">
            {/* Keep the greeting while agents load. */}
            {!sessionId && gate.state === 'none'
              ? <FirstMileCard onSettingsOpen={onSettingsOpen} />
              : <Greeting />}
            {workflowStrip}
            <MessageInput
              shortcuts={!sessionId && gate.state === 'ready'}
              agentId={agentConfigId}
              drafts={drafts}
              key={`input-${sessionId || 'new'}`}
              sessionId={sessionId || ''}
              onSend={handleSend}
              onCancel={handleCancel}
              disabled={running || !agentConfigId}
              blocked={gate.blocked}
              running={running}
              allowAttachments={allowAttachments}
              toolbar={inputToolbar}
              plusItems={plusItems}
            />
          </div>
        </div>
        {sessionId ? sidePanels : null}
      </div>
    );
  }

  return scoped(
    <div ref={chat} className={'chat-main' + (panel ? ' trace-open' : '')}>
      <div className="chat-content">
        {topBar}
        {im ? <IMSession key={sessionId} source={imSource} detached={detached} scheduled={scheduled} task={imKind === 'task'} derived={imKind === 'derived'} derivedFrom={derivedFrom} pending={ownPending}
          onStop={scheduled && running ? () => handleCancel() : undefined} approvalExpires={approvalExpires} {...imData} />
          : derivedFrom && <div className="im-banner"><DerivedSource id={derivedFrom} /></div>}
        <div className="chat-messages-area">
          <div ref={composedScrollRef} className="chat-messages" onClick={handleCopyClick}>
            {/* One child, so useScrollToBottom can watch the log's height. */}
            <div className="chat-log">
              {before && <div className="text-center mb-3">
                {earlierError && <div role="alert" className="fgColor-danger">{earlierError}</div>}
                <Button variant="invisible" disabled={loadingEarlier} onClick={earlier}>
                  {loadingEarlier ? 'Loading…' : earlierError ? 'Retry earlier messages' : 'Load earlier messages'}
                </Button>
              </div>}
              {branchPending ? loadError
                ? <LoadError what="the selected attempt" error={loadError} onRetry={actions.onRetryLoad} />
                : <Loading kind="panel" />
                : messages.map(renderMessage)}
            </div>
          </div>
          {!branchPending && <ChatToc items={tocItems} scrollElRef={chatElRef} onJump={jumpToMsg} />}
          {!restricted && <ComposerDock
            following={isSticky}
            transcriptRef={chatElRef}
            responding={running}
            onJump={scrollToBottom}
          >
            <div className="composer-dock-extras">
              {workflowStrip}
              {/* Mounted empty: a live region announces what is added to it,
                  not what it arrives holding. */}
              <div className="chat-queued" aria-live="polite">
                {queued.map(q => (
                  <div key={q.clientMsgId} className="chat-queued-item">
                    <span className="chat-queued-note">{q.queue === 'follow_up' ? 'Queued until this run ends' : 'Queued until this step ends'}</span>
                    <span className="chat-queued-text">{q.text}</span>
                  </div>
                ))}
              </div>
              {im && <IMReplyNotice derived={imKind === 'derived'} joining={target?.intent === 'slack'} />}
            </div>
            <MessageInput
              agentId={agentConfigId}
              drafts={drafts}
              key={`input-${sessionId}`}
              sessionId={sessionId}
              onSend={handleSend}
              onCancel={handleCancel}
              disabled={running || (!im && !agentConfigId)}
              blocked={branchPending ? (loadError ? 'Retry loading this attempt before sending' : 'Loading the selected attempt…') : im ? undefined : gate.blocked}
              hint={ownPending ? PENDING_HINT : target?.intent === 'slack' ? 'Wait to send locally, or join the Slack reply' : undefined}
              running={running}
              onLocalSend={im ? handleLocalSend : undefined}
              onQueue={liveRunId && (!im || target?.intent === 'local') ? handleQueue : undefined}
              joinSlack={target?.intent === 'slack' ? {
                runId: target.runId, place: slackPlace(imData.history?.place), send: text => handleQueue(text, 'steer'),
              } : undefined}
              allowAttachments={!im && allowAttachments}
              toolbar={inputToolbar}
              plusItems={im ? undefined : plusItems}
            />
          </ComposerDock>}
        </div>
      </div>

      {sidePanels}
    </div>
  );
}

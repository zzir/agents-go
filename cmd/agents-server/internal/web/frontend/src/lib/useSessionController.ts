import type { BridgePendingCall } from '@/lib/api/types';
import { useCallback, useEffect, useMemo, useRef, useState, type Dispatch, type SetStateAction } from 'react';
import { useConfirm } from '@primer/react';
import type { ChatViewActions, InspectorPanel } from '@/features/chat/ChatView';
import type { SessionListActions } from '@/features/sessions/SessionList';
import { SESSION_REMOVED } from '@/features/sessions/SessionPicker';
import { api } from './api';
import { invalidate } from './apiCache';
import type { Drafts } from './drafts';
import { IM_FORK, type IMSessionSource } from './im';
import type { SessionStatus } from './protocol';
import { SESSION_LISTS } from './sessionPages';
import { mergeTaskReply } from './taskEvents';
import { toast } from './toast';
import { useAgentSocket, type SessionEvents } from './useAgentSocket';
import { useSessionState } from './useSessionState';

type SessionMeta = {
  id: string;
  name: string;
  workspaceId: string;
  agentConfigId: string;
  hidden?: boolean;
  origin?: string;
  imKind?: string;
  imSource?: IMSessionSource;
  derivedFrom?: string;
  pending?: BridgePendingCall[];
};

type SessionActions = Pick<ChatViewActions,
  'onFork' | 'onSwitchBranch' | 'onCompact' | 'onWatchTask' | 'onUnwatchTask' | 'onPatchTask' |
  'onLoadSpan' | 'onRetryLoad' | 'onRetryTasks' | 'onLoadEarlier' | 'onLoadTraces'>;

type DetailRead = { id: string; changes: Partial<SessionMeta>; generatedTitle?: string };

// Match SessionStore.NameIfDefault when the hub replays an automatic title.
const unnamed = (name?: string) => !name || name === 'New Session';

// A hub remembers the selected session without subscribing to its transcript.
export function useSessionController({ activeSession, visibleSession, setActiveSession, setActivePanel, drafts }: {
  activeSession: string | null;
  visibleSession: string | null;
  setActiveSession: Dispatch<SetStateAction<string | null>>;
  setActivePanel: (panel: InspectorPanel) => void;
  drafts: Drafts;
}) {
  const confirm = useConfirm();
  const sessionList = useRef<SessionListActions>(null);
  const activeSessionRef = useRef(activeSession);
  activeSessionRef.current = activeSession;
  const state = useSessionState(visibleSession);
  const { currentSS, getSession, updateSS, removeSession } = state;
  const [details, setDetails] = useState<SessionMeta | null>(null);
  const [revision, setRevision] = useState(0);
  const [statuses, setStatuses] = useState<Record<string, SessionStatus>>({});
  const detailRead = useRef<DetailRead | null>(null);
  const meta = useMemo(() => details?.id === activeSession
    ? { ...details, ownPending: details.pending?.find(call => !call.task_id) } : null, [details, activeSession]);
  // A socket may attach to an IM run before the session detail arrives.
  const imKind = meta?.origin === 'im' ? meta.imKind || 'thread'
    : currentSS.liveIM?.destination === 'root' ? 'schedule' : currentSS.liveIM ? 'thread' : undefined;
  const workspaceId = meta?.workspaceId;
  const binding = useMemo(() => workspaceId ? { workspaceId } : null, [workspaceId]);

  // Keep changes made during this GET, including events before the first render.
  const patch = useCallback(<K extends 'name' | 'workspaceId' | 'pending'>(id: string, key: K, value: SessionMeta[K]) => {
    if (detailRead.current?.id === id) detailRead.current.changes[key] = value;
    setDetails(prev => prev?.id === id && prev[key] !== value ? { ...prev, [key]: value } : prev);
  }, []);
  const rename = useCallback((id: string, name: string) => patch(id, 'name', name), [patch]);

  const events = useMemo<SessionEvents>(() => ({
    activeSession: () => visibleSession,
    onDetailsChanged: imOnly => { if (!imOnly || imKind) setRevision(n => n + 1); },
    onTitleUpdated(id, title) {
      if (detailRead.current?.id === id) detailRead.current.generatedTitle = title;
      setDetails(prev => prev?.id === id && unnamed(prev.name) ? { ...prev, name: title } : prev);
    },
    onWorkspaceBound(sid, workspaceId) {
      patch(sid, 'workspaceId', workspaceId);
      invalidate('workspaces');
    },
    onStatus(st) {
      setStatuses(prev => {
        if (!st) return Object.keys(prev).length ? {} : prev;
        return prev[st.session_id] === st.status ? prev : { ...prev, [st.session_id]: st.status };
      });
      if (!st || st.session_id !== visibleSession) return;
      if (st.pending_count === 0) {
        patch(st.session_id, 'pending', undefined);
      } else if (document.visibilityState !== 'hidden') {
        setRevision(n => n + 1);
      }
    },
  }), [visibleSession, imKind, patch]);

  const socket = useAgentSocket(state, events, drafts);
  const { loadSession, loadEarlier, loadTasks, loadTraces, loadSpanPayload, deleteSession, reloadSession, watchTask, unwatchTask } = socket;

  useEffect(() => {
    setDetails(prev => prev?.id === activeSession ? prev : null);
    if (!visibleSession || document.visibilityState === 'hidden') return;
    const read: DetailRead = { id: visibleSession, changes: {} };
    detailRead.current = read;
    const load = () => loadSession(visibleSession).catch(() => {
      if (getSession(visibleSession).messages.length) toast.error('Could not refresh the session');
    });
    // The timeline alone cannot distinguish an unknown session from an empty one.
    api.sessions.get(visibleSession).then(s => {
      if (detailRead.current !== read) return;
      detailRead.current = null;
      setDetails({
        id: visibleSession, agentConfigId: s?.agent_config_id || '',
        name: read.generatedTitle && unnamed(s?.name) ? read.generatedTitle : s?.name || '',
        hidden: s?.hidden, origin: s?.origin, imKind: s?.im_kind, imSource: s?.im_source, derivedFrom: s?.derived_from,
        workspaceId: s?.workspace_id || '', pending: s?.pending,
        ...read.changes,
      });
      void load();
    }, (e: { status?: number }) => {
      if (detailRead.current !== read) return;
      detailRead.current = null;
      if (e?.status === 404) setActiveSession(null);
      else void load();
    });
    return () => { detailRead.current = null; };
  }, [activeSession, visibleSession, revision, loadSession, getSession, setActiveSession]);

  const selectSession = useCallback((id: string | null, reveal?: 'chat' | 'im', panel: InspectorPanel = null) => {
    if (reveal) sessionList.current?.reveal(reveal);
    setActiveSession(id);
    setActivePanel(panel);
  }, [setActiveSession, setActivePanel]);

  // First send creates the session. Stay on New until acceptance (invariant 69).
  const withSession = useCallback(async (agentId: string, workspace: string | undefined, send: (sid: string) => Promise<boolean>) => {
    if (activeSession) return send(activeSession);
    let id: string;
    try {
      const created = await api.sessions.create(agentId ? { agent_config_id: agentId } : {}) as { id: string };
      id = created.id;
      invalidate(SESSION_LISTS);
    } catch {
      toast.error('Could not start a new session');
      return false;
    }
    if (!await send(id)) return false;
    drafts.adoptNewSessionPrefs(id, agentId, workspace);
    if (!activeSessionRef.current) selectSession(id, 'chat');
    return true;
  }, [activeSession, drafts, selectSession]);

  const remove = useCallback((id: string) => {
    deleteSession(id);
    drafts.clearSessionPrefs(id);
    setActiveSession(prev => prev === id ? null : prev);
    removeSession(id);
    if (detailRead.current?.id === id) detailRead.current = null;
    invalidate('workspaces');
  }, [deleteSession, drafts, removeSession, setActiveSession]);

  useEffect(() => {
    const handler = (e: Event) => remove((e as CustomEvent<string>).detail);
    window.addEventListener(SESSION_REMOVED, handler);
    return () => window.removeEventListener(SESSION_REMOVED, handler);
  }, [remove]);

  const switchBranch = useCallback(async (sid: string, entryId: string) => {
    updateSS(sid, s => ({ ...s, branchPending: { leaf: entryId, moving: true } }));
    try {
      return (await api.sessions.branch(sid, entryId)).previous_leaf;
    } finally {
      // A lost response may still have moved the server's tip.
      await reloadSession(sid, entryId);
    }
  }, [reloadSession, updateSS]);

  const actions = useMemo<SessionActions>(() => ({
    async onFork(messageId) {
      if (!activeSession || (imKind && imKind !== 'thread' && imKind !== 'derived')) return;
      if (imKind && (!await confirm(IM_FORK) || activeSessionRef.current !== activeSession)) return;
      try {
        const forked = await api.sessions.fork(activeSession, String(messageId));
        invalidate(SESSION_LISTS);
        if (activeSessionRef.current === activeSession) selectSession(forked.id || null, 'chat');
      } catch (e) {
        toast.error((e as Error).message || 'Fork failed');
      }
    },
    async onSwitchBranch(tip) {
      if (!activeSession) return;
      try {
        await switchBranch(activeSession, tip);
      } catch (e) {
        toast.error((e as Error).message || 'Could not switch attempt');
      }
    },
    async onCompact() {
      if (!activeSession) return;
      try {
        const res = await api.sessions.compact(activeSession) as { compacted?: boolean; before_items?: number; after_items?: number };
        if (res.compacted) {
          toast.success(`Compacted ${res.before_items} items into ${res.after_items}`);
          await reloadSession(activeSession);
        } else {
          toast.info('Nothing to fold — the kept window already covers the history');
        }
      } catch (e) {
        toast.error((e as Error).message || 'Compaction failed');
      }
    },
    onWatchTask: watchTask,
    onUnwatchTask: unwatchTask,
    onPatchTask(sid, taskId, reply) {
      updateSS(sid, s => mergeTaskReply(s, taskId, reply));
    },
    async onLoadSpan(spanSessionId, runId, spanId) {
      if (activeSession) await loadSpanPayload(activeSession, spanSessionId, runId, spanId);
    },
    onRetryLoad() { if (activeSession) void loadSession(activeSession).catch(() => undefined); },
    onRetryTasks() { if (activeSession) void loadTasks(activeSession); },
    onLoadTraces(mode) { if (activeSession) loadTraces(activeSession, mode); },
    onLoadEarlier() { if (activeSession) void loadEarlier(activeSession); },
  }), [activeSession, imKind, confirm, selectSession, switchBranch, reloadSession, watchTask, unwatchTask, updateSS,
    loadSpanPayload, loadSession, loadEarlier, loadTasks, loadTraces]);

  return {
    sessionList, selectSession, rename, remove, actions, statuses, meta, imKind, binding, currentSS, connected: socket.connected,
    run: { activeSession, activeSessionRef, withSession, switchBranch, meta, imKind, socket, drafts, getSession, updateSS },
  };
}

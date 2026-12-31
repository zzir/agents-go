import { remember } from './recent';
import type { AttachmentMeta } from './attachments';

export type WorkflowPick = { id: string; name: string };
type PendingSend = { text: string; images: Set<string> };
export type Drafts = ReturnType<typeof draftsFor>;

// Bind even late upload and queue callbacks to their original account.
// Legacy chat.<kind>.<session> keys have no known owner and stay unread.
export function draftsFor(userId: string) {
  if (!userId) throw new Error('Drafts need a signed-in account');
  const prefix = 'chat.user.' + userId + '.';
  // A send outlives the mounted composer, but never a page reload.
  const sending = new Map<string, PendingSend>();
  const listeners = new Set<() => void>();

  function loadKey(kind: string, sessionId: string): string {
    try {
      return localStorage.getItem(prefix + kind + '.' + sessionId) || '';
    } catch {
      return '';
    }
  }

  function saveKey(kind: string, sessionId: string, value: string): void {
    try {
      const key = prefix + kind + '.' + sessionId;
      if (value) localStorage.setItem(key, value);
      else localStorage.removeItem(key);
    } catch {
      // The composer still works when storage is unavailable or full.
    }
  }

  function loadWorkflow(sessionId: string): WorkflowPick | undefined {
    const saved = loadKey('workflow', sessionId);
    if (!saved) return;
    try {
      const pick = JSON.parse(saved);
      if (typeof pick?.id === 'string' && typeof pick.name === 'string') return pick;
    } catch { /* Ignore malformed local data. */ }
  }

  function saveDraft(sessionId: string, text: string, workflow?: WorkflowPick) {
    saveKey('draft', sessionId, text);
    saveKey('workflow', sessionId, workflow ? JSON.stringify(workflow) : '');
  }

  return {
    pendingSend: (sessionId: string) => sending.get(sessionId),
    subscribeSending(fn: () => void) {
      listeners.add(fn);
      return () => { listeners.delete(fn); };
    },
    setSending(sessionId: string, pending: PendingSend | undefined) {
      if (pending) sending.set(sessionId, pending);
      else sending.delete(sessionId);
      for (const notify of listeners) notify();
    },

    loadDraft: (sessionId: string) => loadKey('draft', sessionId),
    loadWorkflow, saveDraft,
    clearDraft: (sessionId: string) => saveDraft(sessionId, ''),

    // Only completed uploads survive a session switch.
    loadAttachmentDraft(sessionId: string): AttachmentMeta[] {
      try {
        return JSON.parse(loadKey('attdraft', sessionId) || '[]');
      } catch {
        return [];
      }
    },
    saveAttachmentDraft(sessionId: string, list: AttachmentMeta[]) {
      saveKey('attdraft', sessionId, list.length ? JSON.stringify(list) : '');
    },

    loadSessionAgent: (sessionId: string) => loadKey('agent', sessionId),
    saveSessionAgent: (sessionId: string, agentId: string) => saveKey('agent', sessionId, agentId),
    loadLastAgent: () => loadKey('lastAgent', ''),
    saveLastAgent: (agentId: string) => {
      if (agentId) saveKey('lastAgent', '', agentId);
      remember(userId, 'agent', agentId);
    },
    loadSessionWorkspace: (sessionId: string) => loadKey('workspace', sessionId),
    saveSessionWorkspace: (sessionId: string, workspaceId: string) => {
      saveKey('workspace', sessionId, workspaceId);
      remember(userId, 'workspace', workspaceId);
    },

    // The first send takes the New composer's picks to the session it creates (invariant 77).
    adoptNewSessionPrefs(sessionId: string, agent: string, workspace = '') {
      for (const [kind, value] of Object.entries({ agent, workspace })) {
        if (!value) continue;
        saveKey(kind, sessionId, value);
        if (loadKey(kind, '') === value) saveKey(kind, '', '');
      }
    },

    clearSessionPrefs(sessionId: string) {
      for (const kind of ['draft', 'workflow', 'attdraft', 'agent', 'workspace']) saveKey(kind, sessionId, '');
    },
  };
}

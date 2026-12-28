import { remember } from './recent';
import type { AttachmentMeta } from './attachments';

export type Drafts = ReturnType<typeof draftsFor>;

// Bind even late upload and queue callbacks to their original account.
// Legacy chat.<kind>.<session> keys have no known owner and stay unread.
export function draftsFor(userId: string) {
  if (!userId) throw new Error('Drafts need a signed-in account');
  const prefix = 'chat.user.' + userId + '.';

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

  return {
    loadDraft: (sessionId: string) => loadKey('draft', sessionId),
    saveDraft: (sessionId: string, text: string) => saveKey('draft', sessionId, text),
    clearDraft: (sessionId: string) => saveKey('draft', sessionId, ''),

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
      for (const kind of ['draft', 'attdraft', 'agent', 'workspace']) saveKey(kind, sessionId, '');
    },
  };
}

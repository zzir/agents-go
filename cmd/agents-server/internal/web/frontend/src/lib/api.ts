import type { HandlerMcpServerInput, HandlerProviderInput, HandlerSandboxReq, HandlerStorageReq, HandlerStorageWrite, HandlerWorkspaceReq, HandlerAgentInput, HandlerGuardrailInput, HandlerSkillReq, StoreSkillReview, HandlerRunWorkflowReq, HandlerTriggerReq, HandlerWorkflowInput } from '@/generated/api/types.gen';
import type { WorkflowFormData } from '@/features/workflows/WorkflowForm';
import * as sdk from '@/generated/api/sdk.gen';
import { BASE, call, cascade, reviewed, type Review, identity, rawFetch, setToken, clearToken } from './api/transport';
export { TOKEN_KEY, clearToken, getToken, setToken, tokenChanged } from './api/transport';
import type {
  BridgeNoteReview,
  BridgePendingCall,
  BridgeSummaryView,
  BridgeTaskInfo,
  HandlerApproveAllRequest,
  HandlerApproveAllResp,
  HandlerImAccount,
  HandlerImHistory,
  HandlerImIntervention,
  HandlerImManifestRequest,
  HandlerImOverview,
  HandlerImResolution,
  HandlerImScheduleView,
  HandlerMemoryFile,
  HandlerMemoryReq,
  HandlerSessionDetail,
  HandlerSessionMemoryInfo,
  HandlerSessionView,
  ProtocolAuthConfig,
  ProtocolAuthSession,
  ProtocolPatCreated,
  ProtocolPatView,
  ProtocolUserInfo,
  StoreAuditEvent,
  StoreImDefinition,
  StoreImMemoryProposal,
  StoreImOutbound,
  StoreImScheduleRun,
  StoreImSitePolicy,
  StoreMessagePage,
  StoreSession,
  StoreTask,
  StoreUser,
} from '@/lib/api/types';
import type { InjectQueue } from '@/lib/protocol';
import type { SessionOrigin } from '@/lib/sessionPages';

export type IMDefinition = Required<StoreImDefinition>;
export type IMDefinitionFields = Pick<IMDefinition, 'name' | 'description' | 'response_mode' | 'agent_config_id'>;
export type ApproveAllRequest = HandlerApproveAllRequest;

async function request<T = unknown>(path: string, opts: RequestInit = {}): Promise<T> {
  const auth = identity();
  const res = await rawFetch(path, { ...opts, headers: { 'Content-Type': 'application/json', ...(opts.headers as Record<string, string>) } });
  if (res.status === 204) return null as T;
  const payload = await res.json();
  auth.check();
  return payload;
}

export async function login(token: string): Promise<boolean> {
  const res = await fetch(`${BASE}/auth/login`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ token }),
  });
  if (!res.ok) throw httpError(res);
  setToken(token, { persist: false });
  return true;
}

function httpError(res: Response): Error & { status: number } {
  const err = new Error(`HTTP ${res.status}`) as Error & { status: number };
  err.status = res.status;
  return err;
}

export type AuthConfig = ProtocolAuthConfig;
export type AuthUser = ProtocolUserInfo;

// How to authenticate — auth-exempt, called by the login page before any
// credential exists.
export async function authConfig(): Promise<AuthConfig> {
  const res = await fetch(`${BASE}/auth/config`);
  if (!res.ok) throw httpError(res);
  return res.json();
}

// Trade the OAuth callback's one-time #auth_code for the session token and
// store it. The token plaintext exists only in this response.
export async function exchangeCode(code: string): Promise<AuthUser> {
  const res = await fetch(`${BASE}/auth/exchange`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ code }),
  });
  if (!res.ok) throw httpError(res);
  const body: ProtocolAuthSession = await res.json();
  setToken(body.token || '', { persist: true });
  return body.user || {};
}

// Revokes the session server-side (no-op in token mode), forgets the local copy
// and reloads so no in-memory state survives; a dead server never blocks sign-out.
export async function logout(): Promise<void> {
  try {
    await request('/auth/logout', { method: 'POST' });
  } catch { /* the local clear below is the part that must happen */ }
  clearToken();
  window.location.reload();
}

interface CrudMethods<T> {
  list: () => Promise<T[]>;
  create: (data: unknown) => Promise<T>;
  get: (id: string | number) => Promise<T>;
  update: (id: string | number, data: unknown) => Promise<T>;
  delete: (id: string | number) => Promise<null>;
}

function crud<T>(base: string): CrudMethods<T> {
  return {
    list: () => request<T[]>(base),
    create: (data: unknown) => request<T>(base, { method: 'POST', body: JSON.stringify(data) }),
    get: (id: string | number) => request<T>(`${base}/${id}`),
    update: (id: string | number, data: unknown) => request<T>(`${base}/${id}`, { method: 'PUT', body: JSON.stringify(data) }),
    delete: (id: string | number) => request<null>(`${base}/${id}`, { method: 'DELETE' }),
  };
}

export interface MemoryScopeRef {
  scope_kind: string;
  scope_id: string;
}

// Collect one mount's metadata before showing directory actions. No file
// bodies are read here, even for a recursive deletion.
async function memoryFiles(scope: MemoryScopeRef) {
  const files: Required<HandlerSessionMemoryInfo>[] = [];
  let after: string | undefined;
  const keys = new Set<string>();
  const cursors = new Set<string>();
  for (;;) {
    const page = await call(o => sdk.listMemoryFiles({ ...o, query: { ...scope, limit: 100, after } }));
    for (const file of page.files) {
      if (!file.id || !file.key || !file.revision || keys.has(file.key)) throw new Error('Incomplete or duplicate file metadata');
      keys.add(file.key);
      files.push(file);
    }
    if (!page.next) return { files, can_write: page.can_write, can_delete: page.can_delete };
    if (cursors.has(page.next)) throw new Error('Repeated file cursor');
    cursors.add(page.next);
    after = page.next;
  }
}

function mcpBody({ name, config, enabled }: HandlerMcpServerInput) {
  return { name, config, enabled };
}

function guardrailBody({ name, description, stages, mode, config }: HandlerGuardrailInput) {
  return { name, description, stages, mode, config };
}

function workflowBody({ name, description, steps, budget }: WorkflowFormData): HandlerWorkflowInput {
  return { name, description, steps: steps.map(({ gate, ...step }) => ({ ...step, gate: gate ?? undefined })), budget };
}

function triggerBody(t: HandlerTriggerReq): HandlerTriggerReq {
  return {
    target: t.target, session_id: t.session_id, brief: t.brief, kind: t.kind, enabled: t.enabled,
    ...(t.target === 'agent' ? { agent_config_id: t.agent_config_id } : { workflow_id: t.workflow_id }),
    ...(t.kind === 'cron' && { schedule: t.schedule }),
  };
}

export const api = {
  auth: {
    me: () => request<AuthUser>('/auth/me'),
    // Admin: every account; role changes and disabling (never one's own
    // account, never the last enabled admin); signing one out everywhere.
    users: {
      list: () => request<StoreUser[]>('/auth/users'),
      patch: (id: string, patch: { role?: 'admin' | 'member'; disabled?: boolean }) =>
        request<null>(`/auth/users/${encodeURIComponent(id)}`, { method: 'PATCH', body: JSON.stringify(patch) }),
      revokeTokens: (id: string) =>
        request<null>(`/auth/users/${encodeURIComponent(id)}/tokens`, { method: 'DELETE' }),
    },
    // The id→person directory row owners are labelled from; admin only.
    userLabels: () => request<{ id: string; name?: string; email: string }[]>('/auth/user-labels'),
    // Admin: the audit log, newest first; `before` (an event id) pages older.
    audit: (limit = 50, before?: string) =>
      request<StoreAuditEvent[]>(`/auth/audit?limit=${limit}${before ? `&before=${encodeURIComponent(before)}` : ''}`),
    // Personal access tokens (OAuth mode): the create response is the only
    // place a token's plaintext appears.
    pats: {
      list: () => request<ProtocolPatView[]>('/auth/tokens'),
      create: (name: string, expiresInDays: number) =>
        request<ProtocolPatCreated>('/auth/tokens', { method: 'POST', body: JSON.stringify({ name, expires_in_days: expiresInDays }) }),
      delete: (id: string) => request<null>(`/auth/tokens/${encodeURIComponent(id)}`, { method: 'DELETE' }),
    },
  },
  approvals: () => request<BridgePendingCall[]>('/approvals'),
  sessions: {
    ...crud<StoreSession>('/sessions'),
    get: (id: string | number) => request<HandlerSessionDetail>(`/sessions/${id}`),
    // One page of the caller's sessions (lib/sessionPages.ts): limit unpinned
    // rows after `before`, matching q and origin; no options is the whole list.
    list: (opts: { limit?: number; before?: string; q?: string; origin?: SessionOrigin; attention?: boolean } = {}) => {
      const p = new URLSearchParams();
      if (opts.attention) p.set('attention', 'true');
      if (opts.limit) p.set('limit', String(opts.limit));
      if (opts.before) p.set('before', opts.before);
      if (opts.q) p.set('q', opts.q);
      if (opts.origin && opts.origin !== 'all') p.set('origin', opts.origin);
      const qs = p.toString();
      return request<HandlerSessionView[]>('/sessions' + (qs ? '?' + qs : ''));
    },
    // Admin: every owner's sessions — existence and recency, never content —
    // and reassigning one (its task sessions follow) to another account.
    listAll: () => request<StoreSession[]>('/sessions?all=true'),
    setOwner: (id: string, userId: string) =>
      request<StoreSession>(`/sessions/${id}/owner`, { method: 'PUT', body: JSON.stringify({ user_id: userId }) }),
    // Both optional: an unnamed conversation is "New Session" until its first
    // message titles it.
    create: (body: { name?: string; agent_config_id?: string } = {}) => request<StoreSession>('/sessions', { method: 'POST', body: JSON.stringify(body) }),
    update: (id: string | number, name: string) => request(`/sessions/${id}`, { method: 'PATCH', body: JSON.stringify({ name }) }),
    // The session's entries, all of them, oldest first.
    messages: (id: string | number) => request(`/sessions/${id}/messages`),
    messagePage: (id: string, cursor?: { before: string } | { after: string }) => {
      const query = cursor ? '?' + new URLSearchParams(cursor) : '';
      return request<StoreMessagePage>(`/sessions/${id}/messages/page${query}`);
    },
    // The session's background work — tasks and workflow executions — newest first.
    tasks: (id: string | number) => request(`/sessions/${id}/tasks`),
    // summary leaves the payload fields (model request and reply, tool arguments
    // and result) out of each row, marked payload_omitted; traceSpan fetches one
    // whole — invariant 22.
    traces: (id: string | number, opts?: { summary?: boolean; runLimit?: number; before?: string }) => {
      const query = new URLSearchParams();
      if (opts?.summary) query.set('summary', 'true');
      if (opts?.runLimit) query.set('run_limit', String(opts.runLimit));
      if (opts?.before) query.set('before_id', opts.before);
      return request(`/sessions/${id}/traces` + (query.size ? '?' + query : ''));
    },
    traceSpan: (id: string | number, spanId: string) => request(`/sessions/${id}/traces/${encodeURIComponent(spanId)}`),
    // What the active branch occupies of the context window, recomputed per
    // call from the entries; no live event carries it, so the panel refetches
    // when a run ends.
    context: (id: string | number) => request(`/sessions/${id}/context`),
    // Forces one compaction pass now; {compacted:false} means nothing to fold.
    notes: (id: string, scope?: 'session' | 'user') => request<BridgeNoteReview>('/sessions/' + id + '/memory-proposal' + (scope ? '?scope=' + scope : ''), { method: scope ? 'POST' : 'GET' }),
    decideNotes: (id: string, proposal: string, approve: boolean, scope: 'session' | 'user') => request('/sessions/' + id + '/memory-proposal/' + proposal + '/decision', { method: 'POST', body: JSON.stringify({ approve, scope }) }),
    summary: (id: string, generate = false) => request<BridgeSummaryView>('/sessions/' + id + '/summary', { method: generate ? 'POST' : 'GET' }),
    compact: (id: string | number) => request(`/sessions/${id}/compact`, { method: 'POST' }),
    memoryKey: (id: string | number, key: string) => request<HandlerMemoryFile>(`/sessions/${id}/memory/${key.split('/').map(encodeURIComponent).join('/')}`),
    approvals: (id: string | number) => request(`/sessions/${id}/approvals`),
    // Approves every call of the session's own pause at once (the per-call
    // kinds excepted, see PER_CALL_APPROVALS) and resumes the run once.
    approveAll: (id: string | number, batch: ApproveAllRequest) =>
      request<HandlerApproveAllResp>(`/sessions/${id}/approvals/approve-all`, { method: 'POST', body: JSON.stringify(batch) }),
    // Moves the session's active branch to an entry. Append-only: the
    // abandoned attempt stays recorded and can be switched back to.
    branch: (id: string | number, entryId: string) => request<{ leaf: string; previous_leaf: string }>(`/sessions/${id}/branch`, { method: 'POST', body: JSON.stringify({ entry_id: entryId }) }),
    fork: (id: string | number, messageId?: string, opts?: { exclusive?: boolean; label?: string }) => request<StoreSession>(`/sessions/${id}/fork`, { method: 'POST', body: JSON.stringify({ ...(messageId ? { message_id: messageId } : {}), ...opts }) }),
    pin: (id: string | number, pinned: boolean) => request(`/sessions/${id}`, { method: 'PATCH', body: JSON.stringify({ pinned }) }),
  },
  attachments: {
    config: () => call(o => sdk.getAttachmentConfig(o)),
    // Multipart, not JSON: request() stamps a JSON Content-Type the multipart
    // boundary must replace.
    upload: async (blob: Blob, name: string) => {
      const form = new FormData();
      form.append('file', blob, name);
      const auth = identity();
      const data = await (await rawFetch('/attachments', { method: 'POST', body: form })).json();
      auth.check();
      return data;
    },
    remove: (id: string) => call(o => sdk.deleteAttachment({ ...o, path: { id } })),
    storage: () => call(o => sdk.getStorage(o)),
    storageSave: (body: HandlerStorageWrite, row: Review) => call(o => sdk.saveStorage({ ...o, body, headers: reviewed(row) })),
    storageTest: (body: HandlerStorageReq, row: Review) => call(o => sdk.testStorage({ ...o, body, headers: reviewed(row) })),
  },
  agents: {
    list: () => call(o => sdk.listAgents(o)),
    get: (id: string | number) => call(o => sdk.getAgent({ ...o, path: { id: String(id) } })),
    create: (data: HandlerAgentInput) => call(o => sdk.createAgent({ ...o, body: data })),
    update: (id: string | number, data: HandlerAgentInput, row?: Review) => call(o => sdk.replaceAgent({
      ...o, path: { id: String(id) }, body: data, headers: reviewed(row),
    })),
    delete: (id: string | number, row?: Review) => call(o => sdk.deleteAgent({
      ...o, path: { id: String(id) }, headers: cascade(row),
    })).then(() => null),
    setScope: (id: string | number, scope: 'global' | 'private', row?: Review) => call(o => sdk.setAgentScope({
      ...o, path: { id: String(id) }, body: { scope }, headers: reviewed(row),
    })).then(() => null),
    setOwner: (id: string, user_id: string, row?: Review) => call(o => sdk.setAgentOwner({
      ...o, path: { id }, body: { user_id }, headers: reviewed(row),
    })).then(() => null),
    skills: (id: string) => call(o => sdk.listAgentSkills({ ...o, path: { id } })),
    draftSkill: (id: string, request: string, sessionId: string, signal: AbortSignal) =>
      call(o => sdk.draftSkill({ ...o, path: { id }, signal, body: { request, session_id: sessionId || undefined } })),
    decisionTest: (id: string) => call(o => sdk.testDecisions({ ...o, path: { id } })),
    decisionUsage: (id: string) => call(o => sdk.getDecisionUsage({ ...o, path: { id } })),
    tools: (id: string | number) => call(o => sdk.listAgentTools({ ...o, path: { id: String(id) } })),
  },
  mcpServers: {
    list: () => call(o => sdk.listMcpServers(o)),
    get: (id: string | number) => call(o => sdk.getMcpServer({ ...o, path: { id: String(id) } })),
    create: (data: HandlerMcpServerInput) => call(o => sdk.createMcpServer({ ...o, body: mcpBody(data) })),
    update: (id: string | number, data: HandlerMcpServerInput, row?: Review) => call(o => sdk.replaceMcpServer({
      ...o, path: { id: String(id) }, body: mcpBody(data), headers: reviewed(row),
    })),
    delete: (id: string | number, row?: Review) => call(o => sdk.deleteMcpServer({
      ...o, path: { id: String(id) }, headers: reviewed(row),
    })).then(() => null),
    setScope: (id: string | number, scope: 'global' | 'private', row?: Review) => call(o => sdk.setMcpServerScope({
      ...o, path: { id: String(id) }, body: { scope }, headers: reviewed(row),
    })).then(() => null),
    setOwner: (id: string, user_id: string, row?: Review) => call(o => sdk.setMcpServerOwner({
      ...o, path: { id }, body: { user_id }, headers: reviewed(row),
    })).then(() => null),
    connect: (id: string | number, row?: Review) => call(o => sdk.connectMcpServer({ ...o, path: { id: String(id) }, headers: reviewed(row) })),
    clearOAuth: (id: string | number, row?: Review) => call(o => sdk.clearMcpOAuth({ ...o, path: { id: String(id) }, headers: reviewed(row) })),
    tools: (id: string | number) => call(o => sdk.listMcpTools({ ...o, path: { id: String(id) } })),
  },
  memories: {
    scopes: () => call(o => sdk.listMemoryScopes(o)),
    files: memoryFiles,
    get: (id: string) => call(o => sdk.getMemory({ ...o, path: { id } })),
    create: (body: HandlerMemoryReq) => call(o => sdk.createMemory({ ...o, body })),
    update: (id: string, body: HandlerMemoryReq, row: Review) =>
      call(o => sdk.replaceMemory({ ...o, path: { id }, body, headers: reviewed(row) })),
    delete: (id: string, revision: string) =>
      call(o => sdk.deleteMemory({ ...o, path: { id }, headers: reviewed({ revision }) })),
    deleteDirectory: (scope: MemoryScopeRef, key: string, expected: { key: string; revision: string }[]) =>
      call(o => sdk.deleteMemoryDirectory({ ...o, body: { scope_kind: scope.scope_kind, scope_id: scope.scope_id, key, expected } })),
  },
  playground: {
    // One model call over SSE: onDelta/onReasoning fire per chunk, the promise resolves
    // with the terminal `done` payload; `signal` aborts the model call server-side.
    generateStream: async (
      body: Record<string, unknown>,
      handlers: { onDelta?: (text: string) => void; onReasoning?: (text: string) => void },
      signal?: AbortSignal,
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
    ): Promise<any> => {
      const auth = identity();
      const res = await rawFetch('/playground/generate', {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ...body, stream: true }), signal,
      });
      if (!res.body) throw new Error(res.statusText);
      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      let buf = '';
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
      let done: any = null;
      for (;;) {
        const { value, done: eof } = await reader.read();
        auth.check();
        if (eof) break;
        buf += decoder.decode(value, { stream: true });
        for (;;) {
          const sep = buf.indexOf('\n\n');
          if (sep < 0) break;
          const frame = buf.slice(0, sep);
          buf = buf.slice(sep + 2);
          let event = '';
          let data = '';
          for (const line of frame.split('\n')) {
            if (line.startsWith('event: ')) event = line.slice(7).trim();
            else if (line.startsWith('data: ')) data += line.slice(6);
          }
          if (!event || !data) continue;
          // eslint-disable-next-line @typescript-eslint/no-explicit-any
          let parsed: any;
          try { parsed = JSON.parse(data); } catch { continue; }
          if (event === 'delta') handlers.onDelta?.(String(parsed.text ?? ''));
          else if (event === 'reasoning') handlers.onReasoning?.(String(parsed.text ?? ''));
          else if (event === 'done') done = parsed;
          else if (event === 'error') throw new Error(String(parsed.message || 'model call failed'));
        }
      }
      if (!done) throw new Error('stream ended unexpectedly');
      return done;
    },
  },
  // What the command line decided: read-only, fixed for the process.
  server: async (signal?: AbortSignal) => {
    const result = await call(opts => sdk.getServer({ ...opts, signal }));
    if (typeof result?.version !== 'string' || typeof result.timezone !== 'string' || typeof result.credentials_sealed !== 'boolean') {
      throw new Error('Invalid server information');
    }
    return result;
  },
  settings: {
    list: () => call(o => sdk.listSettings(o)),
    defs: () => call(o => sdk.listSettingDefs(o)),
    create: (key: string, value: string) => call(o => sdk.createSetting({ ...o, body: { key, value } })),
    set: (key: string, value: string, row: Review) =>
      call(o => sdk.replaceSetting({ ...o, path: { key }, body: { value }, headers: reviewed(row) })),
    delete: (key: string, row?: Review) => call(o => sdk.deleteSetting({ ...o, path: { key }, headers: reviewed(row) })),
  },
  skills: {
    list: () => call(o => sdk.listSkills(o)),
    get: (id: string | number) => call(o => sdk.getSkill({ ...o, path: { id: String(id) } })),
    create: (data: HandlerSkillReq) => call(o => sdk.createSkill({ ...o, body: data })),
    update: (id: string | number, data: HandlerSkillReq, row?: Review) => call(o => sdk.replaceSkill({
      ...o, path: { id: String(id) }, body: data, headers: reviewed(row),
    })),
    delete: (id: string | number, row?: Review) => call(o => sdk.deleteSkill({
      ...o, path: { id: String(id) }, headers: reviewed(row),
    })).then(() => null),
    setScope: (id: string | number, scope: 'global' | 'private', row?: Review) => call(o => sdk.setSkillScope({
      ...o, path: { id: String(id) }, body: { scope }, headers: reviewed(row),
    })).then(() => null),
    setOwner: (id: string, user_id: string, row?: Review & { expected?: StoreSkillReview[] }) =>
      call(o => sdk.setSkillOwner({ ...o, path: { id }, headers: reviewed(row), body: { user_id, expected: row?.expected ?? [] } })).then(() => null),
    setRepoScope: (repo: string, scope: 'global' | 'private', expected: StoreSkillReview[], owner_id?: string) =>
      call(o => sdk.setSkillRepoScope({ ...o, body: { repo, scope, owner_id, expected } })),
    import: (url: string, expected: StoreSkillReview[], owner_id?: string) =>
      call(o => sdk.importSkills({ ...o, body: { url, owner_id, expected } })),
  },
  guardrails: {
    list: () => call(o => sdk.listGuardrails(o)),
    get: (id: string | number) => call(o => sdk.getGuardrail({ ...o, path: { id: String(id) } })),
    create: (data: HandlerGuardrailInput) => call(o => sdk.createGuardrail({ ...o, body: guardrailBody(data) })),
    update: (id: string | number, data: HandlerGuardrailInput, row?: Review) => call(o => sdk.replaceGuardrail({
      ...o, path: { id: String(id) }, body: guardrailBody(data), headers: reviewed(row),
    })),
    delete: (id: string | number, row?: Review) => call(o => sdk.deleteGuardrail({
      ...o, path: { id: String(id) }, headers: reviewed(row),
    })).then(() => null),
  },
  providers: {
    list: () => call(o => sdk.listProviders(o)),
    get: (id: string | number) => call(o => sdk.getProvider({ ...o, path: { id: String(id) } })),
    create: (data: HandlerProviderInput) => call(o => sdk.createProvider({ ...o, body: data })),
    update: (id: string | number, data: HandlerProviderInput, row?: Review) => call(o => sdk.replaceProvider({
      ...o, path: { id: String(id) }, body: data, headers: reviewed(row),
    })),
    delete: (id: string | number, row?: Review) => call(o => sdk.deleteProvider({
      ...o, path: { id: String(id) }, headers: reviewed(row),
    })).then(() => null),
    setScope: (id: string | number, scope: 'global' | 'private', row?: Review) => call(o => sdk.setProviderScope({
      ...o, path: { id: String(id) }, body: { scope }, headers: reviewed(row),
    })).then(() => null),
    setOwner: (id: string, user_id: string, row?: Review) => call(o => sdk.setProviderOwner({
      ...o, path: { id }, body: { user_id }, headers: reviewed(row),
    })).then(() => null),
    models: (id: string) => call(o => sdk.listProviderModels({ ...o, path: { id } })),
    testDecision: (id: string, model: string, row?: Review) =>
      call(o => sdk.testProvider({ ...o, path: { id }, body: { model, decision: true }, headers: reviewed(row) })),
    test: (id: string, row?: Review) => call(o => sdk.testProvider({ ...o, path: { id }, body: {}, headers: reviewed(row) })),
  },
  workspaces: {
    list: () => call(o => sdk.listWorkspaces(o)),
    listAll: () => call(o => sdk.listWorkspaces({ ...o, query: { all: true } })),
    create: (body: HandlerWorkspaceReq) => call(o => sdk.createWorkspace({ ...o, body })),
    get: (id: string) => call(o => sdk.getWorkspace({ ...o, path: { id } })),
    update: (id: string, body: HandlerWorkspaceReq, row: Review) =>
      call(o => sdk.replaceWorkspace({ ...o, path: { id }, body, headers: reviewed(row) })),
    delete: (id: string, row: Review) => call(o => sdk.deleteWorkspace({ ...o, path: { id }, headers: reviewed(row) })),
    rebuildContainer: (id: string, row: Review, session_id?: string) =>
      call(o => sdk.rebuildWorkspaceContainer({ ...o, path: { id }, body: session_id ? { session_id } : undefined, headers: reviewed(row) })),
    sandboxStatus: (id: string) => call(o => sdk.getWorkspaceSandboxStatus({ ...o, path: { id } })),
    sandboxHost: (id: string) => call(o => sdk.getWorkspaceSandboxHost({ ...o, path: { id } })),
    sandboxStart: (id: string, row: Review) => call(o => sdk.startWorkspaceSandbox({ ...o, path: { id }, headers: reviewed(row) })),
    sandboxStop: (id: string, row: Review) => call(o => sdk.stopWorkspaceSandbox({ ...o, path: { id }, headers: reviewed(row) })),
    // The working tree as a tar: a DOWNLOAD, not JSON — the bearer token must
    // ride on the fetch, and the body is a stream.
    exportTar: async (id: string, name: string): Promise<void> => {
      const auth = identity();
      const res = await rawFetch(`/workspaces/${id}/export`);
      const data = await res.blob();
      auth.check();
      const url = URL.createObjectURL(data);
      const a = document.createElement('a');
      a.href = url;
      a.download = `${name || 'workspace'}.tar`;
      // Appended to the DOM (older Firefox ignores a detached anchor); the URL
      // is revoked on a delay, since revoking right after click() can cancel
      // Safari's download.
      a.style.display = 'none';
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 60_000);
    },
  },
  workflows: {
    list: () => call(o => sdk.listWorkflows(o)),
    get: (id: string) => call(o => sdk.getWorkflow({ ...o, path: { id } })),
    create: (data: WorkflowFormData) => call(o => sdk.createWorkflow({ ...o, body: workflowBody(data) })),
    update: (id: string | number, data: WorkflowFormData, row?: Review) => call(o => sdk.replaceWorkflow({
      ...o, path: { id: String(id) }, headers: reviewed(row), body: workflowBody(data),
    })),
    delete: (id: string | number, row?: Review) => call(o => sdk.deleteWorkflow({
      ...o, path: { id: String(id) }, headers: cascade(row),
    })).then(() => null),
    setScope: (id: string | number, scope: 'global' | 'private', row?: Review) => call(o => sdk.setWorkflowScope({
      ...o, path: { id: String(id) }, body: { scope }, headers: reviewed(row),
    })).then(() => null),
    setOwner: (id: string, user_id: string, row?: Review) => call(o => sdk.setWorkflowOwner({
      ...o, path: { id }, body: { user_id }, headers: reviewed(row),
    })).then(() => null),
    run: (id: string, body: HandlerRunWorkflowReq, row?: Review) =>
      call(o => sdk.runWorkflow({ ...o, path: { id }, body, headers: reviewed(row) })),
  },
  triggers: {
    list: () => call(o => sdk.listTriggers(o)),
    get: (id: string) => call(o => sdk.getTrigger({ ...o, path: { id } })),
    listFor: (workflow_id: string) => call(o => sdk.listTriggers({ ...o, query: { workflow_id } })),
    create: (body: HandlerTriggerReq) => call(o => sdk.createTrigger({ ...o, body: triggerBody(body) })),
    update: (id: string, data: HandlerTriggerReq & Review) => call(o => sdk.replaceTrigger({
      ...o, path: { id }, body: triggerBody(data), headers: reviewed(data),
    })),
    delete: (id: string, row: Review) => call(o => sdk.deleteTrigger({ ...o, path: { id }, headers: reviewed(row) })),
    fire: (id: string, row: Review, payload = '') => call(o => sdk.fireTrigger({
      ...o, path: { id }, headers: reviewed(row), body: { payload },
    })),
    rotateSecret: (id: string, row: Review) => call(o => sdk.rotateTriggerSecret({ ...o, path: { id }, headers: reviewed(row) })),
  },
  providerTypes: {
    list: () => call(o => sdk.listProviderTypes(o)),
  },
  im: {
    listDefinitions: () => request<IMDefinition[]>('/im/definitions'),
    createDefinition: (data: IMDefinitionFields) =>
      request<IMDefinition>('/im/definitions', { method: 'POST', body: JSON.stringify(data) }),
    updateDefinition: (id: string, data: IMDefinitionFields & { version: number }) =>
      request<IMDefinition>(`/im/definitions/${id}`, { method: 'PUT', body: JSON.stringify(data) }),
    scopeDefinition: (id: string, scope: 'private' | 'global', version: number) =>
      request<IMDefinition>(`/im/definitions/${id}/scope`, { method: 'PATCH', body: JSON.stringify({ scope, version }) }),
    deleteDefinition: (id: string, version: number) =>
      request<null>(`/im/definitions/${id}?version=${version}`, { method: 'DELETE' }),
    memoryProposals: () => request<Required<StoreImMemoryProposal>[]>('/im/memory-proposals'),
    decideMemory: (id: string, approve: boolean, memory_scope?: 'agent' | 'chat') =>
      request<null>(`/im/memory-proposals/${id}/decision`, { method: 'POST', body: JSON.stringify({ approve, memory_scope }) }),
    schedules: {
      ...crud<HandlerImScheduleView>('/triggers/im'),
      delete: (id: string, version: number) => request<null>(`/triggers/im/${id}?version=${version}`, { method: 'DELETE' }),
      fire: (id: string, version: number, requestId: string) => request<StoreImScheduleRun>(`/triggers/im/${id}/fire`, {
        method: 'POST', body: JSON.stringify({ version, request_id: requestId }),
      }),
      runs: (id: string, before: string, limit: number) => {
        const params = new URLSearchParams({ limit: String(limit) });
        if (before) params.set('before', before);
        return request<StoreImScheduleRun[]>(`/triggers/im/${id}/runs?${params}`);
      },
    },
    savePolicy: (data: StoreImSitePolicy) => request<null>('/im/policy', { method: 'PUT', body: JSON.stringify(data) }),
    intervene: (data: HandlerImIntervention) => request<null>('/im/intervention', { method: 'POST', body: JSON.stringify(data) }),
    overview: () => request<HandlerImOverview>('/im/accounts'),
    get: (id: string) => request<HandlerImAccount>(`/im/accounts/${id}`),
    createConnection: (data: { name: string; definition_id: string; definition_version: number }) =>
      request<HandlerImAccount>('/im/accounts', { method: 'POST', body: JSON.stringify(data) }),
    applyDefinition: (id: string, version: number, definitionVersion: number) =>
      request<HandlerImAccount>(`/im/accounts/${id}/apply-definition`, {
        method: 'POST', body: JSON.stringify({ version, definition_version: definitionVersion }),
      }),
    save: (id: string, data: HandlerImAccount) =>
      request<HandlerImAccount>(`/im/accounts/${id}`, { method: 'PUT', body: JSON.stringify(data) }),
    disable: (id: string) => request<null>(`/im/accounts/${id}/disable`, { method: 'POST' }),
    delete: (id: string, version: number) => request<null>(`/im/accounts/${id}?version=${version}`, { method: 'DELETE' }),
    manifest: ({ name, description, file_replies, image_reading }: HandlerImManifestRequest) =>
      request('/im/manifest', { method: 'POST', body: JSON.stringify({ name, description, file_replies, image_reading }) }),
    deliveries: (id: string) => request<StoreImOutbound[]>(`/im/accounts/${id}/deliveries`),
    resolve: (id: string, message: string, data: HandlerImResolution) =>
      request<null>(`/im/accounts/${id}/deliveries/${message}`, { method: 'POST', body: JSON.stringify(data) }),
    // The dictionary is cached for a day. Keep the previous full table out of new sessions.
    emoji: () => request<Record<string, string>>('/im/emoji?v=1'),
    history: (id: string, runIds?: string[]) => {
      const query = runIds === undefined ? '' : '?run_ids=' + encodeURIComponent(runIds.join(','));
      return request<HandlerImHistory>(`/im/sessions/${id}${query}`);
    },
  },
  runs: {
    // Queues input on a live run; 409 when the run is paused, starting or over.
    inject: (runId: string, body: { queue: InjectQueue; input: string; intent?: 'local' | 'slack'; input_id?: string }) =>
      request<{ run_id: string; queue: string }>(`/runs/${runId}/inject`, { method: 'POST', body: JSON.stringify(body) }),
  },
  tasks: {
    // One page across every session, newest first ({items, total}), for the
    // hub's Runs view: kind narrows, live keeps working / input_required rows,
    // limit/offset page.
    list: (q: { kind?: string; live?: boolean; limit?: number; offset?: number } = {}) => {
      const p = new URLSearchParams();
      if (q.kind) p.set('kind', q.kind);
      if (q.live) p.set('live', 'true');
      if (q.limit) p.set('limit', String(q.limit));
      if (q.offset) p.set('offset', String(q.offset));
      const qs = p.toString();
      return request(`/tasks${qs ? '?' + qs : ''}`);
    },
    stop: (id: string | number, graceful = false) => request<BridgeTaskInfo>(`/tasks/${id}/stop`, { method: 'POST', body: JSON.stringify({ graceful }) }),
    retry: (id: string | number) => request<BridgeTaskInfo>(`/tasks/${id}/retry`, { method: 'POST' }),
    // Hides a finished task from the chat strip; the panel keeps it, a retry
    // brings it back.
    dismiss: (id: string | number) => request<StoreTask>(`/tasks/${id}/dismiss`, { method: 'POST' }),
  },
  sandboxes: {
    list: () => call(o => sdk.listSandboxes(o)),
    get: (id: string | number) => call(o => sdk.getSandbox({ ...o, path: { id: String(id) } })),
    create: (data: HandlerSandboxReq) => call(o => sdk.createSandbox({ ...o, body: data })),
    update: (id: string | number, data: HandlerSandboxReq, row?: Review) => call(o => sdk.replaceSandbox({
      ...o, path: { id: String(id) }, body: data, headers: reviewed(row),
    })),
    delete: (id: string | number, row?: Review) => call(o => sdk.deleteSandbox({
      ...o, path: { id: String(id) }, headers: reviewed(row),
    })).then(() => null),
    test: (id: string | number, row: Review) => call(o => sdk.testSandbox({ ...o, path: { id: String(id) }, headers: reviewed(row) })),
  },
  chatgpt: {
    login: (id: string, row?: Review) => call(o => sdk.startChatGpt({ ...o, path: { id }, headers: reviewed(row) })),
    complete: (id: string, redirect_url: string, row?: Review) =>
      call(o => sdk.completeChatGpt({ ...o, path: { id }, body: { redirect_url }, headers: reviewed(row) })),
    logout: (id: string, row?: Review) => call(o => sdk.logoutChatGpt({ ...o, path: { id }, headers: reviewed(row) })),
  },
};

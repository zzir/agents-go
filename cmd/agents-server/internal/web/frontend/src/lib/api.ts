import type { HandlerMcpServerInput, HandlerProviderInput, HandlerSandboxReq, HandlerStorageReq, HandlerStorageWrite, HandlerWorkspaceReq, HandlerAgentInput, HandlerGuardrailInput, HandlerSkillReq, StoreSkillReview, HandlerRunWorkflowReq, HandlerTriggerReq, HandlerWorkflowInput } from '@/generated/api/types.gen';
import type { WorkflowFormData } from '@/features/workflows/WorkflowForm';
import * as sdk from '@/generated/api/sdk.gen';
import { BASE, call, cascade, reviewed, type Review, identity, rawFetch, setToken, clearToken } from './api/transport';
export { TOKEN_KEY, clearToken, getToken, setToken, tokenChanged } from './api/transport';
import type {
  HandlerApproveAllRequest,
  HandlerImAccount,
  HandlerImHistory,
  HandlerImIntervention,
  HandlerImManifestRequest,
  HandlerImOverview,
  HandlerImResolution,
  HandlerImScheduleView,
  HandlerMemoryReq,
  HandlerSessionMemoryInfo,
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
  approvals: () => call(o => sdk.listApprovals(o)),
  sessions: {
    get: (id: string | number) => call(o => sdk.getSession({ ...o, path: { id: String(id) } })),
    list: (opts: { limit?: number; before?: string; q?: string; origin?: SessionOrigin; attention?: boolean } = {}) =>
      call(o => sdk.listSessions({ ...o, query: {
        limit: opts.limit, before: opts.before, q: opts.q || undefined,
        origin: opts.origin === 'all' ? undefined : opts.origin, attention: opts.attention || undefined,
      } })),
    listAll: () => call(o => sdk.listSessions({ ...o, query: { all: true } })),
    setOwner: (id: string, user_id: string, row: Review) =>
      call(o => sdk.setSessionOwner({ ...o, path: { id }, body: { user_id }, headers: cascade(row) })),
    create: (body: { name?: string; agent_config_id?: string } = {}) => call(o => sdk.createSession({ ...o, body })),
    update: (id: string, name: string, row: Review) =>
      call(o => sdk.patchSession({ ...o, path: { id }, body: { name }, headers: reviewed(row) })),
    pin: (id: string, pinned: boolean, row?: Review) =>
      call(o => sdk.patchSession({ ...o, path: { id }, body: { pinned }, headers: reviewed(row) })),
    delete: (id: string, row?: Review) => call(o => sdk.deleteSession({ ...o, path: { id }, headers: cascade(row) })),
    messages: (id: string | number) => call(o => sdk.listSessionMessages({ ...o, path: { id: String(id) } })),
    messagePage: (id: string, cursor?: { before: string } | { after: string }) =>
      call(o => sdk.getSessionMessagePage({ ...o, path: { id }, query: cursor })),
    tasks: (id: string | number) => call(o => sdk.listSessionTasks({ ...o, path: { id: String(id) } })),
    traces: (id: string | number, opts?: { summary?: boolean; runLimit?: number; before?: string }) =>
      call(o => sdk.listSessionTraces({ ...o, path: { id: String(id) }, query: {
        summary: opts?.summary, run_limit: opts?.runLimit, before_id: opts?.before,
      } })),
    traceSpan: (id: string | number, span_id: string) => call(o => sdk.getTraceSpan({ ...o, path: { id: String(id), span_id } })),
    context: (id: string | number) => call(o => sdk.getSessionContext({ ...o, path: { id: String(id) } })),
    notes: (id: string, scope?: 'session' | 'user') => scope
      ? call(o => sdk.generateSessionMemoryProposal({ ...o, path: { id }, query: { scope } }))
      : call(o => sdk.getSessionMemoryProposal({ ...o, path: { id } })),
    decideNotes: (id: string, proposal: string, approve: boolean, scope: 'session' | 'user') =>
      call(o => sdk.decideSessionMemoryProposal({ ...o, path: { id, proposal }, body: { approve, scope } })),
    summary: (id: string, generate = false) => generate
      ? call(o => sdk.refreshSessionSummary({ ...o, path: { id } }))
      : call(o => sdk.getSessionSummary({ ...o, path: { id } })),
    compact: (id: string | number) => call(o => sdk.compactSession({ ...o, path: { id: String(id) } })),
    memoryKey: (id: string | number, key: string) => call(o => sdk.getSessionMemory({ ...o, path: { id: String(id), key } })),
    approvals: (id: string | number) => call(o => sdk.listSessionApprovals({ ...o, path: { id: String(id) } })),
    approveAll: (id: string | number, body: ApproveAllRequest) =>
      call(o => sdk.approveBatch({ ...o, path: { id: String(id) }, body })),
    branch: (id: string | number, entry_id: string) => call(o => sdk.branchSession({ ...o, path: { id: String(id) }, body: { entry_id } })),
    fork: (id: string | number, message_id?: string, opts?: { exclusive?: boolean; label?: string }) =>
      call(o => sdk.forkSession({ ...o, path: { id: String(id) }, body: { message_id, ...opts } })),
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
      call(o => sdk.injectRun({ ...o, path: { id: runId }, body })),
  },
  tasks: {
    list: (query: { kind?: string; live?: boolean; limit?: number; offset?: number } = {}) =>
      call(o => sdk.listTasks({ ...o, query })),
    stop: (id: string | number, graceful = false) => call(o => sdk.stopTask({ ...o, path: { id: String(id) }, body: { graceful } })),
    retry: (id: string | number) => call(o => sdk.retryTask({ ...o, path: { id: String(id) } })),
    dismiss: (id: string | number) => call(o => sdk.dismissTask({ ...o, path: { id: String(id) } })),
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

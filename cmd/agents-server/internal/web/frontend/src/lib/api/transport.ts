import { createClient, type Client } from '@/generated/api/client';
import { clearResponses } from '../apiCache';

export const BASE = '/api/v1';
export const TOKEN_KEY = 'auth_token';

function storedToken(): string {
  return localStorage.getItem(TOKEN_KEY) || sessionStorage.getItem(TOKEN_KEY) || '';
}

let epoch = 0;
let pageToken: string | undefined;

export function tokenChanged(): boolean {
  return pageToken !== undefined && storedToken() !== pageToken;
}

export function getToken(): string {
  const token = storedToken();
  pageToken ??= token;
  return token === pageToken ? token : '';
}

function changeIdentity(token: string): void {
  ++epoch;
  pageToken = token;
  clearResponses();
}

export function setToken(t: string, opts: { persist: boolean }): void {
  (opts.persist ? sessionStorage : localStorage).removeItem(TOKEN_KEY);
  (opts.persist ? localStorage : sessionStorage).setItem(TOKEN_KEY, t);
  changeIdentity(t);
}

export function clearToken(): void {
  if (tokenChanged()) return;
  localStorage.removeItem(TOKEN_KEY);
  sessionStorage.removeItem(TOKEN_KEY);
  changeIdentity('');
}

export class ApiError extends Error {
  constructor(message: string, readonly status: number, readonly code?: string) {
    super(message);
  }
}

// Capture before the SDK's first await. Check at dispatch, after reading
// headers and after decoding. One request never borrows a later login.
export function identity() {
  const token = getToken();
  const captured = epoch;
  const check = () => {
    if (captured !== epoch || tokenChanged() || token !== getToken()) {
      throw new ApiError('unauthorized', 401, 'account_changed');
    }
  };
  check();
  return { token, check };
}

async function checked(res: Response, auth: ReturnType<typeof identity>, profile: boolean, anonymous: boolean): Promise<Response> {
  auth.check();
  if (res.ok) return res;
  if (!anonymous && (res.status === 401 || (profile && res.status === 403))) {
    clearToken();
    window.dispatchEvent(new Event('auth:logout'));
    throw new ApiError('unauthorized', res.status, 'unauthorized');
  }
  const body = await res.json().catch(() => null);
  auth.check();
  const error = body?.error;
  const message = error?.message || (typeof error === 'string' && error) || res.statusText || 'HTTP ' + res.status;
  throw new ApiError(message, res.status, error?.code);
}

export interface Review { revision?: string; set_revision?: string }

export function reviewed(row: Review) {
  if (!row?.revision) throw new Error('Refresh and review the current record.');
  return { 'Expected-Revision': row.revision };
}

export function cascade(row: Review) {
  if (!row?.set_revision) throw new Error('Refresh and review related records.');
  return { ...reviewed(row), 'Expected-Set-Revision': row.set_revision };
}

interface Call { client: Client; throwOnError: true }

// Each invocation owns its credentials, abort signal and response. A 204
// has no JSON payload even when the generator supplies a placeholder.
export async function call<T>(send: (opts: Call) => Promise<{ data: T; response: Response }>, anonymous = false): Promise<T> {
  const auth = identity();
  const baseUrl = new URL(BASE, location.origin).href;
  const client = createClient({
    baseUrl, parseAs: 'json', redirect: 'error',
    fetch: async input => {
      if (!(input instanceof Request) || !input.url.startsWith(baseUrl + '/')) throw new Error('Unexpected API destination');
      auth.check();
      input.headers.delete('Authorization');
      if (!anonymous && auth.token) input.headers.set('Authorization', 'Bearer ' + auth.token);
      const res = await checked(await fetch(input), auth, new URL(input.url).pathname === BASE + '/auth/me', anonymous);
      // The generated client otherwise turns an empty success body into {}.
      if (res.status !== 204 && (!res.body || res.headers.get('content-length') === '0')) {
        throw new Error('Missing API response. Reload before retrying.');
      }
      return res;
    },
  });
  const result = await send({ client, throwOnError: true });
  auth.check();
  return result.data;
}

export async function rawFetch(path: string, opts: RequestInit = {}): Promise<Response> {
  const auth = identity();
  const headers = new Headers(opts.headers);
  if (auth.token) headers.set('Authorization', 'Bearer ' + auth.token);
  return checked(await fetch(BASE + path, { ...opts, redirect: 'error', headers }), auth, path === '/auth/me', false);
}

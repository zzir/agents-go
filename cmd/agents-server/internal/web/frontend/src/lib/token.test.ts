// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { TOKEN_KEY, api, clearToken, exchangeCode, getToken, login, logout, setToken, tokenChanged } from '@/lib/api';

beforeEach(() => { localStorage.clear(); sessionStorage.clear(); });
afterEach(() => { vi.unstubAllGlobals(); });

describe('token storage', () => {
  it('persists an OAuth session across tabs and a token-mode login within one', () => {
    setToken('t1', { persist: true });
    expect(localStorage.getItem(TOKEN_KEY)).toBe('t1');
    expect(sessionStorage.getItem(TOKEN_KEY)).toBeNull();
    expect(getToken()).toBe('t1');

    setToken('t2', { persist: false });
    expect(sessionStorage.getItem(TOKEN_KEY)).toBe('t2');
    // One credential at a time: the other storage is emptied.
    expect(localStorage.getItem(TOKEN_KEY)).toBeNull();
    expect(getToken()).toBe('t2');
  });
  it('clears both', () => {
    setToken('t1', { persist: true });
    clearToken();
    expect(getToken()).toBe('');
    expect(localStorage.getItem(TOKEN_KEY)).toBeNull();
  });
});

describe('account changes', () => {
  it('blocks old drafts before another tab’s storage event and leaves its new login intact', async () => {
    setToken('first', { persist: true });
    const fetch = vi.fn();
    vi.stubGlobal('fetch', fetch);
    localStorage.setItem(TOKEN_KEY, 'second');
    expect(tokenChanged()).toBe(true);
    expect(getToken()).toBe('');
    await expect(api.sessions.create()).rejects.toThrow();
    expect(fetch).not.toHaveBeenCalled();
    clearToken();
    expect(localStorage.getItem(TOKEN_KEY)).toBe('second');
  });

  it('keeps the login when a member lacks permission for an operation', async () => {
    setToken('member', { persist: true });
    vi.stubGlobal('fetch', async () => new Response(null, { status: 403 }));
    await expect(api.auth.users.list()).rejects.toMatchObject({ status: 403 });
    expect(getToken()).toBe('member');
  });

  it.each([401, 403])('only signs out the account whose profile request returned %i', async status => {
    const logout = vi.fn();
    window.addEventListener('auth:logout', logout);
    try {
      vi.stubGlobal('fetch', async () => new Response(null, { status }));
      setToken('first', { persist: true });
      const stale = api.auth.me();
      setToken('second', { persist: true });
      await expect(stale).rejects.toThrow('unauthorized');
      expect(getToken()).toBe('second');
      expect(logout).not.toHaveBeenCalled();
      await expect(api.auth.me()).rejects.toThrow('unauthorized');
      expect(getToken()).toBe('');
      expect(logout).toHaveBeenCalledOnce();
    } finally {
      window.removeEventListener('auth:logout', logout);
    }
  });
});


describe('generated server request', () => {
  const info = { version: 'test', timezone: 'UTC', credentials_sealed: false };
  beforeEach(() => setToken('first', { persist: true }));

  it('sends a single same-origin bearer and decodes required fields', async () => {
    const send = vi.fn(async (r: Request) => {
      expect(r.url).toBe(location.origin + '/api/v1/server');
      expect(r.method).toBe('GET');
      expect(r.headers.get('authorization')).toBe('Bearer first');
      expect(r.headers.has('content-type')).toBe(false);
      return Response.json(info);
    });
    vi.stubGlobal('fetch', send);
    expect(await api.server()).toEqual(info);
    expect(send).toHaveBeenCalledOnce();
  });

  it.each([401, 403, 502])('keeps status on non-JSON HTTP %d', async status => {
    vi.stubGlobal('fetch', async () => new Response('failure', { status }));
    await expect(api.server()).rejects.toMatchObject({ status });
    expect(getToken()).toBe(status === 401 ? '' : 'first');
  });

  it('rejects malformed success, network failure and cancellation without retry', async () => {
    const send = vi.fn().mockResolvedValueOnce(Response.json({}))
      .mockResolvedValueOnce(new Response('{'))
      .mockRejectedValueOnce(new TypeError('offline'))
      .mockImplementationOnce((r: Request) => r.signal.throwIfAborted());
    vi.stubGlobal('fetch', send);
    await expect(api.server()).rejects.toThrow('Invalid server');
    await expect(api.server()).rejects.toThrow();
    await expect(api.server()).rejects.toThrow('offline');
    const controller = new AbortController();
    const read = api.server(controller.signal);
    controller.abort();
    await expect(read).rejects.toMatchObject({ name: 'AbortError' });
    expect(send).toHaveBeenCalledTimes(4);
  });

  it.each(['tab', 'page'])('discards a %s identity change before dispatch and during decoding', async kind => {
    const replace = () => kind === 'page' ? setToken('second', { persist: true }) : localStorage.setItem(TOKEN_KEY, 'second');
    const send = vi.fn(async () => {
      const response = Response.json(info);
      vi.spyOn(response, 'text').mockImplementation(async () => {
        replace();
        return JSON.stringify(info);
      });
      return response;
    });
    vi.stubGlobal('fetch', send);
    const early = api.server();
    replace();
    await expect(early).rejects.toThrow('unauthorized');
    expect(send).not.toHaveBeenCalled();
    setToken('first', { persist: true });
    await expect(api.server()).rejects.toThrow('unauthorized');
    expect(send).toHaveBeenCalledOnce();
    expect(localStorage.getItem(TOKEN_KEY)).toBe('second');
  });
});

describe('authentication responses', () => {
  it('does not clear a newer login when an old logout finishes', async () => {
    setToken('first', { persist: true });
    let finish!: (res: Response) => void;
    vi.stubGlobal('fetch', () => new Promise<Response>(resolve => { finish = resolve; }));
    const pending = logout();
    await vi.waitFor(() => expect(finish).toBeTypeOf('function'));
    setToken('second', { persist: true });
    finish(new Response(null, { status: 204 }));
    await pending;
    expect(getToken()).toBe('second');
  });

  it('refuses missing or incomplete success responses without changing identity', async () => {
    setToken('first', { persist: true });
    const send = vi.fn()
      .mockResolvedValueOnce(new Response(null))
      .mockResolvedValueOnce(Response.json({}))
      .mockResolvedValueOnce(Response.json({ token: 'another' }));
    vi.stubGlobal('fetch', send);
    await expect(login('second')).rejects.toThrow('Missing API response');
    await expect(login('second')).rejects.toThrow('Invalid sign-in');
    await expect(exchangeCode('code')).rejects.toThrow('Invalid sign-in');
    expect(getToken()).toBe('first');
    expect(send).toHaveBeenCalledTimes(3);
  });
});

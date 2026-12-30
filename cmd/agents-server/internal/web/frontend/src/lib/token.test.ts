// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { TOKEN_KEY, api, clearToken, getToken, setToken, tokenChanged } from '@/lib/api';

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

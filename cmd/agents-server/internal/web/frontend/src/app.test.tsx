// @vitest-environment jsdom
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, it, vi } from 'vitest';
import { getToken, setToken } from './lib/api';
import Root from './app';

vi.mock('@primer/react', () => ({ Flash: 'div', Button: 'button' }));
vi.mock('@primer/react/experimental', () => ({}));
vi.mock('@/features/sessions/SessionList', () => ({ SessionList: () => null }));
vi.mock('@/features/chat/ChatView', () => ({ ChatView: () => null }));
vi.mock('@/theme/ThemeProvider', () => ({ ThemeProvider: 'main' }));
vi.mock('@/layout/LoginPage', () => ({ LoginPage: () => 'Sign in' }));

it.each([
  { persist: true, status: 401 },
  { persist: false, status: 403 },
])('reads the account once, retries a temporary failure and signs out on $status', async ({ persist, status }) => {
  const host = document.createElement('div');
  const root = createRoot(host);
  const fetch = vi.fn().mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(new Response(null, { status }));
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal('fetch', fetch);
  setToken('stored', { persist });
  try {
    await act(async () => root.render(<Root />));
    expect(fetch.mock.calls.map(([request]) => new URL(request.url).pathname)).toEqual(['/api/v1/auth/me']);
    expect(getToken()).toBe('stored');
    expect(host.textContent).toContain('Retry');
    await act(async () => Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'Retry')!.click());
    expect(fetch.mock.calls.map(([request]) => new URL(request.url).pathname)).toEqual(['/api/v1/auth/me', '/api/v1/auth/me']);
    expect(getToken()).toBe('');
    expect(host.textContent).toBe('Sign in');
  } finally {
    await act(async () => root.unmount());
    localStorage.clear();
    sessionStorage.clear();
    vi.unstubAllGlobals();
  }
});

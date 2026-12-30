// @vitest-environment jsdom
import { describe, it, expect, vi } from 'vitest';
import { act, createElement, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';

// Primer ships CSS the node loader cannot import; the page's own logic is
// what is under test.
vi.mock('@primer/react', () => ({
  Flash: 'div', Button: () => null, Heading: 'h1',
  FormControl: Object.assign(({ children }: { children: ReactNode }) => children, {
    Label: 'label', Caption: 'span', Validation: 'div',
  }),
}));
vi.mock('@/components/SecretInput', () => ({ SecretInput: () => null }));

import { LoginPage, providerLabel } from './LoginPage';

it('distinguishes a rejected auth token from temporary failures', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(Response.json({ mode: 'token' }))
    .mockResolvedValueOnce(new Response(null, { status: 401 }))
    .mockRejectedValueOnce(new TypeError('offline'))
    .mockResolvedValueOnce(new Response(null, { status: 503 })));
  const el = document.createElement('div');
  const root = createRoot(el);
  try {
    await act(async () => root.render(createElement(LoginPage, { onLogin: vi.fn() })));
    expect(el.querySelector('label')?.textContent).toBe('Auth token');
    expect(el.querySelector('span')?.textContent).toBe('Check server output or ask your admin.');
    for (const message of ['rejected', 'connection', 'unavailable']) {
      await act(async () => el.querySelector('form')!.requestSubmit());
      expect(el.querySelector('[role=alert]')?.textContent).toContain(message);
    }
  } finally {
    act(() => root.unmount());
    vi.unstubAllGlobals();
  }
});

describe('providerLabel', () => {
  it('spells a known provider the way it spells itself', () => {
    expect(providerLabel('google')).toBe('Google');
    expect(providerLabel('github')).toBe('GitHub');
  });

  it('capitalizes an unlisted one', () => {
    expect(providerLabel('okta')).toBe('Okta');
  });
});

// @vitest-environment jsdom
import { describe, it, expect, beforeAll, afterAll, afterEach, vi } from 'vitest';
import { act, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';

import { api } from '@/lib/api';
import { invalidate } from '@/lib/apiCache';
import { useRunnableAgents } from '@/lib/useRunnableAgents';
vi.mock('@/lib/me', () => ({ useMe: () => ({ me: { id: 'me', role: 'admin' } }) }));
vi.mock('@primer/react', () => ({
  Button: ({ children, onClick }: { children?: ReactNode; onClick?: () => void }) => <button type="button" onClick={onClick}>{children}</button>,
  Flash: ({ children }: { children?: ReactNode }) => <div>{children}</div>,
}));
vi.mock('@primer/react/experimental', () => ({
  Blankslate: Object.assign(({ children }: { children: ReactNode }) => children, {
    Heading: 'h2', Visual: 'span', Description: 'p',
  }),
}));
import { FirstMileCard, composerGate } from '@/features/chat/FirstMile';

const g = globalThis as Record<string, unknown>;
let savedActEnv: unknown;
beforeAll(() => { savedActEnv = g.IS_REACT_ACT_ENVIRONMENT; g.IS_REACT_ACT_ENVIRONMENT = true; });
afterAll(() => { if (savedActEnv === undefined) delete g.IS_REACT_ACT_ENVIRONMENT; else g.IS_REACT_ACT_ENVIRONMENT = savedActEnv; });

describe('composerGate', () => {
  it('offers setup when an admin can only inspect the listed agents', async () => {
    const agents = [
      { revision: 'agent.1', set_revision: 'set', model: 'm', skills: [], name: 'Example', id: 'other', scope: 'private', owner_id: 'member' },
      { revision: 'agent.1', set_revision: 'set', model: 'm', skills: [], name: 'Example', id: 'decision', scope: 'global', behavior: { purpose: 'decision' } },
    ];
    const list = vi.spyOn(api.agents, 'list').mockResolvedValue(agents);
    function Gate() {
      const { data, error } = useRunnableAgents<{ id: string }>();
      return <span>{composerGate(data, error).state}</span>;
    }
    const host = document.createElement('div');
    const root = createRoot(host);
    try {
      await act(async () => root.render(<Gate />));
      expect(host.textContent).toBe('none');
      for (const agent of [{ revision: 'agent.1', set_revision: 'set', model: 'm', skills: [], name: 'Example', id: 'mine', owner_id: 'me' }, { revision: 'agent.1', set_revision: 'set', model: 'm', skills: [], name: 'Example', id: 'shared', scope: 'global' }]) {
        list.mockResolvedValue([...agents, agent]);
        await act(async () => invalidate('agents'));
        expect(host.textContent).toBe('ready');
      }
    } finally {
      act(() => root.unmount());
      invalidate('agents');
      list.mockRestore();
    }
  });

  // A list not yet in hand is never "no agents": the first-mile card and the
  // disabled composer wait for the answer.
  it('treats a null list as loading, or as the failure it was', () => {
    expect(composerGate(null, null).state).toBe('loading');
    expect(composerGate(null, 'boom').state).toBe('error');
    expect(composerGate(null, null).blocked).toBeTruthy();
  });

  it('blocks the composer only on an empty list', () => {
    expect(composerGate([], null)).toEqual({ state: 'none', blocked: expect.stringContaining('Settings') });
    expect(composerGate([{ id: 'a' }], null)).toEqual({ state: 'ready' });
  });
});

describe('FirstMileCard', () => {
  const host = document.createElement('div');
  let root: ReturnType<typeof createRoot>;
  const open = vi.fn();
  const render = () => act(async () => {
    root = createRoot(host);
    root.render(<FirstMileCard onSettingsOpen={open} />);
  });
  afterEach(() => {
    act(() => root.unmount());
    invalidate('providers');
    vi.restoreAllMocks();
    open.mockClear();
  });

  it.each([
    { providers: [], action: 'Connect a model', tab: 'providers' },
    { providers: [{ owner_id: 'me', api_key: '********' }], action: 'Create an agent', tab: 'agents' },
    { providers: [{ scope: 'global', auth_mode: 'chatgpt_login', chatgpt_logged_in: true }], action: 'Create an agent', tab: 'agents' },
    { providers: [{ owner_id: 'me', auth_mode: 'chatgpt_login' }], action: 'Finish connecting', tab: 'providers' },
    { providers: [{ owner_id: 'me' }], action: 'Finish connecting', tab: 'providers' },
    { providers: [{ owner_id: 'other', api_key: '********' }, { scope: 'global', owner_id: 'other' },
      { owner_id: 'me', api_key: '********', type: 'system_one' }], action: 'Connect a model', tab: 'providers' },
  ])('offers one next action, $action, for $providers', async ({ providers, action, tab }) => {
    vi.spyOn(api.providers, 'list').mockResolvedValue(providers.map((p, i) => ({ revision: 'p.1', id: String(i), name: 'Demo', type: 'openai', ...p })));
    await render();
    expect(host.querySelector('h2')?.textContent).toBe('Start your first chat');
    expect(host.textContent).toContain(action === 'Create an agent'
      ? 'Choose a model for your private agent.' : 'Use an API key or sign in to ChatGPT.');
    expect(host.textContent).not.toContain('Your first message');
    const buttons = host.querySelectorAll('button');
    expect(buttons).toHaveLength(1);
    expect(buttons[0].textContent).toBe(action);
    act(() => buttons[0].click());
    expect(open).toHaveBeenCalledExactlyOnceWith(tab, 'setup');
  });

  it('retries a failed provider lookup without mistaking it for an empty catalog', async () => {
    vi.spyOn(api.providers, 'list').mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce([]);
    await render();
    expect(host.textContent).toContain('Could not load providers');
    const retry = host.querySelector('button')!;
    expect(retry.textContent).toBe('Retry');
    await act(async () => retry.click());
    expect(host.querySelector('button')?.textContent).toBe('Connect a model');
  });
});

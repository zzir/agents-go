// @vitest-environment jsdom
import '@/features/agents/agentPanelMocks';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { invalidate } from '@/lib/apiCache';
import { toast } from '@/lib/toast';
import { ProviderPanel } from './ProviderPanel';

vi.mock('@/lib/me', () => ({ useMe: () => ({ me: { id: 'me', role: 'member' } }) }));
vi.mock('@/lib/toast', () => ({ toast: { info: vi.fn(), success: vi.fn(), error: vi.fn() } }));

const endpoint = 'https://proxy.example.com/v1';
const custom = { id: 'one', owner_id: 'me', name: 'Proxy', api_key: '********', base_url: endpoint };
const chatgpt = { id: 'two', owner_id: 'me', name: 'Account', auth_mode: 'chatgpt_login', chatgpt_logged_in: true };
let host: HTMLElement;
let root: ReturnType<typeof createRoot>;
const writes: Record<string, string>[] = [];
const button = (text: string) => [...host.querySelectorAll('button')].find(b => b.textContent === text)!;
const click = (target: string | HTMLElement) => act(async () => (typeof target === 'string' ? button(target) : target).click());
const field = (selector: string) => host.querySelector<HTMLInputElement>(selector)!;
const type = (el: HTMLInputElement, text: string) => act(() => {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(el, text);
  el.dispatchEvent(new Event('input', { bubbles: true }));
});

async function render(provider?: object) {
  vi.stubGlobal('fetch', async (url: string, options: RequestInit) => {
    if (url.endsWith('/provider-types')) return Response.json([
      { type: 'openai', auth_modes: ['chatgpt_login'] }, { type: 'anthropic', auth_modes: [] },
    ]);
    if (url.endsWith('/chatgpt/login')) return Response.json({ authorize_url: 'https://auth.example.com/' });
    if (url.endsWith('/test')) return Response.json(provider === chatgpt
      ? { ok: true, detail: 'chatgpt_logged_in' } : { ok: true, model_count: 7 });
    if (options.body) {
      writes.push(JSON.parse(String(options.body)));
      return Response.json({});
    }
    return Response.json(provider ? [provider] : []);
  });
  await act(async () => root.render(<ProviderPanel />));
}

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  invalidate(/.*/);
  writes.length = 0;
  host = document.createElement('div');
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  vi.unstubAllGlobals();
});

describe('Provider setup', () => {
  it('keeps the default URL implicit and the custom field collapsed until requested', async () => {
    await render();
    await click('New provider');
    expect(host.textContent).toContain('New provider');
    const details = host.querySelector('details')!;
    expect(details.open).toBe(false);
    const summary = details.querySelector('summary')!;
    expect(summary.textContent).toContain('OpenAI default');
    await click(summary);
    const url = field('details input');
    expect(url.placeholder).toBe('https://api.openai.com/v1');
    expect(url.value).toBe('');
    type(url, endpoint);
    await click(summary);
    expect(summary.textContent).toContain(endpoint);
    await click(summary);
    expect(url.value).toBe(endpoint);
    type(url, '');
    type(field('input'), 'Main');
    type(field('input[type=password]'), 'new-key');
    await click('Create provider');
    expect(writes).toEqual([{ name: 'Main', type: '', auth_mode: '', base_url: '', api_key: 'new-key' }]);
    expect(toast.success).toHaveBeenCalledWith(expect.stringContaining('actions menu and choose New agent'));
  });

  it('shows an existing endpoint immediately and warns before reusing a key on another host', async () => {
    await render(custom);
    await click('Edit');
    const url = field('input[placeholder^="https://"]');
    expect(url.value).toBe(endpoint);
    expect(url.closest('details:not([open])')).toBeNull();
    await click('Test connection');
    expect(host.textContent).toContain('7 models listed');
    type(url, endpoint + '/');
    expect(host.textContent).not.toContain('previous destination');
    type(url, 'https://other.example.com');
    expect(host.textContent).toContain('previous destination');
    expect(button('Test connection').disabled).toBe(true);
    type(field('input[type=password]'), 'replacement');
    await click('Save changes');
    expect(writes).toMatchObject([{ api_key: 'replacement', base_url: 'https://other.example.com' }]);
  });

  it.each(['View', 'Proxy'])('opens a shared provider read-only from %s', async entry => {
    await render({ ...custom, scope: 'global', owner_id: 'other', api_key: 'never-render-this' });
    await click(entry);
    expect(host.textContent).toContain('Provider details');
    expect(host.querySelector('dl')?.textContent).toContain(endpoint);
    expect(host.querySelector('input, select')).toBeNull();
    expect(host.innerHTML).not.toContain('never-render-this');
    expect(host.textContent).not.toContain('Test connection');
    expect(host.textContent).not.toContain('Save changes');
    await click('Back');
    expect(writes).toHaveLength(0);
  });

  it('clears API credentials when switching to ChatGPT and drops sign-in on Anthropic', async () => {
    await render(custom);
    await click('Edit');
    await click('ChatGPT sign-in');
    expect(host.querySelector('input[type=password],input[placeholder^="https://"]')).toBeNull();
    expect(host.textContent).toContain('choose Sign in');
    await click('Anthropic (Messages API)');
    expect(host.textContent).not.toContain('ChatGPT sign-in');
    expect(field('input[type=password]').value).toBe('');
    expect(field('input[placeholder="https://api.anthropic.com"]').value).toBe('');
    await click('Save changes');
    expect(writes).toMatchObject([{ type: 'anthropic', auth_mode: '', base_url: '', api_key: '' }]);
  });

  it('keeps Sign in outside the menu and accepts the callback with Enter', async () => {
    vi.stubGlobal('open', () => null);
    await render({ ...chatgpt, chatgpt_logged_in: false });
    expect(host.querySelector('.resource-row-meta')?.textContent).toBe('Not signed in to ChatGPT');
    expect(button('Sign in').closest('[role="menu"]')).toBeNull();
    expect(button('New agent')).toBeUndefined();
    await click('Sign in');
    const callback = field('input[aria-label="Paste the ChatGPT callback URL"]');
    const url = 'https://example.com/callback';
    type(callback, url);
    await act(async () => {
      callback.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    });
    expect(writes).toEqual([{ redirect_url: url }]);
  });

  it('reports the stored ChatGPT sign-in state in place of a model count', async () => {
    await render(chatgpt);
    expect(host.querySelector('.resource-row-meta')?.textContent).toBe('Signed in to ChatGPT');
    await click('Edit');
    await click('Test connection');
    expect(host.textContent).toContain('Signed in to ChatGPT');
    expect(host.textContent).not.toContain('models listed');
    await click('API key');
    expect(host.querySelector('details')!.open).toBe(false);
    expect(button('Test connection').disabled).toBe(true);
  });
});

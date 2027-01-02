// @vitest-environment jsdom
import { mockRequest } from '@/lib/api/mockRequest';
import '@/features/agents/agentPanelMocks';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { getCached, invalidate, publish } from '@/lib/apiCache';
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
const select = (name: string, value: string) => act(() => {
  const input = host.querySelector<HTMLSelectElement>('select[name=' + name + ']')!;
  input.value = value;
  input.dispatchEvent(new Event('change', { bubbles: true }));
});
const type = (el: HTMLInputElement, text: string) => act(() => {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(el, text);
  el.dispatchEvent(new Event('input', { bubbles: true }));
});

async function render(provider?: object) {
  vi.stubGlobal('fetch', async (input: Request | string, init?: RequestInit) => {
    const { url, opts: options } = await mockRequest(input, init);
    if (url.endsWith('/provider-types')) return Response.json([
      { type: 'system_one', decision_api: 'systemone' },
      { type: 'openai', auth_modes: ['chatgpt_login'], decision_api: 'decisions' }, { type: 'chat_completions', auth_modes: [] },
    ]);
    if (url.endsWith('/chatgpt/login')) return Response.json({ authorize_url: 'https://auth.example.com/' });
    if (url.endsWith('/test')) return Response.json(provider === chatgpt
      ? { ok: true, detail: 'chatgpt_logged_in' } : { ok: true, model_count: 7 });
    if (options.body) {
      writes.push(JSON.parse(String(options.body)));
      return Response.json({});
    }
    return Response.json(provider ? [{ ...provider, revision: "p.1" }] : []);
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
    expect(summary.textContent).toContain('Server default');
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

  it('keeps System One vendor neutral and tests only the saved destination', async () => {
    await render({ ...custom, type: 'system_one', base_url: 'https://api.typesafe.ai/v1' });
    await click('Edit');
    expect(host.textContent).not.toMatch(/Use Jev|Use Bailian|WORKSPACE/);
    expect(host.textContent).toContain('Decision models only');
    expect(field('details input').value).toBe('jev-1.16.0');
    expect(field('details input').closest('details')!.open).toBe(false);
    type(field('input[placeholder^="https://"]'), 'https://demo.cn-beijing.maas.aliyuncs.com/compatible-mode/v1');
    expect(field('details input').value).toBe('decision-model');
    expect(button('Test decision').disabled).toBe(true);
    expect(button('Save changes').disabled).toBe(true);
    expect(button('Test connection')).toBeUndefined();
  });

  it('identifies an invalid System One URL even before testing a connection', async () => {
    await render();
    await click('New provider');
    select('type', 'system_one');
    type(field('input'), 'Reviewer');
    type(field('input[type=password]'), 'test-key');
    const url = field('input[placeholder^="https://"]');
    for (const base of ['http://example.org', 'https://example.org/systemone', 'https://example.org/v1?test']) {
      type(url, base);
      expect(host.textContent).toContain('Enter an HTTPS API root');
      expect(button('Create provider').disabled).toBe(true);
    }
    type(url, 'https://example.org/v1');
    expect(host.textContent).not.toContain('Enter an HTTPS API root');
    expect(button('Create provider').disabled).toBe(false);
  });

  it('explains OpenAI decisions before save and hides the option for ChatGPT', async () => {
    await render();
    await click('New provider');
    expect(host.textContent).toContain('Responses and decision models');
    expect(button('Test decision')).toBeUndefined();
    select('auth_mode', 'chatgpt_login');
    expect(host.textContent).not.toContain('decision models');
  });

  it('groups connection and decision tests with the saved key and explains billing', async () => {
    await render(custom);
    await click('Edit');
    const tests = button('Test decision').closest('details')!;
    expect(tests.open).toBe(false);
    expect(tests.textContent).toContain('Charges may apply');
    expect(tests.querySelector('input')!.value).toBe('gpt-6-luna');
    expect(tests).toBe(button('Test connection').closest('details'));
    await click(tests.querySelector('summary')!);
    await click('Test decision');
    expect(host.textContent).toContain('Correct');
    select('auth_mode', 'chatgpt_login');
    expect(button('Test decision')).toBeUndefined();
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
    expect(button('Save changes').disabled).toBe(true);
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

  it('explains retired shared providers without exposing credentials or enabling actions', async () => {
    await render({ ...custom, scope: 'global', owner_id: 'other', type: 'anthropic', api_key: 'never-render-this' });
    expect(button('New agent')).toBeUndefined();
    await click('View');
    expect(host.textContent).toContain('Unsupported (anthropic)');
    expect(host.textContent).toContain('Ask the provider owner');
    expect(host.innerHTML).not.toContain('never-render-this');
    expect(host.querySelector('input, select')).toBeNull();
    expect(host.textContent).not.toContain('Test connection');
    expect(writes).toHaveLength(0);
  });

  it('saves a custom Chat Completions API root and key with no login option', async () => {
    await render();
    await click('New provider');
    select('type', 'chat_completions');
    expect(host.textContent).not.toContain('ChatGPT sign-in');
    const url = field('input[placeholder="https://api.openai.com/v1"]');
    expect(url.closest('details')).toBeNull();
    expect(host.textContent).toContain('without /chat/completions');
    type(url, endpoint);
    type(field('input'), 'Proxy');
    type(field('input[type=password]'), 'test-key');
    await click('Create provider');
    expect(writes).toEqual([{ name: 'Proxy', type: 'chat_completions', auth_mode: '', base_url: endpoint, api_key: 'test-key' }]);
  });

  it('keeps the current backend intact and resets the destination and model cache when switching', async () => {
    await render({ ...custom, type: 'openai' });
    publish('provider-models:one', ['old-model']);
    await click('Edit');
    select('type', '');
    expect(field('input[type=password]').value).toBe('********');
    expect(field('input[placeholder^="https://"]').value).toBe(endpoint);
    select('type', 'chat_completions');
    expect(field('input[type=password]').value).toBe('');
    expect(field('input[placeholder^="https://"]').value).toBe('');
    expect(host.textContent).toContain('removes the stored key');
    await click('Save changes');
    expect(writes).toMatchObject([{ type: 'chat_completions', auth_mode: '', base_url: '', api_key: '' }]);
    expect(getCached('provider-models:one')).toBeUndefined();
  });

  it('requires a deliberate backend choice and drops credentials from a retired provider', async () => {
    await render({ ...custom, type: 'anthropic' });
    expect(host.textContent).toContain('Reconfiguration required');
    expect(button('New agent')).toBeUndefined();
    await click('Edit');
    expect(button('Save changes').disabled).toBe(true);
    expect(host.textContent).not.toContain('Test connection');
    expect(host.querySelector('input[type=password]')).toBeNull();
    const typeField = host.querySelector<HTMLSelectElement>('[name=type]')!;
    expect(typeField.selectedOptions[0].textContent).toBe('Unsupported (anthropic)');
    select('type', 'chat_completions');
    expect(button('Test connection').disabled).toBe(true);
    expect(field('input[type=password]').value).toBe('');
    const url = field('input[placeholder^="https://"]');
    expect(url.value).toBe('');
    type(url, 'https://new.example/v1');
    type(field('input[type=password]'), 'replacement');
    await click('Save changes');
    expect(writes).toEqual([{ name: 'Proxy', type: 'chat_completions', auth_mode: '', base_url: 'https://new.example/v1', api_key: 'replacement' }]);
  });

  it('clears API credentials when switching to ChatGPT and drops sign-in on Chat Completions', async () => {
    await render(custom);
    await click('Edit');
    select('auth_mode', 'chatgpt_login');
    expect(host.querySelector('input[type=password],input[placeholder^="https://"]')).toBeNull();
    expect(host.textContent).toContain('choose Sign in');
    select('type', 'chat_completions');
    expect(host.textContent).not.toContain('ChatGPT sign-in');
    expect(field('input[type=password]').value).toBe('');
    expect(field('input[placeholder="https://api.openai.com/v1"]').value).toBe('');
    await click('Save changes');
    expect(writes).toMatchObject([{ type: 'chat_completions', auth_mode: '', base_url: '', api_key: '' }]);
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
    select('auth_mode', '');
    expect(host.querySelector('details')!.open).toBe(false);
    expect(button('Test connection').disabled).toBe(true);
  });
});

// @vitest-environment jsdom
import '@/features/agents/agentPanelMocks';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { invalidate } from '@/lib/apiCache';
import { UnsavedContext } from '@/lib/unsaved';
import { AgentConfigPanel } from '@/features/agents/AgentConfigPanel';
import { ProviderPanel } from '@/features/providers/ProviderPanel';
import { AgentSetup } from './AgentSetup';

vi.mock('@/lib/me', () => ({ useMe: () => ({ me: { id: 'me', role: 'admin' } }) }));
vi.mock('@/lib/toast', () => ({ toast: { info: vi.fn() } }));

const providers = [
  { id: 'team', name: 'Team', type: 'anthropic', scope: 'global', api_key: '********' },
  { id: 'mine', name: 'Mine', owner_id: 'me', auth_mode: 'chatgpt_login', chatgpt_logged_in: true },
  { id: 'pending', name: 'Pending', owner_id: 'me', auth_mode: 'chatgpt_login' },
  { id: 'keyless', name: 'Keyless', owner_id: 'me' },
  { id: 'other', name: 'Other', owner_id: 'other', scope: 'private', api_key: '********' },
];
const sharedAgent = { id: 'shared', name: 'Writer', provider_id: 'team', model: 'example', scope: 'global', owner_id: 'other' };
const writes: Record<string, unknown>[] = [];
const modelRequests: string[] = [];
let host: HTMLElement;
let root: ReturnType<typeof createRoot>;
const render = async (withAgents = true) => act(async () => root.render(
  <AgentSetup>
    <ProviderPanel />
    {withAgents && <section><AgentConfigPanel /></section>}
  </AgentSetup>,
));
const create = async (name: string) => act(async () =>
  host.querySelector<HTMLButtonElement>(`[aria-label="Create agent with ${name}"]`)!.click());
const action = async (name: string) => act(async () =>
  [...host.querySelectorAll<HTMLButtonElement>('section button')].find(b => b.textContent === name)!.click());
const provider = () => host.querySelector<HTMLSelectElement>('section [name=provider_id]')!;
const endpoint = () => provider().value;
const chooseProvider = (id: string) => act(async () => {
  provider().value = id;
  provider().dispatchEvent(new Event('change', { bubbles: true }));
});
const model = () => host.querySelector<HTMLInputElement>('section [name=model]')!;
const options = () => host.querySelectorAll<HTMLButtonElement>('section [role=option]');
const press = (key: string) => act(() => {
  model().dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
});
const nameField = () => host.querySelector<HTMLInputElement>('section .form-identity input')!;
const type = (input: HTMLInputElement, value: string) => act(() => {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value);
  input.dispatchEvent(new Event('input', { bubbles: true }));
});

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal('fetch', async (url: string, opts: RequestInit) => {
    if (opts.body) writes.push(JSON.parse(String(opts.body)));
    if (url === '/api/v1/providers') return Response.json(providers);
    if (url === '/api/v1/provider-types') return Response.json([{ type: 'anthropic', unsupported: ['service_tier'] }]);
    if (url === '/api/v1/agents') return Response.json([sharedAgent]);
    if (url.endsWith('/models')) modelRequests.push(url);
    if (url === '/api/v1/providers/team/models') return Response.json([
      { id: 'example', display_name: 'Standard' },
      { id: 'fast-v2', display_name: 'Swift', context_window: 4096, thinking_types: ['enabled'] },
    ]);
    return Response.json([]);
  });
  invalidate(/.*/);
  writes.length = 0;
  modelRequests.length = 0;
  window.history.replaceState(null, '', '#/session/s?settings=providers');
  host = document.body.appendChild(document.createElement('div'));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

describe('Provider to agent setup', () => {
  it('offers ready, referenceable providers and carries the choice across a lazy tab load', async () => {
    await render(false);
    const actions = [...host.querySelectorAll('button[aria-label^="Create agent with"]')];
    expect(actions.map(b => b.getAttribute('aria-label'))).toEqual(['Create agent with Team', 'Create agent with Mine']);
    await create('Mine');
    expect(location.hash).toBe('#/session/s?settings=agents');
    await render();
    expect(endpoint()).toBe('mine');
    expect(writes).toHaveLength(0);
    await action('Create agent');
    expect(writes).toMatchObject([{
      provider_id: 'mine', model: '', skills: [], approval: { approval_mode: 'never' },
      behavior: { max_tool_concurrency: 8, subagents: true },
    }]);
    await action('+ Add');
    expect(endpoint()).toBe('');
  });

  it('fills an empty endpoint in a draft but never replaces an existing choice', async () => {
    await render();
    await action('+ Add');
    type(nameField(), 'My draft');
    await create('Mine');
    expect(endpoint()).toBe('mine');
    await create('Team');
    expect(nameField().value).toBe('My draft');
    expect(endpoint()).toBe('mine');
    expect(writes).toHaveLength(0);
  });

  it('keeps an edit intact and offers one private fork action on a shared row', async () => {
    await render();
    await action('Edit');
    type(nameField(), 'Unsaved edit');
    await create('Mine');
    expect(nameField().value).toBe('Unsaved edit');
    expect(endpoint()).toBe('team');
    await action('Cancel');
    expect(host.querySelector('section')!.textContent).not.toContain('Fork');
    await action('Make a copy');
    expect(nameField().value).toBe('Writer-fork');
    expect(writes).toHaveLength(0);
    await action('Create agent');
    expect(writes[0]).toMatchObject({ name: 'Writer-fork', provider_id: 'team', model: 'example' });
    for (const key of ['id', 'scope', 'owner_id']) expect(writes[0]).not.toHaveProperty(key);
  });

  it('keeps an incompatible tier visible after a provider change until it is cleared', async () => {
    await render();
    await action('+ Add');
    const tier = () => host.querySelector<HTMLSelectElement>('section [name=service_tier]');
    const setTier = (value: string) => act(() => {
      const field = tier()!;
      field.value = value;
      field.dispatchEvent(new Event('change', { bubbles: true }));
    });
    await chooseProvider('mine');
    setTier('flex');
    await chooseProvider('team');
    expect(tier()!.value).toBe('flex');
    expect(host.textContent).toContain('This provider does not support service tiers');
    setTier('');
    expect(tier()).toBeNull();
    await action('Create agent');
    expect(writes[0].model_settings).toBe('');
  });

  it('requests only the selected provider, filters by display name and applies the chosen model capabilities', async () => {
    await render();
    await action('+ Add');
    expect(modelRequests).toEqual([]);
    await chooseProvider('team');
    expect(modelRequests).toEqual(['/api/v1/providers/team/models']);
    act(() => model().focus());
    expect(model().value).toBe('');
    expect(options()).toHaveLength(2);
    type(model(), 'WIF');
    expect(options()).toHaveLength(1);
    expect(options()[0].textContent).toContain('fast-v2');
    press('ArrowDown');
    expect(model().getAttribute('aria-activedescendant')).toBe(options()[0].id);
    press('Enter');
    expect(model().value).toBe('fast-v2');
    expect(options()).toHaveLength(0);
    await action('Create agent');
    expect(writes[0]).toMatchObject({
      provider_id: 'team', model: 'fast-v2', context_window: 4096, behavior: { thinking_mode: 'budget' },
    });
  });

  it('shows all alternatives on edit and accepts a custom ID alongside the listed models', async () => {
    await render();
    await action('Edit');
    act(() => host.querySelector<HTMLButtonElement>('[aria-label="Show all models"]')!.click());
    expect(document.activeElement).toBe(model());
    expect(options()).toHaveLength(2);
    act(() => model().blur());
    expect(options()).toHaveLength(0);
    act(() => model().focus());
    expect(options()).toHaveLength(2);
    press('ArrowDown');
    press('Escape');
    expect(options()).toHaveLength(0);
    expect(model().value).toBe('example');
    type(model(), 'custom/team.model');
    expect(options()).toHaveLength(0);
    await action('Save changes');
    expect(writes[0]).toMatchObject({ model: 'custom/team.model', provider_id: 'team' });
  });

  it('retains a copied model when switching to a provider that cannot list models', async () => {
    await render();
    await action('Make a copy');
    await chooseProvider('mine');
    act(() => model().focus());
    expect(options()).toHaveLength(0);
    expect(model().value).toBe('example');
    type(model(), 'local:model');
    await action('Create agent');
    expect(writes[0]).toMatchObject({ model: 'local:model', provider_id: 'mine' });
  });

  it('lets a newly linked provider offer models by ID without selecting one automatically', async () => {
    await render();
    await create('Team');
    expect(model().value).toBe('');
    type(model(), 'V2');
    expect(options()).toHaveLength(1);
    act(() => options()[0].click());
    expect(model().value).toBe('fast-v2');
    expect(writes).toHaveLength(0);
  });

  it('marks a mouse selection as an unsaved edit even with no typing', async () => {
    const registry = { set: vi.fn(), any: () => false };
    await act(async () => root.render(
      <UnsavedContext value={registry}><section><AgentConfigPanel /></section></UnsavedContext>,
    ));
    await action('Edit');
    act(() => model().focus());
    expect(registry.set).not.toHaveBeenCalledWith(expect.any(String), true);
    act(() => options()[1].click());
    expect(model().value).toBe('fast-v2');
    expect(registry.set).toHaveBeenCalledWith(expect.any(String), true);
  });
});

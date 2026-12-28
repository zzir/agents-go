// @vitest-environment jsdom
import { mockPanelWidth } from '@/features/agents/agentPanelMocks';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { api } from '@/lib/api';
import { invalidate } from '@/lib/apiCache';
import { UnsavedContext } from '@/lib/unsaved';
import { AgentConfigPanel } from '@/features/agents/AgentConfigPanel';
import { ProviderPanel } from '@/features/providers/ProviderPanel';
import { DecisionEvaluation } from './DecisionEvaluation';
import { AgentSetup } from './AgentSetup';

vi.mock('@/lib/me', () => ({ useMe: () => ({ me: { id: 'me', role: 'admin' } }) }));
vi.mock('@/lib/toast', () => ({ toast: { info: vi.fn() } }));

const providers = [
  { id: 'team', name: 'Team', type: 'chat_completions', scope: 'global', api_key: '********' },
  { id: 'old', name: 'Old', type: 'anthropic', scope: 'global', api_key: '********' },
  { id: 'mine', name: 'Mine', owner_id: 'me', auth_mode: 'chatgpt_login', chatgpt_logged_in: true },
  { id: 'pending', name: 'Pending', owner_id: 'me', auth_mode: 'chatgpt_login' },
  { id: 'keyless', name: 'Keyless', owner_id: 'me' },
  { id: 'other', name: 'Other', owner_id: 'other', scope: 'private', api_key: '********' },
];
const sharedAgent = { id: 'shared', name: 'Writer', provider_id: 'team', model: 'example', scope: 'global', owner_id: 'other' };
let agent: Record<string, unknown>;
let unsupported: string[];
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
const agentItem = (name: string, label: string) => {
  const row = host.querySelector(`li [aria-label="Actions for ${name}"]`)!.closest('li')!;
  return [...row.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find(b => b.textContent === label);
};
const newAgentItem = (name: string) => agentItem(name, 'New agent');
const create = async (name: string) => act(async () => newAgentItem(name)!.click());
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
  agent = sharedAgent;
  unsupported = ['reasoning.summary', 'response_include'];
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal('fetch', async (url: string, opts: RequestInit) => {
    if (opts.body) writes.push(JSON.parse(String(opts.body)));
    if (url === '/api/v1/providers') return Response.json(providers);
    if (url === '/api/v1/provider-types') return Response.json([{ type: 'chat_completions', unsupported }, { type: 'openai', decision_api: 'decisions' }, { type: 'system_one', decision_api: 'systemone' }]);
    if (url === '/api/v1/agents') return Response.json([agent]);
    if (url.endsWith('/models')) modelRequests.push(url);
    if (url === '/api/v1/providers/team/models') return Response.json([
      { id: 'example' },
      { id: 'deepseek-flash' },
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
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe('Provider to agent setup', () => {
  it('searches providers without matching credentials and keeps one agent menu across layouts', async () => {
    const resize = mockPanelWidth();
    await render();
    const table = () => host.querySelector<HTMLTableElement>('section table');
    const search = host.querySelector<HTMLInputElement>('input[aria-label="Search agents"]')!;
    type(search, '********');
    expect(table()).toBeNull();
    type(search, 'tEaM');
    const titleId = table()!.getAttribute('aria-labelledby')!;
    expect(document.getElementById(titleId)?.textContent).toBe('Agents');
    const headers = table()!.querySelectorAll('thead th[scope="col"]');
    expect([...headers].map(h => h.textContent)).toEqual(['Agent', 'Model', 'Provider', '']);
    const row = table()!.tBodies[0].rows[0];
    expect(row.querySelector('th[scope="row"] button')?.textContent).toBe('Writer');
    expect(row.cells[1].textContent).toBe('example');
    expect(row.cells[2].textContent).toBe('Team');
    expect(row.cells[3].querySelector('button[aria-label="Actions for Writer"]')).not.toBeNull();
    act(() => resize(380));
    expect(table()).toBeNull();
    expect(host.querySelector('section ul')?.getAttribute('aria-labelledby')).toBe(titleId);
    const item = host.querySelector('section ul > li')!;
    expect(item.textContent).toContain('example · Team');
    expect(item.querySelector('.resource-summary [aria-hidden="true"]')?.textContent?.trim()).toBe('·');
    expect(item.querySelectorAll('[aria-label="Actions for Writer"]')).toHaveLength(1);
    expect(search.value).toBe('tEaM');
    await action('Make a copy');
    expect(nameField().value).toBe('Writer-fork');
  });

  it('keeps the full agent description available when the list clips it', async () => {
    const description = 'Research project updates and summarize support requests. '.repeat(5) + 'Searchable ending';
    agent = { ...sharedAgent, description };
    await render();
    type(host.querySelector<HTMLInputElement>('input[aria-label="Search agents"]')!, 'searchable ending');
    const preview = host.querySelector<HTMLElement>('section tbody th .resource-row-sub')!;
    expect(preview.textContent).toBe(description);
    expect(preview.classList.contains('list-clip')).toBe(true);
    expect(preview.title).toBe('');
  });

  it('shows every matching agent without pagination at either width', async () => {
    const resize = mockPanelWidth();
    vi.spyOn(api.agents, 'list').mockResolvedValueOnce(Array.from({ length: 51 }, (_, i) => ({
      ...sharedAgent, id: String(i), name: 'Writer ' + i, description: 'Drafts copy',
    })));
    await render();
    type(host.querySelector<HTMLInputElement>('input[aria-label="Search agents"]')!, 'writer');
    expect(host.querySelectorAll('section tbody tr')).toHaveLength(51);
    expect(host.querySelector('section tbody')!.textContent).toContain('Drafts copy');
    expect(host.querySelector('section nav')).toBeNull();
    act(() => resize(380));
    expect(host.querySelectorAll('section ul > li')).toHaveLength(51);
    expect(host.querySelector('section ul')!.textContent).not.toContain('Drafts copy');
    expect(host.querySelector('section nav')).toBeNull();
  });

  it('offers ready, referenceable providers and carries the choice across a lazy tab load', async () => {
    await render(false);
    expect(providers.map(p => p.name).filter(newAgentItem)).toEqual(['Team', 'Mine']);
    expect(host.textContent).not.toContain('Create agent');
    await create('Mine');
    expect(location.hash).toBe('#/session/s?settings=agents');
    await render();
    expect(endpoint()).toBe('mine');
    expect(writes).toHaveLength(0);
    await action('Create agent');
    expect(writes).toHaveLength(0);
    type(nameField(), 'Researcher');
    type(model(), 'test.model');
    await action('Create agent');
    expect(writes).toMatchObject([{
      provider_id: 'mine', model: 'test.model', skills: [], approval: { approval_mode: 'never' },
      behavior: { max_tool_concurrency: 8, subagents: false },
    }]);
    await action('New agent');
    expect(endpoint()).toBe('');
  });

  it('fills an empty endpoint in a draft but never replaces an existing choice', async () => {
    await render();
    await action('New agent');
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
    const copy = [...host.querySelectorAll('section tr button')].filter(b => b.textContent === 'Make a copy');
    expect(copy).toHaveLength(1);
    expect(copy[0].getAttribute('role')).toBe('menuitem');
    await action('Make a copy');
    expect(nameField().value).toBe('Writer-fork');
    expect(writes).toHaveLength(0);
    await action('Create agent');
    expect(writes[0]).toMatchObject({ name: 'Writer-fork', provider_id: 'team', model: 'example' });
    for (const key of ['id', 'scope', 'owner_id']) expect(writes[0]).not.toHaveProperty(key);
  });

  it('requires replacing a retired primary and fallback before saving and skips their model listings', async () => {
    agent = { ...sharedAgent, provider_id: 'old', resilience: { fallback_models: [{ provider_id: 'old' }] } };
    await render();
    await action('Edit');
    const save = () => [...host.querySelectorAll<HTMLButtonElement>('section button')].find(b => b.textContent === 'Save changes')!;
    expect(save().disabled).toBe(true);
    expect(modelRequests).toEqual([]);
    expect(provider().selectedOptions[0].textContent).toBe('Old (unsupported)');
    expect(host.textContent).toContain('reconfigure this backend');
    await chooseProvider('team');
    expect(save().disabled).toBe(true);
    expect(host.textContent).toContain('Change or remove the unsupported fallback');
    expect(Array.from(provider().options, o => o.value)).not.toContain('old');
    const fallback = host.querySelector<HTMLSelectElement>('[aria-label="Fallback 1 endpoint"]')!;
    expect(fallback.selectedOptions[0].textContent).toBe('Old (unsupported)');
    act(() => {
      fallback.value = 'team';
      fallback.dispatchEvent(new Event('change', { bubbles: true }));
    });
    await action('Save changes');
    expect(writes[0]).toMatchObject({ provider_id: 'team', resilience: { fallback_models: [{ provider_id: 'team' }] } });
  });

  it('keeps an incompatible tier visible after a provider change until it is cleared', async () => {
    unsupported = ['service_tier'];
    await render();
    await action('New agent');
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
    type(nameField(), 'Researcher');
    type(model(), 'test.model');
    await action('Create agent');
    expect(writes[0].model_settings).toBe('');
  });

  it('filters by model ID and keeps user settings for Chat Completions', async () => {
    await render();
    await action('New agent');
    expect(modelRequests).toEqual([]);
    await chooseProvider('team');
    expect(modelRequests).toEqual(['/api/v1/providers/team/models']);
    expect(host.textContent).toContain('reasoning.summary, response_include');
    const effort = host.querySelector<HTMLSelectElement>('section [name=reasoning_effort]')!;
    const tier = host.querySelector<HTMLSelectElement>('section [name=service_tier]')!;
    act(() => {
      effort.value = 'high';
      effort.dispatchEvent(new Event('change', { bubbles: true }));
      tier.value = 'auto';
      tier.dispatchEvent(new Event('change', { bubbles: true }));
    });
    type(host.querySelector<HTMLInputElement>('section [name=context_window]')!, '8192');
    act(() => model().focus());
    expect(model().value).toBe('');
    expect(options()).toHaveLength(2);
    type(model(), 'DEEP');
    expect(options()).toHaveLength(1);
    expect(options()[0].textContent).toBe('deepseek-flash');
    press('ArrowDown');
    expect(model().getAttribute('aria-activedescendant')).toBe(options()[0].id);
    press('Enter');
    expect(model().value).toBe('deepseek-flash');
    expect(options()).toHaveLength(0);
    type(nameField(), 'Researcher');
    await action('Create agent');
    expect(writes[0]).toMatchObject({
      provider_id: 'team', model: 'deepseek-flash', context_window: 8192,
    });
    expect(JSON.parse(String(writes[0].model_settings))).toEqual({ reasoning: { effort: 'high' }, service_tier: 'auto' });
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
    const outerEscape = vi.fn();
    document.addEventListener('keydown', outerEscape);
    press('Escape');
    expect(outerEscape).not.toHaveBeenCalled();
    press('Escape');
    document.removeEventListener('keydown', outerEscape);
    expect(outerEscape).toHaveBeenCalledOnce();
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
    type(model(), 'FLASH');
    expect(options()).toHaveLength(1);
    act(() => options()[0].click());
    expect(model().value).toBe('deepseek-flash');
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
    expect(model().value).toBe('deepseek-flash');
    expect(registry.set).toHaveBeenCalledWith(expect.any(String), true);
  });
});

it.each([
  ['system_one', 'https://api.typesafe.ai/v1', 'jev-1.16.0'],
  ['openai', '', 'gpt-6-luna'],
])('prefills the %s model for both decision setup paths without model discovery', async (type, base_url, expected) => {
  const row = { id: 'test', type, name: 'Endpoint', base_url, scope: 'global', api_key: '********' };
  providers.push(row);
  try {
    await render(false);
    await act(async () => agentItem('Endpoint', 'New decision agent')!.click());
    await render();
    expect(endpoint()).toBe(row.id);
    expect(model().value).toBe(expected);
    expect(host.querySelector('section [name=reasoning_effort]')).toBeNull();
    await action('Cancel');
    await action('New decision agent');
    expect(endpoint()).toBe('');
    await chooseProvider(row.id);
    expect(model().value).toBe(expected);
    expect(modelRequests).toEqual([]);
  } finally {
    providers.pop();
  }
});

it('saves a decision agent without generation defaults or model listing', async () => {
  const jev = { id: 'jev', type: 'system_one', name: 'Jev', base_url: 'https://example.com/v1', scope: 'global', api_key: '********' };
  providers.push(jev);
  try {
    await render();
    expect(newAgentItem('Jev')).toBeUndefined();
    await act(async () => agentItem('Jev', 'New decision agent')!.click());
    expect(endpoint()).toBe('jev');
    expect([...provider().options].map(o => o.value)).toEqual(['', 'jev']);
    expect(host.querySelector('section [name=reasoning_effort]')).toBeNull();
    type(nameField(), 'Review');
    type(model(), 'jev-latest');
    await action('Create agent');
    expect(modelRequests).toEqual([]);
    expect(writes[writes.length - 1]).toEqual({ name: 'Review', avatar: '', description: '', behavior: { purpose: 'decision' }, model: 'jev-latest', provider_id: 'jev' });
  } finally {
    providers.pop();
  }
});

it('only sends synthetic samples after a click and distinguishes missing tokens from zero', async () => {
  agent = { ...sharedAgent, behavior: { purpose: 'decision' } };
  const test = vi.spyOn(api.agents, 'decisionTest').mockResolvedValue([
    { name: 'Read', expected: 'allow', elapsed_ms: 123, result: { choice: 'allow', input_tokens: 20, output_tokens: 0 } },
    { name: 'Write', expected: 'ask', elapsed_ms: 77, result: { choice: 'unavailable' } },
  ]);
  try {
    await act(async () => root.render(<DecisionEvaluation />));
    const pick = host.querySelector('select')!;
    const run = host.querySelector('button')!;
    expect(run.disabled).toBe(true);
    await act(async () => {
      pick.value = sharedAgent.id;
      pick.dispatchEvent(new Event('change', { bubbles: true }));
    });
    const refresh = host.querySelector<HTMLButtonElement>('button[aria-label="Refresh usage for Writer · Decision · example"]')!;
    expect(refresh).not.toBeNull();
    await act(async () => refresh.click());
    expect(test).not.toHaveBeenCalled();
    expect(host.textContent).toContain('5 synthetic requests');
    await act(async () => run.click());
    expect(test).toHaveBeenCalledExactlyOnceWith(sharedAgent.id);
    expect(host.textContent).toContain('1/2 correct · 100 ms avg');
    expect(host.textContent).toContain('20/0');
    expect(host.textContent).toContain('—/—');
    expect(host.textContent).toContain('unavailable (expected ask)');
  } finally {
    test.mockRestore();
  }
});

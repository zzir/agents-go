// @vitest-environment jsdom
import { mockRequest } from '@/lib/api/mockRequest';
import '@/features/agents/agentPanelMocks';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, useState } from 'react';
import * as primer from '@primer/react';
import { createRoot } from 'react-dom/client';
import { ScopeFilterContext } from '@/components/ScopeFilter';
import { api } from '@/lib/api';
import { invalidate } from '@/lib/apiCache';
import { UnsavedContext } from '@/lib/unsaved';
import { readHash } from '@/lib/route';
import { useHubNavigation } from '@/lib/useHubNavigation';
import { openSettingsTab } from './settingsLink';
import { AgentConfigPanel } from '@/features/agents/AgentConfigPanel';
import { ProviderPanel } from '@/features/providers/ProviderPanel';
import { DecisionEvaluation } from './DecisionEvaluation';
import { AgentSetup } from './AgentSetup';

let role = 'admin';
vi.mock('@/lib/me', () => ({ useMe: () => ({ me: { id: 'me', role } }) }));
vi.mock('@/lib/toast', () => ({ toast: { info: vi.fn(), error: vi.fn(), success: vi.fn() } }));

const providers = [
  { id: 'team', name: 'Team', type: 'chat_completions', scope: 'global', api_key: '********' },
  { id: 'old', name: 'Old', type: 'anthropic', scope: 'global', api_key: '********' },
  { id: 'mine', name: 'Mine', owner_id: 'me', auth_mode: 'chatgpt_login', chatgpt_logged_in: true },
  { id: 'pending', name: 'Pending', owner_id: 'me', auth_mode: 'chatgpt_login' },
  { id: 'keyless', name: 'Keyless', owner_id: 'me' },
  { id: 'other', name: 'Other', owner_id: 'other', scope: 'private', api_key: '********' },
];
const sharedAgent = { revision: 'agent.1', set_revision: 'set', skills: [], id: 'shared', name: 'Writer', provider_id: 'team', model: 'example', scope: 'global', owner_id: 'other' };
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
  role = 'admin';
  agent = sharedAgent;
  unsupported = ['reasoning.summary', 'response_include'];
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal('fetch', async (input: Request | string, init?: RequestInit) => {
  const { url, opts } = await mockRequest(input, init);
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

describe('First session', () => {
  const ready = { type: 'openai', revision: 'p.1', id: 'fresh', owner_id: 'me', name: 'Main', api_key: '********' };
  const created = { revision: 'agent.1', set_revision: 'set', model: 'm', skills: [], id: 'chosen', name: 'Writer', provider_id: ready.id, owner_id: 'me' };
  const start = vi.fn();
  const providerAction = (text: string) => act(async () => {
    [...host.querySelectorAll<HTMLButtonElement>('aside button')].find(b => b.textContent === text)!.click();
  });
  function Guide() {
    const [route, setRoute] = useState(readHash);
    const { navigate, settingsEdits } = useHubNavigation(route, vi.fn(), setRoute);
    if (route.settings === null) return null;
    return <UnsavedContext value={settingsEdits}>
      <AgentSetup firstSession={{ tab: route.settings, startSession: id => navigate(null, () => start(id), null) }}>
        <aside hidden={route.settings !== 'providers'}><ProviderPanel /></aside>
        <section hidden={route.settings !== 'agents'}><AgentConfigPanel /></section>
      </AgentSetup>
    </UnsavedContext>;
  }
  async function open(tab = 'providers') {
    start.mockClear();
    history.replaceState(null, '', '/');
    history.pushState(null, '', '#/?settings=' + tab);
    await act(async () => root.render(<Guide />));
  }
  const addProvider = async () => {
    type(host.querySelector<HTMLInputElement>('aside input')!, ready.name);
    type(host.querySelector<HTMLInputElement>('aside input[type=password]')!, 'new-key');
    await providerAction('Create provider');
  };

  it('starts a chat connection even when other providers are visible but unusable', async () => {
    vi.spyOn(api.providers, 'list').mockResolvedValue([
      { ...ready, type: 'system_one' }, { ...ready, id: 'foreign', owner_id: 'other' },
    ]);
    await open();
    const form = host.querySelector('aside')!;
    expect(form.querySelector<HTMLInputElement>('input')!.value).toBeTruthy();
    expect(form.querySelector('select[name=type]')!.textContent).not.toContain('System One');
    expect(form.textContent).toContain('Step 1 of 2 · Connect a provider.');
    expect(form.textContent).toContain('Enter an API key');
  });

  it('repairs the existing connection and keeps the first agent policy explicit', async () => {
    vi.spyOn(api.providers, 'list').mockResolvedValueOnce([{ ...ready, api_key: '' }]).mockResolvedValue([ready]);
    vi.spyOn(api.agents, 'list').mockResolvedValue([]);
    const update = vi.spyOn(api.providers, 'update').mockResolvedValue(ready);
    await open();
    type(host.querySelector<HTMLInputElement>('aside input[type=password]')!, 'new-key');
    await providerAction('Save changes');
    expect(update).toHaveBeenCalledWith(ready.id, expect.objectContaining({ api_key: 'new-key' }), expect.objectContaining({ revision: ready.revision }));
    expect(endpoint()).toBe(ready.id);
    expect(nameField().value).toBeTruthy();
    expect(model().value).toBe('');
    expect(host.textContent).toContain('Step 2 of 2 · Choose a model for your private agent.');
    expect(host.querySelector<HTMLSelectElement>('[name=approval_mode]')!.value).toBe('never');
    expect(host.querySelector('[name=max_turns]')).toBeNull();
    type(model(), 'chosen');
    await action('Show all agent settings');
    expect(host.querySelector('[name=max_turns]')).not.toBeNull();
    expect(model().value).toBe('chosen');
  });

  it('retries a failed catalog without clearing a manual model or sending a test', async () => {
    vi.spyOn(api.providers, 'list').mockResolvedValue([ready]);
    vi.spyOn(api.agents, 'list').mockResolvedValue([]);
    const list = vi.spyOn(api.providers, 'models').mockRejectedValueOnce(new Error('offline')).mockResolvedValue([{ id: 'live' }]);
    const check = vi.spyOn(api.providers, 'test');
    await open('agents');
    expect(host.textContent).toContain('Could not load models');
    type(model(), 'manual-id');
    await action('Retry');
    expect(list).toHaveBeenCalledTimes(2);
    expect(model().value).toBe('manual-id');
    expect(host.textContent).not.toContain('Could not load models');
    expect(check).not.toHaveBeenCalled();
  });

  it('continues by creation ID, including when a same-name row comes first, and writes no session', async () => {
    const confirm = vi.fn(async () => true);
    vi.spyOn(primer, 'useConfirm').mockReturnValue(confirm);
    vi.spyOn(api.providers, 'list').mockResolvedValueOnce([]).mockResolvedValue([{ ...ready, id: 'other' }, ready]);
    vi.spyOn(api.providers, 'create').mockResolvedValue(ready);
    vi.spyOn(api.agents, 'list').mockResolvedValueOnce([]).mockResolvedValue([{ ...created, id: 'other' }, created]);
    const save = vi.spyOn(api.agents, 'create').mockResolvedValue(created);
    const session = vi.spyOn(api.sessions, 'create');
    await open();
    const length = history.length;
    await addProvider();
    expect(location.hash).toBe('#/?settings=agents');
    expect(history.length).toBe(length);
    expect(endpoint()).toBe(ready.id);
    type(nameField(), created.name);
    type(model(), 'chat');
    await action('Create and open chat');
    expect(save).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ provider_id: ready.id, model: 'chat' }));
    expect(start).toHaveBeenCalledExactlyOnceWith(created.id);
    expect(confirm).not.toHaveBeenCalled();
    expect(session).not.toHaveBeenCalled();
  });

  it('opens the first agent form when an admin sees only another account’s private agent', async () => {
    vi.spyOn(api.providers, 'list').mockResolvedValue([ready]);
    vi.spyOn(api.agents, 'list').mockResolvedValue([{ ...sharedAgent, scope: 'private' }]);
    await open('agents');
    expect(endpoint()).toBe(ready.id);
    expect(host.textContent).not.toContain('Open chat');
    expect(start).not.toHaveBeenCalled();
  });

  it('offers only usable chat providers and preserves a draft when changing steps', async () => {
    vi.spyOn(api.providers, 'list').mockResolvedValue([
      ready, { ...ready, id: 'decision', type: 'system_one' }, { ...ready, id: 'foreign', owner_id: 'other' },
      { ...ready, name: 'Pending', api_key: '', id: 'pending', owner_id: 'me', auth_mode: 'chatgpt_login' }, { ...ready, name: 'Blank', api_key: '', id: 'blank', owner_id: 'me' },
    ]);
    vi.spyOn(api.agents, 'list').mockResolvedValue([]);
    await open('agents');
    expect(endpoint()).toBe(ready.id);
    type(nameField(), 'Unsaved agent');
    await act(async () => openSettingsTab('providers'));
    expect([...host.querySelectorAll('aside button')].filter(b => b.textContent === 'Create agent')).toHaveLength(1);
    await providerAction('Create agent');
    expect(nameField().value).toBe('Unsaved agent');
    expect(endpoint()).toBe(ready.id);
    await action('Cancel');
    expect(host.querySelector('section [name=provider_id]')).toBeNull();
    await action('New agent');
    expect(endpoint()).toBe('');
    expect(start).not.toHaveBeenCalled();
  });

  it('waits for ChatGPT sign-in and keeps a failed agent draft available to retry', async () => {
    vi.stubGlobal('open', () => null);
    const account = { ...ready, auth_mode: 'chatgpt_login', api_key: '' };
    vi.spyOn(api.providers, 'list').mockResolvedValueOnce([account]).mockResolvedValue([{ ...account, chatgpt_logged_in: true }]);
    vi.spyOn(api.chatgpt, 'login').mockResolvedValue({ authorize_url: 'https://example.test' });
    vi.spyOn(api.chatgpt, 'complete').mockResolvedValue(undefined);
    vi.spyOn(api.agents, 'list').mockResolvedValueOnce([]).mockResolvedValue([created]);
    vi.spyOn(api.agents, 'create').mockRejectedValueOnce(new Error('offline')).mockResolvedValue(created);
    await open();
    await providerAction('Sign in');
    expect(location.hash).toBe('#/?settings=providers');
    type(host.querySelector<HTMLInputElement>('aside input[aria-label="Paste the ChatGPT callback URL"]')!, 'https://example.test/callback');
    await providerAction('Complete');
    expect(endpoint()).toBe(ready.id);
    expect(modelRequests).toEqual([]);
    expect(host.textContent).toContain('Use the model ID');
    type(nameField(), created.name);
    type(model(), 'chat');
    await action('Create and open chat');
    expect(start).not.toHaveBeenCalled();
    expect(model().value).toBe('chat');
    await action('Create and open chat');
    expect(start).toHaveBeenCalledExactlyOnceWith(created.id);
  });

  it('remains on the current tab if a provider finishes saving after a switch', async () => {
    vi.spyOn(api.providers, 'list').mockResolvedValueOnce([]).mockResolvedValue([ready]);
    let finish!: (row: typeof ready) => void;
    vi.spyOn(api.providers, 'create').mockReturnValue(new Promise(resolve => { finish = resolve; }));
    await open();
    await addProvider();
    await act(async () => openSettingsTab('general'));
    await act(async () => finish(ready));
    expect(location.hash).toBe('#/?settings=general');
    expect(start).not.toHaveBeenCalled();
    await act(async () => openSettingsTab('providers'));
    await providerAction('Create agent');
    expect(endpoint()).toBe(ready.id);
  });

  it('keeps a seeded draft and the current settings URL on canceled Back, then allows exit', async () => {
    const confirm = vi.fn(async () => false);
    vi.spyOn(primer, 'useConfirm').mockReturnValue(confirm);
    vi.spyOn(api.providers, 'list').mockResolvedValue([ready]);
    vi.spyOn(api.agents, 'list').mockResolvedValue([]);
    await open();
    await providerAction('Create agent');
    type(nameField(), 'Keep me');
    const back = () => act(async () => {
      const changed = new Promise(resolve => window.addEventListener('hashchange', resolve, { once: true }));
      history.back();
      await changed;
    });
    await back();
    expect(confirm).toHaveBeenCalledOnce();
    expect(location.hash).toBe('#/?settings=agents');
    expect(nameField().value).toBe('Keep me');
    expect(endpoint()).toBe(ready.id);
    confirm.mockResolvedValueOnce(true);
    await back();
    expect(confirm).toHaveBeenCalledTimes(2);
    expect(location.hash).toBe('');
    expect(host.textContent).toBe('');
    expect(start).not.toHaveBeenCalled();
  });

  it('guards a hidden draft when starting and lets the person resume after canceling', async () => {
    const confirm = vi.fn(async () => false);
    vi.spyOn(primer, 'useConfirm').mockReturnValue(confirm);
    vi.spyOn(api.providers, 'list').mockResolvedValue([ready]);
    vi.spyOn(api.agents, 'list').mockResolvedValueOnce([]).mockResolvedValue([created]);
    vi.spyOn(api.agents, 'create').mockResolvedValue(created);
    await open();
    await providerAction('New provider');
    type(host.querySelector<HTMLInputElement>('aside input')!, 'Unfinished provider');
    await act(async () => openSettingsTab('agents'));
    type(nameField(), created.name);
    type(model(), 'chat');
    await action('Create and open chat');
    expect(confirm).toHaveBeenCalledOnce();
    expect(start).not.toHaveBeenCalled();
    expect(host.querySelector<HTMLInputElement>('aside input')!.value).toBe('Unfinished provider');
    confirm.mockResolvedValueOnce(true);
    await action('Open chat');
    expect(start).toHaveBeenCalledExactlyOnceWith(created.id);
  });
});

describe('Provider to agent setup', () => {
  it('opens a private draft directly from shared read-only details', async () => {
    role = 'member';
    await render();
    expect(agentItem('Writer', 'Transfer…')).toBeUndefined();
    expect(agentItem('Writer', 'Make private')).toBeUndefined();
    await action('View');
    expect(host.querySelector('section fieldset:disabled')).not.toBeNull();
    await action('Make a private copy');
    expect(nameField().value).toBe('Writer-fork');
    expect(writes).toHaveLength(0);
    await action('Create agent');
    expect(writes[0]).toMatchObject({ provider_id: 'team', model: 'example' });
    for (const key of ['id', 'scope', 'owner_id']) expect(writes[0]).not.toHaveProperty(key);
  });

  it('keeps the owner filter and search applied when opening and closing a card', async () => {
    vi.spyOn(api.agents, 'list').mockResolvedValue([
      sharedAgent, { ...sharedAgent, id: 'local', name: 'My writer', owner_id: 'me', scope: 'private' },
    ]);
    const setMine = vi.fn();
    await act(async () => root.render(
      <ScopeFilterContext value={{ mine: true, setMine }}><section><AgentConfigPanel /></section></ScopeFilterContext>,
    ));
    const names = () => Array.from(host.querySelectorAll('.resource-card-heading button'), b => b.textContent);
    expect(names()).toEqual(['My writer']);
    expect(host.querySelector('[data-counter]')?.textContent).toBe('1');
    expect(agentItem('My writer', 'Transfer…')).toBeDefined();
    type(host.querySelector<HTMLInputElement>('[aria-label="Search agents"]')!, 'example');
    await action('My writer');
    expect(nameField().value).toBe('My writer');
    expect(host.querySelector('[data-counter]')).toBeNull();
    await action('Cancel');
    expect(host.querySelector<HTMLInputElement>('[aria-label="Search agents"]')!.value).toBe('example');
    expect(names()).toEqual(['My writer']);
    expect(setMine).not.toHaveBeenCalled();
  });

  it('searches agent cards by provider without matching credentials or instructions', async () => {
    agent = { ...sharedAgent, instructions: 'Private prompt' };
    await render();
    const cards = () => host.querySelectorAll('section ul[aria-label="Agents"] > li');
    const search = host.querySelector<HTMLInputElement>('input[aria-label="Search agents"]')!;
    for (const hidden of ['********', 'Private prompt']) {
      type(search, hidden);
      expect(cards()).toHaveLength(0);
      expect(host.querySelector('section [data-counter]')?.textContent).toBe('0');
      expect(host.textContent).toContain('No matching agents');
    }
    await action('Clear search');
    expect(document.activeElement).toBe(search);
    expect(search.value).toBe('');
    type(search, 'tEaM');
    expect(cards()).toHaveLength(1);
    const [item] = cards();
    expect(item.querySelector('.resource-card-heading button')?.textContent).toBe('Writer');
    expect(item.textContent).toContain('Global');
    expect(item.textContent).toContain('Model example');
    expect(item.textContent).toContain('Provider Team');
    expect(item.textContent).not.toContain('Private prompt');
    expect(item.querySelectorAll('[aria-label="Actions for Writer"]')).toHaveLength(1);
    await action('Make a copy');
    expect(nameField().value).toBe('Writer-fork');
  });

  it('labels a decision agent separately and keeps another owner’s private card read-only for admins', async () => {
    agent = { ...sharedAgent, scope: 'private', behavior: { purpose: 'decision' }, provider_id: 'missing', model: '' };
    await render();
    const card = host.querySelector('section ul > li')!;
    expect(card.querySelector('.resource-card-heading')?.textContent).toContain('Decision');
    expect(card.textContent).toContain('Private');
    expect(card.textContent).toContain('No model');
    expect(card.textContent).toContain('No endpoint');
    expect(agentItem('Writer', 'Edit')).toBeUndefined();
    expect(agentItem('Writer', 'View')).toBeDefined();
    expect(agentItem('Writer', 'Fork')).toBeDefined();
    await action('Writer');
    expect(host.querySelector('section fieldset:disabled')).not.toBeNull();
    expect(writes).toHaveLength(0);
  });

  it('keeps the card body selectable and opens the agent only from its name or menu', async () => {
    agent = { ...sharedAgent, description: 'Drafts release notes' };
    await render();
    const card = host.querySelector<HTMLElement>('section ul > li')!;
    const name = card.querySelector<HTMLButtonElement>('.resource-card-heading button')!;
    expect(name.dataset.fullCardHitArea).toBe('false');
    act(() => card.querySelector('p')!.click());
    act(() => card.click());
    expect(card.isConnected).toBe(true);
    await action('Writer');
    expect(nameField().value).toBe('Writer');
  });

  it.each([220, 380])('only labels clipped card names with a Primer tooltip at %i px', async width => {
    const name = 'Release verification for a long project name';
    agent = { ...sharedAgent, name };
    vi.spyOn(Element.prototype, 'scrollWidth', 'get').mockReturnValue(380);
    vi.spyOn(Element.prototype, 'clientWidth', 'get').mockReturnValue(width);
    await render();
    const button = host.querySelector<HTMLButtonElement>('.resource-card-heading button')!;
    expect(button.closest('[data-tip-type="label"]')?.getAttribute('data-tip')).toBe(width < 380 ? name : '');
    expect(button.title).toBe('');
  });

  it.each([undefined, '   '])('shows the placeholder only on cards with a blank description (%j)', async description => {
    agent = { ...sharedAgent, description };
    await render();
    const placeholder = 'No description yet';
    expect(host.querySelector('section ul > li p')?.textContent).toBe(placeholder);
    type(host.querySelector<HTMLInputElement>('input[aria-label="Search agents"]')!, placeholder);
    expect(host.textContent).toContain('No matching agents');
    await action('Clear search');
    await action('Writer');
    type(nameField(), 'Editor');
    await action('Save changes');
    expect(writes[0]).toMatchObject({ name: 'Editor', description: description ?? '' });
  });

  it('searches and previews a clipped description without opening the editor', async () => {
    const description = 'Research project updates and summarize support requests. '.repeat(5) + 'Searchable ending';
    agent = { ...sharedAgent, description };
    vi.spyOn(Element.prototype, 'scrollHeight', 'get').mockReturnValue(120);
    vi.spyOn(Element.prototype, 'clientHeight', 'get').mockReturnValue(40);
    await render();
    type(host.querySelector<HTMLInputElement>('input[aria-label="Search agents"]')!, 'searchable ending');
    const preview = host.querySelector<HTMLButtonElement>('section li p button[aria-haspopup="dialog"]')!;
    expect(preview.textContent).toBe(description);
    expect(preview.title).toBe('');
    act(() => preview.click());
    const dialog = document.querySelector('[role="dialog"][aria-label="Description"]')!;
    expect(dialog.textContent).toContain(description);
    act(() => dialog.querySelector<HTMLButtonElement>('[aria-label="Close preview"]')!.click());
    expect(dialog.isConnected).toBe(false);
    expect(preview.isConnected).toBe(true);
  });

  it('shows every matching agent card without pagination', async () => {
    vi.spyOn(api.agents, 'list').mockResolvedValueOnce(Array.from({ length: 51 }, (_, i) => ({
      ...sharedAgent, id: String(i), name: 'Writer ' + i, description: 'Drafts copy',
    })));
    await render();
    type(host.querySelector<HTMLInputElement>('input[aria-label="Search agents"]')!, 'writer');
    expect(host.querySelectorAll('section ul > li')).toHaveLength(51);
    expect(host.querySelector('section ul')!.textContent).toContain('Drafts copy');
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
    const copy = [...host.querySelectorAll('section li button')].filter(b => b.textContent === 'Make a copy');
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
    expect(writes[writes.length - 1]).toEqual({ skills: [], name: 'Review', avatar: '', description: '', behavior: { purpose: 'decision' }, model: 'jev-latest', provider_id: 'jev' });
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

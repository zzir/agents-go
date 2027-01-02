import type { HandlerMcpServerListItem } from '@/lib/api/types';
// @vitest-environment jsdom
import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import './agentPanelMocks';
import { UnsavedContext } from '@/lib/unsaved';
import { AgentConfigPanel } from './AgentConfigPanel';

const draft = vi.hoisted(() => ({
  editing: null as null | Record<string, unknown>,
  reviewer: '' as '' | 'decision' | 'general',
  skills: [] as { id: string; owner_id: string; name: string }[],
  servers: [] as Partial<HandlerMcpServerListItem>[],
  save: vi.fn(),
}));
vi.mock('@/lib/me', () => ({ useMe: () => ({ me: { id: 'me', role: 'member' } }) }));
vi.mock('@/lib/hooks', () => ({
  useCrud: () => ({
    items: draft.reviewer ? [{ id: 'reviewer', scope: 'global', behavior: draft.reviewer === 'decision' ? { purpose: 'decision' } : {} }] : [],
    editing: draft.editing && { name: 'Researcher', provider_id: 'team', model: 'test-model', ...draft.editing },
    adding: !draft.editing, save: draft.save, cancel: vi.fn(),
  }),
  useApi: (_fetcher: unknown, _deps: unknown, key?: string) => ({
    data: key === 'settings' && draft.reviewer ? [{ key: 'system_command_review_agent', value: 'reviewer' }]
      : key === 'providers' ? [{ id: 'team', name: 'Team', type: 'openai', scope: 'global' }]
      : key === 'guardrails' ? [{ name: 'content_filter' }]
      : key === 'skills' ? draft.skills : key === 'mcp-servers' ? draft.servers : [],
  }),
}));
vi.mock('@/lib/toast', () => ({ toast: { error: vi.fn() } }));

let host: HTMLDivElement;
let root: Root;
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  draft.editing = null;
  draft.reviewer = '';
  draft.skills = [];
  draft.servers = [];
  draft.save.mockClear();
  host = document.body.appendChild(document.createElement('div'));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

function render(complete = true) {
  act(() => root.render(<AgentConfigPanel />));
  if (complete && !draft.editing) {
    type(host.querySelector<HTMLInputElement>('.form-identity input')!, 'Researcher');
    select('provider_id', 'team');
    type(host.querySelector<HTMLInputElement>('[name=model]')!, 'test-model');
  }
}
const submit = () => host.querySelector<HTMLButtonElement>('.form-actions > button:last-child')!;
const save = () => act(() => submit().click());
function toggle(label: string) {
  return [...host.querySelectorAll<HTMLInputElement>('.settings-checkbox input[type=checkbox]')]
    .find(input => input.nextElementSibling?.textContent === label)!;
}

function select(name: string, value: string) {
  const input = host.querySelector<HTMLSelectElement>(`select[name="${name}"]`)!;
  act(() => {
    input.value = value;
    input.dispatchEvent(new Event('change', { bubbles: true }));
  });
}

function add(label: string) {
  const button = [...host.querySelectorAll<HTMLButtonElement>('.agent-add-field button')].find(b => b.textContent?.trim() === label);
  act(() => button!.click());
}

function type(input: HTMLInputElement, value: string) {
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
}

describe('agent settings groups', () => {
  it('lets a private workbench agent use its owner’s Slack MCP server independently of IM', () => {
    const slack = { id: 'slack', name: 'My Slack', owner_id: 'me', scope: 'private', status: 'connected' as const,
      config: { endpoint: 'https://mcp.slack.com/mcp' } };
    draft.servers = [slack, { ...slack, id: 'foreign', owner_id: 'other', name: 'Other Slack' },
      { owner_id: 'me', name: 'Missing ID' }];
    render();
    expect(host.textContent).not.toContain('Other Slack');
    expect(host.textContent).not.toContain('Missing ID');
    const control = [...host.querySelectorAll<HTMLInputElement>('.form-checkbox-group input[type=checkbox]')]
      .find(input => input.nextElementSibling?.textContent === 'My Slack')!;
    expect(control.checked).toBe(false);
    act(() => control.click());
    save();
    expect(draft.save).toHaveBeenCalledWith(expect.objectContaining({ tools: ['slack'] }));
  });

  it('recognizes the original all-skills default after a batch selection is reversed', () => {
    draft.editing = { id: 'a', owner_id: 'me', skills: null };
    const set = vi.fn();
    const mount = () => act(() => root.render(
      <UnsavedContext value={{ set, any: () => false }}><AgentConfigPanel /></UnsavedContext>,
    ));
    mount();
    draft.skills = ['review', 'triage'].map(id => ({ id, owner_id: 'me', name: id }));
    mount();
    const group = host.querySelector<HTMLInputElement>('.checkbox-group-header > input')!;
    expect(group.checked).toBe(true);
    expect(set.mock.lastCall![1]).toBe(false);
    act(() => group.click());
    expect(set.mock.lastCall![1]).toBe(true);
    act(() => group.click());
    expect(set.mock.lastCall![1]).toBe(false);
  });

  it('compares selections without order and saves the actual IDs after reselecting', () => {
    draft.servers = ['one', 'two'].map(id => ({ id, name: id, owner_id: 'me' }));
    draft.editing = { id: 'a', owner_id: 'me', tools: ['one', 'two'], handoffs: ['saved'], skills: [] };
    const set = vi.fn();
    act(() => root.render(<UnsavedContext value={{ set, any: () => false }}><AgentConfigPanel /></UnsavedContext>));
    const first = host.querySelector<HTMLInputElement>('.form-checkbox-group input')!;
    act(() => first.click());
    expect(set.mock.lastCall![1]).toBe(true);
    act(() => first.click());
    expect(set.mock.lastCall![1]).toBe(false);
    save();
    expect(draft.save.mock.lastCall![0]).toMatchObject({ tools: ['two', 'one'], handoffs: ['saved'], skills: [] });
  });

  it('protects checkbox and approval drafts, then clears the flag when reverted', () => {
    const set = vi.fn();
    act(() => root.render(<UnsavedContext value={{ set, any: () => false }}><AgentConfigPanel /></UnsavedContext>));
    const dirty = () => set.mock.lastCall![1];
    expect(host.querySelector('[role=switch]')).toBeNull();
    expect(dirty()).toBe(false);
    act(() => toggle('Keep a checklist').click());
    expect(dirty()).toBe(true);
    act(() => toggle('Keep a checklist').click());
    expect(dirty()).toBe(false);
    select('approval_mode', 'always');
    expect(dirty()).toBe(true);
    select('approval_mode', 'never');
    expect(dirty()).toBe(false);
    expect(draft.save).not.toHaveBeenCalled();
  });

  it('loads a saved delegation opt-in and lets the owner turn it off', () => {
    draft.editing = { id: 'a', owner_id: 'me', behavior: { subagents: true } };
    render();
    const subagents = toggle('Spawn subagents & background tasks');
    expect(subagents.checked).toBe(true);
    act(() => subagents.click());
    save();
    expect(draft.save.mock.calls[0][0].behavior.subagents).toBe(false);
  });

  it('starts with a short form and saves the defaults without opening a group', () => {
    render(false);
    const fields = host.querySelector('.settings-editor .settings-form > .settings-editor-fields')!;
    expect(fields.querySelector('.form-actions')).toBeNull();
    expect(host.querySelector('.form-review')?.textContent).toBe('Enter a name');
    expect(submit().disabled).toBe(true);
    type(host.querySelector<HTMLInputElement>('.form-identity input')!, 'Researcher');
    expect(submit().disabled).toBe(true);
    select('provider_id', 'team');
    expect(submit().disabled).toBe(true);
    type(host.querySelector<HTMLInputElement>('[name=model]')!, 'test-model');
    expect(submit().disabled).toBe(false);
    expect(fields.nextElementSibling?.classList.contains('form-actions')).toBe(true);
    expect(Array.from(fields.nextElementSibling!.querySelectorAll(':scope > button'), b => b.textContent)).toEqual(['Cancel', 'Create agent']);
    expect(host.querySelector('details[open]')).toBeNull();
    expect(toggle('Spawn subagents & background tasks').checked).toBe(false);
    expect(Array.from(host.querySelectorAll('.settings-groups > details > summary .settings-group-title'),
      item => item.textContent)).toEqual(['Tools & access', 'Model settings', 'History & run limits', 'Retries, guardrails & output']);
    expect(host.querySelector('textarea')!.closest('details')).toBeNull();
    const pairs = fields.querySelectorAll(':scope > .settings-field-pair');
    expect(Array.from(pairs, row => Array.from(row.querySelectorAll('[name]'), field => field.getAttribute('name'))))
      .toEqual([['provider_id', 'model'], ['approval_mode']]);
    for (const name of ['reasoning_effort', 'service_tier']) {
      const field = fields.querySelector<HTMLSelectElement>(`select[name="${name}"]`)!;
      expect(field.closest('details')!.querySelector('summary')!.textContent).toContain('Model settings');
      expect(field.value).toBe('');
    }
    expect(fields.querySelector<HTMLInputElement>('[name=max_turns]')!.placeholder).toBe('Unlimited');
    expect(host.textContent).not.toContain('Handoff input filter');
    expect(host.querySelector('[name=handoff_description]')!.closest('details')!.open).toBe(false);
    expect(host.querySelector('[name=description]')).toBeNull();
    expect(host.querySelector('[aria-label="Also ask for these tools"]')).toBeNull();
    save();
    expect(draft.save).toHaveBeenCalledWith(expect.objectContaining({
      behavior: expect.objectContaining({ subagents: false, max_turns: 0, max_tool_concurrency: 8, vision: false }),
      approval: { approval_mode: 'never', approve_tools: [], command_review: 'off' }, skills: [], tools: [], model_settings: '',
    }));
  });

  it('limits command review to relevant modes and blocks incompatible changes without losing the draft', () => {
    draft.reviewer = 'general';
    render();
    expect(host.querySelector('[name=purpose], [name=command_review]')).toBeNull();
    select('approval_mode', 'always');
    const options = () => Array.from(host.querySelectorAll<HTMLOptionElement>('[name=command_review] option'), o => o.value);
    expect(options()).toEqual(['off', 'assist']);
    select('approval_mode', 'on_change');
    expect(options()).toContain('auto');
    select('command_review', 'auto');
    select('approval_mode', 'never');
    expect(host.textContent).toContain('Limited auto requires');
    save();
    expect(draft.save).not.toHaveBeenCalled();
    select('approval_mode', 'on_change');
    save();
    expect(draft.save.mock.lastCall![0].approval.command_review).toBe('auto');
  });

  it('keeps explicit command approvals out of limited auto', () => {
    draft.reviewer = 'general';
    draft.editing = { id: 'a', owner_id: 'me', approval: { approval_mode: 'on_change', approve_tools: ['exec_command'] } };
    render();
    expect(host.querySelector('[name=command_review] option[value=auto]')).toBeNull();
  });

  it.each(['', 'decision'] as const)('keeps review advisory when the reviewer is %s', reviewer => {
    draft.reviewer = reviewer;
    render();
    select('approval_mode', 'on_change');
    expect(host.querySelector('[name=command_review] option[value=auto]')).toBeNull();
    select('command_review', 'assist');
    expect(host.textContent).toContain(reviewer ? 'Decision agents give advice only' : 'No reviewer available');
  });

  it('preserves a configured turn limit and removes it on zero or blank input', () => {
    draft.editing = { id: 'a', owner_id: 'me', behavior: { max_turns: 12 } };
    render();
    const limit = host.querySelector<HTMLInputElement>('[name=max_turns]')!;
    expect(limit.value).toBe('12');
    expect(host.querySelector('.agent-option-section:has([name=max_turns]) summary')!.textContent).toContain('12 turns');
    save();
    expect(draft.save.mock.lastCall![0].behavior.max_turns).toBe(12);
    for (const value of ['0', '']) {
      type(limit, value);
      save();
      expect(draft.save.mock.lastCall![0].behavior.max_turns).toBe(0);
    }
  });

  it('keeps unlisted effort and tier values visible and preserves other model settings when edited', () => {
    const settings = { reasoning: { effort: 'custom', summary: 'auto' }, service_tier: 'custom', temperature: 0, parallel_tool_calls: false };
    draft.editing = { id: 'a', owner_id: 'me', model_settings: JSON.stringify(settings) };
    render();
    const effort = host.querySelector<HTMLSelectElement>('[name=reasoning_effort]')!;
    const tier = host.querySelector<HTMLSelectElement>('[name=service_tier]')!;
    expect(effort.value).toBe('custom');
    expect(tier.value).toBe('custom');
    save();
    expect(JSON.parse(draft.save.mock.lastCall![0].model_settings)).toEqual(settings);
    act(() => {
      effort.value = 'max';
      effort.dispatchEvent(new Event('change', { bubbles: true }));
      tier.value = 'priority';
      tier.dispatchEvent(new Event('change', { bubbles: true }));
    });
    save();
    expect(JSON.parse(draft.save.mock.lastCall![0].model_settings)).toEqual({
      ...settings, reasoning: { effort: 'max', summary: 'auto' }, service_tier: 'priority',
    });
  });

  it('saves explicit none and clears only the effort when returning to Not set', () => {
    draft.editing = { id: 'a', owner_id: 'me', model_settings: '{"reasoning":{"effort":"max","summary":"auto"}}' };
    render();
    const field = host.querySelector<HTMLSelectElement>('[name=reasoning_effort]')!;
    expect(field.value).toBe('max');
    for (const value of ['none', '']) {
      act(() => {
        field.value = value;
        field.dispatchEvent(new Event('change', { bubbles: true }));
      });
      save();
      const saved = JSON.parse(draft.save.mock.lastCall![0].model_settings);
      expect(saved.reasoning).toEqual(value ? { effort: 'none', summary: 'auto' } : { summary: 'auto' });
    }
  });

  it('adds optional fields next to the main controls and preserves the handoff description without targets', () => {
    render();
    add('Add description');
    const description = host.querySelector<HTMLInputElement>('[name=description]')!;
    expect(document.activeElement).toBe(description);
    type(description, 'For the agent list');
    add('Require approval for specific tools');
    const tool = host.querySelector<HTMLInputElement>('[aria-label="Also ask for these tools"]')!;
    expect(document.activeElement).toBe(tool);
    type(tool, 'apply_patch');
    act(() => tool.blur());
    const handoff = host.querySelector<HTMLInputElement>('[name=handoff_description]')!;
    handoff.closest('.settings-group')!.setAttribute('open', '');
    handoff.closest('details')!.open = true;
    type(handoff, 'Delegate when editing');
    save();
    expect(draft.save.mock.calls[0][0]).toMatchObject({
      description: 'For the agent list', approval: { approve_tools: ['apply_patch'] },
      behavior: { handoff_description: 'Delegate when editing' },
    });
  });

  it.each([false, true])('includes history with session access without overwriting its own choice (%s)', history => {
    draft.editing = { id: 'a', owner_id: 'me', memory: { history_tools: history } };
    render();
    const historyBox = toggle('History tools');
    historyBox.closest('.settings-group')!.setAttribute('open', '');
    historyBox.closest('details')!.open = true;
    act(() => toggle('Session tools').click());
    expect(historyBox.matches(':disabled')).toBe(true);
    expect(historyBox.checked).toBe(true);
    expect(historyBox.closest('.settings-checkbox')!.textContent).toContain('Included with session tools');
    save();
    expect(draft.save.mock.calls[0][0]).toMatchObject({ session: { session_tools: true }, memory: { history_tools: history } });
    act(() => toggle('Session tools').click());
    expect(historyBox.matches(':disabled')).toBe(false);
    expect(historyBox.checked).toBe(history);
  });

  it('selects guardrails without dropping unlisted rules', () => {
    draft.editing = { id: 'a', owner_id: 'me', guardrails: { guardrails: ['legacy_rule'] } };
    render();
    const section = [...host.querySelectorAll<HTMLDetailsElement>('.agent-option-section')].find(el => el.textContent?.includes('Guardrails & output'))!;
    act(() => {
      section.open = true;
      section.dispatchEvent(new Event('toggle'));
    });
    const rules = section.querySelectorAll<HTMLInputElement>('[aria-label=Guardrails] input[type=checkbox]');
    expect(rules).toHaveLength(2);
    expect(rules[1].checked).toBe(true);
    act(() => rules[0].click());
    expect(rules[1].checked).toBe(true);
    act(() => rules[1].click());
    expect(section.querySelectorAll('[aria-label=Guardrails] input:checked')).toHaveLength(1);
    save();
    expect(draft.save.mock.calls[0][0].guardrails.guardrails).toEqual(['content_filter']);
  });

  it('keeps hidden custom values and flags unavailable tools before saving', () => {
    draft.editing = {
      id: 'a', owner_id: 'me', tools: ['gone'], behavior: { vision: true, override_system_prompt: true },
      description: 'Existing', approval: { approve_tools: ['apply_patch'] },
      session: { session_tools: true }, model_settings: '{"temperature":0,"extra_body":{"flag":true}}',
    };
    render();
    expect(host.querySelector<HTMLInputElement>('[name=description]')!.value).toBe('Existing');
    expect(host.querySelector('[aria-label="Also ask for these tools"]')).not.toBeNull();
    const summaries = Array.from(host.querySelectorAll('summary'), s => s.textContent).join(' ');
    expect(summaries).toContain('Saving removes 1 unavailable item');
    expect(summaries).toContain('Global prompt overridden');
    expect(summaries).toContain('Session access');
    expect(summaries).toContain('2 custom options');
    save();
    expect(draft.save.mock.calls[0][0]).toMatchObject({
      description: 'Existing', approval: { approve_tools: ['apply_patch'] },
      behavior: { vision: true, override_system_prompt: true }, session: { session_tools: true }, tools: [],
    });
    expect(JSON.parse(draft.save.mock.calls[0][0].model_settings)).toEqual({ temperature: 0, extra_body: { flag: true } });
  });

  it.each([
    ['[name=max_turns]', '1.5'],
    ['[name=history_limit]', '2.5'],
    ['[data-field=extra_body] input', '{'],
    ['[data-field=extra_body] input', '[]'],
  ])('reveals and focuses invalid input in a collapsed group (%s)', (selector, value) => {
    render();
    const input = host.querySelector<HTMLInputElement>(selector)!;
    const group = input.closest('details')!;
    const outer = input.closest<HTMLDetailsElement>('.settings-group')!;
    outer.open = true;
    group.open = true;
    type(input, value);
    group.open = false;
    outer.open = false;
    save();
    expect(draft.save).not.toHaveBeenCalled();
    expect(outer.open).toBe(true);
    expect(group.open).toBe(true);
    expect(document.activeElement).toBe(input);
    expect(input.value).toBe(value);
  });

  it('keeps an invalid saved extra_body visible until it is fixed or cleared', () => {
    draft.editing = { id: 'a', owner_id: 'me', model_settings: '{"extra_body":false}' };
    render();
    const input = host.querySelector<HTMLInputElement>('[data-field=extra_body] input')!;
    expect(input.value).toBe('false');
    save();
    expect(draft.save).not.toHaveBeenCalled();
    expect(document.activeElement).toBe(input);
    type(input, '{"max_completion_tokens":32}');
    save();
    expect(JSON.parse(draft.save.mock.lastCall![0].model_settings)).toEqual({ extra_body: { max_completion_tokens: 32 } });
    type(input, '  ');
    save();
    expect(draft.save.mock.lastCall![0].model_settings).toBe('');
  });

  it('keeps a saved retry policy out of view when retries are off, preserving it on save', () => {
    draft.editing = { id: 'a', owner_id: 'me', resilience: { retry_enabled: false, retry_policy: '{"max_attempts":2}' } };
    render();
    expect(host.querySelector('[data-field=retry_policy]')).toBeNull();
    save();
    expect(draft.save.mock.calls[0][0].resilience).toMatchObject({ retry_enabled: false, retry_policy: '{"max_attempts":2}' });
  });

  it('shows the mode that still requires compaction when compaction is turned off', () => {
    draft.editing = { id: 'a', owner_id: 'me', compaction: { compaction_mode: 'hybrid', compaction_enabled: true } };
    render();
    const mode = host.querySelector<HTMLSelectElement>('[name=compaction_mode]')!;
    const group = mode.closest('details')!;
    expect(toggle('History tools').matches(':disabled')).toBe(true);
    expect(toggle('Memory tools').matches(':disabled')).toBe(true);
    group.open = true;
    act(() => mode.closest('.form-group')!.querySelector<HTMLInputElement>('input[type=checkbox]')!.click());
    group.open = false;
    save();
    expect(draft.save).not.toHaveBeenCalled();
    expect(group.open).toBe(true);
    expect(document.activeElement).toBe(mode);
    expect(mode.value).toBe('hybrid');
  });

  it('can fix an invalid policy after turning retries off without changing the checkbox', () => {
    draft.editing = { id: 'a', owner_id: 'me', resilience: { retry_enabled: true } };
    render();
    const policy = () => host.querySelector<HTMLInputElement>('[data-field=retry_policy] input');
    const group = policy()!.closest('details')!;
    group.open = true;
    type(policy()!, '{');
    const toggle = policy()!.closest('.form-group')!.querySelector<HTMLInputElement>('input[type=checkbox]')!;
    act(() => toggle.click());
    expect(policy()).toBeNull();
    group.open = false;
    save();
    expect(group.open).toBe(true);
    expect(document.activeElement).toBe(policy());
    expect(toggle.checked).toBe(false);
    type(policy()!, '{}');
    save();
    expect(draft.save.mock.calls[0][0].resilience).toMatchObject({ retry_enabled: false, retry_policy: '{}' });
  });

  it('keeps the shared agent read-only while letting a member inspect a group', () => {
    draft.editing = {
      id: 'a', name: 'Shared', owner_id: 'admin', scope: 'global',
      instructions: 'Keep every line.\nIncluding this one.', context_window: 12000,
      behavior: { subagents: false }, approval: { approval_mode: 'always' },
    };
    render();
    expect(host.querySelector('dl')?.textContent).toContain(draft.editing.instructions);
    expect(host.textContent).toContain('Always ask');
    expect(host.textContent).toContain('Make a private copy');
    expect(Array.from(host.querySelectorAll('details .settings-group-title'), el => el.textContent))
      .toEqual(['Tools & access', 'Model settings', 'History & run limits', 'Retries, guardrails & output']);
    for (const section of host.querySelectorAll('details')) {
      // jsdom's click() suppresses every fieldset descendant, even a summary.
      act(() => { section.querySelector('summary')!.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true })); });
      expect(section.open).toBe(true);
    }
    expect(host.textContent).toContain('Subagents & background tasksDisabled');
    expect(host.textContent).toContain('Context window12000');
    expect(host.querySelector('input, select, textarea, [role=switch]')).toBeNull();
    expect(host.textContent).not.toContain('Model connections');
    expect(host.querySelector('.agent-add-field')).toBeNull();
    expect(host.querySelector('.form-actions')).toBeNull();
  });
});

import type { StoreAgentConfig } from '@/lib/api/types';
// @vitest-environment jsdom
import { act, type ComponentProps, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { IMDefinition } from '@/lib/api';
import { agentRows } from './imAgent';
import { IMDefinitionForm } from './IMDefinitionForm';
import { IMAgents } from './IMAgents';
import rowStyles from './imAgents.css?raw';

const { me, confirm, toast, im } = vi.hoisted(() => ({
  me: { id: 'me', role: 'member' },
  confirm: vi.fn(async (_options: { title: string }) => true),
  toast: { success: vi.fn(), error: vi.fn() },
  im: { createDefinition: vi.fn(), updateDefinition: vi.fn(), scopeDefinition: vi.fn(), deleteDefinition: vi.fn() },
}));
vi.mock('@/lib/me', () => ({ useMe: () => ({ me, loading: false }) }));
vi.mock('@/lib/api', () => ({ api: { im } }));
vi.mock('@/lib/toast', () => ({ toast }));

// Render Primer's menus inline to exercise the real permission gates, agent picker and draft guard.
vi.mock('@primer/react', async () => {
  const Box = ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  const Button = ({ children, onClick, disabled, 'aria-label': label }: ComponentProps<'button'>) =>
    <button type="button" aria-label={label} disabled={disabled} onClick={onClick}>{children}</button>;
  return {
    PageHeader: Object.assign(Box, { Title: 'h2', TitleArea: Box, TrailingVisual: Box, Description: Box, Actions: Box }),
    Stack: Box, Heading: Box, Button, IconButton: Button, Link: Button, Label: Box, Flash: Box, useConfirm: () => confirm,
    Pagination: (await import('@/components/paginationTestStub')).PaginationStub,
    Select: Object.assign(({ value, onChange, children, 'aria-label': label }: ComponentProps<'select'>) =>
      <select aria-label={label} value={value} onChange={onChange}>{children}</select>, { Option: 'option' }),
    TextInput: ({ value, onChange, 'aria-label': label }: ComponentProps<'input'>) =>
      <input aria-label={label} value={value} onChange={onChange} />,
    Textarea: ({ value, onChange, 'aria-label': label }: ComponentProps<'textarea'>) =>
      <textarea aria-label={label} value={value} onChange={onChange} />,
    FormControl: Object.assign(Box, { Label: Box, Caption: Box, Validation: Box }),
    SegmentedControl: Object.assign(Box, { Button }),
    ActionMenu: Object.assign(Box, { Button, Anchor: Box, Overlay: Box }),
    ActionList: Object.assign(Box, {
      LeadingVisual: () => null, Divider: () => null,
      Item: ({ children, onSelect, disabled }: { children: ReactNode; onSelect: () => void; disabled?: boolean }) =>
        <Button onClick={onSelect} disabled={disabled}>{children}</Button>,
    }),
  };
});
vi.mock('@primer/react/experimental', () => ({
  Blankslate: Object.assign(({ children }: { children: ReactNode }) => <div>{children}</div>,
    { Visual: 'div', Heading: 'h3', Description: 'p' }),
}));

const mine: IMDefinition = {
  id: 'mine', name: 'Scout', scope: 'private', owner_id: 'me', description: 'Triage issues',
  revision: 'd.5', response_mode: 'active', agent_config_id: 'shared', created_at: '', updated_at: '',
};
const other: IMDefinition = { ...mine, id: 'other', name: 'Under review', owner_id: 'other' };
const shared: IMDefinition = { ...other, id: 'global', name: 'Reviewer', scope: 'global' };
const agents: StoreAgentConfig[] = [
  { revision: 'agent.1', set_revision: 'set', model: 'm', skills: [], id: 'shared', scope: 'global', name: 'Published', memory: { memory_tools: true } },
  { revision: 'agent.1', set_revision: 'set', model: 'm', skills: [], id: 'local', scope: 'private', owner_id: 'me', name: 'Local', compaction: { compaction_mode: 'reset', compaction_enabled: true } },
  { revision: 'agent.1', set_revision: 'set', model: 'm', skills: [], id: 'hybrid', scope: 'global', name: 'Hybrid', compaction: { compaction_mode: 'hybrid', compaction_enabled: true } },
  { revision: 'agent.1', set_revision: 'set', model: 'm', skills: [], id: 'foreign', scope: 'private', owner_id: 'other', name: 'Foreign', memory: { memory_tools: true } },
  { revision: 'agent.1', set_revision: 'set', model: 'm', skills: [], id: 'unavailable', scope: 'global', name: 'Unavailable', compaction: { compaction_mode: 'reset', compaction_enabled: false } },
];
const host = document.createElement('div');
let root: ReturnType<typeof createRoot>;
const changed = vi.fn();
vi.mock('./IMAccountForm', () => ({ IMAccountForm: ({ source, onClose, agents }: { source?: IMDefinition; onClose: () => void; agents: StoreAgentConfig[] }) =>
  source ? <button onClick={onClose}>{'Use ' + source.name}</button> :
    <IMDefinitionForm agents={agents} duplicate={false} stale={false} onCancel={onClose} onChanged={vi.fn()} onSaved={onClose} /> }));
vi.mock('./IMDeliveries', () => ({ IMDeliveries: () => null }));
const render = async (rows: IMDefinition[], hidden = false, notice?: ReactNode) => {
  const allowed = rows.filter(d => me.role === 'admin' || d.scope === 'global' || d.owner_id === me.id);
  await act(async () => root.render(<IMAgents rows={agentRows(allowed, [], me.id)} agents={agents} hidden={hidden}
    onChanged={changed} notice={notice} ready={!notice} />));
};
const visible = () => host.querySelector('.hub-view:not([hidden])')!;
const button = (label: string, within: Element = visible()) =>
  [...within.querySelectorAll('button')].find(b => b.textContent === label || b.getAttribute('aria-label') === label)!;
const click = async (label: string, within?: Element) => act(async () => button(label, within).click());
const row = (d: IMDefinition) => button(d.name).closest('li')!;
const input = (name: string) => visible().querySelector<HTMLInputElement | HTMLTextAreaElement>('[aria-label="' + name + '"]')!;
const enter = (name: string, text: string) => act(() => {
  const field = input(name);
  Object.getOwnPropertyDescriptor(Object.getPrototypeOf(field), 'value')!.set!.call(field, text);
  field.dispatchEvent(new Event(field.tagName === 'SELECT' ? 'change' : 'input', { bubbles: true }));
});

beforeEach(() => {
  vi.clearAllMocks();
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  me.role = 'member';
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  vi.unstubAllGlobals();
});

describe('IM definitions', () => {
  it('wraps row actions on phones without enlarging the shared compact buttons', async () => {
    await render([shared]);
    const style = document.head.appendChild(document.createElement('style'));
    document.body.append(host);
    try {
      // jsdom parses container rules but does not evaluate them.
      style.textContent = rowStyles;
      const narrow = Array.from(style.sheet!.cssRules).find(r => r instanceof CSSContainerRule) as CSSContainerRule;
      style.textContent = 'button { min-height: 32px; }' + Array.from(narrow.cssRules, r => r.cssText).join('\n');
      const duplicate = button('Use', row(shared));
      expect(getComputedStyle(duplicate.closest('.im-agent-actions')!).gridColumn).toBe('1 / -1');
      expect(getComputedStyle(duplicate).minHeight).toBe('32px');
    } finally {
      style.remove();
      host.remove();
    }
  });

  it('keeps sharing help on demand and explains the selected response mode in context', async () => {
    await render([mine]);
    expect(visible().textContent).toContain('Connect your own Slack app.');
    const help = 'What does publishing share?';
    expect(button(help).getAttribute('aria-expanded')).toBe('false');
    expect(visible().textContent).not.toContain('Credentials, permissions');
    await click(help);
    expect(visible().textContent).toContain('stay private to each connection');
    await click('Edit', row(mine));
    expect(button(help)).toBeUndefined();
    expect(visible().textContent).toContain('without a mention');
    await click('Mentions and follow-ups');
    expect(visible().textContent).not.toContain('without a mention');
    expect(visible().textContent).toContain('follow-ups in that thread');
  });

  it('shows members only their own and global rows, with clearable filters and a refresh action', async () => {
    await render([], false, 'Loading…');
    expect(visible().textContent).not.toContain('No agents yet');
    await render([mine, other, shared]);
    expect(visible().textContent).not.toContain(other.name);
    expect(button('Edit', row(mine))).toBeDefined();
    expect(button('Delete', row(mine))).toBeDefined();
    expect(button('Make global')).toBeUndefined();
    expect(button('Use')).toBeDefined();
    enter('Filter agents', 'mine');
    expect(button(shared.name)).toBeUndefined();
    enter('Filter agents', 'global');
    expect(button(mine.name)).toBeUndefined();
    expect(button(shared.name)).toBeDefined();
    enter('Search agents', 'absent');
    await click('Clear filters');
    expect(button(mine.name)).toBeDefined();
    expect(button(shared.name)).toBeDefined();
    await click('Refresh agents');
    expect(changed).toHaveBeenCalledOnce();
  });

  it('lets a member inspect and privately duplicate a published definition, sending only definition fields', async () => {
    await render([shared]);
    for (const action of ['Edit', 'Delete', 'Make private']) expect(button(action)).toBeUndefined();
    await click(shared.name);
    expect(visible().textContent).toContain(shared.description);
    expect(visible().querySelector('input')).toBeNull();
    expect(button('Edit')).toBeUndefined();
    await click('Duplicate');
    expect(visible().textContent).toContain('independent copy has no connections or permissions');
    expect(button('Local')).toBeDefined();
    await click('Create agent');
    expect(im.createDefinition).toHaveBeenCalledWith({
      name: 'Reviewer (copy)', description: shared.description, agent_config_id: 'shared', response_mode: 'active',
    });
    expect(im.updateDefinition).not.toHaveBeenCalled();
    expect(changed).toHaveBeenCalledOnce();
  });

  it('defaults to passive, restricts eligible agents and requires a description for active mode', async () => {
    await render([]);
    await click('New agent');
    expect(button('Create agent').disabled).toBe(true);
    expect(button('Foreign')).toBeUndefined();
    expect(button('Unavailable')).toBeUndefined();
    expect(button('Hybrid')).toBeDefined();
    await click('Local');
    enter('Name', '🌳'.repeat(36));
    expect(button('Create agent').disabled).toBe(true);
    enter('Name', '🌳'.repeat(35));
    expect(button('Create agent').disabled).toBe(false);
    await click('Also relevant posts');
    enter('Description', '   ');
    expect(host.querySelector('.form-review')?.textContent).toBe('Enter a description');
    expect(button('Create agent').disabled).toBe(true);
    enter('Description', 'x'.repeat(301));
    expect(button('Create agent').disabled).toBe(true);
    enter('Description', '  Review issues ');
    expect(button('Create agent').disabled).toBe(false);
    await click('Mentions and follow-ups');
    enter('Description', '');
    await click('Create agent');
    expect(im.createDefinition).toHaveBeenCalledWith({
      name: '🌳'.repeat(35), description: '', agent_config_id: 'local', response_mode: 'passive',
    });
  });

  it('allows an author to unpublish, guards unsaved edits and prevents stale writes after a refresh', async () => {
    const published: IMDefinition = { ...mine, scope: 'global' };
    await render([published]);
    await click('Make private');
    expect(im.scopeDefinition).toHaveBeenCalledWith(mine.id, 'private', mine.revision);
    await click('Edit');
    expect(button('Local')).toBeUndefined();
    enter('Name', 'Revised');
    confirm.mockResolvedValueOnce(false);
    await click('Cancel');
    await render([published], true);
    await render([published]);
    expect(input('Name').value).toBe('Revised');
    im.updateDefinition.mockRejectedValueOnce(Object.assign(new Error('Newer version'), { status: 409 }));
    await click('Save changes');
    expect(im.updateDefinition).toHaveBeenCalledWith(mine.id, {
      name: 'Revised', description: mine.description, response_mode: 'active', agent_config_id: 'shared',
    }, mine.revision);
    expect(visible().textContent).toContain('Newer version');
    expect(changed).toHaveBeenCalledTimes(2);
    await render([{ ...published, revision: 'd.6' }]);
    expect(input('Name').value).toBe('Revised');
    expect(button('Save changes').disabled).toBe(true);
    expect(visible().textContent).toContain('This agent changed');
  });

  it('limits admins to reviewing, publishing and deleting another author’s private row', async () => {
    me.role = 'admin';
    await render([other]);
    for (const action of ['Edit', 'Duplicate', 'Use']) expect(button(action)).toBeUndefined();
    await click('View');
    expect(visible().textContent).toContain(other.description);
    expect(button('Edit')).toBeUndefined();
    expect(button('Use')).toBeUndefined();
    await click('Agents');
    confirm.mockResolvedValueOnce(false);
    await click('Make global');
    expect(im.scopeDefinition).not.toHaveBeenCalled();
    await click('Make global');
    expect(im.scopeDefinition).toHaveBeenCalledWith(other.id, 'global', other.revision);
    confirm.mockResolvedValueOnce(false);
    await click('Delete');
    expect(im.deleteDefinition).not.toHaveBeenCalled();
    await click('Delete');
    expect(im.deleteDefinition).toHaveBeenCalledWith(other.id, other.revision);
  });

  it('lets admins use accessible definitions and edit global rows with global agents only', async () => {
    me.role = 'admin';
    const personal = { ...mine, agent_config_id: 'local' };
    await render([personal, shared]);
    await click('Use', row(personal));
    await click('Use ' + personal.name);
    await click('Use', row(shared));
    await click('Use ' + shared.name);
    await click('Make global', row(personal));
    expect(confirm).toHaveBeenCalledWith(expect.objectContaining({ confirmButtonContent: 'Edit behavior' }));
    expect(input('Name').value).toBe(personal.name);
    await click('Cancel');
    expect(im.scopeDefinition).not.toHaveBeenCalled();
    await click('Edit', row(shared));
    expect(button('Local')).toBeUndefined();
    expect(button('Foreign')).toBeUndefined();
    expect(button('Hybrid')).toBeDefined();
  });

  it('requires an agent replacement after the original is removed', async () => {
    me.role = 'admin';
    await render([{ ...mine, agent_config_id: '' }]);
    expect(button('Use').disabled).toBe(true);
    await click('Make global');
    expect(im.scopeDefinition).not.toHaveBeenCalled();
    expect(visible().textContent).toContain('Select a new agent');
    enter('Name', 'Repaired');
    expect(button('Save changes').disabled).toBe(true);
    await click('Hybrid');
    await click('Save changes');
    expect(im.updateDefinition).toHaveBeenCalledWith(mine.id, {
      name: 'Repaired', description: mine.description, response_mode: 'active', agent_config_id: 'hybrid',
    }, mine.revision);
  });
});

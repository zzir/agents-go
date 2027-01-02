// @vitest-environment jsdom
import { act, type ComponentProps, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { invalidate } from '@/lib/apiCache';
import { PAGE_SIZE } from '@/lib/hooks';
import { UnsavedContext } from '@/lib/unsaved';
import { TriggersView } from './TriggersView';
import { TriggersDialog, type Trigger } from './TriggersDialog';

// Keep the list and its request cache real. Primer's CSS needs a browser.
vi.mock('@primer/react', async () => {
  const Box = ({ children, className }: ComponentProps<'div'>) => <div className={className}>{children}</div>;
  const Button = ({ children, onClick, disabled, 'aria-label': label }: ComponentProps<'button'>) =>
    <button type="button" aria-label={label} onClick={onClick} disabled={disabled}>{children}</button>;
  return {
    PageHeader: Object.assign(Box, { Title: 'h2', TitleArea: Box, Description: Box, Actions: Box }),
    Stack: Box, Dialog: Box, Button, IconButton: Button, Label: 'span', Flash: Box, Heading: 'h3', useConfirm: () => confirm,
    FormControl: Object.assign(Box, { Label: 'label', Caption: 'span' }),
    Select: Object.assign(({ value, onChange, children }: ComponentProps<'select'>) =>
      <select value={value} onChange={onChange}>{children}</select>, { Option: 'option' }),
    TextInput: ({ value, disabled, onChange, 'aria-label': label }: ComponentProps<'input'>) =>
      <input value={value} disabled={disabled} onChange={onChange} aria-label={label} />,
    Pagination: (await import('@/components/paginationTestStub')).PaginationStub,
    Textarea: ({ value, onChange }: ComponentProps<'textarea'>) => <textarea value={value} onChange={onChange} />,
    SelectPanel: ({ items, onSelectedChange }: { items: { text: string }[]; onSelectedChange: (item: unknown) => void }) =>
      items.map(item => <Button key={item.text} onClick={() => onSelectedChange(item)}>{item.text}</Button>),
    SegmentedControl: Object.assign(Box, { Button }),
    RelativeTime: ({ datetime }: { datetime: string }) => <time dateTime={datetime} />,
    ActionMenu: Object.assign(Box, { Anchor: Box, Overlay: ({ children }: { children: ReactNode }) => <div role="menu">{children}</div>, Button }),
    ActionList: Object.assign(Box, {
      LeadingVisual: () => null, Divider: 'hr',
      Item: ({ children, onSelect }: { children: ReactNode; onSelect: () => void }) =>
        <button type="button" onClick={onSelect}>{children}</button>,
    }),
  };
});
vi.mock('@primer/react/experimental', () => ({
  Blankslate: Object.assign(({ children }: { children: ReactNode }) => <div>{children}</div>,
    { Visual: 'div', Heading: 'h3', Description: 'p' }),
  SkeletonText: () => null,
}));

const { list, update, fire, create, confirm, makeSession, removeSession } = vi.hoisted(() => ({
  list: vi.fn<() => Promise<Trigger[]>>(),
  update: vi.fn(async (_id: string, _body: unknown) => ({})),
  fire: vi.fn(async () => ({ task_id: 'task' })),
  create: vi.fn<() => Promise<Trigger>>(),
  confirm: vi.fn(async () => false),
  makeSession: vi.fn(async () => ({ id: 'new' })),
  removeSession: vi.fn(async () => null),
}));
vi.mock('@/lib/api', () => ({ api: {
  triggers: { list, listFor: list, update, fire, create },
  workflows: { list: async () => [{ id: 'w', name: 'Review' }] },
  agents: { list: async () => [{ id: 'a', name: 'Writer', scope: 'global' }] },
  sessions: { list: async () => [{ id: 's', name: 'Engineering' }], get: async () => null, create: makeSession, delete: removeSession },
  server: async () => ({ timezone: 'Asia/Singapore' }),
} }));
vi.mock('@/lib/toast', () => ({ toast: { error: vi.fn(), success: vi.fn() } }));

const host = document.createElement('div');
let root: ReturnType<typeof createRoot>;
const button = (label: string) => [...host.querySelectorAll('button')].find(b => b.textContent === label)!;
const click = (label: string) => act(async () => button(label).click());
const render = (hidden = false) => act(async () => { root.render(<TriggersView sessionId={null} hidden={hidden} />); });
const trigger: Trigger = {
  revision: 'v1',
  id: 't', target: 'workflow', workflow_id: 'w', session_id: 's', kind: 'cron',
  enabled: true, schedule: '0 9 * * 1-5', brief: 'Check the latest changes',
};

beforeEach(() => {
  vi.clearAllMocks();
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  root = createRoot(host);
  list.mockReset().mockResolvedValue([]);
});
afterEach(() => {
  act(() => root.unmount());
  invalidate(/.*/);
  vi.unstubAllGlobals();
});

describe('Triggers', () => {
  it('does not show the empty state before the first request finishes', async () => {
    list.mockReturnValueOnce(new Promise<Trigger[]>(() => {}));
    await render();
    expect(host.querySelector('[aria-label="Loading"]')).not.toBeNull();
    expect(host.textContent).not.toContain('No triggers yet');
  });

  it('keeps the create action available on an initial error and shows the empty state after retry', async () => {
    list.mockRejectedValueOnce(new Error('Offline'));
    await render();
    expect(host.querySelector('h2')?.textContent).toBe('Triggers');
    expect(button('New trigger')).toBeDefined();
    expect(host.textContent).toContain('Could not load triggers');
    expect(host.textContent).not.toContain('No triggers yet');
    await act(async () => button('Retry').click());
    expect(list).toHaveBeenCalledTimes(2);
    expect(host.textContent).toContain('No triggers yet');
  });

  it('summarizes a schedule and keeps actions separate from expanding its details', async () => {
    list.mockResolvedValue([trigger]);
    await render();
    expect(host.querySelector('.resource-row-head')?.textContent).toContain('Review');
    const summary = host.querySelector('.wf-trigger-summary')!;
    expect(summary.firstElementChild?.textContent).toBe('Weekdays at 09:00 Asia/Singapore →\u00a0Engineering');
    expect(summary.lastElementChild?.textContent).toBe('Never triggered');
    await act(async () => button('Run now').click());
    expect(fire).toHaveBeenCalledWith('t', trigger);
    await act(async () => button('Disable').click());
    expect(update).toHaveBeenCalledWith('t', expect.objectContaining({ enabled: false }));
    expect(host.textContent).not.toContain(trigger.brief);
    act(() => host.querySelector<HTMLElement>('.disclosure-header')!.click());
    expect(host.textContent).toContain(trigger.schedule);
    expect(host.textContent).toContain(trigger.brief);
    expect(host.querySelector('.wf-trigger-meta')?.textContent).toContain('Server time Asia/Singapore');
  });

  it('keeps the row menu labelled and unavailable until Run now completes', async () => {
    list.mockResolvedValue([trigger]);
    let finish!: () => void;
    fire.mockReturnValueOnce(new Promise(resolve => { finish = () => resolve({ task_id: 'task' }); }));
    await render();
    const menu = () => host.querySelector<HTMLButtonElement>('[aria-label="Actions for Review in Engineering"]')!;
    expect(button('Disable').closest('[role="menu"]')).not.toBeNull();
    expect(menu().disabled).toBe(false);
    await click('Run now');
    expect(menu().disabled).toBe(true);
    expect(button('Run now').disabled).toBe(true);
    await act(async () => finish());
    expect(menu().disabled).toBe(false);
    expect(host.textContent).not.toContain(trigger.brief);
  });

  it('separates a zoned schedule, next fire and last receipt without punctuation at line breaks', async () => {
    const next = '2026-10-06T07:00:00Z', last = '2026-10-05T07:00:00Z';
    list.mockResolvedValue([{
      ...trigger, schedule: 'CRON_TZ=Europe/Paris 0 9 * * 1-5', next_fire_at: next, last_fired_at: last, last_started_id: '123456789',
    }]);
    await render();
    act(() => host.querySelector<HTMLElement>('.disclosure-header')!.click());
    const detail = host.querySelector('.wf-trigger-detail')!;
    expect(detail.textContent).not.toContain('Asia/Singapore');
    expect(detail.textContent).not.toContain('·');
    expect(detail.querySelector('code')?.textContent).toBe('CRON_TZ=Europe/Paris 0 9 * * 1-5');
    expect([...detail.querySelectorAll('time')].map(t => t.dateTime)).toEqual([next, last]);
    expect(detail.querySelector('.wf-trigger-meta:last-child code')?.textContent).toBe('12345678');
    expect(detail.querySelector('time code')).toBeNull();
  });

  it('keeps webhook details separate from a failed attempt, showing only the secret hint', async () => {
    list.mockResolvedValue([{
      ...trigger, kind: 'webhook', schedule: undefined, hook_path: '/hooks/review', secret_hint: '9ABC',
      secret: 'not-for-display', last_error: 'Session busy', last_fired_at: '2026-10-05T07:00:00Z',
    }]);
    await render();
    expect(host.querySelector('.wf-trigger-summary .wf-trigger-error')?.textContent).toContain('Last trigger failed');
    act(() => host.querySelector<HTMLElement>('.disclosure-header')!.click());
    const detail = host.querySelector('.wf-trigger-detail')!;
    expect([...detail.querySelectorAll('code')].map(el => el.textContent)).toEqual(['/hooks/review', '9ABC']);
    expect(detail.querySelector('.wf-trigger-error')?.textContent).toBe('Session busy');
    expect(detail.textContent).not.toContain('not-for-display');
    expect(detail.textContent).not.toContain('Server time');
  });

  it('searches displayed trigger fields across pages, excluding secrets and instructions', async () => {
    const hooks: Trigger[] = Array.from({ length: PAGE_SIZE }, (_, i) => ({
      revision: 'v1', id: String(i), kind: 'webhook', target: 'agent', agent_config_id: 'a', session_id: 's',
      brief: '', enabled: false, secret: 'secret-value', last_error: 'Internal detail',
    }));
    list.mockResolvedValue([...hooks, trigger]);
    await render();
    const input = host.querySelector<HTMLInputElement>('[aria-label="Search triggers"]')!;
    expect(input.closest('.list-toolbar')).toBe(button('New trigger').closest('.list-toolbar'));
    const search = (text: string) => act(() => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, text);
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });
    act(() => host.querySelector<HTMLAnchorElement>('a[rel=next][href]')!.click());
    expect(host.querySelector('.resource-row-head')?.textContent).toContain('Review');
    search('  engINeering ');
    expect(host.querySelector('.resource-row-head')?.textContent).toContain('Writer');
    expect(host.querySelector('a[rel=prev][href]')).toBeNull();
    for (const query of ['review', 'weekdays', '0 9 *', 'Singapore', 'cron', 'enabled']) {
      search(query);
      expect(host.querySelectorAll('.wf-trigger-row')).toHaveLength(1);
      expect(host.querySelector('.resource-row-head')?.textContent).toContain('Review');
    }
    for (const query of ['writer', 'disabled', 'webhook', 'failed']) {
      search(query);
      expect(host.querySelector('.resource-row-head')?.textContent).toContain('Writer');
    }
    for (const query of [trigger.brief, 'secret-value', 'Internal detail']) {
      search(query);
      expect(host.textContent).toContain('No matching triggers');
      expect(host.textContent).not.toContain('No triggers yet');
      expect(host.querySelector('.wf-trigger-row')).toBeNull();
    }
    await click('Clear search');
    expect(input.value).toBe('');
    expect(host.querySelectorAll('.wf-trigger-row')).toHaveLength(PAGE_SIZE);
    expect(list).toHaveBeenCalledOnce();
  });

  it('ignores the hidden agent pick when switching back to the original workflow', async () => {
    list.mockResolvedValue([trigger]);
    await render();
    await click('Edit');
    expect(host.querySelector('.hub-field-pair')?.textContent).toContain('Session');
    await click('Agent turn');
    await click('Writer');
    expect(button('Save changes').disabled).toBe(false);
    await click('Workflow');
    expect(button('Save changes').disabled).toBe(true);
    await click('Cancel');
    expect(confirm).not.toHaveBeenCalled();
    expect(update).not.toHaveBeenCalled();
  });

  it('reports disabled and failed webhooks without exposing the signing secret', async () => {
    list.mockResolvedValue([{
      revision: 'v1', id: 'hook', target: 'agent', agent_config_id: 'a', session_id: 's', kind: 'webhook', enabled: false,
      brief: '', last_error: 'Quota exceeded', last_fired_at: '2026-10-07T03:12:44Z', secret: 'do-not-display',
    }]);
    await render();
    const title = host.querySelector('.resource-row-head')?.textContent;
    expect(title).toContain('Writer');
    expect(title).toContain('Disabled');
    expect(host.querySelector('.resource-row-sub')?.textContent).toContain('Last trigger failed');
    expect(host.querySelector('time')?.dateTime).toBe('2026-10-07T03:12:44Z');
    expect(button('Run now').disabled).toBe(true);
    expect(button('Rotate secret')).toBeDefined();
    expect(host.textContent).not.toContain('Quota exceeded');
    act(() => host.querySelector<HTMLElement>('.disclosure-header')!.click());
    expect(host.textContent).toContain('Quota exceeded');
    expect(host.innerHTML).not.toContain('do-not-display');
  });

  it('honors an explicit time zone and preserves custom cron in the workflow dialog', async () => {
    list.mockResolvedValue([
      { ...trigger, schedule: 'CRON_TZ=UTC 0 9 * * *' },
      { ...trigger, id: 'custom', schedule: '*/11 * * * *' },
    ]);
    await act(async () => {
      root.render(<TriggersDialog workflowId="w" workflowName="Review" sessionId={null} onClose={vi.fn()} />);
    });
    expect(list).toHaveBeenCalledWith('w');
    expect(host.querySelector('.resource-row-head')?.textContent).toBe('Cron');
    expect(host.textContent).toContain('Daily at 09:00 UTC');
    expect(host.textContent).toContain('*/11 * * * *');
  });

  it('keeps list scroll and the draft across tab changes, guarding menu-only edits', async () => {
    list.mockResolvedValue([trigger]);
    await render();
    const rows = host.querySelector<HTMLElement>('.hub-view')!;
    rows.scrollTop = 200;
    await click('Edit');
    expect(rows.hidden).toBe(true);
    expect(host.querySelector('.hub-view:not([hidden]) h2')?.textContent).toBe('Edit trigger');
    expect(host.querySelector<HTMLInputElement>('input[disabled]')?.value).toBe('Schedule');
    expect(button('Save changes').disabled).toBe(true);
    await click('Agent turn');
    await click('Writer');
    await render(true);
    expect(host.querySelector('.hub-view:not([hidden])')).toBeNull();
    await render();
    await click('Triggers');
    expect(confirm).toHaveBeenCalledOnce();
    expect(button('Save changes').disabled).toBe(false);
    await click('Save changes');
    expect(update).toHaveBeenCalledWith('t', expect.objectContaining({
      kind: 'cron', schedule: trigger.schedule, brief: trigger.brief, target: 'agent', agent_config_id: 'a', revision: trigger.revision,
    }));
    expect(update.mock.calls[0][1]).not.toHaveProperty('workflow_id');
    expect(host.querySelector('.hub-view:not([hidden])')).toBe(rows);
    expect(rows.scrollTop).toBe(200);
  });

  it('creates a session only on save, keeps it on failure and retains the draft', async () => {
    create.mockRejectedValueOnce(new Error('Refused'));
    await render();
    await click('New trigger');
    await click('Agent turn');
    await click('Writer');
    await click('Webhook');
    await click('New session');
    expect(makeSession).not.toHaveBeenCalled();
    await click('Create trigger');
    expect(makeSession).toHaveBeenCalledWith(expect.objectContaining({ agent_config_id: 'a' }));
    expect(create).toHaveBeenCalledWith(expect.objectContaining({ kind: 'webhook', session_id: 'new', enabled: true }));
    expect(removeSession).not.toHaveBeenCalled();
    expect(button('Create trigger').disabled).toBe(false);
    expect(host.querySelector('.hub-view:not([hidden]) h2')?.textContent).toBe('New trigger');
    Element.prototype.scrollIntoView = vi.fn();
    create.mockResolvedValueOnce({ ...trigger, kind: 'webhook', secret: 'test-only' });
    await click('Create trigger');
    expect(host.querySelector('.hub-view:not([hidden]) h2')?.textContent).toBe('Triggers');
    expect(host.querySelector('.wf-secret-row code')?.textContent).toBe('test-only');
    expect(Element.prototype.scrollIntoView).toHaveBeenCalledOnce();
    expect(removeSession).not.toHaveBeenCalled();
  });

  it('guards the only draft in a workflow dialog and reports it to the parent', async () => {
    list.mockResolvedValue([trigger]);
    const registry = { set: vi.fn(), any: vi.fn() };
    await act(async () => {
      root.render(<UnsavedContext value={registry}>
        <TriggersDialog workflowId="w" workflowName="Review" sessionId={null} onClose={vi.fn()} />
      </UnsavedContext>);
    });
    await click('Edit');
    expect(button('New trigger')).toBeUndefined();
    expect(button('Agent turn')).toBeUndefined();
    await click('New session');
    expect(registry.set).toHaveBeenLastCalledWith(expect.any(String), true, 'dialog');
    await click('Cancel');
    expect(confirm).toHaveBeenCalledOnce();
    expect(button('New trigger')).toBeUndefined();
    confirm.mockResolvedValueOnce(true);
    await click('Cancel');
    expect(registry.set).toHaveBeenLastCalledWith(expect.any(String), false, 'dialog');
    expect(button('New trigger')).toBeDefined();
  });

  it('refreshes the kept-alive Triggers tab after a change in the workflow dialog', async () => {
    list.mockResolvedValue([trigger]);
    await act(async () => {
      root.render(<>
        <TriggersDialog workflowId="w" workflowName="Review" sessionId={null} onClose={vi.fn()} />
        <TriggersView sessionId={null} hidden />
      </>);
    });
    list.mockResolvedValue([{ ...trigger, enabled: false }]);
    await click('Disable');
    expect(host.querySelector('.hub-view[hidden] .resource-row-head')?.textContent).toContain('Disabled');
  });
});

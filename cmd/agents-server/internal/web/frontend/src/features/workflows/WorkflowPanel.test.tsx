// @vitest-environment jsdom
import { act, type ComponentProps, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { invalidate, PAGE_SIZE } from '@/lib/hooks';
import { WorkflowPanel } from './WorkflowPanel';
import type { Workflow } from './graph';
import type { WorkflowFormData } from './WorkflowForm';

const confirm = vi.hoisted(() => vi.fn<() => Promise<boolean>>());
// Keep the list, paging, row actions and dialogs real. Render Primer's
// controls inline and use the graph's text fallback in jsdom.
vi.mock('@primer/react', async () => {
  const Box = ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  const Button = ({ children, onClick, disabled, 'aria-label': label }: ComponentProps<'button'>) =>
    <button type="button" aria-label={label} disabled={disabled} onClick={onClick}>{children}</button>;
  return {
    PageHeader: Object.assign(Box, { Title: 'h2', TitleArea: Box, TrailingVisual: Box, Description: Box, Actions: Box }),
    Stack: Box, Button, IconButton: Button, Label: 'span', Flash: Box, useConfirm: () => confirm,
    CounterLabel: 'span', Heading: Box,
    Pagination: (await import('@/components/paginationTestStub')).PaginationStub,
    Checkbox: ({ checked, onChange }: ComponentProps<'input'>) =>
      <input type="checkbox" checked={checked} onChange={onChange} />,
    Select: Object.assign(({ value, onChange, children }: ComponentProps<'select'>) =>
      <select value={value} onChange={onChange}>{children}</select>, { Option: 'option' }),
    TextInput: ({ value, onChange, 'aria-label': label }: ComponentProps<'input'>) =>
      <input aria-label={label} value={value} onChange={onChange} />,
    Textarea: ({ value, onChange }: ComponentProps<'textarea'>) => <textarea value={value} onChange={onChange} />,
    FormControl: Object.assign(Box, { Label: Box, Caption: Box, Validation: Box }),
    SelectPanel: ({ renderAnchor }: { renderAnchor: (props: object) => ReactNode }) => renderAnchor({}),
    Dialog: ({ title, children }: { title: string; children: ReactNode }) =>
      <div role="dialog" aria-label={title}>{children}</div>,
    ActionMenu: Object.assign(Box, { Button, Anchor: Box, Overlay: Box }),
    ActionList: Object.assign(Box, {
      LeadingVisual: () => null,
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
vi.mock('@/features/chat/MermaidBlock', () => ({ useMermaidSvg: () => ({ svg: null, failed: true }) }));
vi.mock('@/lib/me', () => ({ useMe: () => ({ me: { id: 'me', role: 'member' }, loading: false }) }));
const { list, listFor, run, create, update } = vi.hoisted(() => ({
  list: vi.fn<() => Promise<Workflow[]>>(), listFor: vi.fn(async () => []), run: vi.fn(),
  create: vi.fn<(form: WorkflowFormData) => Promise<void>>(),
  update: vi.fn<(id: string, form: WorkflowFormData) => Promise<void>>(),
}));
vi.mock('@/lib/api', () => ({ api: {
  workflows: { list, run, create, update }, triggers: { listFor },
  agents: { list: async () => [{ id: 'a', name: 'Researcher' }] },
  sessions: { list: async () => [{ id: 's', name: 'Engineering' }], get: async () => ({ workspace_id: 'w' }) },
  sandboxes: { list: async () => [] }, workspaces: { list: async () => [] },
  server: async () => ({ timezone: 'UTC' }),
} }));

const review: Workflow = {
  id: 'review', name: 'Code review', description: 'Check a pull request', owner_id: 'me',
  steps: [{ agent_config_id: 'a', prompt: 'Inspect the patch' }, { name: 'Summarize', agent_config_id: 'a', prompt: '' }],
};
const rows = (count: number): Workflow[] => Array.from({ length: count }, (_, i) => ({
  id: String(i), name: `Report ${i}`, steps: [],
}));
const host = document.createElement('div');
let root: ReturnType<typeof createRoot>;
const render = async (workflows: Workflow[]) => {
  list.mockResolvedValue(workflows);
  await act(async () => { root.render(<WorkflowPanel sessionId="s" />); });
};
const button = (label: string, container: Element = host) =>
  [...container.querySelectorAll('button')].find(b => b.textContent === label)!;
const input = () => host.querySelector<HTMLInputElement>('[aria-label="Search workflows"]');
const enter = (el: HTMLInputElement, text: string) => act(() => {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(el, text);
  el.dispatchEvent(new Event('input', { bubbles: true }));
});
const search = (text: string) => enter(input()!, text);
const names = () => [...host.querySelectorAll('.resource-row-title')].map(el => el.textContent);

beforeEach(() => {
  vi.clearAllMocks();
  confirm.mockResolvedValue(true);
  create.mockResolvedValue(undefined);
  update.mockResolvedValue(undefined);
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  invalidate(/.*/);
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe('Workflow definitions', () => {
  it('keeps stale rows on a failed refresh and shows the empty state only after retry succeeds', async () => {
    await render([review]);
    list.mockRejectedValueOnce(new Error('Offline')).mockResolvedValue([]);
    await act(async () => invalidate('workflows'));
    expect(host.textContent).toContain('Could not load workflows');
    expect(names()).toEqual([review.name]);
    expect(button('New workflow')).toBeDefined();
    await act(async () => button('Retry').click());
    expect(host.textContent).not.toContain('Could not load workflows');
    expect(host.textContent).toContain('No workflows yet');
  });

  it('offers search above five rows and keeps an active filter clearable when the list shrinks', async () => {
    await render(rows(5));
    expect(input()).toBeNull();
    list.mockResolvedValue([...rows(5), review]);
    await act(async () => invalidate('workflows'));
    search('review');
    expect(names()).toEqual([review.name]);
    list.mockResolvedValue(rows(5));
    await act(async () => invalidate('workflows'));
    expect(input()?.value).toBe('review');
    expect(host.textContent).toContain('No matching workflows');
    act(() => button('Clear search').click());
    expect(input()).toBeNull();
    expect(names()).toHaveLength(5);
  });

  it('matches the name, description and displayed step labels, excluding prompts', async () => {
    await render([...rows(5), review]);
    for (const query of ['  CODE  ', 'Pull Request', 'sumMAR', 'researcher']) {
      search(query);
      expect(names()).toEqual([review.name]);
    }
    search('inspect the patch');
    expect(names()).toEqual([]);
    expect(host.textContent).not.toContain('No workflows yet');
    act(() => button('Clear search').click());
    expect(input()?.value).toBe('');
    expect(names()).toHaveLength(6);
  });

  it('returns to the first page even when the search still spans two pages', async () => {
    await render([...rows(PAGE_SIZE + 1), review]);
    expect(host.querySelector('[aria-label="Workflow pages"]')?.getAttribute('data-show-pages')).toBe('false');
    expect(names()).toHaveLength(50);
    act(() => host.querySelector<HTMLAnchorElement>('a[rel=next][href]')!.click());
    expect(names()).toEqual([`Report ${PAGE_SIZE}`, review.name]);
    expect(host.querySelector('a[rel=next][href]')).toBeNull();
    expect(host.querySelector('a[rel=prev][href]')).not.toBeNull();
    search('report');
    expect(names()[0]).toBe('Report 0');
    expect(names()).toHaveLength(PAGE_SIZE);
    expect(host.querySelector('a[rel=prev][href]')).toBeNull();
    search('report 1');
    expect(host.querySelector('nav')).toBeNull();
    expect(list).toHaveBeenCalledOnce();
  });

  it('expands the description and draws the same step labels as the summary', async () => {
    await render([review]);
    expect(host.querySelector('.resource-row-sub')?.textContent).toBe('2 steps · Researcher → Summarize');
    const header = host.querySelector<HTMLElement>('[aria-expanded]')!;
    expect(host.textContent).not.toContain(review.description);
    act(() => header.click());
    expect(header.getAttribute('aria-expanded')).toBe('true');
    expect(host.textContent).toContain(review.description);
    expect(host.textContent).toContain('Researcher → Summarize → end');
    act(() => { header.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })); });
    expect(header.getAttribute('aria-expanded')).toBe('false');
  });

  it('opens Run with the current session without expanding the row or starting a run', async () => {
    await render([review]);
    await act(async () => button('Run').click());
    expect(host.querySelector('[role="dialog"]')?.getAttribute('aria-label')).toBe('Run "Code review"');
    expect(host.querySelector('[role="dialog"]')?.textContent).toContain('Engineering');
    expect(host.querySelector('[aria-expanded]')?.getAttribute('aria-expanded')).toBe('false');
    expect(run).not.toHaveBeenCalled();
  });

  it('opens the selected workflow’s Triggers from its menu without expanding the row', async () => {
    await render([...rows(1), review]);
    const actions = host.querySelector('[aria-label="Actions for Code review"]')!.closest('.resource-row-actions')!;
    await act(async () => button('Triggers', actions).click());
    expect(listFor).toHaveBeenCalledWith(review.id);
    expect(host.querySelector('[role="dialog"]')?.getAttribute('aria-label')).toBe('Triggers · Code review');
    expect(host.querySelector('[aria-expanded="true"]')).toBeNull();
  });
});

describe('Workflow editor', () => {
  const steps = () => [...host.querySelectorAll('.wf-step')];
  const stepNames = () => steps().map(step => step.querySelector<HTMLInputElement>('.wf-step-head input')!.value);
  const stepButton = (index: number, label: string) =>
    steps()[index].querySelector<HTMLButtonElement>(`[aria-label="${label}"]`)!;

  it('creates the review → fix loop with stable step ids and a numeric budget after collapsing the options', async () => {
    await render([]);
    act(() => button('review → fix loop').click());
    expect(stepNames()).toEqual(['review', 'fix']);
    expect(button('Create workflow').disabled).toBe(true);
    for (const step of steps()) {
      act(() => button('Researcher', step).click());
      act(() => button('Advanced options', step).click());
      expect(step.querySelector('select')).toBeNull();
    }
    act(() => button('Budget per run').click());
    const fields = host.querySelectorAll<HTMLInputElement>('.wf-budget input');
    ['12', '9200', '', '4'].forEach((value, i) => enter(fields[i], value));
    act(() => button('Budget per run').click());
    await act(async () => button('Create workflow').click());
    expect(create).toHaveBeenCalledOnce();
    const saved = create.mock.calls[0][0];
    expect(saved.budget).toEqual({ max_steps: 12, max_tokens: 9200, max_minutes: 0, max_laps: 4 });
    const [check, fix] = saved.steps;
    expect(check.id).toBeTruthy();
    expect(fix.id).toBeTruthy();
    expect(check.id).not.toBe(fix.id);
    expect(check).toMatchObject({ name: 'review', agent_config_id: 'a', gate: {}, on_success: 'end', on_failure: fix.id });
    expect(fix).toMatchObject({ name: 'fix', agent_config_id: 'a', on_success: check.id });
  });

  it('moves steps with their ids, resets only edges to the removed step and retains the existing budget', async () => {
    const budget = { max_steps: 16, max_minutes: 5, max_tokens: 7200, max_laps: 2 };
    await render([{ ...review, budget, steps: [
      { ...review.steps[0], id: 'a1', name: 'Check', gate: {}, on_success: 'end', on_failure: 'b2' },
      { ...review.steps[0], id: 'b2', name: 'Repair' },
      { ...review.steps[0], id: 'c3', name: 'Report', on_success: 'b2', on_failure: 'a1' },
    ] }]);
    act(() => button('Edit').click());
    expect(button('Save changes').disabled).toBe(true);
    act(() => button('Budget per run').click());
    expect(host.querySelector('.wf-budget input')).toBeNull();
    act(() => button('Advanced options', steps()[2]).click());
    expect(stepButton(0, 'Move up').disabled).toBe(true);
    expect(stepButton(2, 'Move down').disabled).toBe(true);
    act(() => stepButton(2, 'Move up').click());
    expect(stepNames()).toEqual(['Check', 'Report', 'Repair']);
    act(() => stepButton(0, 'Move down').click());
    expect(stepNames()).toEqual(['Report', 'Check', 'Repair']);
    expect(button('Advanced options', steps()[0]).getAttribute('aria-expanded')).toBe('false');
    expect(button('Advanced options', steps()[1]).getAttribute('aria-expanded')).toBe('true');
    act(() => stepButton(2, 'Remove step').click());
    expect(stepNames()).toEqual(['Report', 'Check']);
    await act(async () => button('Save changes').click());
    expect(update).toHaveBeenCalledWith(review.id, expect.objectContaining({
      budget, steps: [
        expect.objectContaining({ id: 'c3', name: 'Report', on_success: '', on_failure: 'a1' }),
        expect.objectContaining({ id: 'a1', name: 'Check', on_success: 'end', on_failure: '' }),
      ],
    }));
  });

  it('reopens an invalid budget and keeps the raw draft for correction', async () => {
    await render([{ ...review, steps: [review.steps[0]] }]);
    act(() => button('Edit').click());
    act(() => button('Budget per run').click());
    enter(host.querySelector<HTMLInputElement>('.wf-budget input')!, '2.5');
    act(() => button('Budget per run').click());
    await act(async () => button('Save changes').click());
    expect(update).not.toHaveBeenCalled();
    expect(host.querySelector('.wf-budget')?.textContent).toContain('Max steps must be a whole number');
    expect(host.querySelector<HTMLInputElement>('.wf-budget input')?.value).toBe('2.5');
  });

  it('guards a button-only edit and keeps the draft when discard is declined', async () => {
    await render([]);
    act(() => button('New workflow').click());
    expect(stepButton(0, 'Remove step').disabled).toBe(true);
    act(() => button('Add step').click());
    confirm.mockResolvedValueOnce(false);
    await act(async () => button('Cancel').click());
    expect(confirm).toHaveBeenCalledOnce();
    expect(steps()).toHaveLength(2);
    await act(async () => button('Cancel').click());
    expect(steps()).toHaveLength(0);
    expect(create).not.toHaveBeenCalled();
  });
});

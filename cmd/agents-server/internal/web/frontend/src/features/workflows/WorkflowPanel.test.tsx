// @vitest-environment jsdom
import { act, type ComponentProps, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { invalidate, PAGE_SIZE } from '@/lib/hooks';
import { WorkflowPanel } from './WorkflowPanel';
import { WorkflowsHub } from './WorkflowsHub';
import type { Workflow } from './graph';
import type { WorkflowFormData } from './WorkflowForm';

const confirm = vi.hoisted(() => vi.fn<() => Promise<boolean>>());
// Keep the list, paging, row actions and dialogs real. Render Primer's
// controls inline and use the graph's text fallback in jsdom.
vi.mock('@primer/react', async () => {
  const Box = ({ children, className }: ComponentProps<'div'>) => <div className={className}>{children}</div>;
  const Button = ({ children, onClick, disabled, 'aria-label': label }: ComponentProps<'button'>) =>
    <button type="button" aria-label={label} disabled={disabled} onClick={onClick}>{children}</button>;
  return {
    UnderlineNav: Object.assign(({ children }: ComponentProps<'nav'>) => <nav>{children}</nav>, {
      Item: ({ children, href, 'aria-current': current }: ComponentProps<'a'>) =>
        <a href={href} aria-current={current}>{children}</a>,
    }),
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
    Dialog: ({ title, children, className }: { title: string; children: ReactNode; className?: string }) =>
      <div role="dialog" className={className} aria-label={title}>{children}</div>,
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
const renderGraph = vi.hoisted(() => vi.fn((): { svg: string | null; failed: boolean } => ({ svg: null, failed: true })));
vi.mock('@/features/chat/MermaidBlock', () => ({ useMermaidSvg: renderGraph }));
vi.mock('@/lib/me', () => ({ useMe: () => ({ me: { id: 'me', role: 'member' }, loading: false }) }));
const { list, listFor, run, create, update } = vi.hoisted(() => ({
  list: vi.fn<() => Promise<Workflow[]>>(), listFor: vi.fn(async () => []), run: vi.fn(),
  create: vi.fn<(form: WorkflowFormData) => Promise<void>>(),
  update: vi.fn<(id: string, form: WorkflowFormData) => Promise<void>>(),
}));
vi.mock('@/lib/api', () => ({ api: {
  workflows: { list, run, create, update }, triggers: { listFor },
  agents: { list: async () => [{ id: 'a', name: 'Researcher', owner_id: 'me' }] },
  sessions: { list: async () => [{ id: 's', name: 'Engineering' }], get: async () => ({ workspace_id: 'w' }) },
  sandboxes: { list: async () => [] }, workspaces: { list: async () => [] },
  server: async () => ({ timezone: 'UTC' }),
} }));

const review: Workflow = {
  revision: "v1", set_revision: "s1",
  id: 'review', name: 'Code review', description: 'Check a pull request', owner_id: 'me',
  steps: [{ agent_config_id: 'a', prompt: 'Inspect the patch' }, { name: 'Summarize', agent_config_id: 'a', prompt: '' }],
};
const rows = (count: number): Workflow[] => Array.from({ length: count }, (_, i) => ({
  revision: 'v1', set_revision: 's1', id: String(i), name: `Report ${i}`, steps: [],
}));
const host = document.createElement('div');
let root: ReturnType<typeof createRoot>;
const render = async (workflows: Workflow[]) => {
  list.mockResolvedValue(workflows);
  await act(async () => { root.render(<WorkflowPanel sessionId="s" hidden={false} />); });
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

function observePane(width: number) {
  let measure!: (width: number) => void;
  vi.stubGlobal('ResizeObserver', class {
    constructor(cb: (entries: { contentRect: { width: number } }[]) => void) {
      measure = width => cb([{ contentRect: { width } }]);
    }
    observe() { measure(width); }
    disconnect() {}
  });
  return (next: number) => act(() => { width = next; measure(width); });
}

beforeEach(() => {
  vi.clearAllMocks();
  confirm.mockResolvedValue(true);
  create.mockResolvedValue(undefined);
  update.mockResolvedValue(undefined);
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  invalidate(/.*/);
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe('Workflow management', () => {
  it('labels the default tab Workflow and keeps its bookmark alongside Triggers and Runs', async () => {
    list.mockResolvedValue([review]);
    await act(async () => root.render(<WorkflowsHub tab="definitions" onTabChange={vi.fn()}
      sessionId="s" onOpenRun={vi.fn()} />));
    const tabs = [...host.querySelectorAll('nav a')];
    expect(tabs.map(tab => tab.textContent)).toEqual(['Workflow', 'Triggers', 'Runs']);
    expect(tabs[0].getAttribute('aria-current')).toBe('page');
    expect(tabs[0].getAttribute('href')).toBe('#/workflows');
    expect(host.querySelector('h2')?.textContent).toBe('Workflows');
    expect(names()).toEqual([review.name]);
  });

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

  it('keeps search and New together for short lists and an active filter clearable after a refresh', async () => {
    await render(rows(5));
    expect(input()?.closest('.list-toolbar')).toBe(button('New workflow').closest('.list-toolbar'));
    list.mockResolvedValue([...rows(5), review]);
    await act(async () => invalidate('workflows'));
    search('review');
    expect(names()).toEqual([review.name]);
    list.mockResolvedValue(rows(5));
    await act(async () => invalidate('workflows'));
    expect(input()?.value).toBe('review');
    expect(host.textContent).toContain('No matching workflows');
    act(() => button('Clear search').click());
    expect(input()?.value).toBe('');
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
    const summary = host.querySelector('.wf-sequence')!;
    expect(summary.firstElementChild?.textContent).toBe('2 steps');
    expect(summary.querySelector('bdi')?.textContent).toBe('Researcher → Summarize');
    const header = host.querySelector<HTMLElement>('[aria-expanded]')!;
    expect(host.textContent).not.toContain(review.description);
    act(() => header.click());
    expect(header.getAttribute('aria-expanded')).toBe('true');
    expect(host.textContent).toContain(review.description);
    expect(host.textContent).toContain('Researcher → Summarize → end');
    act(() => { header.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })); });
    expect(header.getAttribute('aria-expanded')).toBe('false');
  });

  it('keeps authored punctuation in step names and omits an empty sequence', async () => {
    await render([...rows(1), { ...review, steps: [{ ...review.steps[0], name: 'Check · test' }] }]);
    const [empty, named] = host.querySelectorAll('.wf-sequence');
    expect(empty.textContent).toBe('0 steps');
    expect(empty.children).toHaveLength(1);
    expect(named.firstElementChild?.textContent).toBe('1 step');
    expect(named.querySelector('bdi')?.textContent).toBe('Check · test');
  });

  it('keeps branch details without rendering a diagram in a narrow pane', async () => {
    const resize = observePane(340);
    await render([review, { ...review, id: 'check', steps: [{ ...review.steps[0], gate: {} }] }]);
    const [linear, branching] = host.querySelectorAll<HTMLElement>('.wf-definition');
    act(() => { for (const row of [linear, branching]) row.querySelector<HTMLElement>('.disclosure-header')!.click(); });
    expect(linear.textContent).toContain('Researcher → Summarize');
    expect(linear.querySelector('.wf-edge-summary')).toBeNull();
    expect([...branching.querySelectorAll('.wf-edge-summary .inline-meta > span')].map(el => el.textContent))
      .toEqual(['PASS → end', 'FAIL → stop, failed']);
    expect(renderGraph).not.toHaveBeenCalled();
    resize(560);
    expect(renderGraph).toHaveBeenCalled();
    expect(linear.querySelector('.wf-edge-summary')?.textContent).toContain('Researcher → Summarize → end');
    renderGraph.mockClear();
    resize(559);
    expect(renderGraph).not.toHaveBeenCalled();
    expect(linear.querySelector('.wf-edge-summary')).toBeNull();
    expect(list).toHaveBeenCalledOnce();
  });

  it.each([['Edit', 'me'], ['View', 'other']])('responds to pane width in the %s view', async (action, owner) => {
    const resize = observePane(340);
    await render([{ ...review, owner_id: owner, scope: 'global', steps: [{ ...review.steps[0], gate: {} }] }]);
    act(() => button(action).click());
    const detail = host.querySelector('.hub-detail')!;
    expect(detail.querySelector('.wf-edge-summary')?.textContent).toContain('PASS → end');
    expect(renderGraph).not.toHaveBeenCalled();
    renderGraph.mockReturnValueOnce({ svg: '<svg></svg>', failed: false });
    resize(700);
    expect(detail.querySelector('.wf-edge-graph svg')).not.toBeNull();
    expect(detail.querySelector('.wf-edge-summary')).toBeNull();
    resize(340);
    expect(detail.querySelector('.wf-edge-graph')).toBeNull();
    expect(detail.querySelector('.wf-edge-summary')).not.toBeNull();
  });

  it('opens Run with the current session without expanding the row or starting a run', async () => {
    await render([review]);
    await act(async () => button('Run').click());
    expect(host.querySelector('[role="dialog"]')?.getAttribute('aria-label')).toBe('Run workflow');
    expect(host.querySelector('.dialog-target')?.textContent).toBe('Code review');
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
  const stepNames = () => steps().map(step => step.querySelector<HTMLInputElement>('[aria-label$=" name"]')!.value);
  const stepButton = (index: number, label: string) =>
    steps()[index].querySelector<HTMLButtonElement>(`[aria-label="${label}"]`)!;

  it('keeps read-only instructions, branches and limits in keyboard-accessible detail groups', async () => {
    await render([{ ...review, owner_id: 'other', scope: 'global', budget: { max_tokens: 3000, max_laps: 2 }, steps: [
      { ...review.steps[0], id: 'check', compact_before: true, pause_before: true, gate: { pass: 'OK' }, on_failure: 'retry' },
      { ...review.steps[0], id: 'retry', name: 'Repair', pause_before: true, on_success: 'check' },
    ] }]);
    act(() => button('View').click());
    const detail = host.querySelector('.hub-detail')!;
    expect(detail.textContent).toContain('Read-only');
    expect(detail.textContent).toContain(review.description);
    expect(detail.querySelector('input,textarea,select,fieldset,.hub-save-bar')).toBeNull();
    const [first, second, limits] = detail.querySelectorAll('details');
    expect(first.querySelector('summary')?.textContent).toContain('Researcher');
    expect(first.open).toBe(false);
    first.querySelector('summary')!.click();
    expect(first.open).toBe(true);
    for (const value of ['Inspect the patch', 'Compact the session', 'OK', 'FAIL', 'Repair']) {
      expect(first.querySelector('dl')?.textContent).toContain(value);
    }
    expect(second.textContent).toContain('Ask for approval');
    expect([...first.querySelectorAll('dd .inline-meta-stack > span')].map(el => el.textContent))
      .toEqual(['Compact the session', 'Ask for approval']);
    expect([...limits.querySelectorAll('summary .inline-meta > span')].map(el => el.textContent))
      .toEqual(['3000 tokens', '2 laps']);
    expect(limits.textContent).toContain('Max tokens3000');
    expect(limits.textContent).toContain('Max minutesUnlimited');
    await act(async () => button('Workflow').click());
    expect(confirm).not.toHaveBeenCalled();
    expect(host.querySelector('.hub-detail')).toBeNull();
  });

  it('clears dirty state when optional fields return to omitted defaults', async () => {
    await render([{ ...review, steps: [review.steps[0]] }]);
    act(() => button('Edit').click());
    const first = steps()[0];
    const pair = first.querySelector('.hub-field-pair')!;
    const name = pair.querySelector<HTMLInputElement>('[aria-label="Step 1 name"]')!;
    expect(pair.querySelector('[aria-label="Step 1 agent"]')).not.toBeNull();
    expect(pair.querySelector('textarea')).toBeNull();
    enter(name, 'Check');
    expect(button('Save changes').disabled).toBe(false);
    enter(name, '');
    expect(button('Save changes').disabled).toBe(true);
    act(() => button('Advanced options', first).click());
    const checks = first.querySelectorAll<HTMLInputElement>('input[type="checkbox"]');
    expect(checks).toHaveLength(3);
    for (const check of checks) {
      act(() => check.click());
      expect(button('Save changes').disabled).toBe(false);
      act(() => check.click());
      expect(button('Save changes').disabled).toBe(true);
    }
    const destination = first.querySelector('select')!;
    for (const value of ['end', '']) {
      act(() => {
        destination.value = value;
        destination.dispatchEvent(new Event('change', { bubbles: true }));
      });
      expect(button('Save changes').disabled).toBe(!value);
    }
    await act(async () => button('Cancel').click());
    expect(confirm).not.toHaveBeenCalled();
    expect(update).not.toHaveBeenCalled();
  });

  it('restores custom gate words when the gate is re-enabled', async () => {
    await render([{ ...review, steps: [{ ...review.steps[0], gate: { pass: 'GOOD' } }] }]);
    act(() => button('Edit').click());
    const check = steps()[0].querySelectorAll<HTMLInputElement>('input[type="checkbox"]')[2];
    act(() => check.click());
    expect(button('Save changes').disabled).toBe(false);
    act(() => check.click());
    const words = steps()[0].querySelectorAll<HTMLInputElement>('.disclosure-body .hub-field-pair input');
    expect(words[0].value).toBe('GOOD');
    expect(button('Save changes').disabled).toBe(true);
    enter(words[1], 'BAD');
    expect(button('Save changes').disabled).toBe(false);
    enter(words[1], '');
    expect(button('Save changes').disabled).toBe(true);
  });

  it('guides the user through missing fields without submitting or losing the draft', async () => {
    await render([]);
    act(() => button('New workflow').click());
    const inputs = host.querySelectorAll<HTMLInputElement>('.hub-editor-section input');
    act(() => button('Enter a name').click());
    expect(document.activeElement).toBe(inputs[0]);
    enter(inputs[0], 'Weekly report');
    act(() => button('Enter a description').click());
    expect(document.activeElement).toBe(inputs[1]);
    enter(inputs[1], 'Summarize updates');
    expect(host.querySelector('.form-review')?.textContent).toContain('Step 1');
    expect(inputs[0].value).toBe('Weekly report');
    expect(button('Create workflow').disabled).toBe(true);
    expect(create).not.toHaveBeenCalled();
  });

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
    }), expect.objectContaining({ revision: 'v1' }));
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

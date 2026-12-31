// @vitest-environment jsdom
import { act, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { ToolCall, TurnPart } from '@/lib/timeline';
import { CompactionCard } from './CompactionCard';
import { ProcessTimeline, WorkingStatus } from './ProcessTimeline';

vi.mock('@primer/react', () => ({
  Label: ({ children }: { children: ReactNode }) => <span>{children}</span>,
  Spinner: () => <i data-spinner="" />,
}));
vi.mock('@/lib/markdown', () => ({ useAsyncMarkdown: () => '' }));
vi.mock('./ChatSessionContext', () => ({
  useChatSession: () => ({ compacting: false }),
  useChatActions: () => ({}),
}));
vi.mock('./ToolCallCard', () => ({ ToolCallCard: ({ toolCall }: { toolCall: ToolCall }) => <div>{toolCall.tool_name}</div> }));

const host = document.createElement('div');
let root: ReturnType<typeof createRoot>;
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  vi.unstubAllGlobals();
});

const call: ToolCall = { tool_name: 'fetch', tool_call_id: 't1', arguments: '{}', output: null, status: null };
const button = () => host.querySelector('button')!;
const thinkingToggle = () => host.querySelector<HTMLButtonElement>('.process-thinking-toggle');
function show(parts: TurnPart[], live = false, textStreaming = false) {
  act(() => root.render(<ProcessTimeline parts={parts} live={live} reasoning={null} textStreaming={textStreaming} />));
}

it('settles the live disclosure when the answer starts and lets the reader reopen it', () => {
  const parts: TurnPart[] = [{ type: 'thinking', content: 'Inspect changes' }, { type: 'tools', toolCalls: [call] }];
  show(parts, true);
  expect(button().textContent).toContain('Running fetch…');
  expect(button().getAttribute('aria-expanded')).toBe('false');
  expect(host.querySelector('.process-timeline')?.textContent).toBe('fetch');
  expect(thinkingToggle()).toBeNull();
  expect(button().querySelector('[data-spinner]')).not.toBeNull();
  show(parts, true, true);
  expect(button().textContent).toBe('2 steps');
  expect(button().getAttribute('aria-expanded')).toBe('false');
  expect(host.querySelector('[data-spinner]')).toBeNull();
  expect(host.textContent).not.toContain('Inspect changes');
  act(() => button().click());
  expect(host.textContent).not.toContain('Inspect changes');
  act(() => thinkingToggle()!.click());
  expect(host.textContent).toContain('Inspect changes');
});

it('reveals all thinking in order with one switch without remounting tools', () => {
  const parts: TurnPart[] = [
    { type: 'thinking', content: 'First' },
    { type: 'tools', toolCalls: [call, { ...call, tool_call_id: 'b', tool_name: 'read' }] },
    { type: 'thinking', content: 'Second' },
  ];
  show(parts);
  expect(thinkingToggle()).toBeNull();
  act(() => button().click());
  const timeline = host.querySelector('.process-timeline')!;
  const firstTool = timeline.firstChild;
  expect(timeline.textContent).toBe('fetchread');
  expect(button().textContent).toContain('4 steps· 2 tool calls');
  expect(thinkingToggle()?.textContent).toBe('Show thinking (2)');
  expect(thinkingToggle()?.getAttribute('aria-expanded')).toBe('false');
  act(() => thinkingToggle()!.click());
  expect(timeline.textContent).toBe('FirstfetchreadSecond');
  expect(timeline.children[1]).toBe(firstTool);
  expect(thinkingToggle()?.getAttribute('aria-expanded')).toBe('true');
  act(() => button().click());
  act(() => button().click());
  expect(thinkingToggle()?.textContent).toBe('Hide thinking (2)');
  act(() => thinkingToggle()!.click());
  expect(host.querySelector('.process-timeline')?.textContent).toBe('fetchread');
});

it('uses the heading alone for thinking with or without a pending decision', () => {
  const thought: TurnPart = { type: 'thinking', content: 'First' };
  show([thought]);
  expect(button().textContent).toContain('Thinking');
  expect(host.textContent).not.toContain('First');
  act(() => button().click());
  expect(host.textContent).toContain('First');
  expect(thinkingToggle()).toBeNull();
  show([thought, { type: 'tools', toolCalls: [{ ...call, needs_approval: true }] }]);
  act(() => button().click());
  expect(host.textContent).not.toContain('First');
  expect(host.textContent).toContain('Waiting for approval');
  expect(host.textContent).toContain('fetch');
});

it('omits short successful group times and keeps fast errors measurable', () => {
  const fast = { ...call, status: 'completed', timing: { start: 1, end: 12 }, output: 'ok' };
  show([{ type: 'tools', toolCalls: [fast] }]);
  expect(host.querySelector('.process-time')).toBeNull();
  show([{ type: 'tools', toolCalls: [{ ...fast, is_error: true }] }]);
  expect(host.querySelector('.process-time')?.textContent).toContain('11ms');
});

it('keeps a pending decision visible after a manual collapse and removes the ineffective toggle', () => {
  show([{ type: 'tools', toolCalls: [call] }], true);
  act(() => button().click());
  show([{ type: 'tools', toolCalls: [{ ...call, needs_approval: true }] }]);
  expect(button()).toBeNull();
  expect(host.querySelector('[role="status"]')?.textContent).toContain('Waiting for approval');
  expect(host.textContent).toContain('fetch');
  show([{ type: 'tools', toolCalls: [{ ...call, status: 'rejected', is_error: true }] }]);
  expect(button().textContent).toBe('1 step');
  expect(host.textContent).toContain('Rejected');
  expect(host.textContent).not.toContain('Completed');
});

it('folds prior steps independently of a live tool and its pending decision', () => {
  const done = { ...call, tool_call_id: 'old', tool_name: 'read_file', status: 'completed', timing: { start: 0, end: 1500 }, output: 'ok' };
  show([{ type: 'tools', toolCalls: [done, call] }], true);
  expect(button().textContent).toContain('1 step');
  expect(host.querySelector('.process-time')?.textContent).toContain('1.5s');
  act(() => button().click());
  expect(host.textContent).toContain('fetch');
  expect(host.textContent).not.toContain('read_file');
  show([{ type: 'tools', toolCalls: [done, { ...call, needs_approval: true }] }]);
  expect(host.textContent).toContain('Waiting for approval');
  expect(host.textContent).toContain('fetch');
  expect(host.textContent).not.toContain('read_file');
  act(() => button().click());
  expect(host.textContent).toContain('read_file');
});

it('shows one elapsed span for overlapping calls only when all steps are timed', () => {
  const a = { ...call, timing: { start: 10, end: 3010 }, output: 'ok' };
  const b = { ...call, tool_call_id: 'b', timing: { start: 1010, end: 4210 }, output: 'ok' };
  show([{ type: 'tools', toolCalls: [a, b] }]);
  expect(button().textContent).toContain('4.2s');
  show([{ type: 'tools', toolCalls: [a, { ...b, timing: undefined }] }]);
  expect(button().textContent).toBe('2 steps');
});

it('distinguishes tool errors from the number of steps even while collapsed', () => {
  show([{ type: 'tools', toolCalls: [{ ...call, status: 'completed', output: 'timed out', is_error: true }] }]);
  expect(button().textContent).toBe('1 step');
  expect(host.textContent).toContain('1 tool error');
  expect(host.textContent).not.toContain('fetch');
  act(() => host.querySelector<HTMLButtonElement>('.process-error-link')!.click());
  expect(button().getAttribute('aria-expanded')).toBe('true');
  expect(host.textContent).toContain('fetch');
});

it('names both live states and makes the settled compaction keyboard accessible', () => {
  act(() => root.render(<WorkingStatus compacting={false} />));
  expect(host.querySelector('[role="status"]')?.textContent).toBe('Working…');
  act(() => root.render(<WorkingStatus compacting />));
  expect(host.querySelector('[role="status"]')?.textContent).toBe('Compacting context…');
  act(() => root.render(<CompactionCard tokensBefore={4000} tokensAfter={1000} />));
  expect(button().getAttribute('aria-expanded')).toBe('false');
  act(() => button().click());
  expect(button().getAttribute('aria-expanded')).toBe('true');
  expect(host.querySelector('.compaction-card-note')).not.toBeNull();
});

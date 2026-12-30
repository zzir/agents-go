// @vitest-environment jsdom
import { act, Children, type ComponentProps, type ReactElement, type ReactNode } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { ReplayResponse, type ReplayAttempt } from './ReplayResponse';

vi.mock('@primer/react', () => ({
  Flash: ({ children, role }: ComponentProps<'div'>) => <div role={role}>{children}</div>,
  Select: Object.assign(({ size: _size, ...props }: ComponentProps<'select'>) => <select {...props} />, { Option: 'option' }),
  SegmentedControl: Object.assign(({ children, onChange }: {
    children: ReactElement<{ selected: boolean; children: ReactNode }>[];
    onChange: (i: number) => void;
  }) => Children.map(children, ({ props }, i) => (
    <button aria-pressed={props.selected} onClick={() => onChange(i)}>{props.children}</button>
  )), { Button: 'button' }),
}));

const original = [{ role: 'assistant', content: 'Original answer' }];
const request = { agent_config_id: 'a', system_instructions: '', input_items: [] };
const first: ReplayAttempt = { request, output: [{ role: 'assistant', content: 'First answer' }], model: 'a', durationMs: 19 };
const second: ReplayAttempt = { ...first, output: [{ role: 'assistant', content: 'Second answer' }], durationMs: 29 };
let host: HTMLDivElement;
let root: Root;
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  host = document.body.appendChild(document.createElement('div'));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

function render(attempts: ReplayAttempt[], extra: Partial<ComponentProps<typeof ReplayResponse>> = {}) {
  act(() => root.render(
    <ReplayResponse original={{ output: original, request }} attempts={attempts} busy={false} streamText="" streamReasoning="" error="" {...extra} />,
  ));
}
const body = () => host.querySelector('[role="region"]')!.textContent;
const picker = () => host.querySelector<HTMLSelectElement>('[aria-label="Replay attempt"]');
const button = (label: string) => Array.from(host.querySelectorAll('button')).find(b => b.textContent === label);

it('reads the whole original message immediately and expands tool calls separately', () => {
  const text = 'A long answer. '.repeat(30);
  render([], { original: { request, output: [
    { type: 'message', role: 'assistant', content: [{ type: 'output_text', text }] },
    { type: 'function_call', name: 'read_file', arguments: '{}' },
  ] } });
  expect(body()).toContain(text);
  expect(picker()).toBeNull();
  expect(button('Replay')).toBeUndefined();
  const tool = host.querySelector<HTMLElement>('[aria-expanded="false"]')!;
  act(() => tool.click());
  expect(tool.getAttribute('aria-expanded')).toBe('true');
  expect(body()).toContain('read_file({})');
});

it('shows one response at a time and keeps metrics with the selected replay', () => {
  render([first, second]);
  expect(body()).toBe('Second answer');
  expect(picker()!.selectedOptions[0].textContent).toBe('Attempt 2');
  expect(host.querySelector('.trace-metrics')?.textContent).toContain('29 ms');
  act(() => {
    picker()!.value = '0';
    picker()!.dispatchEvent(new Event('change', { bubbles: true }));
  });
  expect(body()).toBe('First answer');
  expect(host.querySelector('.trace-metrics')?.textContent).toContain('19 ms');
  act(() => button('Original')!.click());
  expect(body()).toBe('Original answer');
  expect(picker()).toBeNull();
  expect(host.querySelector('.trace-metrics')).toBeNull();
  act(() => button('Replay')!.click());
  expect(body()).toBe('First answer');
});

it('streams without stale output and restores the selected view until a retry succeeds', () => {
  render([first]);
  act(() => button('Diff')!.click());
  expect(host.querySelector('.diff-del')?.textContent).toContain('Original answer');
  expect(host.querySelector('.diff-add')?.textContent).toContain('First answer');
  render([first], { busy: true });
  expect(body()).toContain('Waiting for the first token');
  expect(picker()).toBeNull();
  render([first], { busy: true, streamText: 'partial', streamReasoning: 'thinking' });
  expect(body()).toBe('thinkingpartial');
  expect(host.querySelector('.trace-metrics')).toBeNull();
  render([first]);
  expect(button('Diff')!.getAttribute('aria-pressed')).toBe('true');
  render([first], { busy: true });
  render([first], { error: 'Model unavailable' });
  expect(host.querySelector('[role="alert"]')?.textContent).toBe('Model unavailable');
  expect(host.querySelector('.diff-add')?.textContent).toContain('First answer');
  render([first, second]);
  expect(body()).toBe('Second answer');
  expect(button('Replay')!.getAttribute('aria-pressed')).toBe('true');
});

it('compares two successful attempts and keeps their submitted requests after a failure', () => {
  const one = { ...first, request: { ...request, system_instructions: 'First prompt' }, usage: { input_tokens: 4 } };
  const two = { ...second, request: { ...request, system_instructions: 'Second prompt' }, usage: { input_tokens: 2 } };
  render([one, two]);
  act(() => button('Diff')!.click());
  const baseline = host.querySelector<HTMLSelectElement>('[aria-label="Compare with"]')!;
  expect(Array.from(baseline.options, o => o.text)).toEqual(['Original', 'Attempt 1']);
  act(() => {
    baseline.selectedIndex = 1;
    baseline.dispatchEvent(new Event('change', { bubbles: true }));
  });
  render([one, two], { error: 'Failed' });
  expect(body()).toContain('First prompt');
  expect(body()).toContain('Second prompt');
  expect(body()).toContain('4 → 2 (-2)');
  expect(body()).toContain('First answer');
  expect(body()).not.toContain('Original answer');
  act(() => {
    picker()!.value = '0';
    picker()!.dispatchEvent(new Event('change', { bubbles: true }));
  });
  expect(body()).toContain('Original answer');
});

it('compares attempts without a recorded output and avoids equality for empty responses', () => {
  render([first, second], { original: { request, output: [] } });
  expect(button('Original')).toBeUndefined();
  act(() => button('Diff')!.click());
  expect(body()).toContain('First answer');
  expect(body()).toContain('Second answer');
  render([{ ...first, output: [] }], { original: { request, output: [{ type: 'reasoning' }] } });
  act(() => button('Diff')?.click());
  expect(body()).not.toContain('Identical');
});

it('omits Diff without a baseline and ignores reasoning when comparing outputs', () => {
  render([], { original: { request, output: [] } });
  expect(body()).toContain('No output recorded');
  render([first], { original: { request, output: [] } });
  expect(body()).toBe('First answer');
  expect(button('Diff')).toBeUndefined();
  render([{ ...first, output: [{ type: 'reasoning', summary: [{ text: 'thinking' }] }, ...original] }]);
  act(() => button('Diff')!.click());
  expect(body()).toContain('Identical to the original response.');
});

it('compares the selected submission and token counts without guessing missing values', () => {
  const baseline = { request, output: original, usage: { input_tokens: 10, output_tokens: 0 } };
  render([
    { ...first, request: { ...request, system_instructions: 'Keep it short' }, usage: { input_tokens: 0, output_tokens: 7 } },
    { ...second, request: { ...request, model_settings: {} }, usage: { input_tokens: 10 } },
  ], { original: baseline });
  const tokens = () => Array.from(host.querySelectorAll('.trace-metrics dd'), el => el.textContent);
  act(() => button('Original')!.click());
  expect(tokens()).toEqual(['10', '0']);
  act(() => button('Diff')!.click());
  expect(tokens()).toEqual(['10 → 10 (0)', '0 → —']);
  expect(body()).toContain('Agent defaults');
  expect(body()).toContain('"model_settings": {}');
  expect(body()).toContain('Second answer');
  act(() => {
    picker()!.value = '0';
    picker()!.dispatchEvent(new Event('change', { bubbles: true }));
  });
  expect(tokens()).toEqual(['10 → 0 (-10)', '0 → 7 (+7)']);
  expect(body()).toContain('Keep it short');
  expect(body()).toContain('First answer');
  expect(body()).not.toContain('model_settings');
});

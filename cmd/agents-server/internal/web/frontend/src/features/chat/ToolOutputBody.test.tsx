// @vitest-environment jsdom
import { act, type ComponentPropsWithRef, type ReactNode } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { ToolOutputBody, ToolTextBlock } from './ToolOutputBody';

vi.mock('@primer/react', () => {
  const button = ({ children, onClick, ref, 'aria-label': label, 'aria-expanded': expanded }: ComponentPropsWithRef<'button'>) =>
    <button type="button" ref={ref} aria-label={label} aria-expanded={expanded} onClick={onClick}>{children}</button>;
  return { Button: button, IconButton: button };
});

let root: Root;
let host: HTMLDivElement;
const writeText = vi.fn();
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal('navigator', { clipboard: { writeText } });
  host = document.createElement('div');
  document.body.appendChild(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
  writeText.mockReset();
});

const render = (node: ReactNode) => act(() => root.render(node));
const shown = () => [...host.querySelectorAll('pre')].map(p => p.textContent).join('');
const button = (name: string) => [...host.querySelectorAll('button')].find(b => (b.textContent || b.ariaLabel) === name)!;
const lines = (n: number) => Array.from({ length: n }, (_, i) => 'line ' + (i + 1) + '\n').join('');

it('keeps a short result intact and counts a trailing newline once', () => {
  const text = 'x'.repeat(5000) + '\n' + lines(39);
  render(<ToolOutputBody output={text} />);
  expect(shown()).toBe(text);
  expect(host.textContent).toContain('40 lines');
  expect(host.querySelectorAll('button')).toHaveLength(1);
});

it('clips the 41st line consistently with CRLF and no final newline', () => {
  const text = lines(41).trimEnd().replace(/\n/g, '\r\n');
  render(<ToolOutputBody output={text} />);
  expect(shown()).toBe(text.replace('line 21\r\n', ''));
  act(() => button('Show all 41 lines').click());
  expect(shown()).toBe(text);
});

it('mounts only the beginning and end until expanded, but copies the whole result', async () => {
  const text = lines(100);
  render(<ToolOutputBody output={text} />);
  expect(shown()).toBe(lines(20) + text.slice(text.indexOf('line 81\n')));
  await act(async () => button('Copy output').click());
  expect(writeText).toHaveBeenCalledWith(text);
  act(() => button('Show all 100 lines').click());
  expect(shown()).toBe(text);
  expect(host.querySelector('.ToolCallCard-output-actions')!.textContent).toContain('Show less');
  act(() => button('Show less').click());
  expect(shown()).not.toContain('line 50\n');
});

it('limits unbroken strings, preserves emoji and loads large text in batches', () => {
  const text = 'a'.repeat(4095) + '🚀' + 'b'.repeat(70000) + '🌳' + 'c'.repeat(4095);
  render(<ToolTextBlock label="Arguments" text={text} />);
  expect(shown()).toBe('a'.repeat(4095) + 'c'.repeat(4095));
  act(() => button('Show more').click());
  expect(shown()).toContain('🚀');
  expect(shown()).not.toBe(text);
  act(() => button('Show more').click());
  expect(shown()).toBe(text);
});

it('bounds live output, pauses while reading older lines and resumes with the latest progress', () => {
  const text = lines(3000);
  const onRead = vi.fn();
  const show = (progress: string) => render(<ToolTextBlock live label="Output" text={progress} onRead={onRead} />);
  show(text);
  expect(shown()).toBe(text.slice(text.indexOf('line 2961\n')));
  act(() => button('Show earlier output').click());
  expect(onRead).toHaveBeenCalledTimes(1);
  const page = shown();
  expect(page).toBe(text.slice(text.indexOf('line 1937\n')));
  show(text + 'new line\n');
  expect(shown()).toBe(page);
  act(() => button('Resume live').click());
  expect(shown()).toBe(text.slice(text.indexOf('line 2962\n')) + 'new line\n');
});

it('keeps a paused snapshot after completion until the reader switches to the actual result', () => {
  const text = lines(2500);
  render(<ToolOutputBody output={text} live />);
  act(() => button('Show earlier output').click());
  const paused = shown();
  render(<ToolOutputBody output='[{"type":"input_text","text":"done"},{"type":"input_image","image_url":"sample.png"}]' />);
  expect(shown()).toBe(paused);
  expect(host.querySelector('img')).toBeNull();
  act(() => button('View result').click());
  expect(shown()).toBe('done');
  expect(host.querySelector('img')).not.toBeNull();
});

it.each(['🚀', '\r\n'])('keeps %j intact at the start of a bounded live tail', separator => {
  const text = 'begin' + separator + 'x'.repeat(8191);
  render(<ToolTextBlock live label="Output" text={text} />);
  expect(shown()).toBe('x'.repeat(8191));
  act(() => button('Show earlier output').click());
  expect(shown()).toBe(text);
});

it('offers no line count or copy button when the only part is an image', () => {
  render(<ToolOutputBody output='[{"type":"input_image","image_url":"sample.png"}]' />);
  expect(host.querySelector('img')).not.toBeNull();
  expect(host.textContent).toBe('Output');
  expect(host.querySelector('button')).toBeNull();
});

it('shares a preview budget across text parts and retains interleaved files and images', async () => {
  const parts = Array.from({ length: 80 }, (_, i) => ({ type: 'input_text', text: 'part-' + i }));
  const output = JSON.stringify([...parts.slice(0, 25), { type: 'input_image', image_url: 'sample.png' },
    ...parts.slice(25, 55), { type: 'input_file', filename: 'build.log' }, ...parts.slice(55)]);
  render(<ToolOutputBody output={output} />);
  expect(host.querySelectorAll('pre')).toHaveLength(40);
  expect(shown()).not.toContain('part-30');
  expect(host.querySelector('img')?.getAttribute('src')).toBe('sample.png');
  expect(host.textContent).toContain('build.log');
  await act(async () => button('Copy output').click());
  expect(writeText).toHaveBeenCalledWith(parts.map(p => p.text).join('\n'));
  act(() => button('Show all 80 lines').click());
  expect(host.querySelectorAll('pre')).toHaveLength(80);
  expect(host.querySelector('img')?.previousElementSibling?.textContent).toBe('part-24');
});

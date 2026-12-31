// @vitest-environment jsdom
import { act, type ComponentPropsWithRef, type ReactNode } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { ToolCode, ToolOutputBody, ToolTextBlock } from './ToolOutputBody';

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

it('highlights only short settled code and keeps the exact source on copy, stale replies or bad markup', async () => {
  const requests: { id: number; text: string; language: string }[] = [];
  let respond: (index: number, html: string) => void;
  vi.stubGlobal('Worker', class {
    onmessage!: (event: MessageEvent) => void;
    postMessage(request: typeof requests[number]) {
      requests.push(request);
      respond = (index, html) => act(() => this.onmessage(new MessageEvent('message', { data: { id: requests[index].id, html } })));
    }
  });
  const text = 'echo "<tag>"';
  render(<ToolCode text={text} language="bash" />);
  expect(shown()).toBe(text);
  expect(requests[0]).toMatchObject({ language: 'bash', text });
  respond!(0, '<span onclick="bad()" class="hljs-string">echo "&lt;tag&gt;"</span>');
  expect(shown()).toBe(text);
  expect(host.querySelector('.hljs-string')).not.toBeNull();
  expect(host.querySelector('[onclick], tag')).toBeNull();
  render(<ToolCode text={text} language="python" />);
  expect(host.querySelector('.hljs')).toBeNull();
  respond!(1, '<span>different</span>');
  expect(shown()).toBe(text);
  expect(host.querySelector('.hljs')).toBeNull();

  render(<ToolOutputBody output="package main" file="src/main.go" />);
  expect(requests[2].language).toBe('go');
  const json = '{"ok": true}';
  render(<ToolOutputBody output={json} />);
  expect(requests[3].language).toBe('json');
  respond!(2, '<span>package main</span>');
  expect(shown()).toBe(json);
  respond!(3, '<span class="hljs-attr">{"ok": true}</span>');
  expect(host.querySelector('.hljs-attr')?.textContent).toBe(json);
  await act(async () => button('Copy output').click());
  expect(writeText).toHaveBeenCalledWith(json);

  render(<ToolOutputBody output={json} live />);
  expect(host.querySelector('.hljs')).toBeNull();
  render(<ToolOutputBody output="[info] compiling" />);
  render(<ToolOutputBody output={lines(41)} file="src/main.go" />);
  render(<ToolOutputBody output="plain" file="a.unknown" />);
  render(<ToolCode text={'a'.repeat(8193)} language="bash" />);
  expect(shown()).toHaveLength(8193);
  expect(requests).toHaveLength(4);
});

it('copies the complete command without its prompt while earlier lines are collapsed', async () => {
  const text = lines(50);
  render(<ToolTextBlock label="Command" language="bash" text={text} />);
  expect(shown()).not.toContain('line 25\n');
  await act(async () => button('Copy command').click());
  expect(writeText).toHaveBeenCalledWith(text);
  act(() => button('Show all 50 lines').click());
  expect(shown()).toBe(text);
  act(() => button('Show less').click());
  expect(shown()).not.toContain('line 25\n');
});

it('keeps a command log snapshot until the reader requests the final output', async () => {
  const text = lines(102);
  render(<ToolOutputBody live output={lines(3)} />);
  expect(shown()).toBe(lines(3));
  expect(host.querySelector('.ToolCallCard-bar')).toBeNull();
  expect(button('Show earlier output')).toBeUndefined();
  render(<ToolOutputBody live output={text} />);
  expect(host.querySelector('.ToolCallCard-bar')?.textContent).toContain('Latest');
  expect(shown()).not.toContain('line 1\n');
  act(() => button('Show earlier output').click());
  expect(host.textContent).toContain('Paused');
  render(<ToolOutputBody output='[{"type":"input_text","text":"done"},{"type":"input_image","image_url":"chart.png"}]' />);
  expect(host.textContent).toContain('Snapshot');
  expect(shown()).toBe(text);
  await act(async () => button('Copy output').click());
  expect(writeText).toHaveBeenCalledWith(text);
  act(() => button('View result').click());
  expect(shown()).toBe('done');
  expect(host.querySelector('img')?.getAttribute('src')).toBe('chart.png');
  expect(host.querySelector('.ToolCallCard-bar')).toBeNull();
});

it('keeps a short result intact and counts a trailing newline once', () => {
  const text = 'x'.repeat(5000) + '\n' + lines(39);
  render(<ToolOutputBody output={text} />);
  expect(shown()).toBe(text);
  expect(host.querySelector('[aria-label="Output"]')?.getAttribute('title')).toBe('Output · 40 lines');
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
  expect(host.querySelector('.ToolCallCard-bar')!.textContent).toContain('Show less');
  act(() => button('Show less').click());
  expect(shown()).not.toContain('line 50\n');
});

it('limits unbroken strings, preserves emoji and loads large text in batches', () => {
  const text = 'a'.repeat(4095) + '🚀' + 'b'.repeat(70000) + '🌳' + 'c'.repeat(4095);
  render(<ToolTextBlock label="Arguments" text={text} />);
  expect(shown()).toBe('');
  act(() => button('Arguments').click());
  expect(shown()).toBe('a'.repeat(4095) + 'c'.repeat(4095));
  act(() => button('Show more').click());
  expect(shown()).toContain('🚀');
  expect(shown()).not.toBe(text);
  act(() => button('Show more').click());
  expect(shown()).toBe(text);
  act(() => button('Arguments').click());
  expect(button('Show less')).toBeUndefined();
  act(() => button('Arguments').click());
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
  expect(host.querySelector('[aria-label="Output"]')?.getAttribute('title')).toBe('Output');
  expect(host.querySelector('button')).toBeNull();
});

it('does not hide a paused log or its final result behind a launch receipt', () => {
  render(<ToolOutputBody live output={lines(102)} />);
  act(() => button('Show earlier output').click());
  render(<ToolOutputBody output="Started task" receipt="launch" />);
  expect(shown()).toBe(lines(102));
  expect(host.querySelector('.ToolCallCard-fold')).toBeNull();
  act(() => button('View result').click());
  expect(shown()).toBe('Started task');
  expect(host.querySelector('.ToolCallCard-fold')?.getAttribute('aria-expanded')).toBe('true');
});

it('folds a multi-part workflow launch and copies both text parts in order', async () => {
  const parts = ['Started workflow "review" (3 steps) as background task t1.', 'task_id: t1\nstatus: working'];
  const output = JSON.stringify(parts.map(text => ({ type: 'input_text', text })));
  render(<ToolOutputBody output={output} receipt="launch" />);
  const toggle = host.querySelector<HTMLButtonElement>('.ToolCallCard-fold')!;
  expect(toggle.textContent).toContain('Started workflow "review" (3 steps)');
  expect(toggle.getAttribute('aria-expanded')).toBe('false');
  expect(shown()).toBe('');
  await act(async () => button('Copy output').click());
  expect(writeText).toHaveBeenCalledWith(parts.join('\n'));
  act(() => toggle.click());
  expect([...host.querySelectorAll('pre')].map(p => p.textContent)).toEqual(parts);
});

it('does not fold attachments or render empty text rows', () => {
  render(<ToolOutputBody output='[{"type":"input_text","text":""}]' />);
  expect(host.childElementCount).toBe(0);
  render(<ToolOutputBody receipt="launch" output='[{"type":"input_file","filename":"report.csv"}]' />);
  expect(host.querySelector('.ToolCallCard-fold')).toBeNull();
  expect(host.textContent).toContain('report.csv');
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

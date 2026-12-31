// @vitest-environment jsdom
import { act, type ButtonHTMLAttributes, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, it, vi } from 'vitest';
import { slackText } from '@/lib/imText';
import markdownCss from '@/theme/markdown.css?raw';
import chatCss from './chat.css?raw';
import { StreamingMarkdown } from './StreamingMarkdown';
import { TextContent } from './TextContent';

vi.mock('./MermaidBlock', () => ({ MermaidBlock: () => null }));
vi.mock('@primer/react', () => {
  const Button = ({ leadingVisual: _icon, icon: _symbol, ...props }: ButtonHTMLAttributes<HTMLButtonElement> & { leadingVisual?: unknown; icon?: unknown }) =>
    <button {...props} />;
  return {
    Button, IconButton: Button,
    Dialog: ({ children, onClose }: { children: ReactNode; onClose: () => void }) =>
      <div role="dialog"><button onClick={onClose}>Close</button>{children}</div>,
  };
});

function tableFixture() {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  const observers = new Set<{ elements: Set<Element>; notify: (entries: { target: Element }[]) => void }>();
  vi.stubGlobal('ResizeObserver', class {
    elements = new Set<Element>();
    constructor(public notify: (entries: { target: Element }[]) => void) { observers.add(this); }
    observe(element: Element) { this.elements.add(element); }
    disconnect() { observers.delete(this); }
  });
  const el = document.body.appendChild(document.createElement('div'));
  const root = createRoot(el);
  const resize = () => act(() => {
    for (const observer of observers) observer.notify([...observer.elements].map(target => ({ target })));
  });
  const render = async (content: string, name = 'Analyst') => {
    const display = slackText(new Map([['U1', name]]), {}).plain;
    await act(async () => root.render(<TextContent content={content} displayText={display} />));
  };
  const cleanup = () => {
    act(() => root.unmount());
    el.remove();
    vi.unstubAllGlobals();
    expect(observers.size).toBe(0);
  };
  return { el, root, render, resize, cleanup };
}

const tableText = '| Name | Details |\n|---|---|\n| @U1 | ' + 'Long text '.repeat(18) + ' |';

it('waits for settled Markdown and clamps only text above five rendered lines', async () => {
  const { el, root, render, resize, cleanup } = tableFixture();
  try {
    await act(async () => root.render(<StreamingMarkdown text={tableText} />));
    expect(el.querySelector('.md-table button')).toBeNull();
    const message = tableText + '\n| Link | [read the full message and instructions](/read) |';
    await render(message);
    const cells = el.querySelectorAll<HTMLElement>('.md-cell');
    let height = 105;
    cells.forEach(cell => {
      cell.style.lineHeight = '21px';
      Object.defineProperty(cell, 'scrollHeight', { get: () => height });
    });
    resize();
    expect(el.querySelector('.md-cell-toggle')).toBeNull();
    height = 126;
    resize();
    const toggle = el.querySelector<HTMLButtonElement>('.md-cell-toggle')!;
    expect(toggle.getAttribute('aria-expanded')).toBe('false');
    expect(el.querySelectorAll('.md-cell-toggle')).toHaveLength(1);
    expect(el.querySelector('a')?.getAttribute('href')).toBe('/read');
    act(() => toggle.click());
    expect(toggle.textContent).toContain('Show less');
    await render(message, 'Reviewer');
    expect(el.querySelector('.md-cell-toggle')).toBe(toggle);
    expect(toggle.getAttribute('aria-expanded')).toBe('true');
    expect(el.querySelector('td')?.textContent).toBe('@Reviewer');
    act(() => toggle.click());
    expect(toggle.getAttribute('aria-expanded')).toBe('false');
    height = 84;
    resize();
    expect(el.querySelector('button')).toBeNull();
  } finally { cleanup(); }
});

it('preserves an open cell when another row no longer needs a toggle', async () => {
  const { el, render, resize, cleanup } = tableFixture();
  try {
    await render(tableText + '\n| Another | ' + 'More details '.repeat(32) + ' |');
    const [first, second] = el.querySelectorAll<HTMLElement>('.md-cell');
    let height = 126;
    first.style.lineHeight = second.style.lineHeight = '21px';
    Object.defineProperty(first, 'scrollHeight', { get: () => height });
    Object.defineProperty(second, 'scrollHeight', { value: 252 });
    resize();
    const buttons = el.querySelectorAll<HTMLButtonElement>('.md-cell-toggle');
    expect(buttons).toHaveLength(2);
    act(() => buttons[1].click());
    height = 105;
    resize();
    expect(el.querySelector('.md-cell-toggle')).toBe(buttons[1]);
    expect(buttons[1].getAttribute('aria-expanded')).toBe('true');
  } finally { cleanup(); }
});

it('keeps table controls local and expands a clean copy without resetting horizontal scroll', async () => {
  const { el, render, resize, cleanup } = tableFixture();
  try {
    await render(tableText + '\n\n' + tableText);
    const [first, second] = el.querySelectorAll<HTMLElement>('.md-table');
    const scroll = second.querySelector<HTMLElement>('.md-table-scroll')!;
    const cell = second.querySelector<HTMLElement>('.md-cell')!;
    cell.style.lineHeight = '21px';
    Object.defineProperty(cell, 'scrollHeight', { value: 160 });
    let width = 350;
    Object.defineProperty(scroll, 'clientWidth', { get: () => width });
    Object.defineProperty(scroll, 'scrollWidth', { value: 900 });
    resize();
    expect(first.querySelector('button')).toBeNull();
    expect(second.querySelector('.md-cell-toggle')).not.toBeNull();
    const arrow = second.querySelector<HTMLButtonElement>('button[aria-label="Scroll left"]')!;
    expect(arrow.disabled).toBe(true);
    scroll.scrollLeft = 140;
    act(() => { scroll.dispatchEvent(new Event('scroll')); });
    expect(arrow.disabled).toBe(false);
    const expand = second.querySelector<HTMLButtonElement>('button[aria-haspopup="dialog"]')!;
    act(() => expand.click());
    const dialog = el.querySelector('[role="dialog"]')!;
    expect(dialog.querySelector('td')?.textContent).toBe('@Analyst');
    expect(dialog.querySelector('.md-cell')?.textContent).toBe(cell.textContent);
    expect(dialog.querySelector('.md-cell-toggle')).toBeNull();
    await render(tableText + '\n\n' + tableText, 'Reviewer');
    expect(dialog.querySelector('td')?.textContent).toBe('@Reviewer');
    expect(dialog.querySelector('.md-cell-toggle')).toBeNull();
    act(() => {
      dialog.querySelector('[role="region"]')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
    });
    expect(el.querySelector('[role="dialog"]')).toBeNull();
    expect(scroll.scrollLeft).toBe(140);
    expect(scroll.contains(cell)).toBe(true);
    width = 900;
    scroll.scrollLeft = 0;
    resize();
    expect(second.querySelector('.md-table-actions')).toBeNull();
    await render('No more tables');
    expect(el.querySelector('.md-table')).toBeNull();
  } finally { cleanup(); }
});

it('keeps Copy outside the scrolling code and exposes the original source only after streaming', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  const style = document.head.appendChild(document.createElement('style'));
  style.textContent = markdownCss + chatCss;
  const el = document.body.appendChild(document.createElement('div'));
  const root = createRoot(el);
  const source = 'printf "%s" "@U1 <a> & b" ' + 'long'.repeat(50);
  const content = '```sh\n' + source + '\n```';
  const display = slackText(new Map([['U1', 'Analyst']]), {}).plain;
  try {
    await act(async () => root.render(<StreamingMarkdown text={content} />));
    expect(getComputedStyle(el.querySelector('.btn-copy')!).display).toBe('none');
    expect(getComputedStyle(el.querySelector('pre')!).marginBlock).toBe('0px');
    await act(async () => root.render(<TextContent content={content} displayText={display} />));
    const copy = el.querySelector<HTMLButtonElement>('button[aria-label="Copy code"]')!;
    const code = el.querySelector('pre')!;
    expect(copy.dataset.code).toBe(source);
    expect(code.textContent).toBe(source);
    expect(copy.parentElement).toBe(code.parentElement);
    expect(getComputedStyle(code.parentElement!).display).toBe('grid');
    expect(getComputedStyle(code).marginBlock).toBe('0px');
    expect(getComputedStyle(code).alignSelf).toBe('center');
    expect(getComputedStyle(code).overflowX).toBe('auto');
    expect(getComputedStyle(code).gridColumn).toBe('1');
    expect(getComputedStyle(copy).gridArea).toBe('1 / 2');
    copy.focus();
    expect(document.activeElement).toBe(copy);
  } finally {
    document.getSelection()?.removeAllRanges();
    act(() => root.unmount());
    el.remove();
    style.remove();
    vi.unstubAllGlobals();
  }
});

it.each(['settled', 'streaming'])('preserves a selection in a %s IM reply when names refresh', async mode => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  const el = document.body.appendChild(document.createElement('div'));
  const root = createRoot(el);
  const selection = document.getSelection()!;
  const content = 'Ask @U1 :+1: to review the implementation.';
  const expected = 'Ask @Analyst 👍 to review the implementation.';
  const render = async (name?: string, suffix = '') => {
    // Refreshing history rebuilds the lookup even if the displayed names stay the same.
    const displayText = name ? slackText(new Map([['U1', name]]), { ':+1:': '👍' }).plain : undefined;
    await act(async () => root.render(mode === 'streaming'
      ? <StreamingMarkdown text={content + suffix} displayText={displayText} />
      : <TextContent content={content + suffix} displayText={displayText} />));
  };
  try {
    await render('Analyst');
    const node = el.querySelector('p')!.firstChild!;
    expect(node.textContent).toBe(expected);
    const range = document.createRange();
    range.setStart(node, 4);
    range.setEnd(node, expected.length - 1);
    selection.addRange(range);
    const selected = expected.slice(4, -1);
    expect(selection.toString()).toBe(selected);
    await render('Analyst');
    expect(selection.toString()).toBe(selected);
    if (mode === 'streaming') {
      await render('Analyst', ' More text.');
      expect(selection.toString()).toBe(selected);
    }
    await render('Reviewer');
    expect(el.textContent?.trim()).toBe(expected.replace('Analyst', 'Reviewer'));
    await render();
    expect(el.textContent?.trim()).toBe(content);
  } finally {
    selection.removeAllRanges();
    act(() => root.unmount());
    el.remove();
    vi.unstubAllGlobals();
  }
});

it('keeps IM names across rerenders and out of shared Markdown, links and code', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  const el = document.createElement('div');
  const root = createRoot(el);
  const content = '**@U1** :+1: [@U1](/docs/@U1) `@U1`';
  const display = slackText(new Map([['U1', 'Analyst']]), { ':+1:': '👍' }).plain;
  const check = () => {
    expect(el.textContent?.trim()).toBe('@Analyst 👍 @U1 @U1');
    expect(el.querySelector('a')?.getAttribute('href')).toBe('/docs/@U1');
  };
  try {
    await act(async () => root.render(<StreamingMarkdown text={content} displayText={display} />));
    check();
    for (let i = 0; i < 2; i++) {
      await act(async () => root.render(<TextContent content={content} displayText={display} />));
      check();
    }
    await act(async () => root.render(<TextContent content={content} />));
    expect(el.textContent?.trim()).toBe('@U1 :+1: @U1 @U1');
  } finally {
    act(() => root.unmount());
    vi.unstubAllGlobals();
  }
});

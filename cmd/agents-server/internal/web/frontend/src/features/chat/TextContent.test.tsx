// @vitest-environment jsdom
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, it, vi } from 'vitest';
import { slackText } from '@/lib/imText';
import markdownCss from '@/theme/markdown.css?raw';
import { StreamingMarkdown } from './StreamingMarkdown';
import { TextContent } from './TextContent';

vi.mock('./MermaidBlock', () => ({ MermaidBlock: () => null }));

it('keeps Copy outside the scrolling code and exposes the original source only after streaming', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  const style = document.head.appendChild(document.createElement('style'));
  style.textContent = markdownCss;
  const el = document.body.appendChild(document.createElement('div'));
  const root = createRoot(el);
  const source = 'printf "%s" "@U1 <a> & b" ' + 'long'.repeat(50);
  const content = '```sh\n' + source + '\n```';
  const display = slackText(new Map([['U1', 'Analyst']]), {}).plain;
  try {
    await act(async () => root.render(<StreamingMarkdown text={content} />));
    expect(getComputedStyle(el.querySelector('.btn-copy')!).display).toBe('none');
    await act(async () => root.render(<TextContent content={content} displayText={display} />));
    const copy = el.querySelector<HTMLButtonElement>('button[aria-label="Copy code"]')!;
    const code = el.querySelector('pre')!;
    expect(copy.dataset.code).toBe(source);
    expect(code.textContent).toBe(source);
    expect(copy.parentElement).toBe(code.parentElement);
    expect(getComputedStyle(code.parentElement!).display).toBe('grid');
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

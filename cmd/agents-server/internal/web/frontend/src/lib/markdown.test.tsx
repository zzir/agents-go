// @vitest-environment jsdom
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, it, vi } from 'vitest';
import { useAsyncMarkdown } from './markdown';

function Preview({ text }: { text: string }) {
  const html = useAsyncMarkdown(text);
  return <div dangerouslySetInnerHTML={{ __html: html }} />;
}

it('keeps math readable until styled and retries failed CSS without caching the fallback', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal('Worker', class {
    onmessage!: (event: MessageEvent) => void;
    postMessage({ id, text }: { id: number; text: string }) {
      const html = text.startsWith('$') ? '<span class="katex">fraction</span>' : '<p>plain</p>';
      queueMicrotask(() => this.onmessage(new MessageEvent('message', { data: { id, html } })));
    }
  });
  const host = document.createElement('div');
  const root = createRoot(host);
  const render = (text: string) => act(async () => root.render(<Preview text={text} />));
  const sheet = () => document.head.querySelector<HTMLLinkElement>('link[href*="katex.min.css"]');
  const math = '$\\frac{1}{4}$';
  try {
    await render('plain');
    expect(sheet()).toBeNull();
    await render(math);
    expect(host.textContent).toContain(math);
    expect(host.querySelector('.katex')).toBeNull();
    await act(async () => { sheet()!.dispatchEvent(new Event('error')); });
    expect(host.textContent).toContain(math);
    expect(sheet()).toBeNull();

    await render('plain');
    await render(math);
    expect(sheet()).not.toBeNull();
    await render('plain');
    await act(async () => { sheet()!.dispatchEvent(new Event('load')); });
    expect(host.textContent).toBe('plain');
    await render(math);
    expect(host.querySelector('.katex')?.textContent).toBe('fraction');
    expect(document.head.querySelectorAll('link[href*="katex.min.css"]')).toHaveLength(1);
  } finally {
    act(() => root.unmount());
    sheet()?.remove();
    vi.unstubAllGlobals();
  }
});

// @vitest-environment jsdom
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { MermaidBlock } from './MermaidBlock';

const { render, copy } = vi.hoisted(() => ({ render: vi.fn(), copy: vi.fn() }));
vi.mock('mermaid', () => ({ default: { initialize: vi.fn(), render } }));
vi.mock('@/lib/hooks', () => ({ useCopy: () => ({ copied: false, copy }) }));

const host = document.createElement('div');
let root: ReturnType<typeof createRoot>;
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.clearAllMocks();
  vi.unstubAllGlobals();
});

const button = (label: string) => document.querySelector<HTMLButtonElement>('button[aria-label="' + label + '"]');

it('opens the same diagram from the toolbar or preview and preserves the source', async () => {
  const source = 'flowchart TD\nA --> B';
  render.mockResolvedValue({ svg: '<svg width="240" height="950"><text>A</text></svg>' });
  await act(async () => root.render(<MermaidBlock source={source} />));
  const zoom = button('View full-size diagram')!;
  zoom.focus();
  act(() => zoom.click());
  expect(document.querySelector('[role="dialog"] svg[height="950"]')).not.toBeNull();
  act(() => document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', shiftKey: true })));
  expect(document.activeElement).toBe(button('Close diagram'));
  act(() => document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' })));
  expect(document.activeElement).toBe(zoom);
  act(() => host.querySelector<HTMLElement>('.mermaid-preview')!.click());
  act(() => button('Close diagram')!.click());
  expect(document.querySelector('[role="dialog"]')).toBeNull();
  act(() => button('Show code')!.click());
  expect(button('View full-size diagram')).toBeNull();
  expect(host.querySelector('pre')?.textContent).toBe(source);
  act(() => button('Copy code')!.click());
  expect(copy).toHaveBeenCalledWith(source);
  act(() => button('Show diagram')!.click());
  expect(host.querySelector('.mermaid-preview svg')).not.toBeNull();
  expect(render).toHaveBeenCalledTimes(1);
});

it('leaves a failed diagram as copyable source without zoom controls', async () => {
  render.mockRejectedValueOnce(new Error('Invalid diagram'));
  await act(async () => root.render(<MermaidBlock source="invalid" />));
  expect(button('View full-size diagram')).toBeNull();
  expect(button('Show code')).toBeNull();
  expect(host.querySelector('pre')?.textContent).toBe('invalid');
  act(() => button('Copy code')!.click());
  expect(copy).toHaveBeenCalledWith('invalid');
});

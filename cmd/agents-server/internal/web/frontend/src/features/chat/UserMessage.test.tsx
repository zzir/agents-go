// @vitest-environment jsdom
import { act, type ButtonHTMLAttributes, type ComponentProps } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { UserMessage } from './UserMessage';

const openTrace = vi.hoisted(() => vi.fn());
vi.mock('@/features/chat/ChatSessionContext', () => ({ useChatActions: () => ({ openTrace }) }));
vi.mock('@primer/react', () => ({
  IconButton: ({ 'aria-label': label, onClick, style }: ButtonHTMLAttributes<HTMLButtonElement>) =>
    <button type="button" aria-label={label} onClick={onClick} style={style} />,
}));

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
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

function render(props: Partial<ComponentProps<typeof UserMessage>>) {
  act(() => root.render(<UserMessage content="" msgIdx={1} {...props} />));
}

it('opens an image-only prompt from a native button, restores focus and omits Copy', () => {
  render({ attachments: [{ id: 'a', url: '/image/a' }, { id: 'b', url: '/image/b' }] });
  expect(host.querySelector('.message-user-actions')).toBeNull();
  const image = host.querySelector<HTMLButtonElement>('button[aria-label="View image 2"]')!;
  image.focus();
  act(() => image.click());
  const overlay = document.querySelector('[role="dialog"]')!;
  expect(document.activeElement).toBe(overlay);
  expect(overlay.querySelector('img')?.getAttribute('src')).toBe('/image/b');
  act(() => { document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' })); });
  expect(document.querySelector('[role="dialog"]')).toBeNull();
  expect(document.activeElement).toBe(image);
});

it('keeps Trace on an image-only message and copies only the visible IM prompt', async () => {
  render({ traceRunId: 'r1', attachments: [{ id: 'a', url: '/image/a' }] });
  expect(host.querySelector('button[aria-label="Copy"]')).toBeNull();
  act(() => host.querySelector<HTMLButtonElement>('.message-user-actions.mobile-actions button')!.click());
  expect(openTrace).toHaveBeenCalledWith('r1');

  vi.useFakeTimers();
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal('navigator', { clipboard: { writeText } });
  render({ content: 'raw input', imMessage: { source: 'Slack', body: 'visible text', notice: 'Earlier messages omitted' } });
  expect(host.querySelector('.im-message-context')?.textContent).toContain('Earlier messages omitted');
  const button = host.querySelector<HTMLButtonElement>('.message-user-actions.mobile-actions button[aria-label="Copy"]')!;
  await act(async () => button.click());
  expect(writeText).toHaveBeenCalledWith('visible text');
  expect(button.getAttribute('aria-label')).toBe('Copied!');
  expect(button.style.color).toBe('var(--fgColor-success)');
  act(() => { vi.advanceTimersByTime(1500); });
  expect(button.getAttribute('aria-label')).toBe('Copy');
  expect(button.style.color).toBe('');
});

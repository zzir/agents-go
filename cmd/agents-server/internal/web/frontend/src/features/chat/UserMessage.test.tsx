// @vitest-environment jsdom
import { act, type ButtonHTMLAttributes, type ComponentProps } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { UserMessage } from './UserMessage';
import chatStyles from './chat.css?raw';

const openTrace = vi.hoisted(() => vi.fn());
vi.mock('@/features/chat/ChatSessionContext', () => ({ useChatActions: () => ({ openTrace }) }));
vi.mock('@primer/react', () => ({
  Button: ({ children, 'aria-controls': controls, 'aria-expanded': expanded, onClick }: ButtonHTMLAttributes<HTMLButtonElement>) =>
    <button type="button" aria-controls={controls} aria-expanded={expanded} onClick={onClick}>{children}</button>,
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

it('aligns the Trace and Copy row below the prompt on wide screens', () => {
  render({ content: 'Hello', traceRunId: 'r1' });
  const actions = host.querySelector<HTMLElement>('.message-user-actions')!;
  const style = document.head.appendChild(document.createElement('style'));
  try {
    style.textContent = chatStyles;
    const layout = getComputedStyle(actions.parentElement!);
    expect(layout.flexDirection).toBe('column');
    expect(layout.alignItems).toBe('flex-end');
    expect(getComputedStyle(actions).order).toBe('0');
  } finally {
    style.remove();
  }
  expect(actions.previousElementSibling).toBe(host.querySelector('.message-body'));
  expect(actions.querySelector('[aria-label="Trace"]')).not.toBeNull();
  expect(actions.querySelector('[aria-label="Copy"]')).not.toBeNull();
});

it('folds only overflowing prompts, keeps the full copy and rechecks wrapping after a resize', async () => {
  let resize!: () => void;
  vi.stubGlobal('ResizeObserver', class {
    constructor(callback: ResizeObserverCallback) {
      resize = () => callback([{ contentRect: new DOMRect(0, 0, 240, 126) } as ResizeObserverEntry], this);
    }
    observe() {}
    unobserve() {}
    disconnect() {}
  });
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal('navigator', { clipboard: { writeText } });
  const content = 'A long line without explicit breaks. '.repeat(15);
  render({ content: 'raw payload', imMessage: { body: content, source: 'Slack', attachment: { label: 'photo.png', status: 'included' } } });
  const text = host.querySelector<HTMLElement>('.message-user-text')!;
  const toggle = () => host.querySelector<HTMLButtonElement>('button[aria-expanded]');
  text.style.maxHeight = '168px';
  let height = 168;
  Object.defineProperty(text, 'scrollHeight', { get: () => height });
  act(resize);
  expect(toggle()).toBeNull();
  height = 336;
  act(resize);
  expect(toggle()?.getAttribute('aria-controls')).toBe(text.id);
  expect(toggle()?.textContent).toBe('Show more');
  expect(host.querySelector('.im-message-attachment')?.textContent).toContain('photo.png');
  expect(text.textContent).toBe(content);
  await act(async () => host.querySelector<HTMLButtonElement>('[aria-label="Copy"]')!.click());
  expect(writeText).toHaveBeenCalledWith(content);
  act(() => toggle()!.click());
  expect(toggle()?.getAttribute('aria-expanded')).toBe('true');
  expect(text.textContent).toBe(content);
  act(() => toggle()!.click());
  expect(toggle()?.getAttribute('aria-expanded')).toBe('false');
  height = 105;
  act(resize);
  expect(toggle()).toBeNull();
});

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
  const trace = host.querySelector<HTMLButtonElement>('button[aria-label="Trace"]')!;
  act(() => trace.click());
  expect(openTrace).toHaveBeenCalledWith('r1', trace);

  vi.useFakeTimers();
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal('navigator', { clipboard: { writeText } });
  render({ content: 'raw input', imMessage: { source: 'Slack', body: 'visible text', notice: 'Earlier messages omitted' } });
  expect(host.querySelector('.im-message-context')?.textContent).toContain('Earlier messages omitted');
  const button = host.querySelector<HTMLButtonElement>('.message-user-actions button[aria-label="Copy"]')!;
  await act(async () => button.click());
  expect(writeText).toHaveBeenCalledWith('visible text');
  expect(button.getAttribute('aria-label')).toBe('Copied!');
  expect(button.style.color).toBe('var(--fgColor-success)');
  act(() => { vi.advanceTimersByTime(1500); });
  expect(button.getAttribute('aria-label')).toBe('Copy');
  expect(button.style.color).toBe('');
});

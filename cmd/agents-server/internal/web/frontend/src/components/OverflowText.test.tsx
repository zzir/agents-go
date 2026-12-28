// @vitest-environment jsdom
import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { OverflowText, previewOverflow } from './OverflowText';

let host: HTMLElement;
let root: Root;
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  host = document.createElement('div');
  root = createRoot(host);
  vi.spyOn(Element.prototype, 'clientWidth', 'get').mockReturnValue(120);
  vi.spyOn(Element.prototype, 'scrollWidth', 'get').mockReturnValue(300);
});

afterEach(() => {
  act(() => root.unmount());
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it('reveals a clipped value on demand and collapses on Escape', () => {
  const name = '工作流创建权限确认 · Customer support';
  act(() => root.render(<OverflowText>{name}</OverflowText>));
  const button = host.querySelector('button')!;
  expect(button.title).toBe(name);
  expect(button.textContent).toBe(name);
  act(() => button.click());
  expect(button.getAttribute('aria-expanded')).toBe('true');
  act(() => button.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })));
  expect(button.getAttribute('aria-expanded')).toBe('false');
});

it('leaves fitting values alone and preserves the full value behind an abbreviation', () => {
  vi.spyOn(Element.prototype, 'scrollWidth', 'get').mockReturnValue(100);
  act(() => root.render(<OverflowText>Short</OverflowText>));
  expect(host.querySelector('button')).toBeNull();
  act(() => root.render(<OverflowText fullText="Channel · C123">Channel</OverflowText>));
  act(() => host.querySelector('button')!.click());
  expect(host.textContent).toBe('Channel · C123');
});

it('uses the existing control for a clipped label and previews only on overflow', () => {
  act(() => root.render(<button onMouseEnter={previewOverflow}><OverflowText>Schedule</OverflowText></button>));
  expect(host.querySelectorAll('button')).toHaveLength(1);
  const button = host.querySelector('button')!;
  button.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
  expect(button.title).toBe('Schedule');
  vi.spyOn(Element.prototype, 'clientWidth', 'get').mockReturnValue(300);
  button.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
  expect(button.title).toBe('');
});

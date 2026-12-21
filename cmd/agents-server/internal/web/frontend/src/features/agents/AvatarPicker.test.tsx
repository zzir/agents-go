// @vitest-environment jsdom
import { act, useLayoutEffect, type ReactNode, type RefObject } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AVATARS } from '@/lib/avatars';
import { AvatarPicker } from './AvatarPicker';

vi.mock('@primer/react', () => ({
  Dialog({ children, initialFocusRef, onClose }: {
    children: ReactNode;
    initialFocusRef: RefObject<HTMLElement | null>;
    onClose: () => void;
  }) {
    useLayoutEffect(() => { initialFocusRef.current?.focus(); }, [initialFocusRef]);
    return <div role="dialog"><button onClick={onClose}>Close</button>{children}</div>;
  },
}));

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

const click = (button: HTMLButtonElement) => act(() => button.click());
function openPicker(value: string) {
  const change = vi.fn();
  const input = vi.fn();
  act(() => root.render(
    <div onInput={input}><AvatarPicker name="Writer" value={value} onChange={change} /></div>,
  ));
  const trigger = host.querySelector<HTMLButtonElement>('[aria-haspopup="dialog"]')!;
  click(trigger);
  const options = [...host.querySelectorAll<HTMLButtonElement>('[role=option]')];
  return { trigger, options, change, input };
}

describe('Agent avatar picker', () => {
  it('labels every built-in picture and applies one choice to the draft', () => {
    const { trigger, options, change, input } = openPicker('');
    expect(trigger.textContent).toBe('W');
    expect(options[0].getAttribute('aria-selected')).toBe('true');
    expect(options.slice(1).map(b => b.querySelector('.avatar-grid-label')?.textContent)).toEqual(AVATARS.map(a => a.label));
    expect(options.slice(1).map(b => b.querySelector('img')?.getAttribute('src'))).toEqual(AVATARS.map(a => a.path));
    click(options[1]);
    expect(change).toHaveBeenCalledWith(AVATARS[0].path);
    expect(input).toHaveBeenCalledTimes(1);
    expect(host.querySelector('[role=dialog]')).toBeNull();
  });

  it('keeps the floating name and selection when a picture falls back to its initial', () => {
    const { trigger, options, change } = openPicker(AVATARS[0].path);
    expect(trigger.querySelector('img')?.style.width).toBe('80px');
    const selected = options[1];
    const picture = selected.querySelector('img')!;
    expect(picture.style.width).toBe('100%');
    act(() => { picture.dispatchEvent(new Event('error')); });
    expect(selected.querySelector('.user-avatar')?.textContent).toBe(AVATARS[0].label[0]);
    expect(selected.querySelector('.avatar-grid-label')?.textContent).toBe(AVATARS[0].label);
    expect(selected.getAttribute('aria-selected')).toBe('true');
    expect(change).not.toHaveBeenCalled();
  });

  it('starts on the saved picture and supports restoring the name initial', () => {
    const { options, change } = openPicker(AVATARS[2].path);
    expect(document.activeElement).toBe(options[3]);
    expect(options[3].getAttribute('aria-selected')).toBe('true');
    expect(options[0].textContent).toContain('Use initial');
    click(options[0]);
    expect(change).toHaveBeenCalledWith('');
  });

  it('moves by the displayed column count and leaves the form untouched on dismissal', () => {
    const { options, change, input } = openPicker('');
    host.querySelector<HTMLElement>('[role=listbox]')!.style.gridTemplateColumns = '100px 100px 100px';
    const key = (key: string) => act(() => {
      document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true }));
    });
    key('ArrowRight');
    key('ArrowDown');
    expect(document.activeElement).toBe(options[4]);
    expect(options.filter(b => b.tabIndex === 0)).toEqual([options[4]]);
    expect(options[0].getAttribute('aria-selected')).toBe('true');
    key('End');
    expect(document.activeElement).toBe(options[options.length - 1]);
    key('Home');
    expect(document.activeElement).toBe(options[0]);
    click(host.querySelector<HTMLButtonElement>('[role=dialog] button')!);
    expect(change).not.toHaveBeenCalled();
    expect(input).not.toHaveBeenCalled();
  });
});

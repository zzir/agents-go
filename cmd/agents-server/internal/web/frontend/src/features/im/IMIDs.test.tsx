// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, useState, type ComponentProps } from 'react';
import { createRoot } from 'react-dom/client';
import { IMIDs } from './IMIDs';

vi.mock('@primer/react', () => ({
  TextInputWithTokens: ({ tokens, onTokenRemove, block: _block, ...input }: ComponentProps<'input'> & {
    tokens: { id: string; text: string }[]; onTokenRemove: (id: string) => void; block: boolean;
  }) => <>
    {tokens.map(t => <button key={t.id} onClick={() => onTokenRemove(t.id)}>{t.text}</button>)}
    <input {...input} />
  </>,
}));

function Field() {
  const [value, setValue] = useState('U1');
  return <>
    <IMIDs value={value} onChange={setValue} label="Member IDs" placeholder="U123" />
    <output>{value}</output>
  </>;
}

let host: HTMLDivElement;
let root: ReturnType<typeof createRoot>;
let input: HTMLInputElement;
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  host = document.createElement('div');
  document.body.append(host);
  root = createRoot(host);
  act(() => root.render(<Field />));
  input = host.querySelector('input')!;
  act(() => input.focus());
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

const type = (text: string, isComposing = false) => act(() => {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, text);
  input.dispatchEvent(new InputEvent('input', { bubbles: true, isComposing }));
});
const key = (key: string, isComposing = false) => act(() => {
  input.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, isComposing }));
});
const value = () => host.querySelector('output')!.textContent;
const tokens = () => [...host.querySelectorAll('button')].map(b => b.textContent);

describe('Slack ID fields', () => {
  it('keeps the pending value in the form before blur, even when removing another ID', () => {
    expect(input.getAttribute('aria-label')).toBe('Member IDs');
    type('U2');
    expect(value()).toBe('U1, U2');
    expect(tokens()).toEqual(['U1']);
    act(() => host.querySelector('button')!.click());
    expect(input.value).toBe('U2');
    expect(value()).toBe('U2');
    act(() => input.blur());
    expect(tokens()).toEqual(['U2']);
    expect(input.value).toBe('');
  });

  it('handles a multiline paste, selection replacement, whitespace and duplicate IDs', () => {
    type('U9');
    input.select();
    const paste = new Event('paste', { bubbles: true, cancelable: true });
    Object.defineProperty(paste, 'clipboardData', { value: { getData: () => 'U1, U2\r\nU3\tU4 U3' } });
    act(() => { input.dispatchEvent(paste); });
    expect(paste.defaultPrevented).toBe(true);
    expect(value()).toBe('U1, U2, U3, U4');
    expect(tokens()).toEqual(['U1', 'U2', 'U3', 'U4']);
    type('U4, U5 U1');
    expect(value()).toBe('U1, U2, U3, U4, U5');
  });

  it('waits for composition to finish before committing keyboard input', () => {
    type('U 2', true);
    key('Enter', true);
    expect(tokens()).toEqual(['U1']);
    expect(input.value).toBe('U 2');
    type('U2');
    key('Enter');
    type('U3');
    key(',');
    type('U4');
    key(' ');
    expect(tokens()).toEqual(['U1', 'U2', 'U3', 'U4']);
    expect(input.value).toBe('');
  });
});

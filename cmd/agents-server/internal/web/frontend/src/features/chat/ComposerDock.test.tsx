// @vitest-environment jsdom
import { describe, it, expect, beforeAll, afterAll, afterEach, vi } from 'vitest';
import { act, useRef, type ElementType } from 'react';
import { createRoot } from 'react-dom/client';

vi.mock('@primer/react', () => ({
  IconButton: ({ icon: Icon, onClick, className, 'aria-label': label }: { icon: ElementType; onClick?: () => void; className?: string; 'aria-label'?: string }) => (
    <button type="button" className={className} aria-label={label} onClick={onClick}><Icon /></button>
  ),
}));
vi.mock('@primer/octicons-react', () => ({ ArrowDownIcon: () => <i className="arrow" /> }));
vi.mock('@/features/chat/ChecklistChip', () => ({ ChecklistChip: () => <span className="chip" /> }));
import { ComposerDock } from '@/features/chat/ComposerDock';

const g = globalThis as Record<string, unknown>;
let savedActEnv: unknown;
beforeAll(() => { savedActEnv = g.IS_REACT_ACT_ENVIRONMENT; g.IS_REACT_ACT_ENVIRONMENT = true; });
afterAll(() => { if (savedActEnv === undefined) delete g.IS_REACT_ACT_ENVIRONMENT; else g.IS_REACT_ACT_ENVIRONMENT = savedActEnv; });

function Harness({ following, responding, onJump }: { following: boolean; responding: boolean; onJump: () => void }) {
  const transcriptRef = useRef<HTMLDivElement>(null);
  return (
    <div className="area">
      <div ref={transcriptRef} className="transcript"><p>history</p></div>
      <ComposerDock
        following={following}
        transcriptRef={transcriptRef}
        responding={responding}
        onJump={onJump}
      >
        <div className="row">bar</div>
        <textarea rows={2} />
        <button type="button">stop</button>
      </ComposerDock>
    </div>
  );
}

function mount(following: boolean) {
  const host = document.createElement('div');
  document.body.appendChild(host);
  const root = createRoot(host);
  const onJump = vi.fn();
  const render = (f: boolean, responding = false) => act(() => { root.render(<Harness following={f} responding={responding} onJump={onJump} />); });
  render(following);
  const q = (sel: string) => host.querySelector(sel) as HTMLElement;
  const fire = (sel: string, type: string) => act(() => {
    q(sel).dispatchEvent(new Event(type, { bubbles: true }));
  });
  // The transcript's geometry, a 600px view: below = how far its bottom lies
  // under the view.
  const geo: Record<string, number> = { scrollHeight: 3000, clientHeight: 600, scrollTop: 2400 };
  for (const k of Object.keys(geo)) Object.defineProperty(q('.transcript'), k, { configurable: true, get: () => geo[k] });
  const scrollTo = (below: number) => {
    geo.scrollTop = geo.scrollHeight - geo.clientHeight - below;
    fire('.transcript', 'scroll');
  };
  return {
    geo, onJump, render, q, fire, scrollTo,
    readBack: () => { render(false); scrollTo(400); },
    unmount: () => { act(() => root.unmount()); host.remove(); },
  };
}

describe('ComposerDock', () => {
  it('shows Jump past a third of the view and keeps it until following again', () => {
    const m = mount(true);
    m.render(false);
    m.scrollTo(200);
    expect(m.q('.dock-jump')).toBeNull();
    m.scrollTo(201);
    expect(m.q('.dock-jump')).not.toBeNull();
    m.scrollTo(100);
    act(() => m.q('.dock-jump').click());
    expect(m.onJump).toHaveBeenCalledTimes(1);
    m.render(true);
    expect(m.q('.dock-jump')).toBeNull();
    m.render(false);
    expect(m.q('.dock-jump')).toBeNull();
    m.unmount();
  });

  it('keeps the checklist beside Jump as the arrow turns to dots', () => {
    const m = mount(true);
    const chip = m.q('.chip');
    expect(chip).not.toBeNull();
    m.readBack();
    expect(m.q('.chip')).toBe(chip);
    expect(m.q('.dock-jump').getAttribute('aria-label')).toBe('Jump to latest');
    expect(m.q('.dock-jump .arrow')).not.toBeNull();
    m.render(false, true);
    expect(m.q('.dock-jump').getAttribute('aria-label')).toBe('Responding — jump to latest');
    expect(m.q('.dock-jump .thinking-dots')).not.toBeNull();
    expect(m.q('.chip')).toBe(chip);
    m.unmount();
  });

  it('leaves the draft, selection and tools in place while reading back', () => {
    const m = mount(true);
    const draft = m.q('textarea') as HTMLTextAreaElement;
    const stop = m.q('.composer-dock-col button');
    draft.value = 'first\nsecond\nthird';
    draft.setSelectionRange(6, 12);
    draft.scrollTop = 18;
    m.readBack();
    m.fire('.transcript p', 'pointerdown');
    expect(m.q('textarea')).toBe(draft);
    expect(draft.value.slice(draft.selectionStart, draft.selectionEnd)).toBe('second');
    expect(draft.scrollTop).toBe(18);
    expect(m.q('.composer-dock-col button')).toBe(stop);
    m.render(true);
    expect(m.q('textarea')).toBe(draft);
    expect(draft.value).toBe('first\nsecond\nthird');
    m.unmount();
  });
});

describe('ComposerDock height', () => {
  let observers: (() => void)[] = [];
  let height = 0;
  let chip = 0;
  const savedRO = g.ResizeObserver;
  const savedOffset = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetHeight');
  const observe = () => act(() => observers.forEach(cb => cb()));
  beforeAll(() => {
    g.ResizeObserver = class { constructor(cb: () => void) { observers.push(cb); } observe() {} disconnect() {} };
    Object.defineProperty(HTMLElement.prototype, 'offsetHeight', {
      configurable: true,
      get(this: HTMLElement) {
        if (this.classList.contains('composer-dock')) return height;
        return this.classList.contains('composer-dock-start') ? chip : 0;
      },
    });
  });
  afterAll(() => {
    g.ResizeObserver = savedRO;
    if (savedOffset) Object.defineProperty(HTMLElement.prototype, 'offsetHeight', savedOffset);
  });
  afterEach(() => { observers = []; });

  it('updates the reserved space as the draft grows and shrinks while reading back', () => {
    height = 120;
    const m = mount(true);
    const area = m.q('.area');
    const dockH = () => area.style.getPropertyValue('--dock-h');
    expect(dockH()).toBe('120px');
    m.readBack();
    expect(dockH()).toBe('120px');
    height = 180;
    observe();
    expect(dockH()).toBe('180px');
    height = 120;
    observe();
    expect(dockH()).toBe('120px');
    m.unmount();
    expect(dockH()).toBe('');
  });

  it('counts arrivals below the visible transcript even without a scroll event', () => {
    height = 120;
    const m = mount(true);
    m.render(false);
    m.scrollTo(160);
    expect(m.q('.dock-jump')).toBeNull();
    m.geo.scrollHeight += 1;
    observe();
    expect(m.q('.dock-jump')).not.toBeNull();
    m.unmount();
  });

  it('reaches up to the checklist chip', () => {
    height = 120;
    chip = 28;
    const rect = (top: number, bottom: number) => ({ top, bottom }) as DOMRect;
    const saved = HTMLElement.prototype.getBoundingClientRect;
    HTMLElement.prototype.getBoundingClientRect = function (this: HTMLElement) {
      return this.classList.contains('composer-dock-start') ? rect(644, 672) : rect(680, 800);
    };
    const m = mount(true);
    expect(m.q('.area').style.getPropertyValue('--dock-h')).toBe('156px');
    m.readBack();
    observe();
    expect(m.q('.area').style.getPropertyValue('--dock-h')).toBe('156px');
    m.unmount();
    HTMLElement.prototype.getBoundingClientRect = saved;
    chip = 0;
  });
});

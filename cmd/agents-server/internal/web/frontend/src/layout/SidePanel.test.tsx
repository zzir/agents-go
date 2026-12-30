// @vitest-environment jsdom
import { act, useState, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { InspectorPanel } from '@/features/chat/ChatView';
import { ChatTopBar } from '@/features/chat/ChatTopBar';
import { useInspectorNavigation } from '@/features/chat/useInspectorNavigation';
import globals from '@/theme/globals.css?raw';
import { SidePanel } from './SidePanel';
import { LensHead } from './LensHead';

vi.mock('@/features/chat/ChatSessionContext', () => ({ useChatSession: () => ({ sessionId: 's' }) }));
vi.mock('@primer/react', () => ({
  // Primer's tooltip supplies the accessible name through aria-labelledby.
  IconButton: ({ 'aria-label': text, 'data-lens-trigger': trigger, onClick }: {
    'aria-label': string; 'data-lens-trigger'?: string; onClick: () => void;
  }) => (
    <>
      <button aria-labelledby={text} data-lens-trigger={trigger} onClick={onClick} />
      <span hidden id={text}>{text}</span>
    </>
  ),
  CounterLabel: ({ children }: { children: ReactNode }) => <span>{children}</span>,
}));

let width: number;
let measure: () => void;
let host: HTMLDivElement;
let root: ReturnType<typeof createRoot>;
beforeEach(() => {
  width = 1140;
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
  vi.stubGlobal('ResizeObserver', class {
    constructor(callback: () => void) { measure = callback; }
    observe() {}
    disconnect() {}
  });
  vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockImplementation(() => width);
  vi.useFakeTimers();
  host = document.createElement('div');
  document.body.appendChild(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  localStorage.clear();
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

function Inspector({ list, mobile = false }: { list: 'tasks' | 'trace' | 'context'; mobile?: boolean }) {
  const [panel, setPanel] = useState<InspectorPanel>(mobile ? null : { kind: list });
  const { chat, remember, traceOpener } = useInspectorNavigation('s', panel);
  const title = list === 'tasks' ? 'Tasks' : list === 'trace' ? 'Traces' : 'Context';
  const id = 'long-identifier';
  return (
    <div className="app-layout">
      {mobile && <button data-lens-trigger="mobile" onClick={() => setPanel({ kind: list })}>Inspector</button>}
      <div ref={chat}>
        <div className="chat-content">
          <ChatTopBar sessionName="Session" panel={panel} onPanelChange={setPanel} terminalEnabled={false} />
          <div className="turn-actions"><button onClick={e => {
            traceOpener.current = e.currentTarget;
            setPanel({ kind: 'run', runId: id });
          }}>More response actions</button></div>
        </div>
        {panel && (
          <SidePanel key={panel.kind} icon={() => null} title={title} onClose={() => setPanel(null)}>
            {list === 'context' ? <p>Context usage</p> : panel.kind === list
              ? <button data-lens-item={id} onClick={() => {
                remember(list, id);
                setPanel(list === 'tasks' ? { kind: 'task', taskId: id } : { kind: 'run', runId: id });
              }}>Open</button>
              : <LensHead backLabel="Back" id={id} activity="Running a long task" onBack={() => setPanel({ kind: list })}
                separateActions actions={<button>Approve</button>} />}
          </SidePanel>
        )}
      </div>
    </div>
  );
}

const find = (selector: string) => host.querySelector<HTMLElement>(selector)!;
const resize = (next: number) => act(() => { width = next; measure(); });
const key = (el: HTMLElement, code: string) => act(() => {
  el.dispatchEvent(new KeyboardEvent('keydown', { bubbles: true, key: code }));
});

it('moves focus from the mobile menu anchor to the panel and back on Escape', () => {
  act(() => root.render(<Inspector list="tasks" mobile />));
  const trigger = find('[data-lens-trigger="mobile"]');
  trigger.focus();
  act(() => trigger.click());
  expect(document.activeElement).toBe(find('.side-panel-title-text'));
  key(find('.side-panel-title-text'), 'Escape');
  expect(document.activeElement).toBe(trigger);
});

it('returns from the trace overlay to the response action that opened it', () => {
  width = 390;
  act(() => root.render(<Inspector list="trace" mobile />));
  const inspect = find('.turn-actions button');
  act(() => inspect.click());
  expect(find('.chat-content').inert).toBe(true);
  expect(document.activeElement).toBe(find('.side-panel-title-text'));
  key(find('.side-panel-title-text'), 'Escape');
  expect(find('.chat-content').inert).toBe(false);
  expect(document.activeElement).toBe(inspect);
});

it('keeps the docked divider above the sticky back row and below the resize handle', () => {
  // jsdom cannot paint the divider pseudo-element. Compare its stacking order.
  const style = document.createElement('style');
  style.textContent = globals;
  host.append(style);
  const rules = Array.from(style.sheet!.cssRules).filter(rule => rule instanceof CSSStyleRule);
  const layer = (selector: string) => Number(rules.find(rule => rule.selectorText === selector)?.style.zIndex);
  const divider = layer('.side-panel:not(.side-panel-overlay)::before');
  expect(divider).toBeGreaterThan(layer('.lens-chrome'));
  expect(divider).toBeLessThan(layer('.side-panel-handle'));
});

it('sizes the Inspector from the available conversation width without losing a wider preference', () => {
  localStorage.setItem('inspectorWidth', '960');
  act(() => root.render(<Inspector list="tasks" />));
  expect(find('.side-panel').style.width).toBe('780px');
  expect(find('[role=slider]').getAttribute('aria-valuemax')).toBe('780');
  resize(630);
  expect(find('.side-panel-overlay')).toBeTruthy();
  expect(find('.chat-content').inert).toBe(true);
  expect(find('[role=slider]')).toBeNull();
  resize(1400);
  expect(find('.chat-content').inert).toBe(false);
  expect(find('.side-panel').style.width).toBe('960px');
  expect(localStorage.getItem('inspectorWidth')).toBe('960');
  resize(760);
  key(find('[role=slider]'), 'ArrowRight');
  expect(find('[role=slider]').getAttribute('aria-valuenow')).toBe('390');
  expect(localStorage.getItem('inspectorWidth')).toBe('390');
});

it.each(['tasks', 'trace'] as const)('restores scroll and focus after leaving a %s detail', list => {
  act(() => root.render(<Inspector list={list} />));
  expect(document.activeElement).toBe(find('.side-panel-title-text'));
  expect(find('.side-panel').style.width).toBe('440px');
  find('.side-panel-body').scrollTop = 143;
  act(() => find('[data-lens-item]').click());
  expect(find('.lens-head .lens-extra-actions')).toBeNull();
  expect(find('.lens-extra-actions').textContent).toBe('Approve');
  act(() => find('.lens-head-id').click());
  expect(find('.lens-identity').textContent).toContain('Running a long task');
  act(() => find('[aria-labelledby=Back]').click());
  act(() => vi.advanceTimersToNextFrame());
  expect(find('.side-panel-body').scrollTop).toBe(143);
  expect(document.activeElement).toBe(find('[data-lens-item]'));
  key(find('[data-lens-item]'), 'Escape');
  expect(document.activeElement).toBe(find(`[data-lens-trigger="${list}"]`));
});

it.each([
  ['tasks', 'Tasks'],
  ['trace', 'Traces'],
  ['context', 'Context'],
] as const)('restores focus to the %s trigger when the Inspector closes', (list, title) => {
  act(() => root.render(<Inspector list={list} />));
  const trigger = find(`.chat-topbar button[aria-labelledby="${title}"]`);
  expect(trigger.hasAttribute('aria-label')).toBe(false);
  if (list !== 'context') act(() => find('[data-lens-item]').click());
  resize(630);
  const close = find('.side-panel button[aria-labelledby=Close]');
  close.focus();
  act(() => close.click());
  expect(find('.side-panel')).toBeNull();
  expect(document.activeElement).toBe(trigger);
});

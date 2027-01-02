// @vitest-environment jsdom
import { describe, it, expect, beforeAll, afterAll, beforeEach, vi } from 'vitest';
import { act, type ReactNode } from 'react';
import chatStyles from './chat.css?raw';
import { createRoot } from 'react-dom/client';

// Primer ships CSS the node loader cannot import; the composer's pieces are
// plain elements here. A menu renders its items inline, so a test can click
// them; the slash popup's rows keep their ids and roles.
vi.mock('@primer/react', () => {
  const Item = ({ children, id, role, onSelect, disabled }: { children?: ReactNode; id?: string; role?: string; onSelect?: () => void; disabled?: boolean }) => (
    <li id={id} role={role} aria-disabled={disabled || undefined} onClick={disabled ? undefined : onSelect}>{children}</li>
  );
  const ActionList = ({ children }: { children?: ReactNode }) => <ul>{children}</ul>;
  ActionList.Item = Item;
  ActionList.LeadingVisual = ({ children }: { children?: ReactNode }) => <span>{children}</span>;
  ActionList.Description = ({ children, className }: { children?: ReactNode; className?: string }) => (
    <span className={className} data-component="ActionList.Description">{children}</span>
  );
  ActionList.Divider = () => <hr />;
  const ActionMenu = ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  ActionMenu.Anchor = ({ children }: { children?: ReactNode }) => <>{children}</>;
  ActionMenu.Overlay = ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  return {
    ButtonGroup: ({ children }: { children: ReactNode }) => <div role="group">{children}</div>,
    ActionList, ActionMenu, Button: ({ leadingVisual: _icon, ...props }: React.ComponentProps<'button'> & { leadingVisual?: unknown }) => <button {...props} />, Flash: 'div',
    Dialog: ({ children, footerButtons }: { children: ReactNode; footerButtons: { content: string; onClick: () => void; disabled?: boolean }[] }) => (
      <div role="dialog">{children}{footerButtons.map(b => <button key={b.content} disabled={b.disabled} onClick={b.onClick}>{b.content}</button>)}</div>
    ),
    Textarea: ({ value, onChange }: { value: string; onChange: () => void }) => <textarea aria-label="SKILL.md" value={value} onChange={onChange} />,
    IconButton: ({ 'aria-label': label, onClick, disabled, type, variant, size = 'medium' }: React.ComponentProps<'button'> & { variant?: string; size?: string }) => (
      <button type={type || 'button'} aria-label={label} onClick={onClick} disabled={disabled} data-variant={variant} data-size={size} />
    ),
    Spinner: () => null,
  };
});
vi.mock('@primer/octicons-react', () => Object.fromEntries(
  ['AlertIcon', 'ImageIcon', 'PaperAirplaneIcon', 'PlusIcon', 'SquareCircleIcon', 'TriangleDownIcon', 'XIcon', 'SyncIcon', 'SparkleIcon', 'WorkflowIcon', 'ClockIcon']
    .map(n => [n, () => null]),
));
const toastMock = vi.hoisted(() => ({ info: vi.fn(), error: vi.fn(), success: vi.fn() }));
vi.mock('@/lib/toast', () => ({ toast: toastMock }));
vi.mock('@/lib/markdown', () => ({ useAsyncMarkdown: (text: string) => text }));
const workflows = vi.hoisted(() => [
  { id: '1', name: 'release' },
  { id: 'global', name: 'check', scope: 'global' },
  { id: 'private', name: 'check', scope: 'private' },
  { id: 'long', name: 'check code' },
]);
vi.mock('@/lib/hooks', () => ({
  useApi: (_load: unknown, deps: string[], key: string) => ({
    data: key === 'workflows' ? workflows : {
      agentId: deps[0], skills: deps[0] === 'a' ? [{ id: 'r', name: 'acme/review:lint', command: '/lint', description: 'Review code' }] : [],
    },
  }),
}));
vi.mock('@/lib/attachments', async importOriginal => ({
  ...await importOriginal<typeof import('@/lib/attachments')>(),
  fetchAttachmentConfig: async () => ({ enabled: true, max_count: 4 }),
  uploadAttachment: vi.fn(),
}));
import { uploadAttachment } from '@/lib/attachments';
import { api, setToken, TOKEN_KEY } from '@/lib/api';
import { WSClient } from '@/lib/ws';
import { EV } from '@/lib/protocol';
import { resolveWorkflow } from '@/features/chat/SlashMenu';
import { MessageInput } from '@/features/chat/MessageInput';
import { draftsFor } from '@/lib/drafts';
import { putBackInComposer } from '@/lib/composer';

const g = globalThis as Record<string, unknown>;
let savedActEnv: unknown;
beforeAll(() => { savedActEnv = g.IS_REACT_ACT_ENVIRONMENT; g.IS_REACT_ACT_ENVIRONMENT = true; });
afterAll(() => { if (savedActEnv === undefined) delete g.IS_REACT_ACT_ENVIRONMENT; else g.IS_REACT_ACT_ENVIRONMENT = savedActEnv; });
beforeEach(() => { localStorage.clear(); toastMock.info.mockClear(); toastMock.error.mockClear(); });

const valueSetter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!;

function mount(props: Partial<Parameters<typeof MessageInput>[0]> = {}) {
  const host = document.createElement('div');
  document.body.appendChild(host);
  const root = createRoot(host);
  const drafts = draftsFor('u1');
  const onSend = vi.fn().mockResolvedValue(true);
  const onCancel = vi.fn();
  const render = (next: typeof props) => act(() => {
    root.render(<MessageInput drafts={drafts} sessionId="s1" onSend={onSend} onCancel={onCancel} disabled={false} running={false} {...next} />);
  });
  render(props);
  const textarea = () => host.querySelector('textarea') as HTMLTextAreaElement;
  // Typing as React sees it: the native setter, then an input event.
  const type = (text: string) => act(() => {
    valueSetter.call(textarea(), text);
    textarea().dispatchEvent(new Event('input', { bubbles: true }));
  });
  const key = (k: string, init: KeyboardEventInit = {}) => act(() => {
    textarea().dispatchEvent(new KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true, ...init }));
  });
  return { host, render, onSend, onCancel, textarea, type, key, unmount: () => { act(() => root.unmount()); host.remove(); } };
}

describe('MessageInput account changes', () => {
  it('keeps text, images and returned messages with the account that drafted them', async () => {
    const a = draftsFor('a');
    const b = draftsFor('b');
    const original = mount({ drafts: a, sessionId: '' });
    original.type('private draft');
    original.unmount();
    a.saveAttachmentDraft('', [{ id: 'image', url: '/my-image' }]);

    const other = mount({ drafts: b, sessionId: '' });
    await act(async () => {});
    expect(other.textarea().value).toBe('');
    expect(other.host.querySelector('img')).toBeNull();
    other.type('other draft');
    act(() => putBackInComposer(a, '', 'unread'));
    expect(other.textarea().value).toBe('other draft');
    act(() => putBackInComposer(b, '', 'returned'));
    expect(other.textarea().value).toBe('other draft\nreturned');
    other.unmount();

    const back = mount({ drafts: draftsFor('a'), sessionId: '' });
    await act(async () => {});
    expect(back.textarea().value).toBe('private draft\nunread');
    expect(back.host.querySelector('img')?.getAttribute('src')).toBe('/my-image');
    back.unmount();
  });
});

it('opens the chosen command list without sending or replacing a draft', () => {
  const m = mount({ sessionId: '', shortcuts: true, agentId: 'a' });
  const shortcut = (name: string) => [...m.host.querySelectorAll('.composer-shortcuts button')].find(b => b.textContent === name) as HTMLButtonElement;
  act(() => shortcut('Run workflow').click());
  expect(m.textarea().value).toBe('/workflow');
  expect(document.activeElement).toBe(m.textarea());
  expect(m.host.querySelector('[role="option"]')?.textContent).toContain('release');
  expect(shortcut('Commands')).toBeUndefined();
  m.type('');
  act(() => shortcut('Commands').click());
  expect(m.textarea().value).toBe('/');
  expect(m.textarea().getAttribute('aria-controls')).toBe('slash-commands');
  m.type('Keep this draft');
  expect(shortcut('Run workflow')).toBeUndefined();
  expect(m.onSend).not.toHaveBeenCalled();
  m.unmount();
});

describe('workflow commands', () => {
  it('shows the scope and ID of same-name options on narrow screens', () => {
    const m = mount();
    const style = document.head.appendChild(document.createElement('style'));
    try {
      m.type('/check');
      // Apply the phone rules explicitly since jsdom does not evaluate media queries.
      style.textContent = chatStyles;
      for (const rule of Array.from(style.sheet!.cssRules)) {
        if (rule instanceof CSSMediaRule && rule.conditionText === '(max-width: 767px)') {
          style.textContent += Array.from(rule.cssRules, r => r.cssText).join('\n');
        }
      }
      const labels = [...m.host.querySelectorAll('[data-component="ActionList.Description"]')]
        .filter(el => getComputedStyle(el).display !== 'none').map(el => el.textContent);
      expect(labels).toEqual(expect.arrayContaining(['Global · global', 'Private · private']));
    } finally {
      style.remove();
      m.unmount();
    }
  });

  it('keeps a selected ID and the entire brief across session switches and a refused send', async () => {
    const drafts = draftsFor('u1');
    const m = mount({ drafts });
    m.type('/check');
    const option = [...m.host.querySelectorAll<HTMLElement>('[role="option"]')].find(el => el.textContent?.includes('Private · private'));
    act(() => option!.click());
    expect(m.textarea().value).toBe('/workflow check ');
    m.type('/workflow check code changes\ninclude tests');
    m.unmount();
    expect(drafts.loadWorkflow('s2')).toBeUndefined();
    expect(draftsFor('other').loadWorkflow('s1')).toBeUndefined();

    const restored = mount({ drafts });
    expect(restored.textarea().getAttribute('aria-description')).toContain('check · private');
    restored.onSend.mockResolvedValueOnce(false);
    restored.key('Enter');
    await act(async () => {});
    const [text, images, pick] = restored.onSend.mock.calls[0];
    expect(images).toBeUndefined();
    expect(resolveWorkflow(text.slice('/workflow '.length), workflows, pick))
      .toEqual({ id: 'private', name: 'check', brief: 'code changes\ninclude tests' });
    expect(drafts.loadWorkflow('s1')).toEqual({ id: 'private', name: 'check' });
    restored.key('Enter');
    await act(async () => {});
    expect(drafts.loadWorkflow('s1')).toBeUndefined();
    expect(restored.textarea().value).toBe('');
    restored.unmount();
  });

  it('drops a pick when the command changes and never falls back to a same-name replacement', () => {
    const m = mount();
    m.type('/check');
    m.key('Enter');
    const drafts = draftsFor('u1');
    const pick = drafts.loadWorkflow('s1');
    expect(pick?.id).toBe('global');
    expect(() => resolveWorkflow('check one', workflows.slice(2), pick)).toThrow(/removed/);
    m.type('/workflow checker one');
    expect(drafts.loadWorkflow('s1')).toBeUndefined();
    m.type('/workflow check one');
    expect(drafts.loadWorkflow('s1')).toBeUndefined();
    m.unmount();
  });

  it('keeps an identically worded draft for a different workflow after a late acceptance', async () => {
    const drafts = draftsFor('u1');
    let accept!: (ok: boolean) => void;
    const pending = new Promise<boolean>(resolve => { accept = resolve; });
    const first = mount({ drafts, onSend: () => pending });
    first.type('/check');
    first.key('Enter');
    first.type('/workflow check one');
    first.key('Enter');
    first.unmount();
    const next = mount({ drafts });
    next.type('/check');
    next.key('ArrowDown');
    next.key('Enter');
    next.type('/workflow check one');
    await act(async () => accept(true));
    expect(next.textarea().value).toBe('/workflow check one');
    expect(drafts.loadWorkflow('s1')?.id).toBe('private');
    next.unmount();
  });

  it('accepts unique typed names and asks on collisions or ambiguous word boundaries', () => {
    expect(resolveWorkflow('CheCk code\tfix', workflows.slice(3))).toEqual({ id: 'long', name: 'check code', brief: 'fix' });
    expect(() => resolveWorkflow('checker go', workflows)).toThrow(/No matching/);
    expect(() => resolveWorkflow('check one', workflows)).toThrow(/Several/);
    expect(() => resolveWorkflow('check code changes', workflows.slice(2))).toThrow(/Several/);
  });
});

describe('MessageInput ordinary sends', () => {
  const image = { id: 'one', url: '/one' };

  it('keeps New locked across a session switch until the send settles', async () => {
    const drafts = draftsFor('u1');
    let rejectSend!: (ok: boolean) => void;
    const onSend = vi.fn(() => new Promise<boolean>(resolve => { rejectSend = resolve; }));
    const first = mount({ drafts, sessionId: '', onSend });
    first.type('pending');
    first.key('Enter');
    expect(first.textarea().value).toBe('');
    expect(first.textarea().placeholder).toBe('Sending…');
    expect(drafts.loadDraft('')).toBe('pending');
    first.unmount();
    const other = mount({ drafts });
    expect(other.textarea().readOnly).toBe(false);
    other.unmount();
    const back = mount({ drafts, sessionId: '', onSend });
    expect(back.textarea().readOnly).toBe(true);
    expect(back.textarea().value).toBe('');
    back.key('Enter');
    expect(onSend).toHaveBeenCalledTimes(1);
    await act(async () => rejectSend(false));
    expect(back.textarea().readOnly).toBe(false);
    expect(back.textarea().value).toBe('pending');
    back.unmount();
  });

  it.each([true, false])('hides first-turn text and images immediately but consumes only on acceptance (accepted=%s)', async accepted => {
    const drafts = draftsFor('u1');
    drafts.saveAttachmentDraft('s1', [image]);
    let accept!: (ok: boolean) => void;
    const pending = new Promise<boolean>(resolve => { accept = resolve; });
    const empty = mount({ drafts, onSend: () => pending });
    empty.type('first');
    empty.key('Enter');
    expect(empty.textarea().value).toBe('');
    expect(empty.host.querySelector('img')).toBeNull();
    expect(drafts.loadDraft('s1')).toBe('first');
    expect(drafts.loadAttachmentDraft('s1')).toEqual([image]);
    empty.unmount();
    const dock = mount({ drafts });
    expect(dock.textarea().value).toBe('');
    expect(dock.host.querySelector('img')).toBeNull();
    await act(async () => accept(accepted));
    expect(dock.textarea().value).toBe(accepted ? '' : 'first');
    expect(dock.host.querySelector('img') !== null).toBe(!accepted);
    expect(drafts.loadDraft('s1')).toBe(accepted ? '' : 'first');
    expect(drafts.loadAttachmentDraft('s1')).toEqual(accepted ? [] : [image]);
    dock.unmount();
  });

  it('collapses on Enter without a forced layout and restores a failed multiline send', async () => {
    const m = mount({ onSend: vi.fn().mockRejectedValue(new Error('offline')) });
    const draft = m.textarea();
    const measure = vi.fn(() => 120);
    Object.defineProperty(draft, 'scrollHeight', { get: measure });
    draft.focus();
    m.type('one\ntwo\nthree\nfour');
    measure.mockClear();
    m.key('Enter');
    expect(draft.value).toBe('');
    expect(draft.style.getPropertyValue('--draft-height')).toBe('');
    expect(measure).not.toHaveBeenCalled();
    expect(draft.getAttribute('aria-busy')).toBe('true');
    await act(async () => {});
    expect(draft.value).toBe('one\ntwo\nthree\nfour');
    expect(draft.style.getPropertyValue('--draft-height')).toBe('120px');
    expect(draft.hasAttribute('aria-busy')).toBe(false);
    expect(document.activeElement).toBe(draft);
    m.unmount();
  });

  it('does not consume identical text in another session after a late acceptance', async () => {
    const drafts = draftsFor('u1');
    let accept!: (ok: boolean) => void;
    const pending = new Promise<boolean>(resolve => { accept = resolve; });
    const first = mount({ drafts, onSend: () => pending });
    first.type('same');
    first.key('Enter');
    first.unmount();
    const next = mount({ drafts, sessionId: 's2' });
    next.type('same');
    await act(async () => accept(true));
    expect(next.textarea().value).toBe('same');
    expect(drafts.loadDraft('s2')).toBe('same');
    expect(drafts.loadDraft('s1')).toBe('');
    next.unmount();
  });

  it('keeps New text and images if another tab switches accounts during session creation', async () => {
    const drafts = draftsFor('a');
    drafts.saveAttachmentDraft('', [image]);
    setToken('account-a', { persist: true });
    const send = vi.fn();
    vi.stubGlobal('WebSocket', class { static OPEN = 1; readyState = 1; send = send; });
    const ws = new WSClient();
    ws.connect();
    let created!: (id: string) => void;
    const session = new Promise<string>(resolve => { created = resolve; });
    const onSend = vi.fn(async (input: string) => ws.send(EV.runCreate, { session_id: await session, input }));
    const m = mount({ drafts, sessionId: '', onSend });
    try {
      expect(ws.isConnected()).toBe(true);
      m.type('for a');
      m.key('Enter');
      m.key('Enter');
      expect(onSend).toHaveBeenCalledTimes(1);
      expect(onSend).toHaveBeenCalledWith('for a', [image], undefined);
      localStorage.setItem(TOKEN_KEY, 'account-b');
      await act(async () => created('s2'));
      expect(send).not.toHaveBeenCalled();
      expect(m.textarea().value).toBe('for a');
      expect(m.textarea().readOnly).toBe(false);
      expect(m.host.querySelector('img')).not.toBeNull();
      expect(drafts.loadDraft('')).toBe('for a');
      expect(drafts.loadAttachmentDraft('')).toEqual([image]);
      expect(draftsFor('b').loadDraft('')).toBe('');
    } finally {
      m.unmount();
      vi.unstubAllGlobals();
    }
  });

  it('keeps refused commands and clears only what the next send used', async () => {
    const drafts = draftsFor('u1');
    drafts.saveAttachmentDraft('s1', [image]);
    const onSend = vi.fn().mockResolvedValueOnce(false).mockResolvedValue(true);
    const m = mount({ drafts, onSend });
    m.type('/workflow release');
    m.key('Enter');
    await act(async () => {});
    expect(m.textarea().value).toBe('/workflow release');
    expect(drafts.loadDraft('s1')).toBe('/workflow release');
    m.key('Enter');
    await act(async () => {});
    expect(m.textarea().value).toBe('');
    expect(drafts.loadAttachmentDraft('s1')).toEqual([image]);
    m.key('Enter');
    await act(async () => {});
    expect(onSend).toHaveBeenLastCalledWith('', [image], undefined);
    expect(drafts.loadAttachmentDraft('s1')).toEqual([]);
    expect(m.host.querySelector('img')).toBeNull();
    m.unmount();
  });

  it('leaves later edits and another tab’s uploads intact when a send finishes', async () => {
    const drafts = draftsFor('u1');
    drafts.saveAttachmentDraft('s1', [image]);
    const m = mount({ drafts });
    m.type('first');
    m.key('Enter');
    act(() => putBackInComposer(drafts, 's1', 'later'));
    const other = { id: 'two', url: '/two' };
    drafts.saveAttachmentDraft('s1', [other]);
    await act(async () => {});
    expect(m.textarea().value).toBe('first\nlater');
    expect(drafts.loadDraft('s1')).toBe('first\nlater');
    expect(drafts.loadAttachmentDraft('s1')).toEqual([other]);
    m.unmount();
  });
});

describe('MessageInput keys', () => {
  it('keeps a draft local when Slack starts and requires the explicit channel action for a steer', () => {
    const onLocalSend = vi.fn();
    const join = vi.fn().mockReturnValueOnce(false).mockReturnValueOnce(true);
    const m = mount({ onLocalSend });
    m.type('do not post automatically');
    m.render({ running: true, disabled: true, onLocalSend, joinSlack: { runId: 'r', place: '#ops', send: join } });
    m.key('Enter');
    expect(m.textarea().value).toBe('do not post automatically');
    expect(onLocalSend).not.toHaveBeenCalled();
    expect(join).not.toHaveBeenCalled();
    expect(m.onSend).not.toHaveBeenCalled();
    expect(m.host.textContent).not.toContain('Send after run');
    expect(m.host.textContent).toContain('Stop run and Slack relays');
    const button = m.host.querySelector<HTMLButtonElement>('button[aria-label="Join Slack reply · #ops"]')!;
    expect(button.type).toBe('button');
    act(() => button.click());
    expect(join).toHaveBeenCalledWith('do not post automatically');
    expect(m.textarea().value).toBe('do not post automatically');
    act(() => button.click());
    expect(m.textarea().value).toBe('');
    m.unmount();
  });

  it('preserves local text on a refused or cancelled start and clears it only on acknowledgement', async () => {
    const onLocalSend = vi.fn().mockResolvedValueOnce(false).mockResolvedValueOnce(true);
    const m = mount({ onLocalSend });
    m.type('local only');
    m.key('Enter');
    await act(async () => {});
    expect(m.textarea().value).toBe('local only');
    m.key('Enter');
    await act(async () => {});
    expect(m.textarea().value).toBe('');
    expect(onLocalSend).toHaveBeenCalledTimes(2);
    expect(m.onSend).not.toHaveBeenCalled();
    m.unmount();
  });

  it('sends on Enter and clears the box; Shift+Enter keeps typing', async () => {
    const m = mount();
    m.type('hello');
    m.key('Enter', { shiftKey: true });
    expect(m.onSend).not.toHaveBeenCalled();
    const measure = vi.fn(() => 60);
    Object.defineProperty(m.textarea(), 'scrollHeight', { get: measure });
    m.key('Enter');
    expect(m.onSend).toHaveBeenCalledWith('hello', undefined, undefined);
    expect(m.textarea().value).toBe('');
    await act(async () => {});
    expect(m.textarea().value).toBe('');
    expect(measure).not.toHaveBeenCalled();
    m.unmount();
  });

  // An IME's Enter commits the candidate, never the message.
  it('ignores Enter while a composition is active', () => {
    const m = mount();
    m.type('你好');
    m.key('Enter', { isComposing: true });
    expect(m.onSend).not.toHaveBeenCalled();
    m.unmount();
  });

  it('walks the slash offer with the arrows, takes a row with Enter, and dismisses it with Escape', () => {
    const m = mount();
    m.type('/');
    const ta = m.textarea();
    expect(ta.getAttribute('aria-controls')).toBe('slash-commands');
    expect(ta.getAttribute('aria-activedescendant')).toBe('slash-command-0');
    m.key('ArrowDown');
    expect(ta.getAttribute('aria-activedescendant')).toBe('slash-command-1');
    m.key('ArrowUp');
    expect(ta.getAttribute('aria-activedescendant')).toBe('slash-command-0');
    m.key('Enter');
    expect(m.onSend).not.toHaveBeenCalled();
    expect(ta.value).toBe('/new_skill ');
    // A space ends the command, so the offer closes on its own.
    expect(ta.getAttribute('aria-controls')).toBeNull();
    m.type('/wo');
    expect(ta.getAttribute('aria-controls')).toBe('slash-commands');
    m.key('Escape');
    expect(ta.getAttribute('aria-controls')).toBeNull();
    expect(ta.value).toBe('/wo');
    m.unmount();
  });

  it('is disabled with the reason as its placeholder when blocked', () => {
    const m = mount({ blocked: 'Add an agent first' });
    expect(m.textarea().disabled).toBe(true);
    expect(m.textarea().placeholder).toBe('Add an agent first');
    m.unmount();
  });

  it('keeps the approval hint visible while typing and gives a blocked reason precedence', () => {
    const hint = 'Sending skips the pending call';
    const m = mount({ hint, warnOnSend: true });
    m.type('continue');
    expect(m.host.querySelector('.chat-input-hint')?.getAttribute('data-warning')).toBe('true');
    expect(m.host.querySelector('.chat-input-hint')?.textContent).toBe(hint);
    expect(m.textarea().getAttribute('aria-description')).toBe(hint);
    expect(m.textarea().disabled).toBe(false);
    m.render({ hint, blocked: 'Create an agent first' });
    expect(m.host.querySelector('.chat-input-hint')?.textContent).toBe('Create an agent first');
    expect(m.textarea().disabled).toBe(true);
    m.unmount();
  });

  it('offers the graceful stop in a menu while running', () => {
    const m = mount({ running: true });
    expect(m.host.querySelector('button[aria-label="More actions for this run"]')).not.toBeNull();
    // Without a way to queue there is nothing to send while it runs.
    expect(m.host.querySelector('button[type="submit"]')).toBeNull();
    const items = [...m.host.querySelectorAll('li')];
    expect(items.map(li => li.textContent)).toEqual([
      'Stop now',
      'Stop after turn',
    ]);
    act(() => items[1].click());
    expect(m.onCancel).toHaveBeenCalledWith(true);
    act(() => items[0].click());
    expect(m.onCancel).toHaveBeenCalledWith(false);
    m.unmount();
  });
});

describe('MessageInput layout', () => {
  it('reflows an untouched draft when the column narrows and widens, ignoring height changes', () => {
    let notify!: () => void;
    const observe = vi.fn();
    const disconnect = vi.fn();
    vi.stubGlobal('ResizeObserver', class {
      constructor(cb: () => void) { notify = cb; }
      observe = observe;
      disconnect = disconnect;
    });
    vi.stubGlobal('requestAnimationFrame', (callback: FrameRequestCallback) => { callback(0); return 1; });
    vi.stubGlobal('cancelAnimationFrame', vi.fn());
    const m = mount();
    try {
      const draft = m.textarea();
      let width = 840;
      const measure = vi.fn(() => width < 700 ? 100 : 79);
      Object.defineProperties(draft, {
        offsetWidth: { get: () => width },
        scrollHeight: { get: measure },
      });
      m.type('a long draft');
      draft.setSelectionRange(2, 6);
      draft.scrollTop = 12;
      expect(observe).toHaveBeenCalledWith(draft, { box: 'border-box' });
      width = 560;
      notify();
      expect(draft.style.getPropertyValue('--draft-height')).toBe('100px');
      measure.mockClear();
      notify();
      expect(measure).not.toHaveBeenCalled();
      width = 840;
      notify();
      expect(draft.style.getPropertyValue('--draft-height')).toBe('79px');
      expect(draft.value.slice(draft.selectionStart, draft.selectionEnd)).toBe('long');
      expect(draft.scrollTop).toBe(12);
    } finally {
      m.unmount();
      vi.unstubAllGlobals();
    }
    expect(disconnect).toHaveBeenCalled();
  });

  it('keeps the full height of a long draft for CSS to fit to the available space', () => {
    const m = mount();
    const draft = m.textarea();
    // A real textarea's scrollHeight never falls below its current height.
    // The previous measurement must be released before measuring fewer lines.
    Object.defineProperty(draft, 'scrollHeight', { get: () =>
      Math.max(60, parseFloat(draft.style.getPropertyValue('--draft-height')) || 0, draft.value.split('\n').length * 21 + 16) });
    m.type(Array(22).fill('line').join('\n'));
    expect(draft.style.getPropertyValue('--draft-height')).toBe('478px');
    expect(draft.style.height).toBe('');
    m.type('one\ntwo\nthree');
    expect(draft.style.getPropertyValue('--draft-height')).toBe('79px');
    m.type('');
    expect(draft.style.getPropertyValue('--draft-height')).toBe('');
    m.unmount();
  });

  it('starts with two rows and sends a multiline draft with Enter', () => {
    const m = mount();
    expect(m.textarea().rows).toBe(2);
    expect(m.host.querySelector('.chat-input-toolbar')).not.toBeNull();
    m.type('first\nsecond\nthird');
    m.key('Enter');
    expect(m.onSend).toHaveBeenCalledWith('first\nsecond\nthird', undefined, undefined);
    m.unmount();
  });

  it('groups Add with the agent, reserving a separate send cell with the shared mobile targets', () => {
    const m = mount({ plusItems: <li>Workspace</li>, toolbar: <button>Agent</button> });
    const tools = m.host.querySelectorAll('.chat-input-toolbar button');
    expect(tools[0].getAttribute('aria-label')).toBe('Add');
    expect(tools[1].textContent).toBe('Agent');
    const send = () => m.host.querySelector('.chat-input-box > .chat-input-toolbar-send button[type="submit"]');
    expect(send()?.getAttribute('data-variant')).toBe('invisible');
    expect(tools[0].getAttribute('data-size')).toBe(send()?.getAttribute('data-size'));
    m.type('hello');
    expect(send()?.getAttribute('data-variant')).toBe('primary');
    m.unmount();
  });

  it('separates failed uploads from thumbnails and lets each be retried or removed', async () => {
    const upload = vi.mocked(uploadAttachment);
    upload.mockRejectedValueOnce(new Error('unavailable')).mockRejectedValueOnce(new Error('unavailable'))
      .mockResolvedValueOnce({ id: 'success', url: '/uploaded.png' });
    vi.stubGlobal('URL', class extends URL {
      static createObjectURL = (file: File) => 'blob:' + file.name;
      static revokeObjectURL = vi.fn();
    });
    const m = mount({ allowAttachments: true });
    try {
      await act(async () => {});
      const input = m.host.querySelector<HTMLInputElement>('input[type=file]')!;
      const files = ['one.png', 'two.png'].map(name => new File(['image'], name, { type: 'image/png' }));
      Object.defineProperty(input, 'files', { value: files });
      await act(async () => { input.dispatchEvent(new Event('change', { bubbles: true })); });
      const rows = m.host.querySelectorAll('.chat-attachment-error');
      expect(Array.from(rows, row => row.textContent)).toEqual(['one.pngUpload failed', 'two.pngUpload failed']);
      expect(m.host.querySelector('.chat-attachment-chip')).toBeNull();
      act(() => rows[1].querySelector<HTMLButtonElement>('[aria-label="Remove image"]')!.click());
      expect(m.host.textContent).not.toContain('two.png');
      await act(async () => rows[0].querySelector<HTMLButtonElement>('[aria-label="Retry upload"]')!.click());
      expect(upload).toHaveBeenLastCalledWith(files[0], expect.anything());
      expect(m.host.querySelector('.chat-attachment-error')).toBeNull();
      expect(m.host.querySelector('.chat-attachment-chip img')?.getAttribute('src')).toBe('/uploaded.png');
      expect(m.host.querySelector('[aria-label="Send"]')?.getAttribute('data-variant')).toBe('primary');
      expect(m.onSend).not.toHaveBeenCalled();
    } finally {
      m.unmount();
      vi.unstubAllGlobals();
    }
  });
});

describe('MessageInput while a run is live', () => {
  const live = (extra: Partial<Parameters<typeof MessageInput>[0]> = {}) => {
    const onQueue = vi.fn(() => true);
    return { onQueue, ...mount({ running: true, disabled: true, onQueue, ...extra }) };
  };

  it('clears the running hint on the same composer after a local Slack turn', async () => {
    const onLocalSend = vi.fn().mockResolvedValue(true);
    const m = live({ onLocalSend });
    const box = m.textarea();
    expect(box.getAttribute('aria-label')).toBe('Message');
    expect(box.placeholder).toBe('Queue after this step');
    expect(m.host.querySelector('.chat-input-hint')).toBeNull();

    m.render({ onLocalSend });
    expect(m.textarea()).toBe(box);
    expect(box.getAttribute('aria-label')).toBe('Message');
    expect(box.hasAttribute('aria-description')).toBe(false);
    expect(m.host.querySelector('.chat-input-hint')).toBeNull();
    expect(box.placeholder).toBe('Ask a question or type / for commands');
    m.type('next local turn');
    m.key('Enter');
    await act(async () => {});
    expect(onLocalSend).toHaveBeenCalledWith('next local turn');
    expect(m.onQueue).not.toHaveBeenCalled();
    m.unmount();
  });

  // Enter used to do nothing while a run was going, without a word.
  it('queues what is typed as a steer on Enter, and does not send', () => {
    const m = live();
    m.type('  use staging instead ');
    expect(m.host.querySelector('.chat-input-hint')).toBeNull();
    expect(m.textarea().getAttribute('aria-description')).toBe('Queue after this step');
    m.key('Enter');
    expect(m.onQueue.mock.calls).toEqual([['use staging instead', 'steer']]);
    expect(m.onSend).not.toHaveBeenCalled();
    expect(m.textarea().value).toBe('');
    // Nothing typed, nothing queued.
    m.key('Enter');
    expect(m.onQueue).toHaveBeenCalledTimes(1);
    m.unmount();
  });

  // The run ended under the keypress: nothing took the text, so it stays.
  it('keeps what is typed when nothing took it', () => {
    const m = live();
    m.onQueue.mockReturnValueOnce(false);
    m.type('use staging instead');
    m.key('Enter');
    expect(m.onQueue).toHaveBeenCalledTimes(1);
    expect(m.textarea().value).toBe('use staging instead');
    m.unmount();
  });

  it('Queue after this step steers too, and is off while the box is empty', () => {
    const m = live();
    const send = () => m.host.querySelector('button[aria-label="Queue after this step"]') as HTMLButtonElement;
    expect(send().disabled).toBe(true);
    expect(send().dataset.variant).toBe('default');
    m.type('check the logs first');
    expect(send().disabled).toBe(false);
    expect(send().dataset.variant).toBe('primary');
    act(() => send().click());
    expect(m.onQueue.mock.calls).toEqual([['check the logs first', 'steer']]);
    m.unmount();
  });

  it('offers Send after run in the run menu, queued as a follow-up', () => {
    const m = live();
    const item = () => [...m.host.querySelectorAll('li')].find(li => li.textContent === 'Send after run')!;
    expect(item().getAttribute('aria-disabled')).toBe('true');
    m.type('then write the changelog');
    expect(item().getAttribute('aria-disabled')).toBeNull();
    act(() => item().click());
    expect(m.onQueue.mock.calls).toEqual([['then write the changelog', 'follow_up']]);
    expect(m.textarea().value).toBe('');
    m.type('one more thing');
    act(() => m.host.querySelector<HTMLButtonElement>('[role="group"] button[type="submit"]')!.click());
    expect(m.onQueue).toHaveBeenLastCalledWith('one more thing', 'steer');
    act(() => m.host.querySelector<HTMLButtonElement>('button[aria-label="Stop now"]')!.click());
    expect(m.onCancel).toHaveBeenCalledWith(false);
    act(() => [...m.host.querySelectorAll('li')].find(li => li.textContent === 'Stop after turn')!.click());
    expect(m.onCancel).toHaveBeenLastCalledWith(true);
    m.unmount();
  });

  // What sets up a new run cannot ride on one that is already going: the
  // text stays for when it finishes, and the box says why.
  it('keeps /new_skill and /workflow out of a live run', () => {
    const m = live();
    for (const text of ['/new_skill example', '/workflow release 1.2']) {
      m.type(text);
      m.key('Enter');
      expect(m.textarea().value).toBe(text);
    }
    expect(m.onQueue).not.toHaveBeenCalled();
    expect(toastMock.info).toHaveBeenCalledTimes(2);
    m.unmount();
  });
});

describe('skill commands', () => {
  function button(host: HTMLElement, label: string) {
    return [...host.querySelectorAll('button')].find(b => b.textContent === label)!;
  }

  it('offers agent-specific skills alongside commands and inserts the selected name', async () => {
    const m = mount({ agentId: 'a' });
    m.type('/');
    expect([...m.host.querySelectorAll('.slash-group')].map(el => el.textContent)).toEqual(['Commands', 'Skills']);
    m.type('/rev');
    expect(m.host.querySelector('[role=option]')?.textContent).toContain('/lint');
    m.key('Tab');
    expect(m.textarea().value).toBe('/lint ');
    m.type('/lint files');
    await act(async () => { m.key('Enter'); });
    expect(m.onSend).toHaveBeenCalledWith('/lint files', undefined, undefined);
    m.type('/lint');
    m.render({ agentId: 'b' });
    expect(m.host.querySelector('[role=option]')).toBeNull();
    m.unmount();
  });

  it('opens the template without using a model and keeps the draft on cancel', async () => {
    const draft = vi.spyOn(api.agents, 'draftSkill');
    const m = mount({ agentId: 'a' });
    m.type('/new_skill');
    await act(async () => { m.key('Enter'); });
    expect(m.host.querySelector<HTMLTextAreaElement>('[aria-label="SKILL.md"]')?.value).toContain('name: my-skill');
    expect(draft).not.toHaveBeenCalled();
    act(() => button(m.host, 'Cancel').click());
    expect(m.textarea().value).toBe('/new_skill');
    expect(m.onSend).not.toHaveBeenCalled();
    draft.mockRestore();
    m.unmount();
  });

  it('drafts against this chat and only creates the edited private document on confirmation', async () => {
    const draft = vi.spyOn(api.agents, 'draftSkill').mockResolvedValue({ content: 'example draft' });
    const save = vi.spyOn(api.skills, 'create').mockRejectedValueOnce(new Error('Name already taken')).mockResolvedValue({ id: 'new', name: 'Draft', description: '', revision: 'new.1' });
    const m = mount({ agentId: 'a' });
    m.type('/new_skill reuse our checklist');
    await act(async () => { m.key('Enter'); });
    expect(draft).toHaveBeenCalledWith('a', 'reuse our checklist', 's1', expect.any(AbortSignal));
    const editor = m.host.querySelector<HTMLTextAreaElement>('[aria-label="SKILL.md"]')!;
    expect(editor.value).toBe('example draft');
    act(() => { valueSetter.call(editor, 'edited checklist'); editor.dispatchEvent(new Event('input', { bubbles: true })); });
    act(() => button(m.host, 'Preview').click());
    expect(m.host.querySelector('.skill-draft-preview')?.textContent).toBe('edited checklist');
    expect(save).not.toHaveBeenCalled();
    await act(async () => button(m.host, 'Create private skill').click());
    expect(m.host.textContent).toContain('Name already taken');
    await act(async () => button(m.host, 'Create private skill').click());
    expect(save).toHaveBeenLastCalledWith({ content: 'edited checklist', scope: 'private' });
    expect(m.host.querySelector('[role=dialog]')).toBeNull();
    expect(m.textarea().value).toBe('');
    expect(m.onSend).not.toHaveBeenCalled();
    draft.mockRestore();
    save.mockRestore();
    m.unmount();
  });
});

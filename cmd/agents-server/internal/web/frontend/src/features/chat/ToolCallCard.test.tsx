// @vitest-environment jsdom
import { describe, it, expect, beforeAll, afterAll, vi } from 'vitest';
import { act, type ButtonHTMLAttributes, type ReactNode, type Ref, type TextareaHTMLAttributes } from 'react';
import { createRoot } from 'react-dom/client';

// Primer ships CSS the node loader cannot import; the card's pieces are plain
// elements here — a menu renders its items inline, so a test can click them —
// and the markdown pipeline (a worker) is not what this test is about.
vi.mock('@primer/react', () => {
  const ActionList = ({ children }: { children?: ReactNode }) => <ul>{children}</ul>;
  ActionList.Item = ({ children, onSelect }: { children?: ReactNode; onSelect?: () => void }) => <li><button type="button" onClick={onSelect}>{children}</button></li>;
  ActionList.Description = () => null;
  const ActionMenu = ({ children }: { children?: ReactNode }) => <>{children}</>;
  ActionMenu.Button = ({ children }: { children: ReactNode }) => <button aria-haspopup="menu">{children}</button>;
  ActionMenu.Anchor = ({ children }: { children?: ReactNode }) => <>{children}</>;
  ActionMenu.Overlay = ({ children }: { children?: ReactNode }) => <>{children}</>;
  return {
    ActionList, ActionMenu,
    Spinner: () => null,
    Button: ({ children, onClick }: { children?: ReactNode; onClick?: () => void }) => <button type="button" onClick={onClick}>{children}</button>,
    ButtonGroup: ({ children }: { children?: ReactNode }) => <>{children}</>,
    IconButton: ({ 'aria-label': label, onClick }: ButtonHTMLAttributes<HTMLButtonElement>) => <button type="button" aria-label={label} onClick={onClick} />,
    Label: ({ children }: { children?: ReactNode }) => <span>{children}</span>,
    Textarea: ({ block: _block, resize: _resize, ...rest }: { block?: boolean; resize?: string } & TextareaHTMLAttributes<HTMLTextAreaElement> & { ref?: Ref<HTMLTextAreaElement> }) => <textarea {...rest} />,
  };
});
vi.mock('@/lib/markdown', () => ({ useAsyncMarkdown: () => '' }));
vi.mock('@/features/chat/WorkflowSpecBody', () => ({ WorkflowSpecBody: () => null }));
import { ProcessTimeline } from './ProcessTimeline';
import { ChatSessionProvider, deriveChatTasks, type ChatActions, type ChatSessionState } from '@/features/chat/ChatSessionContext';
import { ToolCallCard } from '@/features/chat/ToolCallCard';
import type { ToolCall } from '@/lib/timeline';

const g = globalThis as Record<string, unknown>;
let savedActEnv: unknown;
beforeAll(() => { savedActEnv = g.IS_REACT_ACT_ENVIRONMENT; g.IS_REACT_ACT_ENVIRONMENT = true; });
afterAll(() => { if (savedActEnv === undefined) delete g.IS_REACT_ACT_ENVIRONMENT; else g.IS_REACT_ACT_ENVIRONMENT = savedActEnv; });

const SESSION: ChatSessionState = { sessionId: 's1', running: true, compacting: false, agentAvatars: {} };
const noop = () => {};
const resolve = async () => {};

function mount(toolCall: ToolCall, stale?: boolean, onInspectTask?: (taskId: string) => void, im = false, reviewBlocked = false) {
  const approve = vi.fn();
  const reject = vi.fn();
  const actions: ChatActions = { approve, reject, openTrace: noop, inspectTask: noop, retryTask: resolve, stopTask: resolve, dismissTask: resolve };
  const host = document.createElement('div');
  document.body.appendChild(host);
  const root = createRoot(host);
  act(() => {
    root.render(
      <ChatSessionProvider session={{ ...SESSION, im }} actions={actions} tasks={deriveChatTasks({})}>
        <ToolCallCard toolCall={toolCall} live reviewBlocked={reviewBlocked} stale={stale} onInspectTask={onInspectTask} />
      </ChatSessionProvider>,
    );
  });
  // The decision buttons by their words; the reject menu's unlabelled caret is left out.
  const buttons = () => ([...host.querySelectorAll('.ToolCallCard-approval button')] as HTMLButtonElement[]).filter(b => b.textContent);
  const click = (label: string) => act(() => buttons().find(b => b.textContent === label)!.click());
  return { host, approve, reject, buttons, click, unmount: () => { act(() => root.unmount()); host.remove(); } };
}

const identity = { run_id: 'r', approval_id: 'pause' };
const pending = (tool_name: string, args: Record<string, unknown>): ToolCall => ({
  tool_call_id: 'c1', tool_name, arguments: JSON.stringify(args), needs_approval: true,
  approvalRunId: identity.run_id, approval_id: identity.approval_id,
} as ToolCall);

it('blocks stale decisions from both buttons and keyboard shortcuts', () => {
  const blocked = mount(pending('exec_command', { cmd: 'ls' }), false, undefined, false, true);
  expect(blocked.buttons()).toHaveLength(0);
  const header = blocked.host.querySelector('.disclosure-header')!;
  for (const key of ['y', 'n']) header.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true }));
  expect(blocked.approve).not.toHaveBeenCalled();
  expect(blocked.reject).not.toHaveBeenCalled();
  blocked.unmount();
});

it('reveals the failed output and individual elapsed time when the group opens', () => {
  const m = mount({ tool_call_id: 'failed', tool_name: 'search', arguments: '{}', status: 'completed',
    output: 'Timed out', is_error: true, timing: { start: 100, end: 1500 } });
  expect(m.host.querySelector('.disclosure-header')?.getAttribute('aria-expanded')).toBe('true');
  expect(m.host.querySelector('.tool-elapsed')?.textContent).toBe('1.4s');
  expect(m.host.textContent).toContain('Timed out');
  m.unmount();
});

describe('ToolCallCard approval', () => {
  it('reserves confirmation for the requester in Slack, including keyboard approval', () => {
    const m = mount({ ...pending('schedule_followup', {}), approvalRunId: 'r', approval_id: 'current', requester_confirmation: true }, false, undefined, true);
    expect(m.host.textContent).toContain('Waiting for the requester');
    expect(m.buttons().map(b => b.textContent)).toEqual(['Reject', 'Reject with reason…']);
    act(() => { m.host.querySelector('.disclosure-header')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'y', bubbles: true })); });
    expect(m.approve).not.toHaveBeenCalled();
    m.unmount();
  });

  it('keeps review advice separate from command authority', () => {
    const m = mount({ ...pending('exec_command', { cmd: 'pwd' }), once_only: true, command_review: 'block' });
    expect(m.host.textContent).toContain('Reviewer recommends rejecting');
    expect(m.host.textContent).not.toContain('Trust this command');
    expect(m.approve).not.toHaveBeenCalled();
    m.unmount();
  });

  it('binds ordinary command trust, keyboard approval and rejection to the displayed pause', () => {
    const decision = { run_id: 'r', approval_id: 'current' };
    const m = mount({ ...pending('exec_command', { cmd: 'ls' }), approvalRunId: 'r', approval_id: 'current' });
    m.click('Approve once');
    m.click('Trust this command');
    m.click('Trust all this session');
    act(() => { m.host.querySelector('.disclosure-header')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'y', bubbles: true })); });
    expect(m.approve.mock.calls).toEqual(['once', 'same', 'all', 'once'].map(scope => ['c1', scope, decision]));
    m.click('Reject');
    expect(m.reject).toHaveBeenCalledWith('c1', undefined, decision);
    m.unmount();
  });

  it('does not downgrade a versioned ordinary call with a missing run ID', () => {
    const m = mount({ ...pending('exec_command', { cmd: 'ls' }), approvalRunId: undefined, approval_id: 'current' });
    expect(m.buttons()).toEqual([]);
    expect(m.host.textContent).toContain('Missing approval details');
    m.unmount();
  });

  it('withholds decisions for an ordinary call without a pause version', () => {
    const m = mount({ ...pending('read_file', { path: 'a' }), approval_id: undefined });
    expect(m.buttons()).toEqual([]);
    expect(m.host.textContent).toContain('Missing approval details');
    m.unmount();
  });

  it('ties both IM decisions to this run and never offers command trust', () => {
    const m = mount({ ...pending('exec_command', { cmd: 'ls' }), approvalRunId: 'r', approval_id: 'pause-2' }, false, undefined, true);
    expect(m.buttons().map(b => b.textContent)).toEqual(['Approve once', 'Reject', 'Reject with reason…']);
    m.click('Approve once');
    m.click('Reject');
    expect(m.approve).toHaveBeenCalledWith('c1', 'once', { run_id: 'r', approval_id: 'pause-2' });
    expect(m.reject).toHaveBeenCalledWith('c1', undefined, { run_id: 'r', approval_id: 'pause-2' });
    m.unmount();
  });

  it('does not approve an IM call without its pause version, even with the keyboard shortcut', () => {
    const m = mount({ ...pending('exec_command', { cmd: 'ls' }), approvalRunId: 'r', approval_id: undefined }, false, undefined, true);
    expect(m.buttons()).toEqual([]);
    expect(m.host.textContent).toContain('Missing approval details');
    act(() => { m.host.querySelector('.disclosure-header')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'y', bubbles: true })); });
    expect(m.approve).not.toHaveBeenCalled();
    m.unmount();
  });

  it('offers exec_command its three trust tiers and a reject, each sending its scope', () => {
    const m = mount(pending('exec_command', { cmd: 'ls -la' }));
    expect(m.host.querySelector('[aria-haspopup="menu"]')?.textContent).toBe('Trust for this session');
    expect(m.buttons().map(b => b.textContent)).toEqual(['Approve once', 'Reject', 'Reject with reason…', 'Trust for this session', 'Trust this command', 'Trust all this session']);
    const header = m.host.querySelector('.disclosure-header')!;
    expect(header.getAttribute('aria-disabled')).toBe('true');
    expect(header.querySelector('.disclosure-chevron')).toBeNull();
    m.click('Approve once');
    m.click('Trust this command');
    m.click('Trust all this session');
    expect(m.approve.mock.calls).toEqual([['c1', 'once', identity], ['c1', 'same', identity], ['c1', 'all', identity]]);
    m.click('Reject');
    expect(m.reject).toHaveBeenCalledWith('c1', undefined, identity);
    m.unmount();
  });

  // The reason is what the model reads as the rejected call's output: typed
  // in the card, sent with the rejection.
  it('Reject with reason sends the typed reason', () => {
    const m = mount(pending('exec_command', { cmd: 'make deploy' }));
    expect(m.host.querySelector('textarea')).toBeNull();
    m.click('Reject with reason…');
    const box = m.host.querySelector('textarea') as HTMLTextAreaElement;
    const key = (k: string, init: KeyboardEventInit = {}) => act(() => {
      box.dispatchEvent(new KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true, ...init }));
    });
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(box, '  use staging ');
      box.dispatchEvent(new Event('input', { bubbles: true }));
    });
    // An IME's Enter confirms the composition — Safari marks the one after
    // compositionend with keyCode 229 alone — and its Escape cancels the
    // composition, not the box; Shift+Enter is a new line.
    key('Enter', { isComposing: true });
    key('Enter', { keyCode: 229 });
    key('Escape', { isComposing: true });
    key('Enter', { shiftKey: true });
    expect(m.reject).not.toHaveBeenCalled();
    expect(m.host.querySelector('textarea')).not.toBeNull();
    key('Enter');
    expect(m.reject.mock.calls).toEqual([['c1', 'use staging', identity]]);
    m.unmount();
  });

  // A reason typed and then the Reject button clicked: the reason goes with it.
  it('Reject sends the reason the open box holds', () => {
    const m = mount(pending('exec_command', { cmd: 'make deploy' }));
    m.click('Reject with reason…');
    const box = m.host.querySelector('textarea') as HTMLTextAreaElement;
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(box, 'wrong target');
      box.dispatchEvent(new Event('input', { bubbles: true }));
    });
    m.click('Reject');
    expect(m.reject.mock.calls).toEqual([['c1', 'wrong target', identity]]);
    m.unmount();
  });

  it('Escape closes the reason box without rejecting, and an empty reason is a plain reject', () => {
    const m = mount(pending('exec_command', { cmd: 'ls' }));
    m.click('Reject with reason…');
    const key = (k: string) => act(() => {
      m.host.querySelector('textarea')!.dispatchEvent(new KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true }));
    });
    key('Escape');
    expect(m.host.querySelector('textarea')).toBeNull();
    expect(m.reject).not.toHaveBeenCalled();
    m.click('Reject with reason…');
    key('Enter');
    expect(m.reject.mock.calls).toEqual([['c1', undefined, identity]]);
    m.unmount();
  });

  it('offers any other tool one approve, named for what it does', () => {
    const a = mount({ ...pending('memory_write', { path: 'agent/k', text: 't' }), memory_preview: { path: 'agent/k', after: 't', version: 'v123' } });
    expect(a.host.textContent).toContain('Version v123');
    expect(a.buttons().map(b => b.textContent)).toEqual(['Approve', 'Reject', 'Reject with reason…']);
    a.click('Approve');
    expect(a.approve).toHaveBeenCalledWith('c1', 'once', identity);
    a.unmount();
    const b = mount(pending('apply_patch', { patch: 'edit' }));
    b.click('Reject with reason…');
    const box = b.host.querySelector('textarea') as HTMLTextAreaElement;
    expect(box.placeholder).toContain('The model reads this');
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(box, 'split step 2');
      box.dispatchEvent(new Event('input', { bubbles: true }));
    });
    act(() => { box.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })); });
    expect(b.reject.mock.calls).toEqual([['c1', 'split step 2', identity]]);
    b.unmount();
    const c = mount(pending('save_workflow', { name: 'w' }));
    expect(c.buttons()[0].textContent).toBe('Save workflow');
    c.unmount();
  });

  it.each([['Channel only', 'chat'], ['Save to Agent', 'agent']])('binds %s to the exact IM pause', (label, scope) => {
    const path = 'agent/MEMORY.md';
    const card = mount({ ...pending('memory_append', { path }), approvalRunId: 'r', approval_id: 'p',
      memory_preview: { path, version: 'old', before: 'Existing', after: 'ExistingNew fact',
        alternative: { path: 'chat/MEMORY.md', version: 'new' } } }, false, undefined, true);
    expect(card.host.textContent).toContain('New fact');
    expect(card.host.textContent).not.toContain('Existing');
    expect(card.host.textContent).toContain('all current and future channels');
    expect(card.host.textContent).toContain('chat/MEMORY.md');
    act(() => { card.host.querySelector('.disclosure-header')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'y', bubbles: true })); });
    expect(card.approve).not.toHaveBeenCalled();
    card.click(label);
    expect(card.approve).toHaveBeenCalledWith('c1', 'once', { run_id: 'r', approval_id: 'p', memory_scope: scope });
    card.unmount();
  });

  it('explains which Slack threads will see a reviewed note', () => {
    for (const [path, hint] of [['chat/MEMORY.md', 'Other threads in this channel or DM'], ['session/notes.md', 'Only this thread']]) {
      const card = mount({ ...pending('memory_append', { path }), memory_preview: { path, after: 'Draft' } }, false, undefined, true);
      expect(card.host.textContent).toContain(hint);
      card.unmount();
    }
    const path = 'session/notes.md';
    const ordinary = mount({ ...pending('memory_append', { path }), memory_preview: { path, after: 'Draft' } });
    expect(ordinary.host.textContent).not.toContain('Slack');
    ordinary.unmount();
  });

  it('reviews server paths and source changes including the exact delete set', () => {
    const path = 'agent/notes.md';
    const edit = mount({ ...pending('memory_edit', { path }), memory_preview: { path, before: 'shared\nold', after: 'shared\nnew' } });
    expect(edit.host.textContent).toContain('Everyone using this agent');
    expect(edit.host.textContent).toContain('Slack cannot access');
    expect(edit.host.querySelector('.diff-del')?.textContent).toBe('-old');
    expect(edit.host.querySelector('.diff-add')?.textContent).toBe('+new');
    edit.unmount();
    const move = mount({ ...pending('memory_move', { path }), memory_preview: { path, destination: 'agent/projects/notes.md' } });
    expect(move.host.textContent).toContain('agent/notes.md → agent/projects/notes.md');
    move.unmount();
    const paths = ['user/a/one', 'user/a/two'];
    const del = mount({ ...pending('memory_delete', { path: 'user/a/' }), memory_preview: { path: 'user/a/', paths } });
    expect(del.host.querySelector('pre')?.textContent).toBe(paths.join('\n'));
    del.click('Approve');
    expect(del.approve).toHaveBeenCalledWith('c1', 'once', identity);
    del.unmount();
  });

  it('only offers rejection for a legacy, incomplete or invalid memory proposal, even with y', () => {
    for (const call of [
      pending('memory_write', { key: 'old', text: 'legacy' }),
      { ...pending('memory_delete', { path: 'user/a/' }), memory_preview: { path: 'user/a/' } },
      { ...pending('memory_append', { path: 'agent/k' }), memory_preview: { path: 'agent/k', error: 'locked' } },
    ]) {
      const card = mount(call);
      expect(card.buttons().map(b => b.textContent)).toEqual(['Reject', 'Reject with reason…']);
      expect(card.host.textContent).toContain('propose the change again');
      act(() => { card.host.querySelector('.disclosure-header')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'y', bubbles: true })); });
      expect(card.approve).not.toHaveBeenCalled();
      card.unmount();
    }
  });

  // With the card focused, y approves (once, for a command) and n opens the
  // reason box; a key typed into the box itself is text, not a decision.
  it('takes y and n from the keyboard while the card has focus', () => {
    const m = mount(pending('exec_command', { cmd: 'ls' }));
    const header = m.host.querySelector('.disclosure-header') as HTMLElement;
    const key = (el: Element, key: string) => act(() => { el.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true })); });
    header.focus();
    key(header, 'n');
    const box = m.host.querySelector('textarea');
    expect(box).not.toBeNull();
    key(box!, 'y');
    key(box!, 'n');
    expect(m.approve).not.toHaveBeenCalled();
    key(header, 'y');
    expect(m.approve).toHaveBeenCalledWith('c1', 'once', identity);
    expect(document.activeElement).toBe(header);
    m.unmount();
    const other = mount(pending('apply_patch', { path: 'a' }));
    key(other.host.querySelector('.disclosure-header')!, 'y');
    expect(other.approve).toHaveBeenCalledWith('c1', 'once', identity);
    other.unmount();
  });

  // The decision unmounts the buttons; focus lands on the card's header, not
  // on <body>.
  it('moves focus to the card before a decision unmounts its buttons', () => {
    const m = mount(pending('exec_command', { cmd: 'ls' }));
    m.click('Reject');
    expect(document.activeElement).toBe(m.host.querySelector('.disclosure-header'));
    m.unmount();
  });

  // A call an abandoned pause never ran offers no decision and says why.
  it('a not-run call offers no decision and names the reason', () => {
    const m = mount({ ...pending('exec_command', { cmd: 'ls' }), status: 'not_run', not_run: 'superseded' });
    expect(m.buttons()).toEqual([]);
    expect(m.host.textContent).toContain('not run — superseded by a newer message');
    m.unmount();
    const s = mount({ ...pending('exec_command', { cmd: 'ls' }), status: 'not_run', not_run: 'stopped' });
    expect(s.host.textContent).toContain('not run — stopped');
    s.unmount();
  });

  it('shows the command as typed, with its working directory', () => {
    const m = mount(pending('exec_command', { cmd: 'make test', workdir: 'src' }));
    expect(m.host.querySelector('.disclosure-body pre')?.textContent).toBe('cd src && make test');
    m.unmount();
  });

  it('never elides the command being approved or duplicates it in the header', () => {
    const cmd = 'echo output\n'.repeat(1000);
    const m = mount(pending('exec_command', { cmd }));
    expect(m.host.querySelector('pre')?.textContent).toBe(cmd);
    expect(m.host.querySelector('.ToolCallCard-tasktitle')).toBeNull();
    m.unmount();
  });
});

describe('ToolCallCard checklist', () => {
  const done = (): ToolCall => ({
    tool_call_id: 'c1', tool_name: 'todo_write', status: 'completed', output: 'ok',
    arguments: JSON.stringify({ todos: [{ content: 'read it', status: 'completed' }, { content: 'fix it', status: 'in_progress' }] }),
  } as ToolCall);

  // The newest list opens on its own; an older one is history and stays folded
  // behind its "1/2 done".
  it('opens the newest checklist and folds a stale one', () => {
    const fresh = mount(done());
    expect(fresh.host.querySelector('.disclosure-header')?.getAttribute('aria-expanded')).toBe('true');
    expect(fresh.host.querySelectorAll('.ToolCallCard-todo').length).toBe(2);
    fresh.unmount();
    const old = mount(done(), true);
    expect(old.host.querySelector('.disclosure-header')?.getAttribute('aria-expanded')).toBe('false');
    expect(old.host.textContent).toContain('1/2 done');
    old.unmount();
  });
});

describe('ToolCallCard background command', () => {
  // The approval card says what is being approved: a run in the background.
  it('tags a background exec_command and leaves a foreground one plain', () => {
    const bg = mount(pending('exec_command', { cmd: 'make test', background: true }));
    expect(bg.host.querySelector('.disclosure-header')?.textContent).toContain('background');
    bg.unmount();
    const fg = mount(pending('exec_command', { cmd: 'make test' }));
    expect(fg.host.querySelector('.disclosure-header')?.textContent).not.toContain('background');
    fg.unmount();
  });

  // The exec_command card is its task's anchor, as a spawn_task card is
  // (invariant 97): Inspect opens the task its result named.
  it('offers Inspect for the task its result named', () => {
    const inspect = vi.fn();
    const card: ToolCall = {
      tool_call_id: 'c1', tool_name: 'exec_command', status: 'completed', output: 'task_id: t9',
      arguments: JSON.stringify({ cmd: 'make test', background: true }), extra: { task_id: 't9' },
    } as ToolCall;
    const m = mount(card, undefined, inspect);
    const header = m.host.querySelector('.disclosure-header')!;
    expect(header.tagName).toBe('BUTTON');
    expect(header.querySelector('button')).toBeNull();
    act(() => m.host.querySelector<HTMLButtonElement>('button[aria-label="Inspect task"]')!.click());
    expect(inspect).toHaveBeenCalledWith('t9');
    expect(header.getAttribute('aria-expanded')).toBe('false');
    m.unmount();
  });
});

describe('tool output in a process group', () => {
  const running: ToolCall = {
    tool_call_id: 'c1', tool_name: 'exec_command', arguments: '{"cmd":"make test"}',
    output: null, status: null, progress: 'working\n'.repeat(100),
  };
  const done = { ...running, progress: '', output: 'all tests passed', status: 'completed' };
  function timeline() {
    const host = document.createElement('div');
    const root = createRoot(host);
    const actions: ChatActions = { openTrace: noop, inspectTask: noop, retryTask: resolve, stopTask: resolve, dismissTask: resolve };
    const render = (tc: ToolCall, reading = false, live = true) => act(() => root.render(
      <ChatSessionProvider session={SESSION} actions={actions} tasks={deriveChatTasks({})}>
        <ProcessTimeline parts={[{ type: 'tools', toolCalls: [tc] }]} live={live} reasoning={null} reading={reading} />
      </ChatSessionProvider>,
    ));
    return { host, render, unmount: () => act(() => root.unmount()) };
  }

  it('does not report execution while a command may still be under review', () => {
    const t = timeline();
    t.render({ ...running, progress: undefined });
    expect(t.host.textContent).toContain('Processing command…');
    expect(t.host.textContent).not.toMatch(/running/i);
    t.render(running);
    expect(t.host.textContent).toContain('Running exec_command…');
    t.unmount();
  });

  it('keeps both disclosures open for a reader through completion and history sync', () => {
    const t = timeline();
    t.render({ ...running, approval_id: 'v', status: 'approved' });
    const header = t.host.querySelector('.disclosure-header');
    expect(header?.getAttribute('aria-expanded')).toBe('true');
    t.render({ ...running, approval_id: 'v', status: 'approved' }, true);
    t.render({ ...done, approval_id: 'v' });
    t.render(done, false, false);
    expect(t.host.querySelector('.disclosure-header')).toBe(header);
    expect(t.host.textContent).toContain(done.output);
    expect(t.host.textContent).not.toContain('working');
    t.unmount();
  });

  it('keeps an explicitly paused view even when the tool returns an empty result', () => {
    const t = timeline();
    t.render(running);
    const earlier = [...t.host.querySelectorAll('button')].find(b => b.textContent === 'Show earlier output')!;
    act(() => earlier.click());
    t.render({ ...done, output: '' }, false, false);
    expect(t.host.textContent).toContain('View result');
    expect(t.host.textContent).toContain('working');
    t.unmount();
  });

  it('respects a manual fold during progress and still auto-folds the group while following', () => {
    const t = timeline();
    t.render(running);
    act(() => t.host.querySelector<HTMLButtonElement>('.disclosure-header')!.click());
    t.render({ ...running, progress: 'next log line' }, true);
    expect(t.host.querySelector('.disclosure-body')).toBeNull();
    t.render(done, false, false);
    expect(t.host.querySelector('.process-group-toggle')?.getAttribute('aria-expanded')).toBe('false');
    t.unmount();
  });
});

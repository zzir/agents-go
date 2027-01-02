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
    Button: ({ children, onClick, disabled }: ButtonHTMLAttributes<HTMLButtonElement>) => <button type="button" disabled={disabled} onClick={onClick}>{children}</button>,
    ButtonGroup: ({ children }: { children?: ReactNode }) => <>{children}</>,
    IconButton: ({ 'aria-label': label, onClick }: ButtonHTMLAttributes<HTMLButtonElement>) => <button type="button" aria-label={label} onClick={onClick} />,
    Label: ({ children }: { children?: ReactNode }) => <span>{children}</span>,
    Textarea: ({ block: _block, resize: _resize, ...rest }: { block?: boolean; resize?: string } & TextareaHTMLAttributes<HTMLTextAreaElement> & { ref?: Ref<HTMLTextAreaElement> }) => <textarea {...rest} />,
  };
});
const access = vi.hoisted(() => ({ management_approval: true }));
vi.mock('@/lib/me', () => ({ useMe: () => ({ me: access }) }));
vi.mock('@/lib/markdown', () => ({ useHighlightedCode: () => '', useAsyncMarkdown: () => '' }));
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

function rowToggle(host: HTMLElement, name: string) {
  return [...host.querySelectorAll<HTMLButtonElement>('.disclosure-body button[aria-expanded]')]
    .find(b => (b.getAttribute('aria-label') || b.textContent).trim().startsWith(name));
}

it('blocks stale decisions from both buttons and keyboard shortcuts', () => {
  const blocked = mount(pending('exec_command', { cmd: 'ls' }), false, undefined, false, true);
  expect(blocked.buttons()).toHaveLength(0);
  const header = blocked.host.querySelector('.disclosure-header')!;
  for (const key of ['y', 'n']) header.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true }));
  expect(blocked.approve).not.toHaveBeenCalled();
  expect(blocked.reject).not.toHaveBeenCalled();
  blocked.unmount();
});

it('combines command and output in one block with two independent copy targets', async () => {
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal('navigator', { clipboard: { writeText } });
  const cmd = 'export ENV="test"\necho "$ENV"';
  const card = mount({ ...pending('exec_command', { cmd }), status: 'completed', output: 'test\n' });
  try {
    const header = card.host.querySelector<HTMLButtonElement>('.disclosure-header')!;
    act(() => header.click());
    const block = card.host.querySelector('.ToolCallCard-output')!;
    expect(card.host.querySelectorAll('.ToolCallCard-output')).toHaveLength(1);
    expect(block.querySelectorAll('.ToolCallCard-row')).toHaveLength(2);
    expect(block.querySelector('.ToolCallCard-output-label')).toBeNull();
    expect(block.querySelector('[role="img"][aria-label="Command"]')?.textContent).toBe('$');
    expect(block.querySelector('[role="img"][aria-label="Output"]')?.textContent).toBe('↳');
    expect([...block.querySelectorAll('pre')].map(pre => pre.textContent)).toEqual([cmd, 'test\n']);
    await act(async () => block.querySelector<HTMLButtonElement>('[aria-label="Copy command"]')!.click());
    await act(async () => block.querySelector<HTMLButtonElement>('[aria-label="Copy output"]')!.click());
    expect(writeText.mock.calls).toEqual([[cmd], ['test\n']]);
    expect(header.getAttribute('aria-expanded')).toBe('true');
  } finally {
    card.unmount();
    vi.unstubAllGlobals();
  }
});

it('keeps tool titles and output languages separate from the summary', () => {
  const card = mount({ ...pending('read_file', { path: 'main.go' }), status: 'completed',
    title: 'Inspected source', summary: 'Read 12 lines', output: 'package main' });
  const header = card.host.querySelector<HTMLButtonElement>('.disclosure-header')!;
  expect(header.textContent).toContain('Inspected source');
  expect(header.textContent).toContain('Read 12 lines');
  expect(card.host.querySelector('pre')).toBeNull();
  act(() => header.click());
  const block = card.host.querySelector('.ToolCallCard-output')!;
  expect(block.querySelector('[role="img"][aria-label="Arguments"]')?.getAttribute('title')).toContain('JSON');
  expect(block.querySelector('[role="img"][aria-label="Output"]')?.getAttribute('title')).toContain('Go');
  expect([...block.querySelectorAll('pre')].map(pre => pre.textContent)).toEqual([JSON.stringify({ path: 'main.go' }, null, 2), 'package main']);
  expect(rowToggle(card.host, 'Arguments')).toBeUndefined();
  card.unmount();
});

it.each([
  { limit: 'five lines', args: { query: 'test', path: 'src', offset: 50, count: 10 } },
  { limit: '240 characters', args: { query: 'x'.repeat(241) } },
])('folds arguments exceeding $limit while keeping the output visible and the full input copyable', async ({ args }) => {
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal('navigator', { clipboard: { writeText } });
  const input = JSON.stringify(args, null, 2);
  const card = mount({ tool_name: 'search', tool_call_id: 's', arguments: JSON.stringify(args), status: 'completed', output: '2 matches' });
  try {
    act(() => card.host.querySelector<HTMLButtonElement>('.disclosure-header')!.click());
    const toggle = rowToggle(card.host, 'Arguments')!;
    expect(toggle.getAttribute('aria-expanded')).toBe('false');
    expect(card.host.textContent).not.toContain(input);
    expect(card.host.textContent).toContain('2 matches');
    await act(async () => card.host.querySelector<HTMLButtonElement>('button[aria-label="Copy arguments"]')!.click());
    expect(writeText).toHaveBeenCalledExactlyOnceWith(input);
    act(() => toggle.click());
    expect(rowToggle(card.host, 'Arguments')?.getAttribute('aria-expanded')).toBe('true');
    expect(card.host.textContent).toContain(input);
    expect(card.host.textContent).toContain('2 matches');
  } finally {
    card.unmount();
    vi.unstubAllGlobals();
  }
});

it('shows the full arguments while a tool awaits approval', () => {
  const args = { path: 'main.go', content: 'long text'.repeat(1000) };
  const card = mount(pending('write_file', args));
  expect(rowToggle(card.host, 'Arguments')).toBeUndefined();
  expect(card.host.querySelector('pre')?.textContent).toBe(JSON.stringify(args, null, 2));
  card.click('Approve');
  expect(card.approve).toHaveBeenCalledWith('c1', 'once', identity);
  card.unmount();
});

it.each(['*** Delete File: gone.txt', '*** Update File: a.go\n*** Move to: b.go'])(
  'keeps the operation visible for a patch without a text hunk (%s)', operation => {
    const card = mount(pending('apply_patch', { patch: '*** Begin Patch\n' + operation + '\n*** End Patch' }));
    expect(card.host.querySelector('pre')?.textContent).toBe(operation);
    expect(card.host.querySelector('button[aria-label="Copy code"]')).not.toBeNull();
    card.unmount();
  });

it('keeps the middle of a large patch visible during approval', () => {
  const diff = Array.from({ length: 60 }, (_, i) => '+' + i + 'x'.repeat(140)).join('\n');
  const card = mount(pending('apply_patch', { patch: '*** Begin Patch\n*** Add File: a.txt\n' + diff + '\n*** End Patch' }));
  expect(card.host.querySelector('pre')?.textContent).toBe(diff);
  expect(card.host.querySelector('button[aria-label="Copy code"]')).not.toBeNull();
  card.unmount();
});

it('shows the target and explicit changed lines for a patch', () => {
  const card = mount(pending('apply_patch', { patch: '*** Begin Patch\n*** Update File: a.go\n@@\n-old\n+new\n+line\n*** End Patch' }));
  expect(card.host.querySelector('.ToolCallCard-tasktitle')?.textContent).toBe('a.go');
  expect(card.host.querySelector('.ToolCallCard-changes')?.textContent).toBe('+2 −1');
  expect(card.host.querySelector('[role="img"][aria-label="Patch"]')).not.toBeNull();
  expect(card.host.querySelector('button[aria-label="Copy code"]')).not.toBeNull();
  expect(card.host.querySelector('pre')?.textContent).toBe('@@\n-old\n+new\n+line');
  card.unmount();
});

it.each([
  [6, false, undefined],
  [99, false, undefined],
  [100, false, '0.1s'],
  [12, true, '12ms'],
] as const)('renders the appropriate tool duration for %ims (error %s)', (ms, failed, expected) => {
  const m = mount({ tool_call_id: 'fast', tool_name: 'memory_view', arguments: '{}', status: 'completed',
    output: 'result', is_error: failed, timing: { start: 50, end: 50 + ms } });
  expect(m.host.querySelector('.tool-elapsed')?.textContent).toBe(expected);
  m.unmount();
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

  it('withholds management decisions and the key field from a token-only client', () => {
    access.management_approval = false;
    try {
      const card = mount({ ...pending('configure_sandbox', {}), management_preview: {
        id: 'o', action: 'create', resource: 'sandboxes', scope: 'site', credential: 'E2B API key',
      } });
      expect(card.buttons()).toHaveLength(0);
      expect(card.host.querySelector('input[type=password]')).toBeNull();
      expect(card.host.textContent).toContain('Sign in as the conversation owner');
      card.unmount();
    } finally {
      access.management_approval = true;
    }
  });

  it('keeps the E2B credential out of the preview and sends it only with this decision', () => {
    const preview = {
      resource: 'sandboxes', id: 'operation', scope: 'site', action: 'create',
      after: { name: 'demo', type: 'e2b' }, credential: 'E2B API key',
    };
    const card = mount({ ...pending('configure_sandbox', { operation: 'create' }), management_preview: preview });
    const field = card.host.querySelector<HTMLInputElement>('input[type=password]')!;
    expect(field.getAttribute('aria-label')).toBe('E2B API key');
    expect(card.buttons()[0].disabled).toBe(true);
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(field, 'test-only-key');
      field.dispatchEvent(new Event('input', { bubbles: true }));
    });
    expect(card.host.textContent).not.toContain('test-only-key');
    expect(JSON.stringify(preview)).not.toContain('test-only-key');
    card.click('Approve once');
    expect(card.approve.mock.calls).toEqual([['c1', 'once', { ...identity, management_credential: 'test-only-key' }]]);
    card.unmount();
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
    const c = mount({ ...pending('configure_workflow', { operation: 'create' }), management_preview: {
      resource: 'workflows', id: 'o', scope: 'private', action: 'create', after: { name: 'w', steps: [] },
    } });
    expect(c.buttons()[0].textContent).toBe('Approve once');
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
    tool_call_id: 'c1', tool_name: 'todo_write', status: 'completed', output: 'Checklist updated: 2 items (1 completed, 1 in progress, 0 pending).',
    arguments: JSON.stringify({ todos: [{ content: 'read it', status: 'completed' }, { content: 'fix it', status: 'in_progress' }] }),
  } as ToolCall);

  // The newest list opens on its own; an older one is history and stays folded
  // behind its "1/2 done".
  it('opens the newest checklist and folds a stale one', () => {
    const fresh = mount(done());
    expect(fresh.host.querySelector('.disclosure-header')?.getAttribute('aria-expanded')).toBe('true');
    expect(fresh.host.querySelectorAll('.ToolCallCard-todo').length).toBe(2);
    expect(fresh.host.querySelector('.ToolCallCard-receipt')?.textContent).toContain('Checklist updated');
    fresh.unmount();
    const old = mount(done(), true);
    expect(old.host.querySelector('.disclosure-header')?.getAttribute('aria-expanded')).toBe('false');
    expect(old.host.textContent).toContain('1/2 done');
    old.unmount();
  });

  it.each([
    { output: 'Failed to update', is_error: true },
    { output: 'Checklist updated\nProgress saved', is_error: false },
  ])('keeps the full output for a failure or multi-line result ($output)', ({ output, is_error }) => {
    const card = mount({ ...done(), output, is_error });
    expect(card.host.querySelector('.ToolCallCard-receipt')).toBeNull();
    expect(card.host.querySelector('pre')?.textContent).toBe(output);
    card.unmount();
  });
});

it.each([
  { tool: 'memory_write', args: { path: 'session/plan.md', text: 'Check tests' }, output: 'Wrote session/plan.md' },
  { tool: 'save_workflow', args: { name: 'build', steps: [{ name: 'Check', agent: 'Tester' }] },
    output: 'Created workflow "build" (1 step).', extra: { workflow_id: 'workflow-1' } },
])('keeps a short $tool confirmation visible and copyable in one row', ({ tool, args, output, extra }) => {
  const card = mount({ ...pending(tool, args), status: 'completed', output, extra });
  act(() => card.host.querySelector<HTMLButtonElement>('.disclosure-header')!.click());
  const receipt = card.host.querySelector('.ToolCallCard-receipt')!;
  expect(receipt.textContent).toContain(output);
  expect(receipt.querySelector('button[aria-label="Copy output"]')).not.toBeNull();
  card.unmount();
});

it.each([
  { tool: 'save_workflow', args: { name: 'build' }, output: 'Nothing was saved: no agent named Tester.' },
  { tool: 'memory_write', args: { path: 'session/plan.md', text: 'Check tests' },
    output: 'Memory proposal is stale. Inspect the files and propose the change again.' },
])('keeps an unconfirmed $tool result out of the confirmation row', ({ tool, args, output }) => {
  const card = mount({ ...pending(tool, args), status: 'completed', output });
  act(() => card.host.querySelector<HTMLButtonElement>('.disclosure-header')!.click());
  expect(card.host.querySelector('.ToolCallCard-receipt')).toBeNull();
  expect(card.host.textContent).toContain(output);
  card.unmount();
});

describe('ToolCallCard background command', () => {
  // The approval card says what is being approved: a run in the background.
  it('tags a background exec_command and leaves a foreground one plain', () => {
    const bg = mount(pending('exec_command', { cmd: 'make test', background: true }));
    expect(bg.host.querySelector('.disclosure-header')?.textContent).toContain('background');
    expect(bg.host.querySelector('pre')?.textContent).toBe('make test');
    expect(rowToggle(bg.host, 'Launch receipt')).toBeUndefined();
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
    const header = m.host.querySelector<HTMLButtonElement>('.disclosure-header')!;
    expect(header.tagName).toBe('BUTTON');
    expect(header.querySelector('button')).toBeNull();
    act(() => m.host.querySelector<HTMLButtonElement>('button[aria-label="Inspect task"]')!.click());
    expect(inspect).toHaveBeenCalledWith('t9');
    expect(header.getAttribute('aria-expanded')).toBe('false');
    act(() => header.click());
    expect(m.host.textContent).toContain('task_id: t9');
    expect(rowToggle(m.host, 'Launch receipt')).toBeUndefined();
    m.unmount();
  });
});

describe('ToolCallCard task results', () => {
  const task = { id: 't1', attempt: 1, status: 'completed', summary: 'Checks passed' };
  const output = 'task_id: t1\nstatus: working';

  it.each([
    { tool: 'spawn_task', args: { agent_name: 'Tester', workflow: '', label: 'Verify', input: 'Run the checks' } },
    { tool: 'exec_command', args: { cmd: 'make test', background: true } },
  ])('shows the task result and lets the reader expand the original $tool receipt', ({ tool, args }) => {
    const card = mount({ tool_name: tool, tool_call_id: 'c1', arguments: JSON.stringify(args), status: 'completed', output, task });
    act(() => card.host.querySelector<HTMLButtonElement>('.disclosure-header')!.click());
    const toggle = rowToggle(card.host, 'Launch receipt')!;
    expect(toggle.getAttribute('aria-expanded')).toBe('false');
    const block = card.host.querySelector('.ToolCallCard-output')!;
    expect(block.querySelector('[role="img"][aria-label="Task result"]')).not.toBeNull();
    expect(block.textContent).toContain(task.summary);
    expect(block.textContent).not.toContain(output);
    expect(block.querySelector('button[aria-label="Copy output"]')).not.toBeNull();
    act(() => toggle.click());
    expect(rowToggle(card.host, 'Launch receipt')?.getAttribute('aria-expanded')).toBe('true');
    expect(block.textContent).toContain(output);
    expect(block.textContent).toContain(task.summary);
    if (tool === 'spawn_task') expect(rowToggle(card.host, 'Arguments')?.getAttribute('aria-expanded')).toBe('false');
    card.unmount();
  });

  it('keeps a failed launch visible even when the call also has a task summary', () => {
    const failed = 'Unable to start worker';
    const card = mount({ tool_name: 'spawn_task', tool_call_id: 'c1', arguments: '{}', status: 'completed',
      is_error: true, output: failed, task: { ...task, status: 'failed', summary: 'No worker available' } });
    expect(card.host.textContent).toContain(failed);
    expect(rowToggle(card.host, 'Launch receipt')).toBeUndefined();
    card.unmount();
  });
});

describe('tool output in a process group', () => {
  const running: ToolCall = {
    tool_call_id: 'c1', tool_name: 'exec_command', arguments: '{"cmd":"make test"}',
    output: null, status: null, progress: 'working\n'.repeat(100),
  };
  const done = { ...running, progress: '', output: 'all tests passed', status: 'completed' };
  function timeline(prior: ToolCall[] = []) {
    const host = document.createElement('div');
    const root = createRoot(host);
    const actions: ChatActions = { openTrace: noop, inspectTask: noop, retryTask: resolve, stopTask: resolve, dismissTask: resolve };
    const render = (tc: ToolCall, reading = false, live = true) => act(() => root.render(
      <ChatSessionProvider session={SESSION} actions={actions} tasks={deriveChatTasks({})}>
        <ProcessTimeline parts={[{ type: 'tools', toolCalls: [...prior, tc] }]} live={live} reasoning={null} reading={reading} />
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

  it.each([
    { ...done, output: 'Declined with a custom reason', name: 'Command' },
    { ...done, tool_name: 'apply_patch', output: 'apply_patch failed: missing file', timing: { start: 0, end: 20 }, name: 'apply_patch' },
    { ...done, tool_name: 'spawn_task', output: 'No workflow available', name: 'spawn_task' },
    { ...done, tool_name: 'spawn_task', task: { id: 't', status: 'failed', attempt: 1 }, name: 'Delegated' },
    { ...done, extra: { exit_code: 1 }, name: 'Ran' },
  ])('does not claim success for $tool_name with an ambiguous or unsuccessful result', ({ name, ...call }) => {
    const t = timeline();
    t.render(call, false, false);
    expect(t.host.querySelector('.process-completed')).toBeNull();
    act(() => t.host.querySelector<HTMLButtonElement>('.process-group-toggle')!.click());
    expect(t.host.querySelector('.ToolCallCard-name')?.textContent).toBe(name);
    t.unmount();
  });

  it('recognizes a confirmed command result on replay', () => {
    const t = timeline();
    t.render({ ...done, extra: { exit_code: 0 } }, false, false);
    expect(t.host.querySelector('.process-completed')).not.toBeNull();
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

  it.each([true, false])('preserves a snapshot across completion with prior steps hidden (fold first %s)', foldFirst => {
    const t = timeline([{ ...done, tool_call_id: 'old', tool_name: 'prior_tool' }]);
    t.render(running);
    const fold = () => act(() => t.host.querySelector<HTMLButtonElement>('.process-group-toggle')!.click());
    const click = (name: string) => act(() => [...t.host.querySelectorAll('button')].find(b => b.textContent === name)!.click());
    if (foldFirst) fold();
    click('Show earlier output');
    if (!foldFirst) fold();
    expect(t.host.textContent).not.toContain('prior_tool');
    t.render(done, false, false);
    expect(t.host.textContent).not.toContain('prior_tool');
    expect(t.host.textContent).toContain('working');
    click('View result');
    expect(t.host.textContent).toContain(done.output);
    fold();
    expect(t.host.textContent).toContain('prior_tool');
    fold();
    expect(t.host.querySelector('.process-timeline')).toBeNull();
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

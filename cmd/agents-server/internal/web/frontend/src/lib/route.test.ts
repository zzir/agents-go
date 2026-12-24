// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { consumeAuthFragment, currentViewHash, readHash, restoreReturnHash, settingsHash, stashReturnHash, writeHash } from '@/lib/route';

beforeEach(() => {
  history.replaceState(null, '', '/');
  sessionStorage.clear();
});

describe('readHash', () => {
  it.each([
    ['', null],
    ['/tasks', { kind: 'tasks' }],
    ['/tasks/t9', { kind: 'task', taskId: 't9' }],
    ['/traces', { kind: 'trace' }],
    ['/traces/r7', { kind: 'run', runId: 'r7' }],
    ['/context', { kind: 'context' }],
  ] as const)('round trips a session%s under Settings', (path, panel) => {
    writeHash('abc-1', panel, null, 'agents', false);
    expect(location.hash).toBe(`#/session/abc-1${path}?settings=agents`);
    expect(currentViewHash()).toBe(`#/session/abc-1${path}`);
    expect(readHash()).toEqual({ sessionId: 'abc-1', panel, hub: null, settings: 'agents' });
  });

  it.each([
    ['definitions', '#/workflows'],
    ['triggers', '#/workflows/triggers'],
    ['runs', '#/workflows/runs'],
    ['im', '#/im'],
    ['im/scheduled', '#/im/scheduled'],
  ] as const)('round trips %s without retaining a previous session or lens', (hub, hash) => {
    writeHash('previous', { kind: 'trace' }, hub, null, true);
    expect(location.hash).toBe(hash);
    expect(readHash()).toEqual({ sessionId: null, panel: null, hub, settings: null });
    writeHash(null, null, hub, 'agents', true);
    expect(location.hash).toBe(hash + '?settings=agents');
    expect(readHash()).toEqual({ sessionId: null, panel: null, hub, settings: 'agents' });
  });

  it('reads Settings as a parameter over the view it covers', () => {
    window.location.hash = '#/workflows/runs?settings';
    expect(readHash()).toEqual({ sessionId: null, panel: null, hub: 'runs', settings: '' });
    window.location.hash = '#/?settings=general';
    expect(readHash()).toEqual({ sessionId: null, panel: null, hub: null, settings: 'general' });
  });
  it.each([
    '', '#auth_code=x', '#/workflows/definitions', '#/im/agents', '#/settings', '#/settings/agents',
    '#/session/s/task/t', '#/session/s/trace', '#/session/s/trace/r', '#/session/s/context/id',
    '#/session/s/tasks/', '#/session/s/traces/r/extra',
    '#/workflows/definitions?settings=agents', '#/session/s/trace/r?settings', '#/unknown?settings=general',
    '#/session/s/context/id?settings=account', '#/im?settings=agents?settings=account', '#/im?settings=',
  ])('ignores unsupported fragments without rewriting them: %s', hash => {
    history.replaceState(null, '', '/' + hash);
    expect(readHash()).toEqual({ sessionId: null, panel: null, hub: null, settings: null });
    expect(currentViewHash()).toBe('');
    expect(location.hash).toBe(hash);
  });
});

describe('consumeAuthFragment', () => {
  it('takes the code off the URL, once', () => {
    window.location.hash = '#auth_code=abc%2Fdef';
    expect(consumeAuthFragment()).toEqual({ code: 'abc/def' });
    expect(window.location.hash).toBe('');
    expect(consumeAuthFragment()).toEqual({});
  });
  it('takes an error tag the same way', () => {
    window.location.hash = '#auth_error=not_allowed';
    expect(consumeAuthFragment()).toEqual({ error: 'not_allowed' });
    expect(window.location.hash).toBe('');
  });
  it('leaves a view fragment alone', () => {
    window.location.hash = '#/session/abc';
    expect(consumeAuthFragment()).toEqual({});
    expect(window.location.hash).toBe('#/session/abc');
  });
});

describe('return hash', () => {
  it('stashes the view a sign-in started from and restores it once', () => {
    window.location.hash = '#/session/abc/traces';
    stashReturnHash();
    window.location.hash = '';
    restoreReturnHash();
    expect(window.location.hash).toBe('#/session/abc/traces');
    window.location.hash = '';
    restoreReturnHash();
    expect(window.location.hash).toBe('');
  });
  it('stashes nothing for the empty view', () => {
    stashReturnHash();
    expect(sessionStorage.getItem('auth_return_hash')).toBeNull();
  });
});

describe('writeHash', () => {
  // A move between views is a history entry, so Back returns to the view
  // before; a lens or a Settings tab replaces the entry in place.
  it('pushes a view move and replaces a lens change', () => {
    const push = vi.spyOn(history, 'pushState');
    const replace = vi.spyOn(history, 'replaceState');
    writeHash('a', null, null, null, false);
    expect(replace).toHaveBeenCalledTimes(1);
    writeHash('b', null, null, null, true);
    expect(push).toHaveBeenCalledTimes(1);
    expect(window.location.hash).toBe('#/session/b');
    writeHash('b', { kind: 'trace' }, null, null, false);
    expect(push).toHaveBeenCalledTimes(1);
    expect(replace).toHaveBeenCalledTimes(2);
    expect(window.location.hash).toBe('#/session/b/traces');
    // What the URL already says is not written again.
    writeHash('b', { kind: 'trace' }, null, null, true);
    expect(push).toHaveBeenCalledTimes(1);
    push.mockRestore();
    replace.mockRestore();
  });
  it('replaces a Settings page with its directory over the same view', () => {
    writeHash(null, null, 'definitions', 'account', true);
    const entries = history.length;
    expect(location.hash).toBe('#/workflows?settings=account');
    writeHash(null, null, 'definitions', '', false);
    expect(location.hash).toBe('#/workflows?settings');
    expect(readHash()).toEqual({ sessionId: null, panel: null, hub: 'definitions', settings: '' });
    expect(history.length).toBe(entries);
  });
  it('writes Settings over the view, the empty view included', () => {
    writeHash('a', null, null, 'agents', true);
    expect(window.location.hash).toBe('#/session/a?settings=agents');
    writeHash(null, null, null, '', true);
    expect(window.location.hash).toBe('#/?settings');
    expect(settingsHash('#/workflows/runs', 'mcp-servers')).toBe('#/workflows/runs?settings=mcp-servers');
  });
});

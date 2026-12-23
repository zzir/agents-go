// @vitest-environment jsdom
import { beforeEach, describe, expect, it } from 'vitest';
import { draftsFor } from '@/lib/drafts';

const { adoptNewSessionPrefs, loadSessionAgent, loadSessionWorkspace, saveSessionAgent, saveSessionWorkspace } = draftsFor('user');

beforeEach(() => { localStorage.clear(); });

describe('adoptNewSessionPrefs', () => {
  it('moves the New composer picks to the session its first message made', () => {
    saveSessionAgent('', 'agent-1');
    saveSessionWorkspace('', 'ws-1');
    adoptNewSessionPrefs('s1', 'agent-1', 'ws-1');
    expect(loadSessionAgent('s1')).toBe('agent-1');
    expect(loadSessionWorkspace('s1')).toBe('ws-1');
    // The next New starts clean: nothing inherits the workspace.
    expect(loadSessionAgent('')).toBe('');
    expect(loadSessionWorkspace('')).toBe('');
  });

  it('adopts the submitted picks and keeps later changes in New', () => {
    saveSessionAgent('', 'later');
    saveSessionWorkspace('', 'other');
    adoptNewSessionPrefs('s1', 'agent', 'ws');
    expect(loadSessionAgent('s1')).toBe('agent');
    expect(loadSessionWorkspace('s1')).toBe('ws');
    expect(loadSessionAgent('')).toBe('later');
    expect(loadSessionWorkspace('')).toBe('other');
  });

  it('keeps what the session already drafted when New picked nothing', () => {
    saveSessionWorkspace('s2', 'kept');
    adoptNewSessionPrefs('s2', '');
    expect(loadSessionWorkspace('s2')).toBe('kept');
    expect(loadSessionAgent('s2')).toBe('');
  });
});

describe('account drafts', () => {
  const image = { id: 'upload', url: '/photo' };

  it('does not read or adopt unattributed drafts, even in token mode', () => {
    expect(() => draftsFor('')).toThrow();
    localStorage.setItem('chat.draft.', 'unknown owner');
    localStorage.setItem('chat.attdraft.', JSON.stringify([image]));
    localStorage.setItem('chat.agent.', 'agent');
    localStorage.setItem('chat.workspace.', 'workspace');
    localStorage.setItem('chat.lastAgent', 'last');
    const local = draftsFor('00000000-0000-0000-0000-000000000001');
    expect(local.loadDraft('')).toBe('');
    expect(local.loadAttachmentDraft('')).toEqual([]);
    local.adoptNewSessionPrefs('s1', '');
    expect(local.loadSessionAgent('s1')).toBe('');
    expect(local.loadSessionWorkspace('s1')).toBe('');
    expect(local.loadLastAgent()).toBe('');
    expect(localStorage.getItem('chat.draft.')).toBe('unknown owner');
  });

  it('isolates New, existing sessions and last-agent picks across accounts', () => {
    const a = draftsFor('a');
    const b = draftsFor('b');
    a.saveLastAgent('last');
    a.saveSessionAgent('', 'agent');
    a.saveSessionWorkspace('', 'ws');
    b.adoptNewSessionPrefs('s1', '');
    expect(b.loadLastAgent()).toBe('');
    expect(b.loadSessionAgent('s1')).toBe('');
    expect(b.loadSessionWorkspace('s1')).toBe('');
    a.adoptNewSessionPrefs('s1', 'agent', 'ws');
    expect(a.loadSessionAgent('s1')).toBe('agent');
    expect(a.loadSessionWorkspace('s1')).toBe('ws');
    a.saveDraft('s1', 'hello');
    a.saveAttachmentDraft('s1', [image]);
    expect(b.loadDraft('s1')).toBe('');
    expect(b.loadAttachmentDraft('s1')).toEqual([]);
    b.saveDraft('s1', 'another');
    b.saveAttachmentDraft('s1', [image]);
    a.clearSessionPrefs('s1');
    expect(a.loadDraft('s1')).toBe('');
    expect(a.loadAttachmentDraft('s1')).toEqual([]);
    expect(a.loadSessionAgent('s1')).toBe('');
    expect(a.loadSessionWorkspace('s1')).toBe('');
    expect(a.loadLastAgent()).toBe('last');
    expect(b.loadDraft('s1')).toBe('another');
    expect(b.loadAttachmentDraft('s1')).toEqual([image]);
  });
});

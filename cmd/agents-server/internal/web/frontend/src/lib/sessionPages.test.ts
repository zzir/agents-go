import { describe, expect, it } from 'vitest';
import { SESSION_LISTS, SESSION_PAGE, hasMoreSessions, sessionListKey } from '@/lib/sessionPages';

describe('sessionPages', () => {
  it('a page is "more" only while its unpinned rows fill the limit', () => {
    const pinned = { pinned: true };
    const plain = { pinned: false };
    expect(hasMoreSessions([pinned, pinned, plain, plain], 2)).toBe(true);
    expect(hasMoreSessions([pinned, pinned, plain], 2)).toBe(false);
    expect(hasMoreSessions([], SESSION_PAGE)).toBe(false);
  });

  it('separates the same search by origin and signed-in person', () => {
    const key = sessionListKey(100, 'deploy', 'chat', 'a');
    expect(key).not.toBe(sessionListKey(100, 'deploy', 'im', 'a'));
    expect(key).not.toBe(sessionListKey(100, 'deploy', 'chat', 'b'));
  });

  it('one invalidation reaches the whole list and every page', () => {
    expect(SESSION_LISTS.test('sessions')).toBe(true);
    expect(SESSION_LISTS.test(sessionListKey(100, '', 'all'))).toBe(true);
    expect(SESSION_LISTS.test(sessionListKey(200, 'deploy', 'im'))).toBe(true);
    expect(SESSION_LISTS.test('sessions-admin')).toBe(false);
    expect(SESSION_LISTS.test('mcp-servers')).toBe(false);
  });
});

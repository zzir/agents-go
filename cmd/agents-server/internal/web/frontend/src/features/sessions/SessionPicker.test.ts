// @vitest-environment jsdom
import { expect, it, vi } from 'vitest';
import { NEW_SESSION, withPickedSession } from './SessionPicker';

const remove = vi.hoisted(() => vi.fn());
vi.mock('@primer/react', () => ({}));
vi.mock('@/lib/api', () => ({ api: { sessions: { delete: remove } } }));
vi.mock('@/lib/hooks', () => ({ invalidate: vi.fn() }));

it.each(['refused', 'response lost', 'cancelled', 'account changed', 'bad JSON'])('keeps an uncertain target after %s', async message => {
  const create = vi.fn(async () => ({ id: 'new' }));
  const work = vi.fn(async () => { throw new Error(message); });
  await expect(withPickedSession(NEW_SESSION, create, work)).rejects.toThrow(message);
  expect(create).toHaveBeenCalledOnce();
  expect(work).toHaveBeenCalledExactlyOnceWith('new');
  await expect(withPickedSession('existing', create, work)).rejects.toThrow(message);
  expect(create).toHaveBeenCalledOnce();
  expect(remove).not.toHaveBeenCalled();
});

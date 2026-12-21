import { describe, expect, it } from 'vitest';
import { fetchShared, getCached, invalidate, subscribe } from './apiCache';
import { imTarget, mayInject, slackPlace, type IMRun } from './im';

describe('IM input intent', () => {
  const slack: IMRun = { id: 'run', source: 'slack', destination: 'thread', status: 'running', channel_id: 'C' };
  const history = { place: { channel_id: 'C', name: 'dev' }, runs: [slack] };
  it('requires a live matching place before offering a public steer', () => {
    expect(imTarget(null, slack, history)).toBeUndefined();
    expect(imTarget('changed', slack, history)).toBeUndefined();
    expect(imTarget('run', slack)).toBeUndefined();
    expect(imTarget('run', slack, { place: { channel_id: 'other' } })).toBeUndefined();
    expect(imTarget('run', { ...slack, status: 'paused' }, history)).toBeUndefined();
    const target = imTarget('run', undefined, history);
    expect(target).toEqual({ runId: 'run', intent: 'slack' });
    expect(imTarget('run', { ...slack, source: 'peer' }, history)).toEqual(target);
    expect(imTarget('run', { ...slack, source: 'wake' }, history)).toEqual(target);
    expect(imTarget('run', { ...slack, source: 'schedule', destination: 'root' }, history)).toBeUndefined();
    expect(imTarget('run', { ...slack, source: 'session' }, history)).toBeUndefined();
    expect(mayInject('run', 'steer', true, target)).toBe(true);
    expect(mayInject('run', 'follow_up', true, target)).toBe(false);
    expect(mayInject('other', 'steer', true, target)).toBe(false);
    expect(mayInject('run', 'steer', false, target)).toBe(false);
    expect(mayInject('run', 'steer', true)).toBe(false);
    expect(slackPlace(history.place)).toBe('#dev');
  });
  it('retains both queue modes for a local workbench run', () => {
    const live = { ...slack, source: 'workbench', destination: 'local' };
    const target = imTarget('run', live);
    expect(target).toEqual({ runId: 'run', intent: 'local' });
    expect(imTarget('run', { ...live, source: 'session' })).toEqual(target);
    expect(imTarget('run', { ...live, source: 'wake' })).toEqual(target);
    expect(imTarget('run', { ...live, source: 'task' })).toBeUndefined();
    expect(mayInject('run', 'follow_up', true, target)).toBe(true);
    expect(mayInject('run', 'steer', true, target)).toBe(true);
    expect(mayInject('run', 'follow_up', false)).toBe(true);
    expect(imTarget('run', { ...live, destination: 'thread' }, history)).toBeUndefined();
  });
});

it('does not regress a receipt when an invalidated request finishes last', async () => {
  const key = 'im:deliveries:test';
  let finish!: (status: string) => void;
  const replies: unknown[] = [];
  const stop = subscribe(key, event => { if (event.kind === 'data') replies.push(event.data); });
  const old = fetchShared(key, () => new Promise<string>(resolve => { finish = resolve; }));
  invalidate(key);
  await fetchShared(key, async () => 'posted');
  finish('unknown');
  await old;
  expect(getCached(key)?.data).toBe('posted');
  expect(replies).toEqual(['posted']);
  stop();
  invalidate(key);
});

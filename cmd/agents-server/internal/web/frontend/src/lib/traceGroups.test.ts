import { describe, expect, it } from 'vitest';
import { groupTraceRuns } from '@/lib/traceGroups';

describe('groupTraceRuns', () => {
  // A wake-up run joins the exchange that spawned the task, after it; a
  // wake-up of a wake-up follows the same chain to the root.
  it('chains wake-up runs under the run that started them', () => {
    const runs = {
      r1: [], r2: [],
      w1: [{ name: 'first' }, { name: 'child', parent_run_id: 'r1' }],
      w2: [{ name: 'child', parent_run_id: 'w1' }],
    };
    const { groups, byRun, missingParent } = groupTraceRuns(runs);
    expect(groups.map(g => g.segments.map(s => s.runId))).toEqual([['r1', 'w1', 'w2'], ['r2']]);
    expect(byRun.get('w2')).toBe(groups[0]);
    expect(groups[0].segments[1].events).toBe(runs.w1);
    expect(missingParent).toBe(false);
  });

  // Retention may have dropped the parent: the wake-up run is listed on its own.
  it('lists a run whose parent is gone as a root', () => {
    const { byRun, missingParent } = groupTraceRuns({ w1: [{ name: 'child', parent_run_id: 'gone' }] });
    expect(byRun.get('w1')?.rootId).toBe('w1');
    expect(missingParent).toBe(true);
  });

  it('keeps insertion order and ignores a run naming itself', () => {
    const { groups, missingParent } = groupTraceRuns({ b: [], a: [{ name: 'self', parent_run_id: 'a' }] });
    expect(groups.map(g => g.rootId)).toEqual(['b', 'a']);
    expect(missingParent).toBe(false);
  });
});

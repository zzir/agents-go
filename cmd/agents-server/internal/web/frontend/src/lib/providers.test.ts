import { describe, it, expect } from 'vitest';
import { providerMeta } from '@/lib/providers';

describe('provider effort options', () => {
  it('distinguishes an unset OpenAI effort from explicit none and offers levels through max', () => {
    const efforts = providerMeta('openai').effortOptions;
    expect(efforts.map(([value]) => value)).toEqual(['', 'none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max']);
    expect(efforts.map(([, label]) => label)).toEqual(['Not set', 'None', 'Minimal', 'Low', 'Medium', 'High', 'Extra High', 'Max']);
    expect(providerMeta('').effortOptions).toEqual(efforts);
  });

  // The Anthropic adapter refuses "none" by name.
  it('anthropic offers the efforts adaptive thinking takes', () => {
    const efforts = providerMeta('anthropic').effortOptions.map(([v]) => v);
    expect(efforts).toEqual(['', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max']);
    expect(efforts).not.toContain('none');
  });
});

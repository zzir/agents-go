import { describe, it, expect } from 'vitest';
import { EFFORT_OPTIONS, providerFacts, providerMeta } from '@/lib/providers';

describe('provider metadata', () => {
  const facts = [{ type: 'openai', auth_modes: ['chatgpt_login'] }, { type: 'chat_completions', auth_modes: [] }];

  it('resolves only an empty selector or openai to Responses', () => {
    for (const type of [undefined, '', 'openai']) {
      expect(providerMeta(type)?.type).toBe('openai');
      expect(providerFacts(facts, type)).toBe(facts[0]);
    }
    expect(providerMeta('chat_completions')?.label).toBe('Chat Completions');
    expect(providerFacts(facts, 'chat_completions')).toBe(facts[1]);
    expect(providerMeta('anthropic')).toBeUndefined();
    expect(providerFacts(facts, 'anthropic')).toBeUndefined();
  });

  it('distinguishes an unset effort from explicit none and offers levels through max', () => {
    expect(EFFORT_OPTIONS.map(([value]) => value)).toEqual(['', 'none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max']);
    expect(EFFORT_OPTIONS.map(([, label]) => label)).toEqual(['Not set', 'None', 'Minimal', 'Low', 'Medium', 'High', 'Extra High', 'Max']);
  });
});

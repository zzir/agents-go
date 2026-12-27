import { describe, it, expect } from 'vitest';
import { decisionModel, EFFORT_OPTIONS, providerFacts, providerMeta, supportsDecisions } from '@/lib/providers';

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

describe('decision model suggestions', () => {
  it('checks registered decision support, authentication mode and the API root', () => {
    const types = [{ type: 'openai', decision_api: 'decisions' }, { type: 'system_one', decision_api: 'systemone' }];
    expect(supportsDecisions({}, types)).toBe(true);
    expect(supportsDecisions({ auth_mode: 'chatgpt_login' }, types)).toBe(false);
    expect(supportsDecisions({ type: 'chat_completions' }, types)).toBe(false);
    expect(supportsDecisions({ type: 'openai' }, [])).toBe(false);
    expect(supportsDecisions({ type: 'system_one' }, types)).toBe(false);
    for (const base_url of ['http://example.org', 'https://example.org/decisions/', 'https://example.org/%73ystemone', 'https://example.org/?token=demo']) {
      expect(supportsDecisions({ base_url }, types)).toBe(false);
    }
  });

  const suggest = (base_url: string) => decisionModel({ type: 'system_one', base_url });

  it('recognizes the HTTPS provider hostname independently of case, port and path', () => {
    expect(suggest('https://demo.cn-beijing.maas.aliyuncs.com/compatible-mode/v1')).toBe('decision-model');
    expect(suggest('https://demo.cn-beijing.MAAS.aliyuncs.com:443')).toBe('decision-model');
    expect(suggest('https://api.typesafe.ai/v1')).toBe('jev-1.16.0');
    expect(suggest('https://API.typesafe.ai')).toBe('jev-1.16.0');
    expect(decisionModel({ type: 'openai' })).toBe('gpt-6-luna');
  });

  it('leaves unrelated or invalid System One endpoints blank', () => {
    for (const url of [
      '', 'invalid', 'http://demo.maas.aliyuncs.com/v1',
      'https://example.org/demo.maas.aliyuncs.com/v1',
      'https://example.org/?next=demo.maas.aliyuncs.com/v1',
      'https://demo.maas.aliyuncs.com.example.org/v1',
      'https://examplemaas.aliyuncs.com/v1', 'https://api.typesafe.ai.example.org/v1',
      'https://user@api.typesafe.ai/v1',
    ]) {
      expect(suggest(url), url).toBe('');
    }
  });
});

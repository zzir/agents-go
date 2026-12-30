import { canReference } from './access';
import type { ApiSchemas } from './api';

// Display metadata for the provider backends the server registers: GET /provider-types
// serves the machine facts (types, auth modes, unsupported features), this table the
// wording. Adding a backend = one providerDef in the server registry + one entry here.

export interface ProviderTypeInfo {
  type: string;
  auth_modes?: string[];
  decision_api?: string;
  unsupported?: string[];
}

export interface ProviderMeta {
  /** provider_type wire value; '' is the openai default. */
  value: string;
  /** The wire value the server reports for this entry ('' maps to 'openai'). */
  type: string;
  label: string;
  /** Short list-row badge text. */
  badge: string;
}

export const DEFAULT_BASE_URL = 'https://api.openai.com/v1';

// Agent settings and Replay both decode extra_body as an optional map.
export function extraBodyError(value: unknown): string | undefined {
  if (value != null && (typeof value !== 'object' || Array.isArray(value))) return 'extra_body must be a JSON object';
}

// Both API formats carry the effort directly. The model decides which levels it accepts.
export const EFFORT_OPTIONS = [
  ['', 'Not set'], ['none', 'None'],
  ['minimal', 'Minimal'], ['low', 'Low'], ['medium', 'Medium'], ['high', 'High'],
  ['xhigh', 'Extra High'], ['max', 'Max'],
] as const;

export const PROVIDERS: ProviderMeta[] = [
  {
    value: '',
    type: 'openai',
    label: 'OpenAI',
    badge: 'OpenAI',
  },
  {
    value: 'chat_completions',
    type: 'chat_completions',
    label: 'Chat Completions',
    badge: 'Chat Completions',
  },
  {
    value: 'system_one',
    type: 'system_one',
    label: 'System One',
    badge: 'System One',
  },
];

// Only an empty selector defaults to Responses. Retired backends need an explicit choice.
export function providerMeta(value: string | undefined): ProviderMeta | undefined {
  return PROVIDERS.find(p => p.type === (value || 'openai'));
}

type Provider = ApiSchemas['store.Provider'];

// A new private chat agent needs a supported backend and a usable credential.
export function readyForChat(p: Provider, meId?: string) {
  const meta = providerMeta(p.type);
  if (!meta || meta.type === 'system_one' || !canReference({ scope: 'private', owner_id: meId }, p)) return false;
  return meta.type === 'openai' && p.auth_mode === 'chatgpt_login' ? !!p.chatgpt_logged_in : !!p.api_key;
}

// Never suggest changing someone else's connection or a shared credential.
export function chatSetup<T extends Provider>(providers: T[], owner?: string) {
  const ready = providers.filter(p => readyForChat(p, owner));
  const repair = ready.length ? [] : providers.filter(p => {
    const meta = providerMeta(p.type);
    return owner && p.owner_id === owner && p.scope !== 'global' && meta && meta.type !== 'system_one';
  });
  return { ready, repair };
}

/** The server-reported facts for a provider_type value, once fetched. */
export function providerFacts(infos: ProviderTypeInfo[] | null | undefined, value: string | undefined): ProviderTypeInfo | undefined {
  return infos?.find(i => i.type === (value || 'openai'));
}

export function decisionURL(base: string) {
  if (!/^https:\/\//i.test(base) || /[?#\\\s]/.test(base)) return;
  let url: URL;
  try {
    url = new URL(base);
    if (/\/(systemone|decisions)\/*$/.test(decodeURIComponent(url.pathname))) return;
  } catch {
    return;
  }
  if (url.username || url.password) return;
  return url;
}

export function supportsDecisions(p: { type?: string; auth_mode?: string; base_url?: string }, types?: ProviderTypeInfo[] | null) {
  if (p.auth_mode || !providerFacts(types, p.type)?.decision_api) return false;
  return p.base_url ? !!decisionURL(p.base_url) : providerMeta(p.type)?.type === 'openai';
}

export function decisionModel(p?: { type?: string; base_url?: string }) {
  if (!p) return '';
  if (providerMeta(p.type)?.type === 'openai') return 'gpt-6-luna';
  if (p.type !== 'system_one' || !p.base_url) return '';
  const url = decisionURL(p.base_url);
  if (!url) return '';
  if (url.hostname.endsWith('.maas.aliyuncs.com')) return 'decision-model';
  return url.hostname === 'api.typesafe.ai' ? 'jev-1.16.0' : '';
}

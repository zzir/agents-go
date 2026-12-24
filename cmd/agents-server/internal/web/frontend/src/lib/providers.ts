// Display metadata for the provider backends the server registers: GET /provider-types
// serves the machine facts (types, auth modes, unsupported features), this table the
// wording. Adding a backend = one providerDef in the server registry + one entry here.

export interface ProviderTypeInfo {
  type: string;
  auth_modes?: string[];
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
    label: 'OpenAI (Responses API)',
    badge: 'OpenAI',
  },
  {
    value: 'chat_completions',
    type: 'chat_completions',
    label: 'Chat Completions',
    badge: 'Chat Completions',
  },
];

// Only an empty selector defaults to Responses. Retired backends need an explicit choice.
export function providerMeta(value: string | undefined): ProviderMeta | undefined {
  return PROVIDERS.find(p => p.type === (value || 'openai'));
}

/** The server-reported facts for a provider_type value, once fetched. */
export function providerFacts(infos: ProviderTypeInfo[] | null | undefined, value: string | undefined): ProviderTypeInfo | undefined {
  return infos?.find(i => i.type === (value || 'openai'));
}

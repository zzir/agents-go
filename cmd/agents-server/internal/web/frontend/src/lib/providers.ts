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
  /** Short list-row badge text, colored by badgeVariant. */
  badge: string;
  /** The badge's Label variant — one color per backend (see lib/badges). */
  badgeVariant: 'accent' | 'severe';
  defaultModel: string;
  modelPlaceholder: string;
  keyPlaceholder: string;
  /** Where an empty base_url sends requests. */
  defaultBaseURL: string;
  /** Extra hint under the reasoning-effort select, when the mapping needs explaining. */
  effortHint?: string;
  /** Reasoning-effort choices this backend accepts (wire value + label). */
  effortOptions: ReadonlyArray<readonly [string, string]>;
}

const EFFORT_UNSET = ['', 'Not set'] as const;
const EFFORT_LEVELS = [
  ['minimal', 'Minimal'], ['low', 'Low'], ['medium', 'Medium'], ['high', 'High'],
  ['xhigh', 'Extra High'], ['max', 'Max'],
] as const;

export const PROVIDERS: ProviderMeta[] = [
  {
    value: '',
    type: 'openai',
    label: 'OpenAI (Responses API)',
    badge: 'OpenAI',
    badgeVariant: 'accent',
    defaultModel: 'gpt-5.5',
    modelPlaceholder: 'gpt-5.5',
    keyPlaceholder: 'sk-…',
    defaultBaseURL: 'https://api.openai.com/v1',
    effortOptions: [EFFORT_UNSET, ['none', 'None'], ...EFFORT_LEVELS],
  },
  {
    value: 'anthropic',
    type: 'anthropic',
    label: 'Anthropic (Messages API)',
    badge: 'Anthropic',
    badgeVariant: 'severe',
    defaultModel: 'claude-opus-5',
    modelPlaceholder: 'claude-opus-5',
    keyPlaceholder: 'sk-ant-…',
    defaultBaseURL: 'https://api.anthropic.com',
    effortHint: 'Sent as adaptive thinking with this effort; Thinking mode below switches to a token budget for models that need one',
    effortOptions: [EFFORT_UNSET, ...EFFORT_LEVELS],
  },
];

export function providerMeta(value: string | undefined): ProviderMeta {
  // Matches the empty default AND the spelled-out type ("openai"), as stored
  // rows carry either; an unknown value falls back to the default entry (the
  // backend rejects it at save).
  const v = value || '';
  return PROVIDERS.find(p => p.value === v || p.type === v) ?? PROVIDERS[0];
}

/** The server-reported facts for a provider_type value, once fetched. */
export function providerFacts(infos: ProviderTypeInfo[] | null | undefined, value: string | undefined): ProviderTypeInfo | undefined {
  const type = providerMeta(value).type;
  return (infos || []).find(i => i.type === type);
}

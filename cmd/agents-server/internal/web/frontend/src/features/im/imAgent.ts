import type { HandlerImAccount, StoreAgentConfig } from '@/lib/api/types';
import { canReference, type ScopedRow } from '@/lib/access';
import type { IMDefinition } from '@/lib/api';

type Agent = StoreAgentConfig;

export function hasMemory(a: Agent) {
  return !!a.memory?.memory_tools || (!!a.compaction?.compaction_enabled && ['hybrid', 'reset'].includes(a.compaction.compaction_mode || ''));
}

export function eligibleAgent(holder: ScopedRow, a: Agent): a is Agent & { id: string } {
  return !!a.id && !a.behavior?.purpose && canReference(holder, a) && hasMemory(a);
}

export function responseModeHint(mode?: string) {
  return mode === 'active'
    ? 'Active · Answers DMs and mentions. The model checks channel posts and may reply to relevant messages and follow-ups without a mention.'
    : 'Passive · Answers DMs and mentions. After a mention and reply, ask related follow-ups in that thread.';
}

type Account = HandlerImAccount;
export type IMRow = { key: string; name: string; source?: IMDefinition; account?: Account };

// A connected bot replaces its source in the list. A local alias still needs
// its own actions, including when its source disappears or becomes private.
export function agentRows(definitions: IMDefinition[], accounts: Account[], userId: string): IMRow[] {
  const sources = new Map(definitions.filter(d => d.owner_id === userId || d.scope === 'global').map(d => [d.id, d]));
  const connected = new Set<string>();
  const rows: IMRow[] = accounts.map(account => {
    const key = 'account:' + account.id;
    if (!account.owned) return { key, account, name: 'Another user’s connection (' + account.id?.slice(0, 8) + ')' };
    const source = sources.get(account.definition_id || '');
    if (source) connected.add(source.id);
    return { key, account, source, name: account.name! };
  });
  for (const source of definitions) {
    if (!connected.has(source.id)) rows.push({ key: 'agent:' + source.id, source, name: source.name });
  }
  return rows;
}

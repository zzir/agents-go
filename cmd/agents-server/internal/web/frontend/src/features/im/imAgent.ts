import type { ApiSchemas, IMDefinition } from '@/lib/api';

export function hasMemory(a: ApiSchemas['store.AgentConfig']) {
  return !!a.memory?.memory_tools || (!!a.compaction?.compaction_enabled && ['hybrid', 'reset'].includes(a.compaction.compaction_mode || ''));
}

export function responseModeHint(mode?: string) {
  return mode === 'active'
    ? 'The model checks eligible channel messages and can reply without a mention.'
    : 'Mention the bot first. After it replies, allowed members can ask follow-ups in that thread.';
}

type Account = ApiSchemas['handler.IMAccount'];
export type IMRow = { key: string; name: string; source?: IMDefinition; account?: Account };

// A connected bot replaces its source in the list. A local alias still needs
// its own actions, including when its source disappears or becomes private.
export function agentRows(definitions: IMDefinition[], accounts: Account[], userId: string): IMRow[] {
  const sources = new Map(definitions.filter(d => d.owner_id === userId || d.scope === 'global').map(d => [d.id, d]));
  const connected = new Set<string>();
  const rows: IMRow[] = accounts.map(account => {
    const key = 'account:' + account.id;
    if (!account.owned) return { key, account, name: 'Another admin’s connection (' + account.id?.slice(0, 8) + ')' };
    const source = sources.get(account.definition_id || '');
    if (source) connected.add(source.id);
    return { key, account, source, name: account.name! };
  });
  for (const source of definitions) {
    if (!connected.has(source.id)) rows.push({ key: 'agent:' + source.id, source, name: source.name });
  }
  return rows;
}

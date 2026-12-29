import { useMemo } from 'react';
import { canRunAgent } from './access';
import { api } from './api';
import { useApi } from './hooks';
import { useMe } from './me';

type Agent = Awaited<ReturnType<typeof api.agents.list>>[number];

// Filter after reading the shared catalog. Editors and system roles need the full list.
export function useRunnableAgents<T = Agent>() {
  const { me } = useMe();
  const query = useApi(() => api.agents.list(), [], 'agents');
  const data = useMemo(() => query.data?.filter(a => canRunAgent(me?.id, a)) as T[] | undefined, [query.data, me?.id]);
  return { ...query, data: data ?? null };
}

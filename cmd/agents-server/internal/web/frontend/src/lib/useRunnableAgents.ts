import { useMemo } from 'react';
import { api } from './api';
import { useApi } from './hooks';

type Agent = Awaited<ReturnType<typeof api.agents.list>>[number];

// Filter after reading the shared catalog. Editors and system roles need the full list.
export function useRunnableAgents<T = Agent>() {
  const query = useApi(() => api.agents.list(), [], 'agents');
  const data = useMemo(() => query.data?.filter(a => !a.behavior?.purpose) as T[] | undefined, [query.data]);
  return { ...query, data: data ?? null };
}

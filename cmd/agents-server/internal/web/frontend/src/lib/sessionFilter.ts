import type { IMSessionSource } from './im';

// While the server search settles, include the agent and place that used to
// be part of an IM session's name. Chat pickers only need the name.
export function filterSessionsByName<T extends { name: string; origin?: string; im_source?: IMSessionSource }>(sessions: T[], query: string): T[] {
  const q = query.trim().toLowerCase();
  if (!q) return sessions;
  const matches = (text?: string) => text?.toLowerCase().includes(q);
  return sessions.filter(s => matches(s.name) || (s.origin === 'im' && (matches(s.im_source?.agent) || matches(s.im_source?.place))));
}

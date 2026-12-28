import { useMemo } from 'react';
import type { DialogTab } from '@/layout/PanelDialog';
import { api } from '@/lib/api';
import { composerWorkspaceRows } from '@/lib/binding';
import { useSandboxes, useWorkspaces } from '@/lib/useWorkspaces';
import { useApi, useDebouncedValue } from '@/lib/hooks';
import { useRunnableAgents } from '@/lib/useRunnableAgents';
import { recentKeys } from '@/lib/recent';
import { hasMoreSessions } from '@/lib/sessionPages';
import { sections, type Filter, type Result } from './commands';

type Named = { name?: string; id?: string };

export function useResults(userId: string, settings: DialogTab[], admin: boolean, query: string, filter: Filter, limit: number) {
  const sessionQuery = filter === 'All' || filter === 'Sessions' ? query : '';
  const q = useDebouncedValue(sessionQuery, 180);
  // Keep the query with its response. A late response must never activate a
  // session from a previous search on Enter.
  const sessions = useApi(async () => ({ q, rows: await api.sessions.list({ q, limit }) }), [q, limit]);
  const agents = useRunnableAgents();
  const workflows = useApi(api.workflows.list, [], 'workflows');
  const workspaces = useWorkspaces();
  const sandboxes = useSandboxes();
  const providers = useApi(api.providers.list, [], 'providers');
  const skills = useApi(api.skills.list, [], 'skills');
  const servers = useApi(api.mcpServers.list, [], 'mcp-servers');
  const recent = useMemo(() => recentKeys(userId), [userId]);
  const sessionRows = sessions.data?.q === sessionQuery ? sessions.data.rows : [];
  const items: Result[] = [
    { kind: 'action', id: 'new', name: 'New session', type: 'Action' },
    { kind: 'page', id: 'definitions', name: 'Workflows', type: 'Page' },
    { kind: 'page', id: 'runs', name: 'Workflow runs', type: 'Page' },
    { kind: 'page', id: 'triggers', name: 'Workflow triggers', type: 'Page' },
    { kind: 'page', id: 'im', name: 'IM', type: 'Page' },
    { kind: 'action', id: 'settings', name: 'Settings', type: 'Page' },
    { kind: 'action', id: 'help', name: 'Keyboard shortcuts', type: 'Help' },
  ];
  if (admin) items.push({ kind: 'page', id: 'im/scheduled', name: 'IM scheduled', type: 'Page' });
  for (const tab of settings) items.push({ kind: 'settings', id: tab.key, name: tab.label, type: 'Settings' });
  for (const s of sessionRows) {
    if (s.id && !s.hidden) items.push({ kind: 'session', id: s.id, name: s.name || 'Untitled session', type: s.origin === 'im' ? 'IM session' : 'Session' });
  }
  for (const a of agents.data || []) {
    if (a.id && a.name) items.push({ kind: 'agent', id: a.id, name: a.name, detail: a.model, type: 'Agent' });
  }
  for (const w of workflows.data || []) {
    if (w.id && w.name) items.push({ kind: 'workflow', id: w.id, name: w.name, detail: w.description, type: 'Workflow' });
  }
  for (const { workspace, sandboxName } of composerWorkspaceRows(workspaces.data, sandboxes.data)) {
    items.push({ kind: 'workspace', id: workspace.id, name: workspace.name, detail: sandboxName, type: 'Workspace' });
  }
  const resources = (rows: Named[] | null, tab: string, type: string) => {
    for (const r of rows || []) {
      if (r.id && r.name) items.push({ kind: 'resource', id: r.id, name: r.name, tab, type });
    }
  };
  resources(providers.data, 'providers', 'Provider');
  resources(skills.data, 'skills', 'Skill');
  resources(servers.data, 'mcp', 'MCP server');
  resources(sandboxes.data, 'sandbox', 'Sandbox');

  const sources = [sessions, agents, workflows, workspaces, sandboxes, providers, skills, servers];
  const failed = sources.filter(s => s.error);
  return {
    groups: sections(items, filter, query, recent),
    busy: sessionQuery !== q || sources.some(s => s.loading),
    retry: failed.length ? () => failed.forEach(s => void s.reload()) : null,
    more: filter === 'Sessions' && hasMoreSessions(sessionRows, limit),
  };
}

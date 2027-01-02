// @vitest-environment jsdom
import '@/features/agents/agentPanelMocks';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, expect, it, vi } from 'vitest';
import { api } from '@/lib/api';
import { invalidate } from '@/lib/apiCache';
import { UnsavedContext } from '@/lib/unsaved';
import { McpServerPanel } from './McpServerPanel';

const me = vi.hoisted(() => ({ id: 'me', role: 'member' }));
vi.mock('@/lib/me', () => ({ useMe: () => ({ me }) }));

const original = '2026-01-02T03:04:05Z';
const refreshed = '2026-01-02T03:04:06Z';

afterEach(() => {
  me.role = 'member';
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it('applies a list toggle once and waits for the refreshed state before allowing edits', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  invalidate('mcp-servers');
  const server = { id: 'docs', name: 'Docs', status: 'connected' as const, owner_id: 'me', enabled: true, revision: original, config: { endpoint: 'https://example.com' } };
  const list = vi.spyOn(api.mcpServers, 'list').mockResolvedValue([server]);
  const update = vi.spyOn(api.mcpServers, 'update').mockResolvedValue({ ...server, enabled: false });
  const host = document.createElement('div');
  const root = createRoot(host);
  try {
    await act(async () => root.render(<McpServerPanel />));
    const control = host.querySelector<HTMLButtonElement>('[role=switch]')!;
    let finish!: () => void;
    list.mockReturnValueOnce(new Promise(resolve => {
      finish = () => resolve([{ ...server, status: 'disabled' as const, enabled: false }]);
    }));
    await act(async () => control.click());
    expect(control.disabled).toBe(true);
    expect(host.querySelector('.resource-row-title button')).toBeNull();
    await act(async () => control.click());
    expect(update).toHaveBeenCalledExactlyOnceWith('docs', { name: server.name, config: server.config, enabled: false }, server);
    await act(async () => finish());
    expect(control.disabled).toBe(false);
    expect(control.getAttribute('aria-checked')).toBe('false');
    expect(host.querySelector('.resource-row-title button')).not.toBeNull();
  } finally {
    act(() => root.unmount());
  }
});

it('tracks a bulk tool selection and keeps the original edit revision across a toggle', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  invalidate('mcp-servers');
  const server = { id: 'docs', name: 'Docs', status: 'connected' as const, owner_id: 'me', enabled: true, revision: original, config: { endpoint: 'https://example.com/mcp' } };
  const list = vi.spyOn(api.mcpServers, 'list').mockResolvedValue([server]);
  const update = vi.spyOn(api.mcpServers, 'update').mockResolvedValue(server);
  vi.spyOn(api.mcpServers, 'tools').mockResolvedValue([{ description: '', name: 'docs__read', original_name: 'read', read_only_hint: true }]);
  const set = vi.fn();
  const host = document.createElement('div');
  const root = createRoot(host);
  try {
    await act(async () => root.render(<UnsavedContext value={{ set, any: () => false }}><McpServerPanel /></UnsavedContext>));
    await act(async () => host.querySelector<HTMLButtonElement>('.resource-row-title button')!.click());
    expect(set.mock.lastCall![1]).toBe(false);
    const button = (start: string) => [...host.querySelectorAll('button')].find(b => b.textContent?.startsWith(start))!;
    act(() => button('Trust suggested reads').click());
    expect(set.mock.lastCall![1]).toBe(true);
    expect(update).not.toHaveBeenCalled();
    list.mockResolvedValue([{ ...server, status: 'disabled' as const, enabled: false, revision: refreshed }]);
    await act(async () => invalidate('mcp-servers'));
    await act(async () => button('Save changes').click());
    expect(update).toHaveBeenCalledWith('docs', expect.objectContaining({
      enabled: true, config: expect.objectContaining({ read_only_tools: ['read'] }),
    }), expect.objectContaining({ revision: original }));
  } finally {
    act(() => root.unmount());
  }
});

it('keeps the editing revision when a refresh shows revoked tools', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  invalidate('mcp-servers');
  const server = { id: 'docs', name: 'Docs', status: 'connected' as const, owner_id: 'me', enabled: true, revision: original,
    config: { endpoint: 'https://example.com/mcp', enabled_tools: ['read'] } };
  let current: Omit<typeof server, 'status'> & { status: string } = server;
  vi.stubGlobal('fetch', async () => Response.json([current]));
  const update = vi.spyOn(api.mcpServers, 'update').mockResolvedValue(server);
  vi.spyOn(api.mcpServers, 'tools').mockResolvedValue([{ description: '', name: 'docs__read', original_name: 'read', read_only_hint: true }]);
  const host = document.createElement('div');
  const root = createRoot(host);
  try {
    await act(async () => root.render(<McpServerPanel />));
    await act(async () => host.querySelector<HTMLButtonElement>('.resource-row-title button')!.click());
    const button = (name: string) => [...host.querySelectorAll('button')].find(b => b.textContent === name)!;
    act(() => button('Trust suggested reads').click());
    current = { ...server, revision: refreshed, config: { ...server.config, enabled_tools: [] } };
    await act(async () => invalidate('mcp-servers'));
    await act(async () => button('Save changes').click());
    expect(update).toHaveBeenCalledWith('docs', expect.anything(), expect.objectContaining({ revision: original }));
  } finally {
    act(() => root.unmount());
  }
});

it('loads tools on connection and keeps the draft across a clear-auth revision', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  invalidate('mcp-servers');
  const server = { id: 'docs', name: 'Docs', status: 'connecting' as const, owner_id: 'me', enabled: true, revision: original,
    has_oauth_token: false, config: { endpoint: 'https://example.com/mcp', auth_mode: 'oauth' } };
  let current: Omit<typeof server, 'status'> & { status: string } = server;
  vi.stubGlobal('fetch', async () => Response.json([current]));
  const update = vi.spyOn(api.mcpServers, 'update').mockResolvedValue(server);
  const tools = vi.spyOn(api.mcpServers, 'tools').mockResolvedValue([{ description: '', name: 'docs__read', original_name: 'read', read_only_hint: true }]);
  vi.spyOn(api.mcpServers, 'clearOAuth').mockResolvedValue(undefined);
  const host = document.createElement('div');
  const root = createRoot(host);
  try {
    await act(async () => root.render(<McpServerPanel />));
    await act(async () => host.querySelector<HTMLButtonElement>('.resource-row-title button')!.click());
    expect(tools).not.toHaveBeenCalled();
    current = { ...server, status: 'connected' as const, has_oauth_token: true };
    await act(async () => invalidate('mcp-servers'));
    expect(tools).toHaveBeenCalledWith('docs');
    const button = (name: string) => [...host.querySelectorAll('button')].find(b => b.textContent === name)!;
    act(() => button('Trust suggested reads').click());
    current = { ...server, status: 'needs_auth' as const, revision: refreshed };
    await act(async () => button('Clear auth').click());
    expect(host.textContent).toContain('Connect this server to edit its tools.');
    await act(async () => button('Save changes').click());
    expect(update).toHaveBeenCalledWith('docs', expect.objectContaining({
      config: expect.objectContaining({ read_only_tools: ['read'] }),
    }), expect.objectContaining({ revision: original }));
  } finally {
    act(() => root.unmount());
  }
});

it('shows a shared server’s trusted read-only tools and header names without exposing credentials', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  invalidate('mcp-servers');
  vi.stubGlobal('fetch', async () => Response.json([{
    id: 'shared', name: 'Shared', status: 'connected' as const, owner_id: 'other', scope: 'global',
    config: { auth_mode: 'header', headers: { Authorization: 'private-value' }, read_only_tools: ['search', 'fetch'] },
    connection: { server_name: 'Docs API', server_version: '1.3', protocol_version: '2025-11-25', capabilities: ['tools', 'tools.listChanged'] },
  }]));
  vi.spyOn(api.mcpServers, 'tools').mockResolvedValue([{ name: 'shared__update', original_name: 'update', description: 'Update a file' }]);
  const host = document.createElement('div');
  const root = createRoot(host);
  try {
    await act(async () => root.render(<McpServerPanel />));
    await act(async () => host.querySelector<HTMLButtonElement>('.resource-row-title button')!.click());
    expect(host.querySelector('dl')!.textContent).toContain('Authorization');
    const details = host.querySelector('.settings-groups')!;
    expect(details.querySelector('details[open]')).toBeNull();
    expect(details.querySelectorAll('details')).toHaveLength(3);
    expect(details.textContent).toContain('search, fetch');
    expect(details.textContent).toContain('Update a file');
    expect(details.textContent).toContain('Docs API 1.3');
    expect(details.textContent).toContain('Latest (2026-07-28)');
    expect(details.textContent).toContain('2025-11-25');
    expect(details.textContent).toContain('Tools, Tool list updates');
    expect(host.innerHTML).not.toContain('private-value');
    expect(host.querySelector('input, textarea, select, [role=switch]')).toBeNull();
  } finally {
    act(() => root.unmount());
  }
});

it('keeps Slack MCP private even when an admin can share other servers', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  invalidate('mcp-servers');
  me.role = 'admin';
  const server = { revision: original, status: 'disconnected' as const, owner_id: 'me', scope: 'private', enabled: true };
  vi.spyOn(api.mcpServers, 'list').mockResolvedValue([
    { ...server, id: 'slack', name: 'Slack', config: { endpoint: 'https://mcp.slack.com/mcp', auth_mode: 'oauth' } },
    { ...server, id: 'other', name: 'Other', config: { endpoint: 'https://example.com/mcp' } },
  ]);
  const host = document.createElement('div');
  const root = createRoot(host);
  try {
    await act(async () => root.render(<McpServerPanel />));
    const rows = [...host.querySelectorAll('.resource-row')];
    expect(rows.find(row => row.textContent?.includes('Other'))?.textContent).toContain('Make global');
    const slack = rows.find(row => row.textContent?.includes('Slack'));
    expect(slack?.textContent).toContain('Edit');
    expect(slack?.textContent).not.toContain('Make global');
  } finally {
    act(() => root.unmount());
  }
});

it('checks the Slack catalog on connection and warns only for a successful empty response', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  invalidate('mcp-servers');
  const slack = { id: 's', name: 'My search', owner_id: 'me', enabled: true, revision: original,
    config: { endpoint: 'https://mcp.slack.com/mcp', auth_mode: 'oauth', enabled_tools: [] } };
  const other = { ...slack, id: 'other', name: 'Slack', status: 'connected' as const, config: { endpoint: 'https://example.com/mcp' } };
  const list = vi.spyOn(api.mcpServers, 'list').mockResolvedValue([{ ...slack, status: 'authorizing' as const }, other]);
  const tools = vi.spyOn(api.mcpServers, 'tools').mockResolvedValue([]);
  const host = document.createElement('div');
  const root = createRoot(host);
  const refresh = async (status: 'connecting' | 'connected', revision = original) => {
    list.mockResolvedValue([{ ...slack, status, revision }, other]);
    await act(async () => invalidate('mcp-servers'));
  };
  try {
    await act(async () => root.render(<McpServerPanel />));
    expect(tools).not.toHaveBeenCalled();
    await refresh('connected');
    expect(host.textContent).toContain('Connected');
    expect(host.textContent).toContain('Slack returned no tools');
    await refresh('connected');
    expect(tools).toHaveBeenCalledExactlyOnceWith('s');
    await refresh('connecting');
    expect(host.textContent).not.toContain('Slack returned no tools');
    tools.mockRejectedValueOnce(new Error('unavailable'));
    await refresh('connected');
    expect(host.textContent).not.toContain('Slack returned no tools');
    tools.mockResolvedValueOnce([{ description: '', name: 's__read', original_name: 'read', enabled: false }]);
    await refresh('connected', refreshed);
    expect(tools).toHaveBeenCalledTimes(3);
    expect(host.textContent).not.toContain('Slack returned no tools');
  } finally {
    act(() => root.unmount());
  }
});

it('shows each MCP state in text and keeps connection actions separate from the switch and row menu', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  invalidate('mcp-servers');
  const statuses = ['connected', 'connecting', 'authorizing', 'needs_auth', 'disconnected', 'disabled'] as const;
  const rows = statuses.map(status => ({
    revision: original, config: {}, id: status, name: status, status, enabled: status !== 'disabled', owner_id: 'me',
  }));
  vi.spyOn(api.mcpServers, 'list').mockResolvedValue([
    ...rows, { revision: original, config: {}, enabled: true, id: 'shared', name: 'Shared', status: 'disconnected' as const, owner_id: 'other', scope: 'global' },
  ]);
  const host = document.createElement('div');
  const root = createRoot(host);
  try {
    await act(async () => root.render(<McpServerPanel />));
    const items = [...host.querySelectorAll('li.resource-row')];
    expect(items.map(el => el.querySelector('.resource-row-meta > :first-child')?.textContent)).toEqual([
      'Connected', 'Connecting…', 'Authorizing…', 'Needs authorization', 'Disconnected', 'Disabled', 'Disconnected',
    ]);
    expect(items.map(el => el.querySelector('.resource-row-connection button')?.textContent)).toEqual([
      undefined, undefined, 'Retry', 'Authorize', 'Connect', undefined, undefined,
    ]);
    expect(items[2].querySelector('button[aria-label="Retry authorization"]')).not.toBeNull();
    for (const item of items.slice(0, statuses.length)) {
      const controls = item.querySelector('.resource-row-actions')!;
      expect(controls.querySelector('[role=switch]')).not.toBeNull();
      expect(controls.querySelector('[aria-label^="Actions for"]')).not.toBeNull();
    }
    const shared = items[statuses.length];
    expect(shared.textContent).toContain('Waiting for an admin to reconnect');
    expect(shared.querySelector('[role=switch]')).toBeNull();
  } finally {
    act(() => root.unmount());
  }
});

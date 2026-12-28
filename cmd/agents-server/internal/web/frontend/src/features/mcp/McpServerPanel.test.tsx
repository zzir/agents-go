// @vitest-environment jsdom
import { describe, it, expect, beforeAll, afterAll, vi } from 'vitest';
import { act, type ComponentProps, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';

// Keep native checkbox behavior in the editor.
vi.mock('@primer/react', () => ({
  Button: ({ children, onClick, disabled }: { children?: ReactNode; onClick?: () => void; disabled?: boolean }) => <button type="button" onClick={onClick} disabled={disabled}>{children}</button>,
  TextInput: ({ monospace: _monospace, block: _block, ...p }: Record<string, unknown>) => <input {...(p as object)} />,
  Label: ({ children }: { children?: ReactNode }) => <span>{children}</span>,
  Link: ({ children }: { children?: ReactNode }) => <a>{children}</a>,
  Select: Object.assign(
    ({ children, block: _block, ...p }: { children?: ReactNode; block?: boolean }) => <select {...(p as object)}>{children}</select>,
    { Option: ({ children, ...p }: { children?: ReactNode }) => <option {...(p as object)}>{children}</option> },
  ),
  Stack: ({ children }: { children?: ReactNode }) => <div>{children}</div>,
  Flash: ({ children }: { children?: ReactNode }) => <div>{children}</div>,
  Checkbox: (p: ComponentProps<'input'>) => <input type="checkbox" {...p} />,
  FormControl: Object.assign(({ children }: { children: ReactNode }) => <div>{children}</div>, { Label: 'label', Caption: 'span' }),
  useConfirm: () => async () => false,
}));
// The field wrappers (lib/form) render as plain boxes.
vi.mock('@/lib/form', () => ({
  fc: (_label: string, control: ReactNode, caption?: ReactNode, opts?: { error?: string }) => <div>{control}{opts?.error || caption}</div>,
  seg: () => null,
}));
vi.mock('@/components/FormActions', () => ({
  FormActions: ({ onSave, onCancel, saveDisabled }: { onSave: () => void; onCancel?: () => void; saveDisabled?: boolean }) =>
    <div><button type="button" onClick={onSave} disabled={saveDisabled}>Save</button>{onCancel && <button type="button" onClick={onCancel}>Cancel</button>}</div>,
}));
vi.mock('@/components/SecretInput', () => ({ SecretInput: ({ monospace: _monospace, block: _block, ...p }: Record<string, unknown>) => <input {...(p as object)} /> }));
vi.mock('@/components/TokenListInput', () => ({ TokenListInput: () => null }));
vi.mock('@/components/CrudPanel', () => ({ CrudPanel: () => null, RowActionsMenu: () => null, ScopeBadge: () => null }));
vi.mock('@/components/ScopeFilter', () => ({ useScopeFilter: () => null }));
vi.mock('@/components/TransferDialog', () => ({ useTransfer: () => ({ dialog: null, start: () => {} }) }));
vi.mock('@/components/ResourceRow', () => ({ ResourceRow: () => null }));
vi.mock('@/lib/JsonField', () => ({ JsonField: () => null }));
vi.mock('@/lib/hooks', () => ({ useCrud: () => ({ items: [] }) }));
vi.mock('@/lib/toast', () => ({ toast: { error: () => {} } }));
const { toolsOf } = vi.hoisted(() => ({ toolsOf: { value: [] as McpTool[] } }));
vi.mock('@/lib/api', () => ({ api: { mcpServers: { tools: async () => toolsOf.value } } }));
import { McpForm, flatten, pack } from '@/features/mcp/McpServerPanel';
import { readOnlyHinted, type McpTool } from './ToolPermissions';

const g = globalThis as Record<string, unknown>;
let savedActEnv: unknown;
beforeAll(() => { savedActEnv = g.IS_REACT_ACT_ENVIRONMENT; g.IS_REACT_ACT_ENVIRONMENT = true; });
afterAll(() => { if (savedActEnv === undefined) delete g.IS_REACT_ACT_ENVIRONMENT; else g.IS_REACT_ACT_ENVIRONMENT = savedActEnv; });

describe('read-only permissions of an MCP server', () => {
  it('shows only live connection details and keeps the configured protocol independent', async () => {
    const host = document.createElement('div');
    const root = createRoot(host);
    const onSave = vi.fn();
    const initial = {
      id: 'm', name: 'files', enabled: true, config: { endpoint: 'https://example.com/mcp', auth_mode: 'oauth' },
      connection: { server_name: 'Catalog', server_version: '3.0', protocol_version: '2025-11-25', capabilities: ['resources.subscribe'] },
    };
    try {
      await act(async () => root.render(<McpForm initial={{ ...initial, status: 'connected' }} onSave={onSave} />));
      expect(host.textContent).not.toContain('CIMD');
      expect([...host.querySelectorAll('.settings-group-title')].map(t => t.textContent)).toEqual([
        'OAuth settings', 'Tool permissions', 'Advanced', 'Connection details',
      ]);
      expect(host.querySelector('details[open]')).toBeNull();
      expect(host.querySelector('input[placeholder="Automatic registration"]')!.closest('details')).not.toBeNull();
      expect(host.querySelector('input[type=number]')!.closest('details')!.querySelector('summary')!.textContent).toContain('Advanced');
      expect(host.querySelector('dl')?.textContent).toContain('Catalog 3.0');
      expect(host.querySelector('dl')?.textContent).toContain('2025-11-25');
      expect(host.querySelector('dl')?.textContent).toContain('Resource subscriptions');
      act(() => [...host.querySelectorAll('button')].find(b => b.textContent === 'Save')!.click());
      expect(onSave.mock.lastCall![0]).toEqual({ name: 'files', enabled: true, config: initial.config });
      await act(async () => root.render(<McpForm initial={{ ...initial, status: 'disconnected' }} onSave={onSave} />));
      expect(host.querySelector('dl')).toBeNull();
    } finally {
      act(() => root.unmount());
    }
  });

  it('keeps custom OAuth and retry drafts when sections close and blocks invalid retries', async () => {
    const host = document.createElement('div');
    const root = createRoot(host);
    const onSave = vi.fn();
    const initial = { id: 'm', name: 'files', enabled: true, status: 'disconnected' as const,
      config: { endpoint: 'https://example.com/mcp', auth_mode: 'oauth', oauth_client_id: 'demo', oauth_scopes: 'read' } };
    try {
      await act(async () => root.render(<McpForm initial={initial} onSave={onSave} />));
      const retries = host.querySelector<HTMLInputElement>('input[type=number]')!;
      const save = [...host.querySelectorAll('button')].find(b => b.textContent === 'Save')!;
      const change = (value: string) => act(() => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(retries, value);
        retries.dispatchEvent(new Event('input', { bubbles: true }));
      });
      expect(host.querySelector('summary')!.textContent).toContain('Registered client');
      expect(host.querySelectorAll('input[type=number]')).toHaveLength(1);
      const details = retries.closest('details')!;
      details.open = true;
      expect(host.querySelector('summary')!.textContent).toContain('read');
      change('1e2');
      expect(save.disabled).toBe(true);
      change('-2');
      details.open = false;
      expect(save.disabled).toBe(true);
      expect(details.querySelector('summary')!.textContent).toContain('Check retry settings');
      details.open = true;
      change('2');
      expect(host.querySelectorAll('input[type=number]')).toHaveLength(2);
      details.open = false;
      expect(details.querySelector('summary')!.textContent).toContain('2 retries');
      act(() => save.click());
      expect(onSave.mock.lastCall![0].config).toEqual({ ...initial.config, max_retry_attempts: 2 });
    } finally {
      act(() => root.unmount());
    }
  });

  it('keeps the client secret visible until the client ID is restored or the secret is explicitly cleared', async () => {
    const host = document.createElement('div');
    const root = createRoot(host);
    const onSave = vi.fn();
    const config = { endpoint: 'https://example.org/mcp', auth_mode: 'oauth', oauth_client_id: 'demo', oauth_client_secret: '********' };
    const change = (field: HTMLInputElement, value: string) => act(() => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(field, value);
      field.dispatchEvent(new Event('input', { bubbles: true }));
    });
    try {
      await act(async () => root.render(<McpForm initial={{ id: 's', name: 'Docs', enabled: true, status: 'disconnected', config }} onSave={onSave} />));
      const id = host.querySelector<HTMLInputElement>('input[placeholder="Automatic registration"]')!;
      const secret = () => host.querySelector<HTMLInputElement>('input[aria-label="Client secret"]');
      const save = [...host.querySelectorAll('button')].find(b => b.textContent === 'Save')!;
      change(id, '');
      expect(secret()?.value).toBe('********');
      expect(host.querySelector('summary')!.textContent).toContain('Check client ID');
      expect(host.textContent).toContain('clear the client secret');
      expect(save.disabled).toBe(true);
      change(id, 'demo');
      act(() => save.click());
      expect(onSave.mock.lastCall![0].config).toEqual(config);
      change(id, '');
      change(secret()!, '');
      expect(save.disabled).toBe(false);
      act(() => save.click());
      expect(onSave.mock.lastCall![0].config).toEqual({ endpoint: config.endpoint, auth_mode: 'oauth' });
    } finally {
      act(() => root.unmount());
    }
  });

  it('preserves an absent legacy allowlist and an explicit empty allowlist independently of trust', () => {
    const legacy = flatten({ id: 'old', config: { read_only_tools: ['old'] } });
    expect(pack(legacy).config).not.toHaveProperty('enabled_tools');
    const closed = flatten({ id: 'new', config: { enabled_tools: [], read_only_tools: ['old'] } });
    expect(pack(closed).config).toEqual({ endpoint: '', enabled_tools: [] });
  });

  it('round-trips read_only_tools through the form and keeps the key out when empty', () => {
    const form = flatten({ name: 's', config: { endpoint: 'http://x', read_only_tools: ['search', 'fetch'] } });
    expect(form.read_only_tools).toEqual(['search', 'fetch']);
    expect(pack(form).config?.read_only_tools).toEqual(['search', 'fetch']);
    expect(pack({ ...form, read_only_tools: [] }).config).not.toHaveProperty('read_only_tools');
  });

  // The pin travels as a plain string and stays out of the config when unset,
  // so a server left on the default keeps following the SDK's latest.
  it('round-trips protocol_version and keeps the key out when unpinned', () => {
    const form = flatten({ name: 's', config: { endpoint: 'http://x', protocol_version: '2025-11-25' } });
    expect(form.protocol_version).toBe('2025-11-25');
    expect(pack(form).config?.protocol_version).toBe('2025-11-25');
    expect(pack({ ...form, protocol_version: '' }).config).not.toHaveProperty('protocol_version');
  });

  it("adopts the server's read-only hints only on the explicit button", () => {
    expect(readOnlyHinted([
      { name: 'd__search', original_name: 'search', read_only_hint: true },
      { name: 'd__write', original_name: 'write' },
      { name: 'd__fetch', original_name: 'fetch', read_only_hint: true },
    ])).toEqual(['search', 'fetch']);
  });

  it('lists a connected server\'s tools, saves the picked ones', async () => {
    toolsOf.value = [
      { name: 'd__search', original_name: 'search', read_only_hint: true, description: 'find' },
      { name: 'd__write', original_name: 'write' },
    ];
    const onSave = vi.fn();
    const host = document.createElement('div');
    document.body.appendChild(host);
    const root = createRoot(host);
    await act(async () => {
      root.render(<McpForm initial={{ id: 'm1', name: 'docs', enabled: true, status: 'connected', config: { endpoint: 'http://x' } }} onSave={onSave} />);
    });
    await act(async () => {});
    const checkbox = (name: string) => [...host.querySelectorAll('label')].find(e => e.textContent === name && !e.closest('.mcp-permissions'))!
      .parentElement!.querySelector<HTMLInputElement>('input[type=checkbox]')!;
    const trust = (name: string) => host.querySelector<HTMLInputElement>('input[aria-label="Trust ' + name + ' as read-only"]')!;
    expect(trust('search').checked).toBe(false);
    await act(async () => { trust('write').click(); });
    await act(async () => { checkbox('Enabled').click(); });
    await act(async () => { checkbox('Use structured content').click(); });
    expect(onSave).not.toHaveBeenCalled();
    await act(async () => { [...host.querySelectorAll('button')].find(b => b.textContent === 'Save')!.click(); });
    expect(onSave).toHaveBeenCalledTimes(1);
    expect(onSave.mock.calls[0][0]).toMatchObject({
      enabled: false, config: { read_only_tools: ['write'], use_structured_content: true },
    });
    // The hints, adopted on purpose.
    await act(async () => { [...host.querySelectorAll('button')].find(b => b.textContent === 'Trust suggested reads')!.click(); });
    await act(async () => { [...host.querySelectorAll('button')].find(b => b.textContent === 'Save')!.click(); });
    expect(onSave.mock.calls[1][0].config.read_only_tools).toEqual(['search']);
    expect(onSave.mock.calls[1][0].config).not.toHaveProperty('enabled_tools');
    const toggle = (name: string) => host.querySelector<HTMLInputElement>('input[aria-label="Enable ' + name + '"]')!;
    await act(async () => { toggle('search').click(); });
    expect(trust('search').disabled).toBe(true);
    expect(trust('search').checked).toBe(false);
    const save = () => act(async () => { [...host.querySelectorAll('button')].find(b => b.textContent === 'Save')!.click(); });
    await save();
    expect(onSave.mock.lastCall![0].config.enabled_tools).toEqual(['write']);
    await act(async () => { toggle('write').click(); });
    await save();
    expect(onSave.mock.lastCall![0].config.enabled_tools).toEqual([]);
    await act(async () => { toggle('search').click(); });
    expect(trust('search').checked).toBe(false);
    await save();
    expect(onSave.mock.lastCall![0].config).not.toHaveProperty('read_only_tools');
    act(() => root.unmount());
    host.remove();
  });

  it('selects OAuth for the hosted Slack endpoint and leaves other endpoints unchanged', async () => {
    const host = document.createElement('div');
    const root = createRoot(host);
    const onSave = vi.fn();
    try {
      await act(async () => root.render(<McpForm onSave={onSave} />));
      const endpoint = host.querySelector<HTMLInputElement>('input[placeholder="http://localhost:3000/mcp"]')!;
      const auth = host.querySelector('select')!;
      const save = [...host.querySelectorAll('button')].find(b => b.textContent === 'Save')!;
      const change = (url: string) => act(() => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(endpoint, url);
        endpoint.dispatchEvent(new Event('input', { bubbles: true }));
      });
      change('https://mcp.slack.com/other');
      expect(save.disabled).toBe(true);
      change('https://mcp.slack.com/mcp');
      expect(auth.value).toBe('oauth');
      expect([...auth.options].map(o => o.value)).toEqual(['header', 'oauth']);
      expect(host.textContent).toContain('Enter the client ID and secret');
      act(() => save.click());
      expect(onSave.mock.lastCall![0].config).toMatchObject({ auth_mode: 'oauth', enabled_tools: [] });
      change('https://example.com/mcp');
      expect(auth.value).toBe('');
      act(() => {
        auth.value = 'header';
        auth.dispatchEvent(new Event('change', { bubbles: true }));
      });
      change('https://mcp.slack.com/mcp');
      expect(auth.value).toBe('header');
      act(() => save.click());
      expect(onSave).toHaveBeenCalledTimes(1);
    } finally {
      act(() => root.unmount());
    }
  });

  it('requires an authorization header for manual Slack authentication', () => {
    const form = flatten({ config: { endpoint: 'https://mcp.slack.com/mcp', auth_mode: 'header' } });
    expect(() => pack({ ...form, headers: '{"Other":"test"}' })).toThrow('Authorization');
    expect(pack({ ...form, headers: '{"authorization":"********"}' }).config).toMatchObject({
      auth_mode: 'header', headers: { authorization: '********' },
    });
  });

  it('prevents repointing a shared server at Slack, including nonstandard paths', async () => {
    const host = document.createElement('div');
    const root = createRoot(host);
    const onSave = vi.fn();
    const server = { id: 'shared', name: 'Shared', enabled: true, status: 'disconnected' as const, scope: 'global',
      config: { endpoint: 'https://example.com/mcp' } };
    try {
      await act(async () => root.render(<McpForm initial={server} onSave={onSave} />));
      const save = [...host.querySelectorAll('button')].find(b => b.textContent === 'Save')!;
      expect(save.disabled).toBe(false);
      const endpoint = host.querySelector<HTMLInputElement>('input[placeholder="http://localhost:3000/mcp"]')!;
      for (const url of ['https://mcp.slack.com/mcp', 'https://MCP.Slack.com.:443/other']) {
        act(() => {
          Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(endpoint, url);
          endpoint.dispatchEvent(new Event('input', { bubbles: true }));
        });
        expect(save.disabled).toBe(true);
        expect(host.textContent).toContain('Slack MCP requires a private server');
      }
    } finally {
      act(() => root.unmount());
    }
  });

  it('explains Slack defaults and distinguishes an empty catalog from disabled tools', async () => {
    const host = document.createElement('div');
    const root = createRoot(host);
    const onSave = vi.fn();
    const server = { id: 's', name: 'Slack', enabled: true, status: 'connected' as const, has_oauth_token: true,
      config: { endpoint: 'https://mcp.slack.com/mcp', auth_mode: 'oauth', enabled_tools: [] } };
    try {
      toolsOf.value = [];
      await act(async () => root.render(<McpForm initial={server} onSave={onSave} />));
      const defaults = 'im:history search:read.im search:read.mpim search:read.private search:read.public';
      expect(host.textContent).toContain('Slack MCP is private');
      expect(host.textContent).toContain('IM bots cannot use this connection');
      expect(host.textContent).toContain(defaults);
      expect(host.textContent).toContain('public and private channels');
      expect(host.textContent).toContain('group DMs');
      const permissions = () => host.querySelector('.mcp-permissions')!.textContent;
      expect(permissions()).toContain('Slack returned no tools');
      expect(permissions()).toContain('Clear auth');
      expect(permissions()).toContain('Authorize');
      await act(async () => { [...host.querySelectorAll('button')].find(b => b.textContent === 'Save')!.click(); });
      expect(onSave.mock.lastCall![0].config).not.toHaveProperty('oauth_scopes');

      toolsOf.value = [{ name: 's__search', original_name: 'search', enabled: false }];
      await act(async () => root.render(<McpForm key="disabled" initial={server} onSave={onSave} />));
      expect(permissions()).toContain('0 of 1 enabled');
      expect(permissions()).not.toContain('Slack returned no tools');

      toolsOf.value = [];
      const other = { ...server, config: { ...server.config, endpoint: 'https://example.com/mcp' } };
      await act(async () => root.render(<McpForm key="other" initial={other} onSave={onSave} />));
      expect(permissions()).toContain('The server lists no tools.');
      expect(host.textContent).not.toMatch(/Slack returned no tools|search:read\.im/);
    } finally {
      act(() => root.unmount());
    }
  });

  it('starts with no tools, keeps disabled tools visible, and never trusts known writes', async () => {
    const host = document.createElement('div');
    const root = createRoot(host);
    const onSave = vi.fn();
    const save = () => act(async () => { [...host.querySelectorAll('button')].find(b => b.textContent === 'Save')!.click(); });
    try {
      await act(async () => root.render(<McpForm onSave={onSave} />));
      await save();
      expect(onSave.mock.lastCall![0].config.enabled_tools).toEqual([]);
      toolsOf.value = [
        { name: 's__search', original_name: 'search', enabled: false, read_only_hint: true },
        { name: 's__send', original_name: 'send', enabled: true, blocked_in_im: true, read_only_hint: true, write_tool: true },
      ];
      await act(async () => root.render(<McpForm key="edit" initial={{
        id: 'slack', name: 'Slack', enabled: true, status: 'connected', config: {
          endpoint: 'https://mcp.slack.com/mcp', auth_mode: 'oauth', enabled_tools: ['send'],
        },
      }} onSave={onSave} />));
      expect(host.textContent).toContain('search:read.im');
      expect(host.textContent).toContain('Excluded');
      expect(host.querySelector<HTMLInputElement>('input[aria-label="Enable search"]')!.checked).toBe(false);
      expect(host.querySelector<HTMLInputElement>('input[aria-label="Trust send as read-only"]')!.disabled).toBe(true);
      expect([...host.querySelectorAll('button')].find(b => b.textContent === 'Trust suggested reads')!.disabled).toBe(true);
    } finally {
      act(() => root.unmount());
    }
  });
});

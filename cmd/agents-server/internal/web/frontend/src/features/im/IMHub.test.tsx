// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, type ReactNode, type ComponentProps } from 'react';
import { createRoot } from 'react-dom/client';
import { invalidate } from '@/lib/apiCache';
import { SettingsPanel } from '@/features/settings/SettingsPanel';
import { IMSession } from './IMSession';
import { IMHub } from './IMHub';

const confirm = vi.hoisted(() => vi.fn(async (_options: { title: string }) => true));
vi.mock('@primer/react', () => {
  const Box = ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  const Button = ({ children, onClick, disabled }: ComponentProps<'button'>) => <button type="button" onClick={onClick} disabled={disabled}>{children}</button>;
  const Input = ({ type, value, onChange, placeholder, 'aria-label': label }: ComponentProps<'input'>) =>
    <input type={type} aria-label={label} value={value} onChange={onChange} placeholder={placeholder} />;
  return {
    PageHeader: Object.assign(Box, { Title: Box, TitleArea: Box, Description: Box }),
    FormControl: Object.assign(Box, { Label: Box, Caption: Box }), Button, Link: Button,
    TextInput: Object.assign(Input, { Action: Box }), Textarea: Input, Stack: Box, Label: Box, Flash: Box, useConfirm: () => confirm,
    Select: Object.assign(Box, { Option: Box }), SegmentedControl: Object.assign(Box, { Button }),
    Checkbox: (props: ComponentProps<'input'>) => <input type="checkbox" {...props} />, ToggleSwitch: Button,
  };
});
vi.mock('@/features/settings/AppearanceSection', () => ({ AppearanceSection: () => null }));
vi.mock('@/features/settings/serverInfo', () => ({ useServerInfo: () => ({ data: null }) }));
vi.mock('@/components/AgentAvatar', () => ({ AgentAvatar: () => null }));
vi.mock('@/components/AgentPicker', () => ({ AgentPicker: () => null }));
vi.mock('@/components/Loading', () => ({ Loading: () => null }));
vi.mock('@/features/chat/WorkspaceControls', () => ({ NewWorkspaceDialog: () => null }));
vi.mock('@/lib/me', () => ({ useMe: () => ({ me: { id: 'me' } }) }));

const mine = {
  id: 'a', team_id: 'T1', bot_user_id: 'U1', owned: true, name: 'Scout', description: 'Researcher', enabled: true, verified: true, status: 'connected',
  agent_config_id: 'agent', version: 3, bot_token: '********', app_token: '********',
};
const foreign = {
  id: 'b', team_id: 'T1', bot_user_id: 'U2', owned: false, enabled: true, status: 'error', name: 'Private name', error: 'Foreign detail',
};
let others: typeof mine[] = [];
const requests: { path: string; method?: string; body?: Record<string, unknown> }[] = [];
const fetchMock = async (url: string, opts: RequestInit) => {
  const path = url.slice('/api/v1'.length);
  requests.push({ path, method: opts.method, body: opts.body ? JSON.parse(String(opts.body)) : undefined });
  if (path === '/im/accounts') return Response.json({ accounts: [mine, foreign, ...others], encrypted: false });
  if (path === '/setting-defs') return Response.json([
    { key: 'im_relay_limit', kind: 'int', group: 'im', min: 0, max: 100, default: '6', label: 'Slack relay limit' },
    { key: 'other', kind: 'string', group: 'prompt', label: 'Ordinary setting' },
  ]);
  if (path === '/settings') return Response.json([]);
  if (path === '/im/accounts/a') return Response.json(mine);
  if (path === '/im/manifest') return Response.json({ name: 'Scout' });
  if (path === '/agents') return Response.json([{ id: 'agent', name: 'Writer', scope: 'global', memory: { memory_tools: true }, tools: ['team', 'personal'] }]);
  if (path === '/mcp-servers') return Response.json([
    { id: 'team', scope: 'global', name: 'Shared server', enabled: true },
    { id: 'personal', scope: 'private', name: 'My documents', enabled: true },
    { id: 'unused', scope: 'global', name: 'Unused server', enabled: true },
  ]);
  if (path === '/im/accounts/a/deliveries') return Response.json([
    { id: 'm', status: 'unknown', version: 4, session_id: 's', channel_id: 'C1', kind: 'final', part: 1, parts: 2 },
    { id: 'f', status: 'failed', version: 2, channel_id: 'C2' },
  ]);
  return opts.method ? new Response(null, { status: 204 }) : Response.json([]);
};

let host: HTMLElement;
let root: ReturnType<typeof createRoot>;
const openSession = vi.fn();
beforeEach(async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal('fetch', fetchMock);
  invalidate(/.*/);
  others = [];
  requests.length = 0;
  confirm.mockClear();
  openSession.mockClear();
  host = document.createElement('div');
  document.body.append(host);
  root = createRoot(host);
  await act(async () => { root.render(<IMHub openSession={openSession} />); });
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});
const buttons = (text: string) => [...host.querySelectorAll('button')].filter(el => el.textContent === text);
const click = (text: string, index = 0) => act(async () => { buttons(text)[index].click(); });
const input = (el: HTMLInputElement, text: string) => act(async () => {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(el, text);
  el.dispatchEvent(new Event('input', { bubbles: true }));
});

describe('IM account boundaries', () => {
  it('uses the settings registry for the site-wide limit, keeps drafts and excludes IM from General', async () => {
    expect(host.textContent).toContain('Slack relay limit');
    expect(host.textContent).not.toContain('Ordinary setting');
    const relay = host.querySelector<HTMLInputElement>('input[type=number]')!;
    expect(relay.placeholder).toBe('6');
    await input(relay, '0');
    await click('Edit');
    await click('Cancel');
    expect(host.querySelector<HTMLInputElement>('input[type=number]')!.value).toBe('0');
    await click('Save');
    expect(requests.find(r => r.method === 'PUT')).toMatchObject({ path: '/settings/im_relay_limit', body: { value: '0' } });
    await act(async () => { root.render(<SettingsPanel />); });
    expect(host.textContent).not.toContain('Slack relay limit');
    expect(host.textContent).toContain('Ordinary setting');
  });

  it('saves only selected peer connection IDs from this owner and workspace, separately from approvers', async () => {
    others = [
      { ...mine, id: 'same', bot_user_id: 'U3', name: 'Peer' },
      { ...mine, id: 'different', team_id: 'T2', bot_user_id: 'U4', name: 'Other workspace' },
    ];
    await click('Refresh');
    await click('Edit');
    expect(host.textContent).toContain('Peer');
    expect(host.textContent).not.toContain('Other workspace');
    expect(host.textContent).not.toContain('Private name');
    const boxes = host.querySelectorAll<HTMLInputElement>('input[type=checkbox]');
    expect(boxes).toHaveLength(2);
    await act(async () => { boxes[0].click(); });
    await input(host.querySelector<HTMLInputElement>('input[placeholder="U123, U789"]')!, 'U1, U2 U1');
    await click('Save');
    expect(requests.find(r => r.path === '/im/accounts/a' && r.method === 'PUT')?.body).toMatchObject({
      approvers: ['U1', 'U2'], members: [], peers: ['same'], mcp_servers: [],
    });
  });

  it('separates relay origin, parent, original sender, approval expiry and actual receipt in a thread', async () => {
    const history = {
      place: { name: 'team', channel_id: 'C1' }, conversation: { thread_ts: '1.1' },
      runs: [{ id: 'r', source: 'peer', initiator: 'U7', sender_id: 'app-sender', parent_id: 'prior-run', generation: '2.2',
        original: 'Please check', destination: 'thread', status: 'completed' }],
      deliveries: [{ id: 'o', run_id: 'r', kind: 'reply', status: 'posted', posted_ts: '3.3' }],
    };
    await act(async () => {
      root.render(<IMSession detached={false} history={history} error={null} reload={async () => {}} approvalExpires="2026-01-01T00:00:00Z" />);
    });
    for (const word of ['#team', 'Slack relay', 'U7', 'app-sender', 'prior-run', '2.2', 'Please check', 'completed', 'posted', '3.3', 'Approval expires']) {
      expect(host.textContent).toContain(word);
    }
    await act(async () => { root.render(<IMSession detached history={history} error={null} reload={async () => {}} />); });
    expect(host.textContent).toContain('Read-only history');
    expect(host.textContent).not.toContain('app-sender');
  });

  it('redacts other admins and offers them only an emergency stop with confirmation', async () => {
    expect(host.textContent).toContain('plain text');
    expect(host.textContent).toContain('Scout');
    expect(host.textContent).not.toContain('Private name');
    expect(host.textContent).not.toContain('Foreign detail');
    expect(buttons('Edit')).toHaveLength(1);
    expect(buttons('Deliveries')).toHaveLength(1);
    expect(buttons('Disable')).toHaveLength(2);
    await click('Disable', 1);
    expect(confirm).toHaveBeenCalledTimes(1);
    expect(requests.some(r => r.path === '/im/accounts/b/disable' && r.method === 'POST')).toBe(true);
  });

  it('only sends the name and description for a manifest, preserves secret masks and grants MCP explicitly', async () => {
    await click('Edit');
    expect(host.querySelectorAll('input[type=password]')).toHaveLength(2);
    await click('Generate manifest');
    expect(requests.find(r => r.path === '/im/manifest')?.body).toEqual({ name: 'Scout', description: 'Researcher' });
    expect(host.textContent).toContain('Shared server');
    expect(host.textContent).not.toContain('My documents');
    expect(host.textContent).not.toContain('Unused server');
    const checkbox = host.querySelector<HTMLInputElement>('input[type=checkbox]')!;
    expect(checkbox.checked).toBe(false);
    await act(async () => { checkbox.click(); });
    await click('Save');
    expect(requests.find(r => r.method === 'PUT')?.body).toMatchObject({
      app_token: '********', bot_token: '********', version: 3, mcp_servers: ['team'], access: 'listed', members: [],
    });
  });

  it('keeps new drafts disabled with an empty access list and no team grants', async () => {
    await click('New IM agent');
    await input(host.querySelector<HTMLInputElement>('input[placeholder=Researcher]')!, 'Draft');
    await click('Save');
    expect(requests.find(r => r.path === '/im/accounts' && r.method === 'POST')?.body).toMatchObject({
      enabled: false, access: 'listed', members: [], agent_config_id: '', workspace_id: '', mcp_servers: [],
    });
  });

  it('confirms duplicate risk for an unknown delivery and posts a versioned decision for just that part', async () => {
    await click('Deliveries');
    expect(host.textContent).toContain('part 1/2');
    expect(buttons('Mark as posted')).toHaveLength(1);
    expect(buttons('Mark as posted')[0].disabled).toBe(true);
    await click('Open conversation');
    expect(openSession).toHaveBeenCalledWith('s');
    confirm.mockResolvedValueOnce(false);
    await click('Retry');
    expect(confirm.mock.calls[0][0].title).toContain('duplicate');
    expect(requests.some(r => r.method === 'POST')).toBe(false);
    await click('Retry');
    expect(requests.find(r => r.method === 'POST')).toMatchObject({
      path: '/im/accounts/a/deliveries/m', body: { action: 'retry', version: 4 },
    });
    await input(host.querySelector<HTMLInputElement>('input[aria-label="Slack message timestamp"]')!, '123.456');
    await click('Mark as posted');
    expect(requests.filter(r => r.method === 'POST')[1]?.body).toEqual({ action: 'posted', posted_ts: '123.456', version: 4 });
    await click('Retry', 1);
    expect(requests.filter(r => r.method === 'POST')[2]).toMatchObject({
      path: '/im/accounts/a/deliveries/f', body: { action: 'retry', version: 2 },
    });
    expect(confirm).toHaveBeenCalledTimes(2);
  });
});

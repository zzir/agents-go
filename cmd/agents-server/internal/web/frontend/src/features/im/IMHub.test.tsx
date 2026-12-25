// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, type ReactNode, type ComponentProps, type ComponentType } from 'react';
import { createRoot } from 'react-dom/client';
import { invalidate } from '@/lib/apiCache';
import type { IMTab } from '@/lib/route';
import { DISCARD_PROMPT, UnsavedContext } from '@/lib/unsaved';
import { SettingsPanel } from '@/features/settings/SettingsPanel';
import { IMReplyNotice, IMSession } from './IMSession';
import { IMHub } from './IMHub';
import { IMAccountForm } from './IMAccountForm';
import { IMMessageAttachment, IMMessageContext, IMMessageMeta } from './IMMessageMeta';
import { IMScheduleForm } from './IMScheduleForm';

const confirm = vi.hoisted(() => vi.fn(async (_options: { title: string }) => true));
vi.mock('@primer/react', async () => {
  const Box = ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  const Button = ({ children, onClick, disabled, 'aria-expanded': expanded, 'aria-controls': controls, 'aria-label': label }: ComponentProps<'button'>) =>
    <button type="button" aria-label={label} aria-expanded={expanded} aria-controls={controls} onClick={onClick} disabled={disabled}>{children}</button>;
  const Input = ({ type, value, onChange, onPaste, placeholder, 'aria-label': label, readOnly }: ComponentProps<'input'>) =>
    <input type={type} aria-label={label} value={value} onChange={onChange} onPaste={onPaste} placeholder={placeholder} readOnly={readOnly} />;
  const Item = ({ children, onSelect, disabled }: { children: ReactNode; onSelect: () => void; disabled?: boolean }) =>
    <Button disabled={disabled} onClick={onSelect}>{children}</Button>;
  return {
    Dialog: ({ children, onClose, footerButtons }: { children: ReactNode; onClose: () => void;
      footerButtons?: { content: string; disabled?: boolean; onClick: () => void }[] }) =>
      <div role="dialog" onKeyDown={e => { if (e.key === 'Escape') onClose(); }}>{children}<button onClick={onClose}>Close</button>{footerButtons?.map(b =>
        <Button key={b.content} onClick={b.onClick} disabled={b.disabled}>{b.content}</Button>)}</div>,
    IconButton: ({ icon: Icon, ...props }: ComponentProps<'button'> & { icon: ComponentType }) => <Button {...props}><Icon /></Button>,
    UnderlineNav: Object.assign(({ children }: ComponentProps<'nav'>) => <nav>{children}</nav>, { Item: ({ children, href, counter, onSelect, 'aria-current': current }: ComponentProps<'a'> & { counter?: number }) =>
      <a href={href} aria-current={current} onClick={onSelect}>{children} {counter}</a> }),
    ActionList: Object.assign(Box, { Item, LinkItem: 'a', LeadingVisual: Box, Divider: Box }),
    ActionMenu: Object.assign(Box, { Anchor: Box, Overlay: ({ children }: { children: ReactNode }) => <div role="menu">{children}</div> }),
    Heading: Box, CounterLabel: Box, RelativeTime: Box, Banner: ({ title }: { title: string }) => <div>{title}</div>,
    PageHeader: Object.assign(Box, { Title: Box, TitleArea: Box, TrailingVisual: Box, Description: Box, Actions: Box }),
    Pagination: (await import('@/components/paginationTestStub')).PaginationStub,
    FormControl: Object.assign(({ children, disabled }: ComponentProps<'fieldset'>) =>
      <fieldset disabled={disabled}>{children}</fieldset>, { Label: Box, Caption: Box }), Button, Link: Button,
    TextInputWithTokens: Input, TextInput: Object.assign(Input, { Action: Box }), Textarea: Input, Stack: Box, Label: Box, Flash: Box, useConfirm: () => confirm,
    Select: Object.assign(({ children, value, onChange, 'aria-label': label }: ComponentProps<'select'>) =>
      <select aria-label={label} value={value} onChange={onChange}>{children}</select>,
    { Option: (props: ComponentProps<'option'>) => <option {...props} /> }), SegmentedControl: Object.assign(Box, { Button }),
    Checkbox: (props: ComponentProps<'input'>) => <input type="checkbox" {...props} />, ToggleSwitch: ({ checked, onClick, disabled }: ComponentProps<'button'> & { checked: boolean }) =>
      <button type="button" role="switch" aria-checked={checked} disabled={disabled} onClick={onClick} />,
  };
});
vi.mock('@primer/react/experimental', () => {
  const Pass = ({ children }: { children: ReactNode }) => <>{children}</>;
  type Rows = {
    'aria-labelledby': string;
    data: { id: string }[];
    columns: { header: string; renderCell: (row: unknown) => ReactNode }[];
  };
  return {
    Blankslate: Object.assign(Pass, { Heading: Pass, Description: Pass, Visual: Pass }),
    Table: { Container: Pass },
    DataTable: ({ data, columns, 'aria-labelledby': label }: Rows) => (
      <table aria-labelledby={label}>
        <thead><tr>{columns.map(c => <th key={c.header}>{c.header}</th>)}</tr></thead>
        <tbody>{data.map(row => <tr key={row.id}>{columns.map(c => <td key={c.header}>{c.renderCell(row)}</td>)}</tr>)}</tbody>
      </table>
    ),
  };
});
vi.mock('@/features/settings/serverInfo', () => ({ useServerInfo: () => ({ data: null }) }));
vi.mock('@/components/AgentAvatar', () => ({ AgentAvatar: () => null }));
vi.mock('@/components/AgentPicker', () => ({ AgentPicker: () => null, ScopeHint: () => null, collidingNames: () => new Set() }));
vi.mock('@/components/Loading', () => ({ Loading: () => <div role="status">Loading…</div> }));
vi.mock('@/features/chat/WorkspaceControls', () => ({ NewWorkspaceDialog: () => null }));
vi.mock('@/lib/me', () => ({ useMe: () => ({ me: { id: 'me' } }) }));

const mine = {
  id: 'a', team_id: 'T1', bot_user_id: 'U1', owned: true, name: 'Scout', description: 'Researcher', enabled: true, verified: true, status: 'connected' as const,
  agent_config_id: 'agent', version: 3, bot_token: '********', app_token: '********',
};
const foreign = {
  id: 'b', team_id: 'T1', bot_user_id: 'U2', owned: false, enabled: true, status: 'error' as const, name: 'Private name', error: 'Foreign detail',
};
let canUpload: boolean | undefined;
let dmApprover: string | undefined;
let images: { image_reading?: boolean; can_read_files?: boolean; vision_verified?: boolean; image_model?: string; image_provider?: string } = {};
let acceptsImages = false;
let rejectProbe = false;
let files: { stage: string; status: string; reason?: string }[] = [];
let others: (typeof mine & { uncertain?: number; queued?: number })[] = [];
let approvals: { session_id: string; im_schedule_account_id?: string; tool_name: string; run_id: string }[] = [];
const schedule = { account_id: 'a', id: 'sch', name: 'Daily digest', version: 8, schedule: '@daily', channel_id: 'C1', target_name: 'team', brief: 'Summarize', enabled: true };
let deadline: string | undefined;
let paused = false;
let settingsFailed = false;
let fireDelay: Promise<void> | undefined;
let lostReply = false;
let longHistory = false;
let secondSchedule = false;
const followup = { ...schedule, id: 'once', schedule: '', name: 'Check CI', run_at: '2027-11-07T06:15:00Z',
  time_zone: 'America/New_York', session_id: 'original', session_gen: 'gen1', thread_ts: '1.100' };
let onceStatus: string | undefined;
let onceReason: string | undefined;
const runId = (n: number) => '00000000-0000-4000-8000-' + String(n).padStart(12, '0');
const requests: { path: string; method?: string; body?: Record<string, unknown> }[] = [];
const fetchMock = async (url: string, opts: RequestInit) => {
  const path = url.slice('/api/v1'.length);
  requests.push({ path, method: opts.method, body: opts.body ? JSON.parse(String(opts.body)) : undefined });
  if (path === '/im/accounts') return Response.json({ accounts: [mine, foreign, ...others], encrypted: false });
  if (path === '/approvals') return Response.json(approvals);
  if (path === '/setting-defs') return Response.json([
    { key: 'im_pause_proactive', kind: 'bool', group: 'im', label: 'Pause proactive messages' },
    { key: 'im_relay_limit', kind: 'int', group: 'im', min: 0, max: 100, default: '6', label: 'Slack relay limit' },
    { key: 'other', kind: 'string', group: 'prompt', label: 'Ordinary setting' },
  ]);
  if (path === '/settings' && settingsFailed) return Response.json({ error: { message: 'Offline' } }, { status: 503 });
  if (path === '/settings') return Response.json(paused ? [{ key: 'im_pause_proactive', value: 'true' }] : []);
  if (path === '/triggers/im' && opts.method === 'POST' && lostReply) { lostReply = false; throw new TypeError('Connection lost'); }
  if (path === '/triggers/im') return Response.json(opts.method === 'POST' ? schedule : [
    ...(onceStatus !== undefined ? [{ ...followup, last_run_status: onceStatus, last_run_reason: onceReason }] : []),
    ...(secondSchedule ? [{ ...schedule, id: 'weekly', name: 'Notes', schedule: '0 9 * * 1', enabled: false,
      account_id: 'second', last_run_status: 'failed', last_run_at: '2026-05-01T00:00:00Z' }] : []),
    { ...schedule, next_fire_at: '2028-04-05T02:00:00Z', deadline }, { ...schedule, account_id: 'b', id: 'other', name: 'Foreign schedule' },
  ]);
  if (path === '/triggers/im/sch/fire') {
    if (fireDelay) await fireDelay;
    if (lostReply) { lostReply = false; throw new TypeError('Connection lost'); }
    return Response.json({ id: 'execution', status: 'queued' });
  }
  const first = '/triggers/im/sch/runs?limit=51';
  const page = [first, first + '&before=' + runId(50), first + '&before=' + runId(100)].indexOf(path);
  if (longHistory && page >= 0) {
    const start = page * 50 + 1;
    return Response.json(Array.from({ length: page === 2 ? 50 : 51 }, (_, i) => ({
      account_id: 'a', schedule_id: 'sch', id: runId(start + i), channel_id: 'C1', status: i ? 'posted' : 'failed',
      session_id: 'session-' + (start + i), brief: 'Report number ' + (start + i),
    })));
  }
  if (path === first) return Response.json([
    { account_id: 'a', schedule_id: 'sch', id: 'execution', status: 'unknown', session_id: 'hidden', run_id: 'r', channel_id: 'C1', schedule_version: 7, version: 2 },
    { account_id: 'a', schedule_id: 'sch', id: 'other', status: 'paused', session_id: 'other' },
    { account_id: 'a', schedule_id: 'sch', id: 'missed', status: 'skipped', reason: 'account_disabled' },
    { account_id: 'a', schedule_id: 'sch', id: 'sent', status: 'posted', session_id: 'posted', run_id: 'done', brief: 'Published report' },
    { account_id: 'b', schedule_id: 'sch', id: 'private', status: 'paused', session_id: 'private', brief: 'Foreign execution' },
    { account_id: 'a', schedule_id: 'elsewhere', id: 'other-run', status: 'paused', session_id: 'elsewhere', brief: 'Unrelated execution' },
  ]);
  if (path === '/im/sessions/hidden') return Response.json({ deliveries: [
    { id: 'm', account_id: 'a', schedule_run_id: 'execution', run_id: 'r', root: true, status: 'unknown', version: 2, session_id: 'hidden' },
    { id: 'x', account_id: 'a', run_id: 'another', status: 'failed', version: 2, session_id: 'hidden' },
    { id: 'y', account_id: 'a', schedule_run_id: 'wrong', run_id: 'r', status: 'failed', version: 2, session_id: 'hidden' },
    { id: 'z', account_id: 'a', run_id: 'r', status: 'failed', version: 2, session_id: 'wrong' },
    { id: 'other', account_id: 'b', run_id: 'r', status: 'failed', version: 2, session_id: 'hidden' },
  ] });
  if (path === '/workflows') return Response.json([
    { id: 'w', scope: 'global', name: 'Execute plan', steps: [{ agent_config_id: 'agent' }] },
    { id: 'missing', scope: 'global', name: 'Not ready', steps: [{ agent_config_id: 'agent' }, { agent_config_id: 'other' }] },
    { id: 'private', owner_id: 'other', name: 'Another user workflow', steps: [{ agent_config_id: 'agent' }] },
  ]);
  if (path === '/im/accounts/a' && opts.method === 'PUT' && rejectProbe) {
    return Response.json({ error: { message: 'Image check failed' } }, { status: 400 });
  }
  if (path === '/im/accounts/a') return Response.json({ ...mine, can_upload: canUpload, dm_approver: dmApprover, ...images });
  if (path === '/im/manifest') return Response.json({ name: 'Scout' });
  if (path === '/providers') return Response.json([{ id: 'provider', name: 'Team provider' }]);
  if (path === '/agents') return Response.json([{ id: 'agent', name: 'Writer', scope: 'global', memory: { memory_tools: true },
    tools: ['team', 'personal'], behavior: { vision: acceptsImages }, model: 'team-model', provider_id: 'provider' }]);
  if (path === '/mcp-servers') return Response.json([
    { id: 'team', scope: 'global', name: 'Shared server', enabled: true, status: 'connected' },
    { id: 'personal', scope: 'private', owner_id: 'me', name: 'My documents', enabled: true },
    { id: 'private-slack', scope: 'private', owner_id: 'me', name: 'Slack personal', enabled: true, status: 'connected',
      config: { endpoint: 'https://mcp.slack.com/mcp', auth_mode: 'oauth' } },
    { id: 'foreign', scope: 'private', owner_id: 'other', name: 'Foreign documents', enabled: true },
    { id: 'global-slack', scope: 'global', name: 'Slack global', enabled: true, config: { endpoint: 'https://mcp.slack.com/mcp', auth_mode: 'oauth' } },
    { id: 'wrong-slack', scope: 'private', owner_id: 'me', name: 'Wrong Slack endpoint', enabled: true,
      config: { endpoint: 'https://mcp.slack.com/other', auth_mode: 'oauth' } },
    { id: 'unused', scope: 'global', name: 'Unused server', enabled: true },
  ]);
  if (path === '/mcp-servers/private-slack/tools') return Response.json([]);
  if (path === '/mcp-servers/team/tools') return Response.json([
    { name: 'shared__slack_read_thread', description: 'Read a thread', blocked_in_im: false },
    { name: 'shared__relay', blocked_in_im: true, read_only_hint: true },
    { name: 'shared__disabled', enabled: false, blocked_in_im: false },
  ]);
  if (path === '/im/accounts/a/deliveries') return Response.json([
    ...(dmApprover ? [{ id: 'notice', account_id: 'a', target_name: dmApprover, dm: true, channel_id: 'D2',
      session_id: 'request', kind: 'approval_dm', status: 'unknown', version: 4 }] : []),
    ...files.map(({ status, stage, reason }, i) => ({
      id: 'file-' + i, account_id: 'a', status, version: 6, channel_id: 'C1', kind: 'reply',
      file: { id: 'F' + i, name: 'reply-' + i + '.md', size: 61440, stage, reason },
    })),
    { id: 'm', account_id: 'a', target_name: '#defects', status: 'unknown', version: 4, session_id: 's', channel_id: 'C1', kind: 'final', part: 1, parts: 2 },
    { id: 'f', account_id: 'a', status: 'failed', version: 2, channel_id: 'C2' },
    { id: 'foreign', account_id: 'b', target_name: 'Private DM', status: 'unknown', version: 5, channel_id: 'C1' },
  ]);
  return opts.method ? new Response(null, { status: 204 }) : Response.json([]);
};

let host: HTMLElement;
let root: ReturnType<typeof createRoot>;
const openSession = vi.fn();
const onTabChange = vi.fn();
const hub = (tab: IMTab) => <IMHub tab={tab} onTabChange={onTabChange} openSession={openSession} />;
const renderIM = (tab: IMTab) => act(async () => { root.render(hub(tab)); });
type Observe = (entries: { contentRect: { width: number } }[]) => void;
const observers = new Set<Observe>();
const resize = (width: number) => act(async () => {
  for (const observer of observers) observer([{ contentRect: { width } }]);
});
beforeEach(async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal('fetch', fetchMock);
  vi.stubGlobal('ResizeObserver', class {
    callback: Observe;
    constructor(callback: Observe) { this.callback = callback; }
    observe() { observers.add(this.callback); }
    disconnect() { observers.delete(this.callback); }
  });
  invalidate(/.*/);
  others = [];
  dmApprover = undefined;
  canUpload = undefined;
  images = {};
  acceptsImages = rejectProbe = false;
  files = [];
  approvals = [];
  deadline = undefined;
  paused = false;
  settingsFailed = false;
  fireDelay = undefined;
  lostReply = false;
  longHistory = false;
  secondSchedule = false;
  onceStatus = undefined;
  onceReason = undefined;
  requests.length = 0;
  confirm.mockClear();
  openSession.mockClear();
  onTabChange.mockClear();
  host = document.createElement('div');
  document.body.append(host);
  root = createRoot(host);
  await renderIM('im');
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});
const buttons = (text: string) => [...host.querySelectorAll('button')].filter(el =>
  !el.closest('[hidden]') && (el.textContent || el.getAttribute('aria-label')) === text);
const sourceParts = () => [...host.querySelectorAll('.im-place > *')].map(el => el.textContent);
const click = (text: string, index = 0) => act(async () => { buttons(text)[index].click(); });
const section = (text: string) => [...host.querySelectorAll<HTMLButtonElement>('.im-form .disclosure-header')]
  .find(el => el.textContent?.startsWith(text))!;
const expand = (text: string) => act(async () => { section(text).click(); });
const expandRecord = (index: number) => act(async () => {
  host.querySelectorAll<HTMLButtonElement>('.hub-view:not([hidden]) .im-record-summary .disclosure-header')[index].click();
});
const checkboxFor = (text: string) => [...host.querySelectorAll<HTMLInputElement>('.im-form input[type=checkbox]')]
  .find(el => el.parentElement?.textContent?.includes(text))!;
const input = (el: HTMLInputElement, text: string) => act(async () => {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(el, text);
  el.dispatchEvent(new Event('input', { bubbles: true }));
});

describe('IM account boundaries', () => {
  it('creates a personal draft with one member, DM approvals and no team permissions', async () => {
    await click('Edit');
    await input(host.querySelector<HTMLInputElement>('input[aria-label="Channel IDs"]')!, 'C1');
    await click('Personal');
    expect(host.textContent).not.toMatch(/Channel IDs|DM approver member ID|Background tasks|Collaboration/);
    const id = host.querySelector<HTMLInputElement>('input[placeholder=U123]')!;
    await input(id, 'U2 U3');
    expect(buttons('Save changes')[0].disabled).toBe(true);
    await input(id, 'U2');
    await click('Manage credentials');
    await click('Generate manifest');
    expect(requests.find(r => r.path === '/im/manifest')?.body).toEqual({
      name: 'Scout', description: 'Researcher', access: 'personal', file_replies: false, image_reading: false,
    });
    await act(async () => { checkboxFor('Review requests in my Slack DM').click(); });
    // An enabled account needs a private agent. A new draft can be saved before connecting.
    expect(buttons('Save changes')[0].disabled).toBe(true);
    await act(async () => { root.render(<IMAccountForm initial={{ name: 'Private' }} accounts={[]} agents={[]} onClose={vi.fn()} />); });
    await click('Personal');
    await input(host.querySelector<HTMLInputElement>('input[placeholder=U123]')!, 'U2');
    await act(async () => { checkboxFor('Review requests in my Slack DM').click(); });
    await click('Create IM agent');
    expect(requests.find(r => r.path === '/im/accounts' && r.method === 'POST')?.body).toMatchObject({
      access: 'personal', members: ['U2'], approvers: ['U2'], channels: [], dm_approver: '', peers: [],
      workspace_id: '', task_agents: [], task_workflows: [], task_commands: false, mcp_servers: [],
    });
  });

  it('locks installed personal identities and only offers authorized private and shared resources', async () => {
    const initial = { ...mine, app_id: 'A1', access: 'personal' as const, members: ['U2'] };
    const agent = { id: 'agent', scope: 'private', owner_id: 'me', memory: { memory_tools: true },
      tools: ['team', 'personal', 'foreign', 'private-slack', 'global-slack', 'wrong-slack'] };
    await act(async () => { root.render(<IMAccountForm initial={initial} accounts={[]} agents={[agent]} onClose={vi.fn()} />); });
    expect(host.querySelector<HTMLInputElement>('input[placeholder=U123]')!.readOnly).toBe(true);
    expect(buttons('Team')).toHaveLength(0);
    await expand('MCP servers');
    expect(host.textContent).toContain('My documents');
    expect(host.textContent).toContain('Slack personal');
    expect(host.textContent).not.toContain('Wrong Slack endpoint');
    expect(host.textContent).toContain('Shared server');
    expect(host.textContent).not.toMatch(/Slack global|Foreign documents/);
    await act(async () => { checkboxFor('Slack personal').click(); });
    expect(host.textContent).toContain('Slack returned no tools');
    expect(host.textContent).toContain('Settings → MCP servers');
    await click('Save changes');
    expect(requests.find(r => r.method === 'PUT')?.body).toMatchObject({
      access: 'personal', members: ['U2'], mcp_servers: ['private-slack'],
    });
  });
  it('routes plain tab clicks in place and keeps modified clicks native', () => {
    const link = host.querySelector<HTMLAnchorElement>('a[href="#/im/scheduled"]')!;
    const clickTab = (keys: MouseEventInit) => {
      const event = new MouseEvent('click', { bubbles: true, cancelable: true, ...keys });
      act(() => { link.dispatchEvent(event); });
      return event.defaultPrevented;
    };
    expect(clickTab({ ctrlKey: true })).toBe(false);
    expect(clickTab({ metaKey: true })).toBe(false);
    expect(onTabChange).not.toHaveBeenCalled();
    expect(clickTab({})).toBe(true);
    expect(onTabChange).toHaveBeenCalledWith('im/scheduled');
  });

  it('counts only visible resources and opens an owned connection by name', async () => {
    expect(host.querySelector('a[aria-current=page]')?.textContent).toBe('Agents 2');
    expect(host.querySelector('a[href="#/im/scheduled"]')?.textContent).toBe('Scheduled 1');
    expect(requests.filter(r => r.path === '/triggers/im')).toHaveLength(1);
    expect(requests.some(r => r.path.includes('/runs'))).toBe(false);
    await click('Scout');
    expect(host.querySelector<HTMLInputElement>('.im-form input[placeholder=Researcher]')?.value).toBe('Scout');
  });

  it('uses the same menu and owner-only warnings across agent table and compact views', async () => {
    const name = 'Support for the enterprise customer success team';
    others = [{ ...mine, id: 'second', name, uncertain: 2, queued: 3 }];
    await click('Refresh');
    const table = host.querySelector('table[aria-labelledby="im-agents-title"]')!;
    expect([...table.querySelectorAll('th')].map(el => el.textContent)).toEqual(['Slack agent', 'Configuration', 'Status', '']);
    expect(buttons('Deliveries')[0].closest('[role=menu]')).not.toBeNull();
    expect(buttons('Verify (2)')[0].closest('[role=menu]')).toBeNull();
    const search = host.querySelector<HTMLInputElement>('input[aria-label="Search agents"]')!;
    await input(search, 'writer');
    await resize(639);
    const list = host.querySelector('ul[aria-labelledby="im-agents-title"]')!;
    expect(table.isConnected).toBe(false);
    expect(list.children.length).toBe(2);
    expect(list.textContent).toContain('3 queued');
    expect(buttons(name)).toHaveLength(1);
    expect(buttons('Actions for ' + name)).toHaveLength(1);
    expect(buttons('Deliveries')).toHaveLength(1);
    expect(buttons('Verify (2)')).toHaveLength(1);
    await input(search, '');
    expect(list.textContent).not.toMatch(/Private name|Foreign detail/);
    expect(buttons('Disable')).toHaveLength(3);
    await click('Verify (2)');
    expect(requests.some(r => r.path === '/im/accounts/second/deliveries')).toBe(true);
  });

  it('reviews unpublished schedules from either tab without opening history or exposing other requests', async () => {
    approvals = [
      { session_id: 'hidden', im_schedule_account_id: 'a', tool_name: 'memory_write', run_id: 'r' },
      { session_id: 'elsewhere', im_schedule_account_id: 'b', tool_name: 'foreign_tool', run_id: 'r2' },
      { session_id: 'ordinary', tool_name: 'local_tool', run_id: 'r3' },
    ];
    await click('Refresh');
    expect(host.textContent).toContain('Scheduled approvals 1');
    expect(host.textContent).toContain('memory_write');
    expect(host.textContent).not.toMatch(/foreign_tool|local_tool/);
    await click('Review');
    expect(openSession).toHaveBeenCalledWith('hidden');
    await renderIM('im/scheduled');
    expect(buttons('Review')).toHaveLength(1);
    await click('Review');
    expect(openSession).toHaveBeenCalledTimes(2);
    expect(requests.some(r => r.path.includes('/runs') || r.method === 'POST')).toBe(false);
    approvals = [];
    await click('Refresh schedules');
    expect(host.textContent).not.toContain('Scheduled approvals');
  });

  it('uses the settings registry for the site-wide limit, keeps drafts and excludes IM from Server settings', async () => {
    const settings = buttons('Site-wide IM settings')[0];
    expect(settings.getAttribute('aria-expanded')).toBe('false');
    await click('Site-wide IM settings');
    expect(settings.getAttribute('aria-expanded')).toBe('true');
    expect(host.textContent).toContain('Slack relay limit');
    expect(host.textContent).not.toContain('Ordinary setting');
    const relay = host.querySelector<HTMLInputElement>('input[type=number]')!;
    expect(relay.placeholder).toBe('6');
    await input(relay, '0');
    await click('Site-wide IM settings');
    expect(relay.closest('[hidden]')?.id).toBe(settings.getAttribute('aria-controls'));
    await click('Edit');
    await click('Cancel');
    await click('Site-wide IM settings');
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
    expect(section('Collaboration').getAttribute('aria-expanded')).toBe('false');
    await expand('Collaboration');
    const form = host.querySelector('.im-form')!;
    expect(form.textContent).toContain('Peer');
    expect(form.textContent).not.toContain('Other workspace');
    expect(form.textContent).not.toContain('Private name');
    expect(section('Collaboration').closest('.disclosure')!.querySelectorAll('input[type=checkbox]')).toHaveLength(2);
    await act(async () => { checkboxFor('Peer').click(); });
    await expand('Collaboration');
    await input(host.querySelector<HTMLInputElement>('input[placeholder="U123, U789"]')!, 'U1, U2 U1');
    await click('Save changes');
    expect(requests.find(r => r.path === '/im/accounts/a' && r.method === 'PUT')?.body).toMatchObject({
      approvers: ['U1', 'U2'], dm_approver: '', members: [], peers: ['same'], mcp_servers: [],
    });
  });

  it('assigns a single DM approver independently of question and thread access', async () => {
    await click('Edit');
    const field = host.querySelector<HTMLInputElement>('input[placeholder=U123]')!;
    expect(field.value).toBe('');
    expect(host.textContent).toContain('Sensitive requests require workbench review');
    const paste = new Event('paste', { bubbles: true, cancelable: true });
    Object.defineProperty(paste, 'clipboardData', { value: { getData: () => 'U7\nU8' } });
    await act(async () => { field.dispatchEvent(paste); });
    await click('Save changes');
    expect(host.textContent).toContain('Enter one Slack member ID');
    expect(requests.some(r => r.method === 'PUT')).toBe(false);
    await input(field, ' U7 ');
    await click('Save changes');
    expect(requests.find(r => r.method === 'PUT')?.body).toMatchObject({ dm_approver: 'U7', approvers: [], members: [] });
  });

  it('loads and clears an existing DM approver', async () => {
    dmApprover = 'U7';
    await click('Edit');
    const field = host.querySelector<HTMLInputElement>('input[placeholder=U123]')!;
    expect(field.value).toBe('U7');
    await input(field, '');
    await click('Save changes');
    expect(requests.find(r => r.method === 'PUT')?.body).toMatchObject({ dm_approver: '' });
  });

  it('offers only workflows with every step agent explicitly selected', async () => {
    await click('Edit');
    await expand('Background tasks');
    expect(host.textContent).not.toContain('Execute plan');
    await act(async () => { checkboxFor('Writer').click(); });
    expect(host.textContent).toContain('Execute plan');
    expect(host.textContent).not.toContain('Not ready');
    expect(host.textContent).not.toContain('Another user workflow');
    await act(async () => { checkboxFor('Execute plan').click(); });
    await click('Workspace');
    expect(checkboxFor('Background commands').matches(':disabled')).toBe(true);
    await expand('Collaboration');
    await act(async () => { checkboxFor('Accept scheduled relays').click(); });
    await click('Save changes');
    expect(requests.find(r => r.path === '/im/accounts/a' && r.method === 'PUT')?.body).toMatchObject({
      task_agents: ['agent'], task_workflows: ['w'], task_commands: false, allow_scheduled_peers: true,
    });
  });

  it('explains the actual workbench or Slack target next to the composer', async () => {
    await act(async () => { root.render(<IMReplyNotice joining={false} derived={false} />); });
    expect(host.textContent).toContain('Future Slack replies');
    await act(async () => { root.render(<IMReplyNotice joining derived={false} />); });
    expect(host.textContent).toContain('Join Slack reply');
    expect(host.textContent).not.toContain('stay here');
  });

  it('keeps message authors, source, time and attachment status separate without splitting user names', async () => {
    const at = '2026-02-01T14:32:00Z';
    const message = { author: 'Release · QA', source: 'Slack', at, body: 'Check', earlier: [{ sender: 'U1', at, body: 'Earlier' }] };
    await act(async () => {
      root.render(<>
        <IMMessageMeta message={message} />
        <IMMessageAttachment attachment={{ names: ['test · image.png'], label: 'test · image.png', status: 'sent' }} />
        <IMMessageContext message={message} names={new Map([['U1', 'Taylor']])} />
      </>);
    });
    const [current, earlier] = host.querySelectorAll('.im-message-meta');
    expect(current.querySelector('strong bdi')?.textContent).toBe('Release · QA');
    expect(current.children[1].textContent).toBe('Slack');
    for (const row of [current, earlier]) {
      expect(row.querySelector<HTMLTimeElement>(':scope > time')?.dateTime).toBe(at);
      expect(row.querySelector('.inline-meta-dot-separator')).toBeNull();
    }
    expect(earlier.textContent).not.toContain('·');
    const attachment = host.querySelector('.im-message-attachment')!;
    expect([...attachment.children].map(el => el.textContent?.trim())).toEqual(['test · image.png', 'Sent to model']);
    await act(async () => {
      root.render(<IMMessageMeta message={{ source: 'Relay', requestedBy: 'Taylor', body: '' }} />);
    });
    expect(host.textContent).toContain('requested by Taylor');
    expect(host.textContent).not.toContain('·');
    expect(host.querySelector('time')).toBeNull();
  });

  it('shows the session source before history arrives without enabling actions and prefers the current owned account and place', async () => {
    const props = { detached: false, accounts: [mine, foreign], error: null, reload: async () => {} };
    const source = { agent: 'Scout', place: 'Taylor', dm: true };
    await act(async () => { root.render(<IMSession {...props} source={source} history={undefined} />); });
    expect(sourceParts()).toEqual(['Scout', 'Slack', 'DM with Taylor']);
    expect(buttons('Sources and deliveries')).toHaveLength(0);
    expect(buttons('Schedule follow-up')).toHaveLength(0);

    const history = { place: { account_id: 'a', name: '#dev' }, runs: [{ source: 'followup' }, { source: 'peer' }] };
    await act(async () => {
      root.render(<IMSession {...props} source={{ agent: 'Old name', place: '#old' }} history={history} />);
    });
    const subtitle = host.querySelector('.im-place')!;
    expect(sourceParts()).toEqual(['Scout', 'Slack', '#dev']);
    expect(subtitle.getAttribute('title')).toBe('Scout · Slack · #dev');
    await act(async () => { root.render(<IMSession {...props} history={{ place: { account_id: 'b', name: 'dev' } }} />); });
    expect(sourceParts()).toEqual(['Slack', '#dev']);
    expect(host.textContent).not.toContain('Private name');
  });

  it('keeps the IM source and retry in the same row with delivery warnings below it', async () => {
    const reload = vi.fn(async () => {});
    const props = { detached: false, source: { agent: 'Scout', place: 'dev' }, reload };
    await act(async () => { root.render(<IMSession {...props} history={undefined} error={null} />); });
    const bar = host.querySelector('.im-source-bar')!;
    expect(bar.classList.contains('mobile-actions')).toBe(true);
    expect(bar.querySelector('.im-place')).not.toBeNull();
    await act(async () => { root.render(<IMSession {...props} history={undefined} error="offline" />); });
    expect(bar.textContent).toContain('Retry delivery history');
    await click('Retry delivery history');
    expect(reload).toHaveBeenCalledOnce();
    await act(async () => { root.render(<IMSession {...props} error={null} history={{ deliveries: [{ status: 'failed' }] }} />); });
    expect(bar.querySelector('button[aria-label="Sources and deliveries"] .octicon-history')).not.toBeNull();
    expect(bar.textContent).not.toContain('Sources and deliveries');
    expect(bar.textContent).not.toContain('Slack delivery failed');
    expect(bar.nextElementSibling?.textContent).toContain('Slack delivery failed');
  });

  it('keeps a published scheduled thread labeled after a follow-up without showing the pending-post warning', async () => {
    const props = { detached: false, accounts: [mine], error: null, reload: async () => {} };
    const history = { place: { account_id: 'a', name: 'dev' }, runs: [{ source: 'followup' }, { source: 'schedule' }] };
    await act(async () => { root.render(<IMSession {...props} history={history} />); });
    expect(sourceParts()).toEqual(['Scout', 'Slack', '#dev', 'Scheduled']);
    expect(host.querySelector('.im-place .octicon-clock[aria-label="Scheduled"]')).not.toBeNull();
    expect(host.textContent).not.toContain('No confirmed Slack thread');
    await act(async () => { root.render(<IMSession {...props} history={undefined} source={{ place: '#dev', scheduled: true }} />); });
    expect(sourceParts()).toEqual(['Slack', '#dev', 'Scheduled']);
    await act(async () => { root.render(<IMSession {...props} history={history} detached />); });
    expect(host.querySelector('.im-place')).toBeNull();
    expect(host.textContent).not.toContain('Scout');
  });

  it('distinguishes background work, unpublished posts and local conversations from connected threads', async () => {
    const data = {
      history: { place: { name: 'team', channel_id: 'C1' }, runs: [
        { id: 'r', source: 'schedule', schedule_run_id: 'execution-1', destination: 'root', status: 'paused' },
        { id: 'local', source: 'wake', destination: 'local', status: 'completed' },
      ] },
      error: null, reload: async () => {},
    };
    const stop = vi.fn();
    await act(async () => { root.render(<IMSession detached={false} scheduled onStop={stop} {...data} />); });
    expect(host.querySelector('.im-source-bar button[aria-label="Stop run"] .octicon-square-circle')).not.toBeNull();
    expect(host.querySelector('.im-source-bar .im-actions')?.textContent).toBe('');
    await click('Sources and deliveries');
    expect(host.textContent).toContain('New Slack post');
    expect(host.textContent).toContain('execution-1');
    expect(host.textContent).toContain('No confirmed Slack thread');
    await click('Stop run');
    expect(stop).toHaveBeenCalledOnce();
    await act(async () => { root.render(<IMSession detached={false} task {...data} />); });
    expect(host.textContent).toContain('Background task');
    expect(host.textContent).not.toContain('Future Slack replies');
    expect(buttons('Stop run')).toHaveLength(0);
    await act(async () => { root.render(<IMSession detached={false} derived derivedFrom="parent-session" {...data} />); });
    expect(host.textContent).toContain('same Slack permissions');
    expect(host.textContent).toContain('conversation parent-s');
    expect(host.textContent).toContain('Task result → Workbench only');
    expect(host.textContent).not.toContain('Future Slack replies');
  });

  it('keeps delivery and interruption warnings visible with the sources dialog closed', async () => {
    const history = {
      conversation: { gap: true }, runs: [{ id: 'r', status: 'interrupted' }],
      deliveries: [{ id: 'o', run_id: 'r', status: 'unknown' }, { id: 'p', run_id: 'r', status: 'failed' }],
    };
    await act(async () => {
      root.render(<IMSession detached={false} history={history} error={null} reload={async () => {}} />);
    });
    expect(host.querySelector('[role=dialog]')).toBeNull();
    for (const message of ['could not be read', 'Last run interrupted', 'delivery unconfirmed', 'delivery failed']) {
      expect(host.textContent).toContain(message);
    }
    await click('Sources and deliveries');
    expect(host.querySelector('[role=dialog]')?.textContent).toContain('Verify delivery');
    await click('Close');
    expect(host.querySelector('[role=dialog]')).toBeNull();
    expect(host.textContent).toContain('Verify in IM');
    expect(requests.some(r => r.method === 'POST')).toBe(false);
  });

  it('distinguishes approval expiry from cancellation in the banner and run history', async () => {
    const history = { runs: [{ id: 'r', status: 'expired' }, { id: 's', status: 'cancelled' }] };
    await act(async () => { root.render(<IMSession detached={false} history={history} error={null} reload={async () => {}} />); });
    expect(host.textContent).toContain('Approval expired.');
    expect(host.textContent).not.toContain('Awaiting approval');
    await click('Sources and deliveries');
    const dialog = host.querySelector('[role=dialog]');
    expect(dialog?.textContent).toContain('Approval expired');
    expect(dialog?.textContent).toContain('Cancelled');
  });

  it('shows the image outcome for each source without previewing attachments or exposing unknown status values', async () => {
    const history = { runs: ['pending', 'sent', 'disabled', 'unsupported', 'unavailable', 'oversized', 'multiple', 'missing_scope', 'failed',
      'model_changed', 'unexpected status value'].map((image_status, i) => ({ id: 'r' + i, status: 'completed', source: 'slack', image_status })) };
    await act(async () => { root.render(<IMSession detached={false} history={history} error={null} reload={async () => {}} />); });
    await click('Sources and deliveries');
    const dialog = host.querySelector('[role=dialog]')!;
    for (const label of ['Image input pending', 'Image input sent to model', 'Reading disabled', 'Unsupported attachment', 'Attachment unavailable',
      'Exceeds size limit', 'Too many attachments', 'Missing files:read', 'Image processing failed', 'Model changed', 'Image status unavailable']) {
      expect(dialog.textContent).toContain(label);
    }
    expect(dialog.textContent).not.toContain('unexpected status value');
    expect(dialog.querySelector('img')).toBeNull();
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
    await click('Sources and deliveries');
    for (const word of ['#team', 'Slack relay', 'U7', 'app-sender', 'prior-run', '2.2', 'Please check', 'Completed', 'Posted', '3.3', 'Approval expires']) {
      expect(host.textContent).toContain(word);
    }
    await act(async () => { root.render(<IMSession detached history={history} error={null} reload={async () => {}} />); });
    expect(host.textContent).toContain('Read-only history');
    expect(host.textContent).not.toContain('app-sender');
  });

  it('keeps clean connections quiet and shows a site-wide pause across tabs', async () => {
    expect(host.textContent).not.toMatch(/0 queued|0 awaiting approval|0 to verify|paused site-wide/);
    expect(buttons('Site-wide IM settings')[0].getAttribute('aria-expanded')).toBe('false');
    paused = true;
    await click('Refresh');
    const active = () => host.querySelector('.hub-view:not([hidden])')!.textContent;
    expect(active()).toContain('paused site-wide');
    await renderIM('im/scheduled');
    expect(active()).toContain('paused site-wide');
    paused = false;
    await click('Refresh schedules');
    expect(host.textContent).not.toContain('paused site-wide');
  });

  it('exposes a failed pause status refresh even while IM settings are collapsed', async () => {
    settingsFailed = true;
    await click('Refresh');
    expect(host.querySelector('.hub-view:not([hidden])')!.textContent).toContain('Could not load site-wide pause status');
    settingsFailed = false;
    await click('Refresh');
    expect(host.textContent).not.toContain('Could not load site-wide pause status');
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

  it('only sends app details and optional scopes for a manifest, preserves secret masks and grants MCP explicitly', async () => {
    await click('Edit');
    expect(host.querySelectorAll('input[type=password]')).toHaveLength(0);
    await click('Installation details');
    expect(host.textContent).toContain('Workspace ID');
    expect(host.textContent).not.toContain('********');
    await click('Manage credentials');
    expect(host.querySelectorAll('input[type=password]')).toHaveLength(2);
    await click('Generate manifest');
    expect(requests.find(r => r.path === '/im/manifest')?.body).toEqual({ name: 'Scout', description: 'Researcher', file_replies: false, image_reading: false });
    await expand('Team MCP servers');
    expect(host.textContent).toContain('Shared server');
    expect(host.textContent).not.toContain('My documents');
    expect(host.textContent).not.toContain('Unused server');
    const checkbox = checkboxFor('Shared server');
    expect(checkbox.checked).toBe(false);
    await act(async () => { checkbox.click(); });
    await click('Save changes');
    expect(requests.find(r => r.method === 'PUT')?.body).toMatchObject({
      app_token: '********', bot_token: '********', version: 3, mcp_servers: ['team'], access: 'listed', members: [],
    });
  });

  it('previews the server IM policy separately from the MCP read-only hint', async () => {
    await click('Edit');
    await expand('Team MCP servers');
    const checkbox = checkboxFor('Shared server');
    expect(requests.some(r => r.path.endsWith('/tools'))).toBe(false);
    await act(async () => { checkbox.click(); });
    expect(section('Available in IM').textContent).toContain('1');
    expect(section('Excluded from IM').textContent).toContain('2');
    await expand('Available in IM');
    expect(host.textContent).toContain('shared__slack_read_thread');
    expect(host.textContent).toContain('Read a thread');
    expect(host.textContent).not.toContain('shared__relay');
    expect(host.textContent).not.toContain('shared__disabled');
    await expand('Excluded from IM');
    expect(host.textContent).toContain('shared__relay');
    expect(host.textContent).toContain('shared__disabled');
    await act(async () => { checkbox.click(); });
    expect(host.textContent).not.toContain('shared__');
  });

  it('invalidates a generated manifest on opt-in and never sends a reported permission on save', async () => {
    canUpload = false;
    await click('Edit');
    expect(checkboxFor('Send long replies as files').checked).toBe(false);
    expect(host.textContent).toContain('Missing');
    await click('Manage credentials');
    await click('Generate manifest');
    expect(host.querySelector('.im-manifest')).not.toBeNull();
    await act(async () => { checkboxFor('Send long replies as files').click(); });
    expect(host.querySelector('.im-manifest')).toBeNull();
    expect(host.textContent).toContain('reinstall the app');
    await click('Generate manifest');
    expect(requests.filter(r => r.path === '/im/manifest')[1]?.body).toEqual({ name: 'Scout', description: 'Researcher', file_replies: true, image_reading: false });
    await click('Save changes');
    const saved = requests.find(r => r.method === 'PUT')?.body;
    expect(saved).toMatchObject({ file_replies: true });
    expect(saved).not.toHaveProperty('can_upload');
  });

  it('only displays a granted file scope for the same credentials', async () => {
    canUpload = true;
    await click('Edit');
    expect(host.textContent).toContain('Granted');
    await click('Manage credentials');
    await input(host.querySelector<HTMLInputElement>('input[type=password]')!, 'updated');
    expect(host.textContent).not.toContain('Granted');
    expect(host.textContent).toContain('Not checked');
  });

  it('can generate a read-only Slack file manifest before Vision is available, without saving the feature', async () => {
    images = { can_read_files: false };
    await click('Edit');
    await click('Manage credentials');
    await click('Generate manifest');
    expect(checkboxFor('Read images').checked).toBe(false);
    await act(async () => { checkboxFor('Read images').click(); });
    expect(host.querySelector('.im-manifest')).toBeNull();
    expect(host.textContent).toContain('Accept image input');
    expect(host.textContent).toContain('Images stay unread');
    expect(host.textContent).toContain('team-model');
    expect(host.textContent).toContain('Team provider');
    expect(buttons('Save changes')[0].disabled).toBe(true);
    await click('Generate manifest');
    expect(requests.filter(r => r.path === '/im/manifest')[1]?.body).toEqual({ name: 'Scout', description: 'Researcher', file_replies: false, image_reading: true });
    expect(requests.some(r => r.method === 'PUT')).toBe(false);
  });

  it('binds verification consent to the displayed primary model and resets it after failure', async () => {
    acceptsImages = true;
    images = { can_read_files: true, image_model: 'live-model', image_provider: 'Live provider' };
    await act(async () => { invalidate('agents'); });
    await click('Edit');
    await act(async () => { checkboxFor('Read images').click(); });
    for (const text of ['live-model', 'Live provider', 'public replies', 'may incur charges', 'up to 4 static JPEG or PNG',
      '5 MiB', '12 megapixels', '12 MiB total', 'no images are sent']) {
      expect(host.textContent).toContain(text);
    }
    expect(buttons('Save changes')[0].disabled).toBe(true);
    const confirmCheck = () => act(async () => { checkboxFor('Verify the image model on save').click(); });
    await confirmCheck();
    expect(buttons('Save changes')[0].disabled).toBe(false);
    rejectProbe = true;
    await click('Save changes');
    expect(host.textContent).toContain('Image check failed');
    expect(buttons('Save changes')[0].disabled).toBe(true);
    rejectProbe = false;
    await confirmCheck();
    await click('Save changes');
    const saved = requests.filter(r => r.method === 'PUT')[1].body;
    expect(saved).toMatchObject({ image_reading: true, file_replies: false, verify_image_model: true,
      image_model: 'live-model', image_provider: 'Live provider' });
    for (const field of ['can_read_files', 'vision_verified']) expect(saved).not.toHaveProperty(field);
  });

  it('allows re-verification of a stale image model without editing any other fields', async () => {
    acceptsImages = true;
    images = { image_reading: true, vision_verified: false };
    await act(async () => { invalidate('agents'); });
    await click('Edit');
    expect(host.textContent).toContain('Verification is out of date');
    await act(async () => { checkboxFor('Verify the image model on save').click(); });
    await click('Save changes');
    expect(requests.find(r => r.method === 'PUT')?.body).toMatchObject({ image_reading: true, verify_image_model: true,
      image_model: 'team-model', image_provider: 'Team provider' });
  });

  it('does not retest an already verified model when saving unrelated settings', async () => {
    acceptsImages = true;
    images = { image_reading: true, vision_verified: true };
    await act(async () => { invalidate('agents'); });
    await click('Edit');
    expect(host.textContent).not.toContain('Verify the image model on save');
    await act(async () => { checkboxFor('Send long replies as files').click(); });
    await click('Save changes');
    const saved = requests.find(r => r.method === 'PUT')?.body;
    expect(saved).toMatchObject({ image_reading: true, file_replies: true });
    expect(saved).not.toHaveProperty('verify_image_model');
    expect(saved).not.toHaveProperty('image_model');
    expect(saved).not.toHaveProperty('image_provider');
  });

  it('retains a replacement token on collapse and saves an unblurred approver ID', async () => {
    await click('Edit');
    await click('Manage credentials');
    await input(host.querySelector<HTMLInputElement>('input[type=password]')!, 'replacement');
    await click('Manage credentials');
    expect(host.textContent).toContain('Credentials changed');
    expect(host.textContent).not.toContain('replacement');
    expect(buttons('Disable')[0].disabled).toBe(true);
    await input(host.querySelector<HTMLInputElement>('input[aria-label="Approver member IDs"]')!, 'U2');
    await click('Save changes');
    expect(requests.find(r => r.method === 'PUT')?.body).toMatchObject({
      bot_token: 'replacement', app_token: '********', approvers: ['U2'],
    });
  });

  it('respects unsaved edits and the existing confirmation in the connection danger zone', async () => {
    await click('Edit');
    const name = host.querySelector<HTMLInputElement>('input[placeholder=Researcher]')!;
    await input(name, 'Updated');
    expect(buttons('Disable')[0].disabled).toBe(true);
    await input(name, mine.name);
    confirm.mockResolvedValueOnce(false);
    await click('Disable');
    expect(confirm).toHaveBeenCalledTimes(1);
    expect(host.querySelector('.im-form')).not.toBeNull();
    expect(requests.some(r => r.path === '/im/accounts/a/disable')).toBe(false);
    await click('Disable');
    expect(confirm).toHaveBeenCalledTimes(2);
    expect(requests.filter(r => r.path === '/im/accounts/a/disable')).toHaveLength(1);
    expect(host.querySelector('.im-form')).toBeNull();
  });

  it('keeps new drafts disabled with an empty access list and no team grants', async () => {
    await click('New agent');
    expect(host.textContent).toMatch(/1\. Configure agent.*2\. Create Slack app.*3\. Install and connect/);
    expect(host.textContent).not.toContain('Danger zone');
    expect(checkboxFor('Enable connection').checked).toBe(false);
    await input(host.querySelector<HTMLInputElement>('input[placeholder=Researcher]')!, 'Draft');
    await click('Create IM agent');
    expect(requests.find(r => r.path === '/im/accounts' && r.method === 'POST')?.body).toMatchObject({
      enabled: false, file_replies: false, image_reading: false, access: 'listed', members: [], agent_config_id: '', workspace_id: '', mcp_servers: [],
      task_agents: [], task_workflows: [], task_commands: false, allow_scheduled_peers: false,
    });
  });

  it('keeps IM agent options in the editor until save and guards both exits', async () => {
    await click('Edit');
    const editor = host.querySelector('.hub-editor.im-form')!;
    expect(editor.querySelector('[role=switch]')).toBeNull();
    expect(editor.querySelector('.hub-save-bar')?.textContent).toBe('CancelSave changes');
    expect(editor.querySelector('.im-danger')!.compareDocumentPosition(editor.querySelector('.hub-save-bar')!))
      .toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    await act(async () => { checkboxFor('Send long replies as files').click(); });
    expect(requests.some(r => r.method === 'PUT')).toBe(false);
    confirm.mockResolvedValueOnce(false);
    await click('Agents');
    expect(confirm).toHaveBeenCalledWith(DISCARD_PROMPT);
    expect(checkboxFor('Send long replies as files').checked).toBe(true);
    await click('Cancel');
    expect(confirm).toHaveBeenCalledTimes(2);
    expect(host.querySelector('.hub-editor')).toBeNull();
  });

  it('opens a delivery inline, scopes the display name and keeps unresolved actions in view', async () => {
    await click('Deliveries');
    expect(host.textContent).toContain('#defects');
    expect(host.textContent).toContain('C2');
    expect(host.textContent).not.toContain('Private DM');
    expect(host.textContent).not.toContain('Delivery ID');
    expect(buttons('Retry')).toHaveLength(2);
    await expandRecord(0);
    expect(host.textContent).toContain('Delivery ID');
    expect(buttons('Copy Channel ID')).toHaveLength(1);
    expect(host.textContent).toContain('C1');
    await expandRecord(0);
    expect(host.textContent).not.toContain('Delivery ID');
    expect(buttons('Mark as posted')).toHaveLength(1);
    expect(requests.some(r => r.method === 'POST')).toBe(false);
  });

  it('distinguishes an approval DM recipient from the original request in both delivery views', async () => {
    dmApprover = 'U7';
    await click('Deliveries');
    const row = host.querySelector('.im-record')!;
    expect(row.textContent).toContain('Approval DM');
    expect(row.textContent).toContain('DM with U7');
    expect(row.textContent).toContain('timestamp of the notification');
    await expandRecord(0);
    expect(row.textContent).not.toMatch(/Scheduled post|Slack thread/);
    await click('Open request');
    expect(openSession).toHaveBeenCalledWith('request');
    const history = {
      place: { dm: true, channel_id: 'D1', user_id: 'U1' },
      runs: [{ id: 'r', source: 'slack', destination: 'thread', status: 'paused' }],
      deliveries: [{ id: 'notice', run_id: 'r', kind: 'approval_dm', dm: true, target_name: 'U7', status: 'posted' }],
    };
    await act(async () => { root.render(<IMSession detached={false} history={history} error={null} reload={async () => {}} />); });
    await click('Sources and deliveries');
    expect(host.textContent).toContain('DM with U1');
    expect(host.querySelector('.im-source-detail')?.textContent).toContain('Approval DM to U7');
  });

  it('filters the current delivery page and restores focus on return', async () => {
    const opener = buttons('Deliveries')[0];
    opener.focus();
    await click('Deliveries');
    const filter = host.querySelector<HTMLSelectElement>('select[aria-label="Filter this page by status"]')!;
    await act(async () => { filter.value = 'failed'; filter.dispatchEvent(new Event('change', { bubbles: true })); });
    expect(buttons('Mark as posted')).toHaveLength(0);
    expect(buttons('Retry')).toHaveLength(1);
    await click('Back to agents');
    expect(document.activeElement).toBe(opener);
    expect(requests.some(r => r.method === 'POST')).toBe(false);
  });

  it('verifies file shares by Slack message timestamp and never offers a duplicate share', async () => {
    files = [{ status: 'unknown', stage: 'sharing' }, { status: 'failed', stage: 'sharing' },
      { status: 'failed', stage: 'uploading' }, { status: 'posted', stage: 'shared' },
      { status: 'unknown', stage: 'fallback', reason: 'Missing files:write permission' },
      { status: 'posted', stage: 'fallback', reason: 'File replies disabled' }];
    await click('Deliveries');
    const rows = host.querySelectorAll<HTMLElement>('.im-record');
    expect(rows[0].textContent).toContain('File reply');
    expect(rows[0].textContent).toContain('reply-0.md');
    expect(rows[0].textContent).toContain('60.0 KiB');
    expect(rows[0].textContent).not.toContain('Retry');
    expect(rows[0].textContent).toContain('Abandon');
    expect(rows[1].textContent).not.toContain('Retry');
    expect(rows[2].textContent).toContain('Retry');
    expect(rows[3].textContent).toContain('Posted');
    expect(rows[4].textContent).toContain('Text fallback (Missing files:write permission)');
    expect(rows[4].textContent).toContain('Retry');
    expect(rows[4].textContent).not.toContain('File reply');
    expect(rows[5].textContent).toContain('Text fallback (File replies disabled)');
    await expandRecord(0);
    expect(buttons('Copy File ID')).toHaveLength(1);
    const ts = rows[0].querySelector<HTMLInputElement>('input[aria-label="Slack message timestamp"]')!;
    await input(ts, 'F0');
    expect(buttons('Mark as posted')[0].disabled).toBe(true);
    await input(ts, '123.456');
    await click('Mark as posted');
    expect(requests.find(r => r.method === 'POST')).toMatchObject({
      path: '/im/accounts/a/deliveries/file-0', body: { action: 'posted', posted_ts: '123.456', version: 6 },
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

describe('Scheduled Slack messages', () => {
  it('locks personal digests to the account member and supplies editable weekday defaults', async () => {
    const personal = { ...mine, access: 'personal' as const, members: ['U2'] };
    await act(async () => { root.render(<IMScheduleForm accounts={[personal]} initial={{ account_id: mine.id }} onClose={vi.fn()} />); });
    expect(host.textContent).toContain('U2');
    expect(host.textContent).not.toMatch(/Slack channel ID|Allow scheduled relays/);
    await act(async () => { checkboxFor('Slack digest').click(); });
    expect(host.textContent).toContain('Weekdays at 09:00');
    const clock = host.querySelector<HTMLInputElement>('input[type=time]')!;
    expect(clock.value).toBe('09:00');
    await input(clock, '08:15');
    expect(host.textContent).toContain('Weekdays at 08:15');
    expect(checkboxFor('Skip empty reports').checked).toBe(true);
    expect(checkboxFor('Enable schedule').checked).toBe(false);
    await click('Create schedule');
    expect(requests.find(r => r.method === 'POST' && r.path === '/triggers/im')?.body).toEqual({
      account_id: 'a', name: 'Slack digest', schedule: '15 8 * * 1-5', dm: true, user_id: 'U2',
      digest: true, brief: expect.stringContaining('Summarize'), allow_relay: false, silent: true, enabled: false,
    });
  });
  const show = () => renderIM('im/scheduled');
  it('shows a loading state and retries a failed first connection read on a Scheduled deep link', async () => {
    act(() => root.render(null));
    invalidate('im:accounts');
    let finish!: (response: Response) => void;
    const pending = new Promise<Response>(resolve => { finish = resolve; });
    vi.stubGlobal('fetch', (url: string, opts: RequestInit) => url.endsWith('/im/accounts') ? pending : fetchMock(url, opts));
    await show();
    const active = () => host.querySelector('.hub-view:not([hidden])')?.textContent;
    expect(active()).toContain('Loading…');
    expect(active()).not.toContain('No scheduled messages');
    await act(async () => { finish(Response.json({ error: { message: 'Offline' } }, { status: 503 })); });
    expect(active()).toContain('Could not load IM connections: Offline');
    expect(buttons('Retry')).toHaveLength(1);
    vi.stubGlobal('fetch', fetchMock);
    await click('Retry');
    expect(active()).toContain('Daily digest');
    expect(active()).not.toMatch(/Offline|Foreign schedule/);
  });

  it('keeps a schedule draft when refreshing IM connections fails and retries in place', async () => {
    await show();
    await click('New schedule');
    const field = host.querySelector<HTMLInputElement>('input[placeholder="Morning update"]')!;
    await input(field, 'Local draft');
    vi.stubGlobal('fetch', (url: string, opts: RequestInit) => url.endsWith('/im/accounts')
      ? Promise.resolve(Response.json({ error: { message: 'Offline' } }, { status: 503 })) : fetchMock(url, opts));
    await act(async () => { invalidate('im:accounts'); });
    expect(host.querySelector('.hub-view:not([hidden])')?.textContent).toContain('Could not load IM connections');
    expect(buttons('Retry')).toHaveLength(1);
    vi.stubGlobal('fetch', fetchMock);
    await click('Retry');
    expect(buttons('Retry')).toHaveLength(0);
    expect(field.isConnected).toBe(true);
    expect(field.value).toBe('Local draft');
  });

  const field = (label: string) => [...host.querySelectorAll<HTMLSelectElement>('.im-form select')]
    .find(el => el.parentElement?.firstElementChild?.textContent === label)!;
  const select = (label: string, value: string) => act(async () => {
    const el = field(label);
    el.value = value;
    el.dispatchEvent(new Event('change', { bubbles: true }));
  });
  const time = () => host.querySelector<HTMLInputElement>('input[type=time]')!;
  const custom = () => host.querySelector<HTMLInputElement>('input[placeholder="0 9 * * 1-5"]')!;
  it('schedules only from an owned live thread and replays an uncertain create without changing its target', async () => {
    vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2027-11-01T12:00Z'));
    const history = {
      place: { account_id: 'a', channel_id: 'C1', name: 'team' },
      conversation: { session_id: 'original', session_gen: 'gen1', thread_ts: '1.100' },
    };
    const render = (account: string, derived = false) => act(async () => {
      root.render(<IMSession detached={false} accounts={[mine, foreign]} history={{ ...history, place: { ...history.place, account_id: account } }}
        error={null} reload={async () => {}} derived={derived} />);
    });
    await render('b');
    expect(buttons('Schedule follow-up')).toHaveLength(0);
    await render('a', true);
    expect(buttons('Schedule follow-up')).toHaveLength(0);
    await render('a');
    await click('Schedule follow-up');
    const dialog = host.querySelector('[role="dialog"]')!;
    expect(dialog.textContent).toContain('Workspace T1');
    expect(dialog.textContent).toContain('Everyone in the channel');
    await input(dialog.querySelector<HTMLInputElement>('input[placeholder="Check CI status"]')!, 'Check CI');
    await input(dialog.querySelector<HTMLInputElement>('input[placeholder^="What should"]')!, 'Check the build');
    await select('Time zone', 'America/New_York');
    const when = dialog.querySelector<HTMLInputElement>('input[type=datetime-local]')!;
    await input(when, '2027-12-07T01:15');
    expect(buttons('Schedule')[0].disabled).toBe(true);
    await input(when, '2027-11-07T01:15');
    expect(buttons('Schedule')[0].disabled).toBe(true);
    await select('UTC offset', String(Date.parse('2027-11-07T06:15Z')));
    expect(dialog.querySelector<HTMLTimeElement>('.im-followup-time time')?.dateTime).toBe('2027-11-07T06:15:00.000Z');
    await act(async () => { checkboxFor('Skip empty reports').click(); });
    lostReply = true;
    await click('Schedule');
    expect(checkboxFor('Skip empty reports').matches(':disabled')).toBe(true);
    confirm.mockResolvedValueOnce(false);
    await click('Cancel');
    expect(confirm).toHaveBeenCalledWith(DISCARD_PROMPT);
    await click('Retry request');
    const posts = requests.filter(r => r.method === 'POST');
    expect(posts).toHaveLength(2);
    expect(posts[0].body).toEqual({
      account_id: 'a', session_id: 'original', session_gen: 'gen1', name: 'Check CI', brief: 'Check the build',
      run_at: '2027-11-07T06:15:00.000Z', time_zone: 'America/New_York', enabled: true, silent: true,
      request_id: expect.stringMatching(/^[a-f0-9-]{36}$/),
    });
    expect(posts[1]).toEqual(posts[0]);
  });

  it('registers follow-up drafts as dialogs, guards Escape and forgets a discarded dialog when switching tabs', async () => {
    vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2027-11-01T12:00Z'));
    onceStatus = '';
    await act(async () => { invalidate('im:schedules'); });
    const registry = { set: vi.fn(), any: () => false };
    const render = (tab: 'im' | 'im/scheduled') => act(async () => {
      root.render(<UnsavedContext value={registry}>{hub(tab)}</UnsavedContext>);
    });
    await render('im/scheduled');
    await click('Edit follow-up');
    expect(buttons('Save changes')[0].disabled).toBe(true);
    const earlier = String(Date.parse('2027-11-07T05:15Z'));
    await select('UTC offset', earlier);
    expect(registry.set).toHaveBeenCalledWith(expect.any(String), true, 'dialog');
    expect(buttons('Save changes')[0].disabled).toBe(false);
    confirm.mockResolvedValueOnce(false);
    await act(async () => { field('UTC offset').dispatchEvent(new KeyboardEvent('keydown', { bubbles: true, key: 'Escape' })); });
    expect(confirm).toHaveBeenCalledWith(DISCARD_PROMPT);
    expect(field('UTC offset').value).toBe(earlier);
    await select('UTC offset', String(Date.parse(followup.run_at)));
    expect(buttons('Save changes')[0].disabled).toBe(true);
    await click('Close');
    expect(confirm).toHaveBeenCalledTimes(1);
    await click('Edit follow-up');
    await act(async () => { checkboxFor('Skip empty reports').click(); });
    registry.set.mockClear();
    await render('im');
    expect(registry.set).toHaveBeenCalledWith(expect.any(String), false, 'dialog');
    await render('im/scheduled');
    expect(host.querySelector('[role=dialog]')).toBeNull();
    expect(requests.some(r => r.method === 'PUT')).toBe(false);
  });

  it('edits and cancels a pending follow-up without offering manual execution or retargeting', async () => {
    vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2027-11-01T12:00Z'));
    onceStatus = '';
    await act(async () => { invalidate('im:schedules'); });
    await show();
    await input(host.querySelector<HTMLInputElement>('input[aria-label="Search schedules"]')!, 'Once');
    expect(buttons('Run now')).toHaveLength(0);
    expect(buttons('Delete')).toHaveLength(0);
    await click('Open thread');
    expect(openSession).toHaveBeenCalledWith('original');
    await click('Edit follow-up');
    expect(field('UTC offset').value).toBe(String(Date.parse('2027-11-07T06:15Z')));
    await input(host.querySelector<HTMLInputElement>('input[placeholder="Check CI status"]')!, 'Updated CI');
    let finish!: () => void;
    const pending = new Promise<void>(resolve => { finish = resolve; });
    vi.stubGlobal('fetch', async (url: string, opts: RequestInit) => {
      if (opts.method === 'PUT') await pending;
      return fetchMock(url, opts);
    });
    await click('Save changes');
    expect(buttons('Saving…')[0].disabled).toBe(true);
    expect(buttons('Cancel')[0].disabled).toBe(true);
    await click('Close');
    expect(confirm).not.toHaveBeenCalled();
    expect(host.querySelector('[role=dialog]')).not.toBeNull();
    await act(async () => { finish(); });
    expect(host.querySelector('[role=dialog]')).toBeNull();
    expect(confirm).not.toHaveBeenCalled();
    expect(requests.find(r => r.method === 'PUT')?.body).toEqual({
      version: 8, name: 'Updated CI', brief: 'Summarize', account_id: 'a', session_id: 'original', session_gen: 'gen1',
      run_at: '2027-11-07T06:15:00.000Z', time_zone: 'America/New_York', enabled: true, silent: false,
    });
    onceStatus = 'queued';
    await click('Refresh schedules');
    await click('Reschedule follow-up');
    expect(host.textContent).toContain('may start before you save');
    await input(host.querySelector<HTMLInputElement>('input[type=datetime-local]')!, '2027-11-02T12:00');
    await click('Save changes');
    expect(requests.filter(r => r.method === 'PUT')[1]?.body).toEqual({
      version: 8, name: 'Check CI', brief: 'Summarize', account_id: 'a', session_id: 'original', session_gen: 'gen1',
      run_at: '2027-11-02T16:00:00.000Z', time_zone: 'America/New_York', enabled: true, silent: false,
    });
    await click('Cancel follow-up');
    expect(requests.find(r => r.method === 'DELETE')?.path).toBe('/triggers/im/once?version=8');
    onceStatus = 'cancelled';
    await click('Refresh schedules');
    expect(buttons('Cancel follow-up')).toHaveLength(0);
    expect(buttons('Open thread')).toHaveLength(1);
    expect(host.textContent).toContain('Cancelled');
  });
  it('blocks a reschedule after claim and explains why a follow-up was skipped', async () => {
    vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2027-11-01T12:00Z'));
    onceStatus = 'queued';
    await act(async () => { invalidate('im:schedules'); });
    await show();
    await click('Reschedule follow-up');
    onceStatus = 'running';
    await act(async () => { invalidate('im:schedules'); });
    expect(buttons('Save changes')[0].disabled).toBe(true);
    await click('Close');
    expect(buttons('Reschedule follow-up')).toHaveLength(0);
    expect(buttons('Cancel follow-up')).toHaveLength(0);
    onceStatus = 'skipped';
    onceReason = 'configuration changed';
    await click('Refresh schedules');
    expect(host.textContent).toContain('Schedule a new follow-up');
    await click('original thread');
    expect(openSession).toHaveBeenCalledWith('original');
  });
  it.each(['deadline expired', 'deadline passed'])('explains skipped follow-ups when the server reports %s', async reason => {
    onceStatus = 'skipped';
    onceReason = reason;
    await act(async () => { invalidate('im:schedules'); });
    await show();
    expect(host.textContent).toContain('could not start within 15 minutes');
    expect(buttons('Edit follow-up')).toHaveLength(0);
  });
  it('shows a private destination, warns about a site pause and blocks stale thread drafts', async () => {
    paused = true;
    await act(async () => { invalidate('settings'); });
    const render = (gen: string) => act(async () => {
      root.render(<IMSession detached={false} accounts={[mine, foreign]} history={{
        place: { account_id: 'a', dm: true, user_id: 'U1', channel_id: 'D1', name: 'Taylor' },
        conversation: { session_id: 'original', session_gen: gen, thread_ts: '1.100' },
      }} error={null} reload={async () => {}} />);
    });
    await render('original');
    await click('Schedule follow-up');
    const dialog = host.querySelector('[role="dialog"]')!;
    expect(dialog.textContent).toContain('DM with Taylor');
    expect(dialog.textContent).toContain('Replies stay in this direct message thread');
    expect(dialog.textContent).toContain('paused site-wide');
    await input(dialog.querySelector<HTMLInputElement>('input[placeholder="Check CI status"]')!, 'Check CI');
    await input(dialog.querySelector<HTMLInputElement>('input[placeholder^="What should"]')!, 'Check the build');
    expect(buttons('Schedule')[0].disabled).toBe(false);
    await render('new');
    expect(buttons('Schedule')[0].disabled).toBe(true);
    expect(dialog.textContent).toContain('conversation has changed');
    confirm.mockResolvedValueOnce(false);
    await click('Close');
    expect(confirm).toHaveBeenCalledWith(DISCARD_PROMPT);
    expect(dialog.isConnected).toBe(true);
    await click('Cancel');
    expect(dialog.isConnected).toBe(false);
  });
  it('sorts enabled rules first and filters local rows without fetching history', async () => {
    others = [{ ...mine, id: 'second', name: 'Peer' }];
    secondSchedule = true;
    await click('Refresh');
    await act(async () => { invalidate('im:schedules'); });
    await show();
    const filter = (label: string, value: string) => act(async () => {
      const el = host.querySelector<HTMLSelectElement>('select[aria-label="Filter schedules by ' + label + '"]')!;
      el.value = value;
      el.dispatchEvent(new Event('change', { bubbles: true }));
    });
    const rows = () => [...host.querySelectorAll('.hub-view:not([hidden]) .im-identity .im-title button')].map(el => el.textContent);
    expect(host.querySelector('table[aria-labelledby="im-schedules-title"] thead')?.textContent).toBe('ScheduleTimingLast run');
    expect(host.querySelector('table .im-timing.inline-meta-stack time')).not.toBeNull();
    expect(rows()).toEqual(['Daily digest', 'Notes']);
    expect(host.textContent).toContain('Mondays at 09:00');
    expect(host.textContent).toContain('Failed');
    await resize(639);
    expect(host.querySelector('table[aria-labelledby="im-schedules-title"]')).toBeNull();
    expect(host.querySelector('ul[aria-labelledby="im-schedules-title"]')?.textContent).toContain('Mondays at 09:00');
    expect(host.querySelector('.im-schedule-meta .im-timing.inline-meta-gap time')).not.toBeNull();
    expect(rows()).toEqual(['Daily digest', 'Notes']);
    await filter('agent', 'second');
    expect(rows()).toEqual(['Notes']);
    await filter('status', 'enabled');
    expect(rows()).toEqual([]);
    await filter('agent', '');
    expect(rows()).toEqual(['Daily digest']);
    expect(requests.some(r => r.path.includes('/runs'))).toBe(false);
  });

  it('does not promise a scheduled run at or beyond the deadline', async () => {
    deadline = '2028-04-05T10:00:00+08:00';
    await act(async () => { invalidate('im:schedules'); });
    await show();
    expect(host.textContent).toContain('No scheduled run before the deadline');
    expect(host.textContent).not.toContain('Next run');
    deadline = '2028-04-05T10:01:00+08:00';
    await click('Refresh schedules');
    expect(host.textContent).toContain('Next run');
    expect(host.textContent).not.toContain('No scheduled run before the deadline');
  });

  it('keeps unsaved changes when switching views and separates the site-wide pause from relay settings', async () => {
    expect(host.textContent).not.toContain('Pause proactive messages');
    await click('Edit');
    await input(host.querySelector<HTMLInputElement>('input[placeholder=Researcher]')!, 'Unsaved');
    await show();
    const view = host.querySelector('.hub-view:not([hidden])')!;
    await click('Site-wide pause settings');
    expect(view.textContent).toContain('Pause proactive messages');
    expect(view.textContent).not.toContain('Slack relay limit');
    expect(view.textContent).not.toContain('Private name');
    expect(view.textContent).not.toContain('Foreign schedule');
    confirm.mockResolvedValueOnce(false);
    const toggle = view.querySelector<HTMLButtonElement>('[role=switch]')!;
    await act(async () => { toggle.click(); });
    expect(toggle.getAttribute('aria-checked')).toBe('false');
    expect(requests.some(r => r.method === 'PUT')).toBe(false);
    await act(async () => { toggle.click(); });
    expect(requests.find(r => r.method === 'PUT')).toMatchObject({ path: '/settings/im_pause_proactive', body: { value: 'true' } });
    await renderIM('im');
    expect(host.querySelector<HTMLInputElement>('input[placeholder=Researcher]')!.value).toBe('Unsaved');
  });

  it('creates a DM schedule with no channel, relay permission or server fields and an absolute deadline', async () => {
    await show();
    await click('New schedule');
    const fill = (placeholder: string, text: string) => input(host.querySelector<HTMLInputElement>('input[placeholder="' + placeholder + '"]')!, text);
    await fill('Morning update', 'Morning news');
    await fill('C123', 'C1');
    await act(async () => { checkboxFor('Allow scheduled relays').click(); });
    await click('Direct message');
    expect(host.textContent).not.toContain('Allow scheduled relays');
    await fill('U123', 'U1');
    expect(field('Frequency').value).toBe('daily');
    expect(time().value).toBe('09:00');
    expect(checkboxFor('Enable schedule').checked).toBe(false);
    await select('Frequency', 'custom');
    await fill('0 9 * * 1-5', '@hourly');
    await fill('What should the agent check and report?', 'Report');
    const deadline = '2028-05-20T12:00';
    await input(host.querySelector<HTMLInputElement>('input[type=datetime-local]')!, deadline);
    await act(async () => { checkboxFor('Skip empty reports').click(); checkboxFor('Enable schedule').click(); });
    expect(requests.some(r => r.method === 'POST')).toBe(false);
    await click('Create schedule');
    expect(requests.find(r => r.path === '/triggers/im' && r.method === 'POST')?.body).toEqual({
      account_id: 'a', name: 'Morning news', schedule: '@hourly', dm: true, user_id: 'U1', brief: 'Report',
      deadline: new Date(deadline).toISOString(), silent: true, enabled: true, allow_relay: false,
    });
  });

  it('converts clock presets to five fields and requires a complete time', async () => {
    await show();
    await click('Edit');
    expect(custom().value).toBe('@daily');
    await select('Frequency', 'weekly');
    await select('Day of week', '0');
    await input(time(), '');
    expect(buttons('Save changes')[0].disabled).toBe(true);
    await input(time(), '23:45');
    await click('Save changes');
    expect(requests.find(r => r.method === 'PUT')?.body?.schedule).toBe('45 23 * * 0');
  });

  it('confirms disabling a schedule on save and keeps its draft after a declined confirmation', async () => {
    await show();
    await click('Edit');
    expect(host.querySelector('.im-form [role=switch]')).toBeNull();
    await act(async () => { checkboxFor('Enable schedule').click(); });
    expect(confirm).not.toHaveBeenCalled();
    expect(requests.some(r => r.method === 'PUT')).toBe(false);
    confirm.mockResolvedValueOnce(false);
    await click('Save changes');
    expect(confirm.mock.calls[0][0].title).toBe('Disable this schedule?');
    expect(checkboxFor('Enable schedule').checked).toBe(false);
    expect(requests.some(r => r.method === 'PUT')).toBe(false);
    await click('Save changes');
    expect(requests.find(r => r.method === 'PUT')?.body).toMatchObject({ version: 8, enabled: false });
  });

  it('preserves a preset time and zone through hourly and monthly edits', async () => {
    await act(async () => { root.render(<IMScheduleForm accounts={[mine]} timezone="Local (CST UTC+08:00)"
      initial={{ ...schedule, schedule: 'TZ=UTC 15 7 * * 6', next_fire_at: '2099-01-03T07:15:00Z' }} onClose={vi.fn()} />); });
    expect(host.querySelector('.im-timing-summary')?.textContent).toContain('Saturdays at 07:15 (UTC)');
    expect(field('Day of week').value).toBe('6');
    expect(time().value).toBe('07:15');
    expect(host.querySelector('.im-form time[datetime]')).not.toBeNull();
    await select('Frequency', 'hourly');
    expect(host.querySelector('.im-form time[datetime]')).toBeNull();
    expect(field('Minute').value).toBe('15');
    await select('Minute', '5');
    await select('Frequency', 'custom');
    expect(custom().value).toBe('TZ=UTC 5 * * * *');
    await select('Frequency', 'monthly');
    expect(time().value).toBe('07:05');
    await select('Day of month', '31');
    expect(host.textContent).toContain('Months without this day are skipped');
    await click('Save changes');
    expect(requests.find(r => r.method === 'PUT')?.body?.schedule).toBe('TZ=UTC 5 7 31 * *');
  });

  it('keeps complex rules and custom edits verbatim across preset changes', async () => {
    const rule = 'CRON_TZ=Asia/Shanghai  30 9 * * 1-5';
    await act(async () => { root.render(<IMScheduleForm accounts={[mine]} initial={{ ...schedule, schedule: rule }} onClose={vi.fn()} />); });
    expect(custom().value).toBe(rule);
    await select('Frequency', 'monthly');
    await select('Frequency', 'custom');
    expect(custom().value).toBe(rule);
    expect(buttons('Save changes')[0].disabled).toBe(true);
    await input(custom(), 'CRON_TZ=UTC @every 90m');
    await select('Frequency', 'daily');
    await select('Frequency', 'custom');
    await click('Save changes');
    expect(requests.find(r => r.method === 'PUT')?.body?.schedule).toBe('CRON_TZ=UTC @every 90m');
  });

  it('sends only writable fields and a revision on edit, and confirms versioned deletion', async () => {
    await show();
    await click('Edit');
    await input(host.querySelector<HTMLInputElement>('input[placeholder="Morning update"]')!, 'Updated brief');
    await click('Save changes');
    const update = requests.find(r => r.method === 'PUT');
    expect(update?.body).toMatchObject({ name: 'Updated brief', version: 8, schedule: '@daily', channel_id: 'C1', account_id: 'a' });
    expect(update?.body).not.toHaveProperty('target_name');
    expect(update?.body).not.toHaveProperty('id');
    confirm.mockResolvedValueOnce(false);
    await click('Delete');
    expect(requests.some(r => r.method === 'DELETE')).toBe(false);
    await click('Delete');
    expect(requests.find(r => r.method === 'DELETE')?.path).toBe('/triggers/im/sch?version=8');
  });

  it('pages in both directions by execution UUID, excludes the lookahead and resets on a manual run', async () => {
    const link = (rel: string) => host.querySelector<HTMLAnchorElement>(`nav[aria-label="Scheduled run pages"] a[rel=${rel}][href]`);
    const move = (rel: string) => act(async () => { link(rel)!.click(); });
    longHistory = true;
    await show();
    await click('Daily digest');
    expect(link('prev')).toBeNull();
    expect(buttons('Open conversation')).toHaveLength(50);
    await expandRecord(49);
    expect(host.textContent).toContain('Report number 50');
    expect(host.textContent).not.toContain('Report number 51');
    const filter = host.querySelector<HTMLSelectElement>('select[aria-label="Filter this page by status"]')!;
    act(() => {
      filter.value = 'failed';
      filter.dispatchEvent(new Event('change', { bubbles: true }));
    });
    expect(buttons('Open conversation')).toHaveLength(1);
    await move('next');
    expect(document.activeElement).toBe(host.querySelector('.hub-view:not([hidden])'));
    expect(requests.some(r => r.path === '/triggers/im/sch/runs?limit=51&before=' + runId(50))).toBe(true);
    expect(buttons('Open conversation')).toHaveLength(50);
    await expandRecord(0);
    expect(host.textContent).toContain('Report number 51');
    expect(host.textContent).not.toContain('Report number 50');
    expect(buttons('Newest')).toHaveLength(0);
    await click('Open conversation');
    expect(openSession).toHaveBeenCalledWith('session-51');
    await move('next');
    expect(requests.some(r => r.path === '/triggers/im/sch/runs?limit=51&before=' + runId(100))).toBe(true);
    expect(link('next')).toBeNull();
    await move('prev');
    expect(requests.filter(r => r.path === '/triggers/im/sch/runs?limit=51&before=' + runId(50))).toHaveLength(2);
    await expandRecord(0);
    expect(host.textContent).toContain('Report number 51');
    await move('prev');
    expect(link('prev')).toBeNull();
    await move('next');
    await move('next');
    await click('Newest');
    await expandRecord(49);
    expect(host.textContent).toContain('Report number 50');
    await move('next');
    await click('Back to schedules');
    await click('Run now');
    await expandRecord(49);
    expect(host.textContent).toContain('Report number 50');
    expect(link('prev')).toBeNull();
    expect(buttons('Newest')).toHaveLength(0);
  });

  it('keeps a routine delivery and its expanded run accessible across width changes', async () => {
    await show();
    await click('Daily digest');
    await resize(320);
    const mail = host.querySelector<HTMLButtonElement>('.im-record button[aria-label="Deliveries"]')!;
    expect(mail.getAttribute('aria-expanded')).toBe('false');
    expect(buttons('Review approval')).toHaveLength(1);
    expect(buttons('Deliveries')[0].hasAttribute('aria-label')).toBe(false);
    await act(async () => { mail.click(); });
    expect(mail.getAttribute('aria-expanded')).toBe('true');
    await expandRecord(3);
    await resize(640);
    expect(host.textContent).toContain('Published report');
    expect(host.textContent).toContain('No delivery recorded.');
    expect(buttons('Deliveries')[1].getAttribute('aria-expanded')).toBe('true');
    expect(requests.filter(r => r.path === '/im/sessions/posted')).toHaveLength(1);
  });

  it('does not let a delayed Run now replace an editor opened while it was pending', async () => {
    await show();
    let finish!: () => void;
    fireDelay = new Promise<void>(resolve => { finish = resolve; });
    await click('Run now');
    await resize(320);
    expect(buttons('Actions for Daily digest')[0].disabled).toBe(true);
    await click('New schedule');
    await act(async () => { finish(); });
    expect(host.querySelector('.im-form')).not.toBeNull();
    await click('Cancel');
    expect(buttons('Daily digest')).toHaveLength(1);
    expect(buttons('Back to schedules')).toHaveLength(0);
    expect(requests.filter(r => r.path.endsWith('/fire'))).toHaveLength(1);
  });

  it('retries an uncertain manual fire with the original UUID and reviews only its own delivery', async () => {
    await show();
    lostReply = true;
    await click('Run now');
    const search = host.querySelector<HTMLInputElement>('input[aria-label="Search schedules"]')!;
    await input(search, 'missing');
    expect(buttons('Retry request')).toHaveLength(0);
    await input(search, '#team');
    await resize(320);
    expect(buttons('Run now')).toHaveLength(0);
    expect(buttons('Retry request')).toHaveLength(1);
    await resize(640);
    expect(host.querySelector('table[aria-labelledby="im-schedules-title"]')).not.toBeNull();
    await click('Retry request');
    const fires = requests.filter(r => r.path === '/triggers/im/sch/fire');
    expect(fires).toHaveLength(2);
    expect(fires[0].body).toEqual({ version: 8, request_id: expect.stringMatching(/^[\da-f]{8}-[\da-f]{4}-4[\da-f]{3}-[89ab][\da-f]{3}-[\da-f]{12}$/) });
    expect(fires[1].body).toEqual(fires[0].body);
    expect(host.textContent).toContain('Verify delivery');
    expect(host.querySelector('nav[aria-label="Scheduled run pages"]')).toBeNull();
    expect(host.textContent).not.toContain('Foreign execution');
    expect(host.textContent).not.toContain('Unrelated execution');
    expect(buttons('Review approval')).toHaveLength(1);
    expect(host.textContent).toContain('account_disabled');
    await click('Review approval');
    expect(openSession).toHaveBeenCalledWith('other');
    await click('Open conversation');
    expect(openSession).toHaveBeenCalledWith('hidden');
    await click('Deliveries');
    expect(host.textContent).toContain('Slack must confirm the delivery reference');
    expect(buttons('Retry')).toHaveLength(1);
    await click('Abandon');
    expect(requests.find(r => r.path === '/im/accounts/a/deliveries/m')?.body).toEqual({ action: 'abandon', version: 2 });
    await click('Back to schedules');
    await click('Run now');
    expect(requests.filter(r => r.path === '/triggers/im/sch/fire')[2].body).not.toEqual(fires[0].body);
  });
});

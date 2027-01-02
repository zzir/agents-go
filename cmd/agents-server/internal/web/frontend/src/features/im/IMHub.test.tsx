// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, type ReactNode, type ComponentProps, type ComponentType } from 'react';
import { createRoot } from 'react-dom/client';
import { invalidate } from '@/lib/apiCache';
import { toast } from '@/lib/toast';
import { api, type IMDefinition } from '@/lib/api';
import type { Workspace } from '@/lib/binding';
import type { IMTab } from '@/lib/route';
import { DISCARD_PROMPT, UnsavedContext } from '@/lib/unsaved';
import { SettingsPanel } from '@/features/settings/SettingsPanel';
import { IMReplyNotice, IMSession, useIMHistory } from './IMSession';
import { IMHub } from './IMHub';
import { IMTurnReceipts } from './IMTurnReceipts';
import { IMAccountForm } from './IMAccountForm';
import { IMMessageAttachment, IMMessageContext, IMMessageMeta } from './IMMessageMeta';
import { IMScheduleForm } from './IMScheduleForm';

const confirm = vi.hoisted(() => vi.fn(async (_options: { title: string }) => true));
vi.mock('@primer/react', async () => {
  const Box = ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  const Button = ({ children, onClick, disabled, 'aria-expanded': expanded, 'aria-controls': controls, 'aria-label': label }: ComponentProps<'button'>) =>
    <button type="button" aria-label={label} aria-expanded={expanded} aria-controls={controls} onClick={onClick} disabled={disabled}>{children}</button>;
  const Input = ({ type, step, value, onChange, onPaste, placeholder, 'aria-label': label, readOnly }: ComponentProps<'input'>) =>
    <input type={type} step={step} aria-label={label} value={value} onChange={onChange} onPaste={onPaste} placeholder={placeholder} readOnly={readOnly} />;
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
    ActionList: Object.assign(({ children, className }: ComponentProps<'div'>) => <div className={className}>{children}</div>,
      { Item, LinkItem: 'a', LeadingVisual: Box, Divider: Box }),
    ActionMenu: Object.assign(Box, { Anchor: Box, Overlay: ({ children }: { children: ReactNode }) => <div role="menu">{children}</div> }),
    Truncate: ({ children, title }: ComponentProps<'span'>) => <span title={title}>{children}</span>,
    Heading: Box, CounterLabel: Box, RelativeTime: Box, Banner: ({ title, description }: { title: string; description: ReactNode }) => <div>{title}{description}</div>,
    PageHeader: Object.assign(Box, { Title: Box, TitleArea: Box, TrailingVisual: Box, Description: Box, Actions: Box }),
    Pagination: (await import('@/components/paginationTestStub')).PaginationStub,
    FormControl: Object.assign(({ children, disabled }: ComponentProps<'fieldset'>) =>
      <fieldset disabled={disabled}>{children}</fieldset>, { Label: Box, Caption: Box, Validation: Box }), Button,
    Link: (props: ComponentProps<'button'> & { href?: string }) => props.href
      ? <a href={props.href}>{props.children}</a> : <Button {...props} />,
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
vi.mock('@/components/AgentPicker', () => ({
  AgentPicker: ({ agents, onChange }: { agents: { id: string; name: string }[]; onChange: (id: string) => void }) =>
    agents.map(a => <button key={a.id} onClick={() => onChange(a.id)}>{a.name}</button>),
  ScopeHint: () => null, collidingNames: () => new Set(),
}));
vi.mock('@/components/Loading', () => ({ Loading: () => <div role="status">Loading…</div> }));
vi.mock('@/features/chat/WorkspaceControls', () => ({
  NewWorkspaceDialog: ({ onCreated }: { onCreated: (workspace: Workspace) => void }) =>
    <button onClick={() => onCreated({ id: 'new', name: 'Created', revision: 'w.1', sandbox_id: 'box' })}>Create workspace</button>,
}));
let role = 'admin';
vi.mock('@/lib/me', () => ({ useMe: () => ({ me: { id: 'me', role } }) }));

const definition: IMDefinition = {
  id: 'source', name: 'Research assistant', owner_id: 'me', revision: 'd.1', scope: 'private',
  description: 'Researcher', response_mode: 'passive', agent_config_id: 'agent', created_at: '', updated_at: '',
};
let definitions = [definition];

const mine = {
  definition_id: definition.id, definition_name: definition.name, definition_revision: definition.revision, response_mode: 'passive' as const,
  id: 'a', team_id: 'T1', bot_user_id: 'U1', owned: true, name: 'Scout', description: 'Researcher', enabled: true, verified: true, status: 'connected' as const,
  agent_config_id: 'agent', revision: 'd.3', bot_token: '********', app_token: '********',
};
let connection: Omit<typeof mine, 'status'> & { status: 'disabled' | 'connected'; memory_pending?: number; uncertain?: number };
const foreign = {
  definition_id: 'source', definition_name: 'Foreign snapshot', definition_revision: 'd.1',
  id: 'b', revision: 'b.1', team_id: 'T1', bot_user_id: 'U2', owned: false, enabled: true, status: 'error' as const, name: 'Private name', error: 'Foreign detail',
};
let canUpload: boolean | undefined;
let dmApprover: string | undefined;
let images: { image_reading?: boolean; can_read_files?: boolean; vision_verified?: boolean; image_model?: string; image_provider?: string } = {};
let acceptsImages = false;
let rejectProbe = false;
let files: { stage: string; status: string; reason?: string; archived?: boolean }[] = [];
let others: (typeof mine & { uncertain?: number; queued?: number })[] = [];
let approvals: { session_id: string; im_schedule_account_id?: string; tool_name: string; run_id: string }[] = [];
const proposal = {
  account_id: 'a', id: 'proposal', session_id: 'thread', run_id: 'run', tool_name: 'memory_write',
  channel_id: 'C8', channel_name: 'design',
  preview: { path: 'chat/notes.md', before: 'Draft', after: 'Review by Friday' },
  expires_at: new Date(Date.now() + 86_400_000).toISOString(),
};
let proposals: (typeof proposal)[] = [];
let conflict = false;
const schedule = { account_id: 'a', id: 'sch', name: 'Daily update', revision: 'd.8', schedule: '@daily', channel_id: 'C1', target_name: 'team', brief: 'Summarize', enabled: true };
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
let channelPost = false;
let onceReason: string | undefined;
const runId = (n: number) => '00000000-0000-4000-8000-' + String(n).padStart(12, '0');
const requests: { path: string; method?: string; body?: Record<string, unknown> }[] = [];
const fetchMock = async (request: string | Request, opts: RequestInit = {}) => {
  const url = typeof request === 'string' ? request : new URL(request.url).pathname + new URL(request.url).search;
  if (request instanceof Request) opts = { method: request.method === 'GET' ? undefined : request.method, body: await request.text() };
  const path = url.slice('/api/v1'.length);
  requests.push({ path, method: opts.method, body: opts.body ? JSON.parse(String(opts.body)) : undefined });
  const body = requests[requests.length - 1]?.body;
  if (path === '/im/definitions' && opts.method === 'POST') {
    const created = { ...definition, ...body, id: 'created' };
    definitions = [...definitions, created];
    return Response.json(created);
  }
  if (path === '/im/definitions/source' && opts.method === 'PUT') {
    const updated = { ...definitions[0], ...body, revision: 'd.2' };
    definitions = [updated];
    return Response.json(updated);
  }
  if (path === '/im/definitions') return Response.json(definitions);
  if (path === '/im/accounts' && opts.method === 'POST') {
    const d = definitions.find(d => d.id === body?.definition_id)!;
    const draft = { ...mine, id: 'draft', name: body?.name, status: 'disabled', enabled: false, verified: false,
      revision: 'd.1', definition_id: d.id, definition_name: d.name, definition_revision: d.revision,
      description: d.description, response_mode: d.response_mode, agent_config_id: d.agent_config_id,
      team_id: '', bot_user_id: '', bot_token: '', app_token: '', access: 'listed', members: [], mcp_servers: [] };
    return Response.json(draft);
  }
  if (path === '/im/accounts/draft' && opts.method === 'PUT') {
    if (rejectProbe) return Response.json({ error: { message: 'Check Slack settings' } }, { status: 400 });
    return Response.json({ ...body, owned: true, revision: 'd.2', id: 'draft' });
  }
  if (path === '/im/accounts') return Response.json({ accounts: [connection, foreign, ...others], encrypted: false });
  if (path === '/im/accounts/a/apply-definition') {
    const next = definitions[0];
    return Response.json({ ...connection, revision: 'd.4', definition_revision: next.revision, definition_name: next.name,
      description: next.description, response_mode: next.response_mode, agent_config_id: next.agent_config_id });
  }
  if (path === '/approvals') return Response.json(approvals);
  if (path === '/im/memory-proposals') return Response.json(proposals);
  if (path === '/im/memory-proposals/proposal/decision' && opts.method === 'POST') {
    if (conflict && body?.approve) return Response.json({ error: { message: 'Stale proposal' } }, { status: 409 });
    if (!proposals.some(p => p.id === proposal.id)) return new Response(null, { status: 404 });
    proposals = proposals.filter(p => p.id !== proposal.id);
    return new Response(null, { status: 204 });
  }
  if (path === '/setting-defs') return Response.json([
    { key: 'im_pause_proactive', kind: 'bool', group: 'im', label: 'Pause automatic Slack replies and schedules' },
    { key: 'im_relay_limit', kind: 'int', group: 'im', min: 0, max: 100, default: '6', label: 'Slack relay limit' },
    { key: 'other', kind: 'string', group: 'prompt', label: 'Ordinary setting' },
  ]);
  if (path === '/settings/im_pause_proactive' && opts.method === 'PUT') {
    paused = body?.value === 'true';
    return Response.json(body);
  }
  if (path === '/settings' && settingsFailed) return Response.json({ error: { message: 'Offline' } }, { status: 503 });
  if (path === '/settings') return Response.json(paused ? [{ revision: 's.1', key: 'im_pause_proactive', value: 'true' }] : []);
  if (path === '/triggers/im' && opts.method === 'POST' && lostReply) { lostReply = false; throw new TypeError('Connection lost'); }
  if (path === '/triggers/im') return Response.json(opts.method === 'POST' ? schedule : [
    ...(onceStatus !== undefined ? [{ ...followup, post_to_channel: channelPost, last_run_status: onceStatus, last_run_reason: onceReason }] : []),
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
  if (path === '/im/sessions/hidden?run_ids=r') return Response.json({ deliveries: [
    { id: 'm', account_id: 'a', schedule_run_id: 'execution', run_id: 'r', root: true, status: 'unknown', revision: 'd.2', session_id: 'hidden' },
    { id: 'x', account_id: 'a', run_id: 'another', status: 'failed', revision: 'd.2', session_id: 'hidden' },
    { id: 'y', account_id: 'a', schedule_run_id: 'wrong', run_id: 'r', status: 'failed', revision: 'd.2', session_id: 'hidden' },
    { id: 'z', account_id: 'a', run_id: 'r', status: 'failed', revision: 'd.2', session_id: 'wrong' },
    { id: 'other', account_id: 'b', run_id: 'r', status: 'failed', revision: 'd.2', session_id: 'hidden' },
  ] });
  if (path === '/workflows') return Response.json([
    { id: 'w', scope: 'global', name: 'Execute plan', steps: [{ agent_config_id: 'agent' }] },
    { id: 'missing', scope: 'global', name: 'Not ready', steps: [{ agent_config_id: 'agent' }, { agent_config_id: 'other' }] },
    { id: 'private', owner_id: 'other', name: 'Another user workflow', steps: [{ agent_config_id: 'agent' }] },
  ]);
  if (path === '/im/accounts/a' && opts.method === 'PUT' && rejectProbe) {
    return Response.json({ error: { message: 'Image check failed' } }, { status: 400 });
  }
  if (path === '/im/accounts/a') return Response.json({ ...connection, can_upload: canUpload, dm_approver: dmApprover, ...images });
  if (path === '/im/manifest') return Response.json({
    display_information: { name: 'Scout', description: 'Public DM privacy notice' },
    features: { agent_view: { agent_description: 'Researcher' } },
  });
  if (path === '/providers') return Response.json([{ id: 'provider', name: 'Team provider' }]);
  if (path === '/agents') return Response.json([{ id: 'agent', name: 'Writer', scope: 'global', memory: { memory_tools: true },
    tools: ['team', 'personal'], behavior: { vision: acceptsImages }, model: 'team-model', provider_id: 'provider' },
    { id: 'new', name: 'Reader', scope: 'global', memory: { memory_tools: true } }]);
  if (path === '/mcp-servers') return Response.json([
    { id: 'team', scope: 'global', name: 'Shared server', enabled: true, status: 'connected' },
    { id: 'personal', scope: 'private', owner_id: 'me', name: 'My documents', enabled: true },
    { id: 'private-slack', scope: 'private', owner_id: 'me', name: 'Slack personal', enabled: true, status: 'connected',
      config: { endpoint: 'https://mcp.slack.com/mcp', auth_mode: 'oauth' } },
    { id: 'foreign', scope: 'private', owner_id: 'other', name: 'Foreign documents', enabled: true },
    { id: 'global-slack', scope: 'global', name: 'Slack global', enabled: true, config: { endpoint: 'https://mcp.slack.com/mcp', auth_mode: 'oauth' } },
    { id: 'wrong-slack', scope: 'global', name: 'Wrong Slack endpoint', enabled: true,
      config: { endpoint: 'https://mcp.slack.com/other', auth_mode: 'oauth' } },
    { id: 'unused', scope: 'global', name: 'Unused server', enabled: true },
  ]);
  if (path === '/mcp-servers/team/tools') return Response.json([
    { name: 'shared__slack_read_thread', description: 'Read a thread', blocked_in_im: false },
    { name: 'shared__relay', blocked_in_im: true, read_only_hint: true },
    { name: 'shared__disabled', enabled: false, blocked_in_im: false },
  ]);
  if (path === '/im/accounts/a/deliveries') return Response.json([
    ...(dmApprover ? [{ id: 'notice', account_id: 'a', target_name: dmApprover, dm: true, channel_id: 'D2',
      session_id: 'request', kind: 'approval_dm', status: 'unknown', approval_status: 'pending', revision: 'd.4' }] : []),
    ...files.map(({ status, stage, reason, archived }, i) => ({
      id: 'file-' + i, account_id: 'a', status, archived, revision: 'd.6', channel_id: 'C1', kind: 'reply',
      file: { id: 'F' + i, name: 'reply-' + i + '.md', size: 61440, stage, reason },
    })),
    { id: 'm', account_id: 'a', target_name: '#defects', status: 'unknown', revision: 'd.4', session_id: 's', channel_id: 'C1', kind: 'final', part: 1, parts: 2 },
    { id: 'f', account_id: 'a', status: 'failed', revision: 'd.2', channel_id: 'C2' },
    { id: 'foreign', account_id: 'b', target_name: 'Private DM', status: 'unknown', revision: 'd.5', channel_id: 'C1' },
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
  role = 'admin';
  connection = { ...mine };
  definitions = [definition];
  others = [];
  dmApprover = undefined;
  canUpload = undefined;
  images = {};
  acceptsImages = rejectProbe = false;
  files = [];
  approvals = [];
  proposals = [];
  conflict = false;
  deadline = undefined;
  paused = false;
  settingsFailed = false;
  fireDelay = undefined;
  lostReply = false;
  longHistory = false;
  secondSchedule = false;
  onceStatus = undefined;
  channelPost = false;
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
const group = (title: string) => [...host.querySelectorAll<HTMLDetailsElement>('.im-form .settings-group')]
  .find(el => el.querySelector('.settings-group-title')?.textContent === title)!;
const toggleGroup = (title: string) => act(async () => {
  const details = group(title);
  const toggled = new Promise(resolve => details.addEventListener('toggle', resolve, { once: true }));
  details.querySelector('summary')!.click();
  await toggled;
});
const expandRecord = (index: number) => act(async () => {
  host.querySelectorAll<HTMLButtonElement>('.hub-view:not([hidden]) .im-record-summary .disclosure-header')[index].click();
});
const checkboxFor = (text: string) => [...host.querySelectorAll<HTMLInputElement>('.im-form input[type=checkbox]')]
  .find(el => el.parentElement?.textContent?.includes(text))!;
const input = (el: HTMLInputElement, text: string) => act(async () => {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(el, text);
  el.dispatchEvent(new Event('input', { bubbles: true }));
});

describe('Unified IM agent editor', () => {
  const newAgent = async () => {
    await click('New agent');
    await input(host.querySelector<HTMLInputElement>('.im-form input[aria-label=Name]')!, 'Support');
    await click('Writer');
    await click('Also relevant posts');
    expect(buttons('Create agent')[0].disabled).toBe(true);
    await input(host.querySelector<HTMLInputElement>('.im-form input[aria-label=Description]')!, 'Answer order questions');
  };

  it('offers Settings before setup and keeps the behavior draft when the agent catalog changes', async () => {
    const prior = window.location.href;
    try {
      window.history.replaceState(null, '', '#/im');
      const list = vi.spyOn(api.agents, 'list').mockResolvedValue([
        { revision: 'agent.1', set_revision: 'set', model: 'm', skills: [], name: 'Example', id: 'no-memory', scope: 'global' },
        { revision: 'agent.1', set_revision: 'set', model: 'm', skills: [], name: 'Example', id: 'private', owner_id: 'someone', memory: { memory_tools: true } },
      ]);
      await act(async () => { invalidate('agents'); });
      expect(host.querySelector('a[href="#/im?settings=agents"]')).not.toBeNull();
      await click('New agent');
      const name = host.querySelector<HTMLInputElement>('.im-form input[aria-label=Name]')!;
      await input(name, 'Support');
      expect(buttons('Create agent')[0].disabled).toBe(true);
      const link = host.querySelector<HTMLAnchorElement>('.im-form a[href="#/im?settings=agents"]')!;
      window.history.replaceState(null, '', link.href);
      list.mockRestore();
      await act(async () => { invalidate('agents'); });
      window.history.replaceState(null, '', '#/im');
      expect(name.isConnected && name.value).toBe('Support');
      expect(buttons('Create agent')[0].disabled).toBe(true);
      await click('Writer');
      expect(buttons('Create agent')[0].disabled).toBe(false);
      expect(requests.some(r => r.method)).toBe(false);
    } finally {
      window.history.replaceState(null, '', prior);
    }
  });

  it('previews the member and channel rules including uncommitted IDs and leaves test messages to the owner', async () => {
    await newAgent();
    await expand('Connect Slack');
    const form = host.querySelector('.im-form')!;
    expect(form.textContent).toContain('Nobody can ask in DMs or channels');
    await input(form.querySelector<HTMLInputElement>('input[aria-label="Member IDs"]')!, 'U1, U2, U1');
    expect(form.textContent).toContain('2 listed members can ask in DMs and in all joined internal channels');
    await input(form.querySelector<HTMLInputElement>('input[aria-label="Channel IDs"]')!, 'C1');
    await click('All members');
    expect(form.textContent).toContain('All internal members can ask in DMs and in one listed channel');
    await expand('Check the connection in Slack');
    expect(form.textContent).toMatch(/short test DM.*Mention it.*threaded reply/);
    expect(requests.some(r => r.method)).toBe(false);
    await click('Create agent');
    expect(requests.find(r => r.method === 'PUT')?.body).toMatchObject({ access: 'members', channels: ['C1'] });
  });

  it('saves a private draft without a Slack account, then opens setup in place', async () => {
    expect([...host.querySelectorAll('nav a')].map(a => a.getAttribute('href'))).toEqual(['#/im', '#/im/scheduled']);
    await newAgent();
    expect(section('Connect Slack').getAttribute('aria-expanded')).toBe('false');
    expect(host.querySelector('.im-form')?.textContent).not.toContain('Permissions');
    expect(host.querySelector('.im-form input[type=password]')).toBeNull();
    await expand('Connect Slack');
    expect(host.querySelector('.im-form')?.textContent).toMatch(/Slack behavior.*Slack app.*Permissions.*Advanced/);
    expect(host.querySelector('.im-form')?.textContent).toContain('read and retain DMs and shared DM memory');
    expect(checkboxFor('Enable connection').checked).toBe(false);
    await expand('Connect Slack');
    await click('Create agent');
    expect(requests.filter(r => r.method === 'POST')).toEqual([{
      method: 'POST', path: '/im/definitions', body: { name: 'Support', description: 'Answer order questions', agent_config_id: 'agent', response_mode: 'active' },
    }]);
    expect(buttons('Support')[0].closest('li')!.textContent).toContain('Draft');
    await click('Use');
    expect(host.querySelector('.im-form')?.textContent).toContain('apply the manifest or add the privacy notice to the Slack app profile');
    expect(host.querySelector<HTMLInputElement>('input[placeholder=Researcher]')!.value).toBe('Support');
    expect(host.querySelectorAll('.im-form input[type=password]')).toHaveLength(2);
    expect(buttons('Create connection')[0].disabled).toBe(false);
    expect(onTabChange).not.toHaveBeenCalled();
  });

  it('creates behavior and Slack settings in one editor, retries only the failed private step', async () => {
    await newAgent();
    await expand('Connect Slack');
    await input(host.querySelector<HTMLInputElement>('input[aria-label="Member IDs"]')!, 'U88');
    await input(host.querySelector<HTMLInputElement>('input[placeholder="xoxb-…"]')!, 'test-bot');
    await act(async () => { checkboxFor('Enable connection').click(); });
    await expand('Connect Slack');
    expect(section('Connect Slack').textContent).toContain('Both tokens required');
    expect(buttons('Create agent')[0].disabled).toBe(true);
    await expand('Connect Slack');
    await input(host.querySelector<HTMLInputElement>('input[placeholder="xapp-…"]')!, 'test-app');
    await expand('Connect Slack');
    expect(section('Connect Slack').textContent).toContain('Will enable on save');
    expect(host.querySelector('.im-form input[type=password]')).toBeNull();
    rejectProbe = true;
    await click('Create agent');
    const writes = () => requests.filter(r => r.method === 'POST' || r.method === 'PUT');
    expect(writes().map(r => r.path)).toEqual(['/im/definitions', '/im/accounts', '/im/accounts/draft']);
    expect(writes()[0].body).toEqual({ name: 'Support', description: 'Answer order questions', agent_config_id: 'agent', response_mode: 'active' });
    expect(writes()[1].body).toEqual({ name: 'Support', definition_id: 'created', definition_revision: 'd.1' });
    expect(writes()[2].body).toMatchObject({ name: 'Support', enabled: true, members: ['U88'], bot_token: 'test-bot', app_token: 'test-app',
    });
    expect(writes()[2].body).not.toHaveProperty('definition_id');
    expect(host.querySelector('.im-form')?.textContent).toContain('Draft created. Check Slack settings');
    rejectProbe = false;
    await click('Save changes');
    expect(writes().map(r => r.path)).toEqual(['/im/definitions', '/im/accounts', '/im/accounts/draft', '/im/accounts/draft']);
    expect(writes()[3].body).toEqual(writes()[2].body);
    expect(host.querySelector('.im-form')).toBeNull();
  });

  it('retries a failed manifest preview and returns to the unsaved Slack draft on Escape', async () => {
    await newAgent();
    await expand('Connect Slack');
    const token = host.querySelector<HTMLInputElement>('input[placeholder="xoxb-…"]')!;
    await input(token, 'test-bot');
    vi.stubGlobal('fetch', (url: Request, opts: RequestInit) => url.url.endsWith('/im/manifest')
      ? Response.json({ error: { message: 'Preview unavailable' } }, { status: 503 }) : fetchMock(url, opts));
    await click('Generate manifest');
    const dialog = host.querySelector('[role=dialog]')!;
    expect(dialog.textContent).toContain('Preview unavailable');
    expect(buttons('Copy JSON')).toHaveLength(0);
    vi.stubGlobal('fetch', fetchMock);
    await click('Retry');
    expect(dialog.querySelector('pre code')?.textContent).toContain('Public DM privacy notice');
    expect(dialog.textContent).not.toContain('test-bot');
    await act(async () => { dialog.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })); });
    expect(host.querySelector('[role=dialog]')).toBeNull();
    expect(host.querySelector('input[placeholder="xoxb-…"]')).toBe(token);
    expect(token.value).toBe('test-bot');
    expect(requests.filter(r => r.method === 'POST').map(r => r.path)).toEqual(['/im/manifest']);
  });

  it('keeps access visible and retains file, approval and advanced changes when collapsed', async () => {
    await click('Scout');
    const memberIDs = host.querySelector('.im-form [aria-label="Member IDs"]')!;
    expect(memberIDs.closest('details')).toBeNull();
    for (const title of ['Files and images', 'Approvals', 'Advanced']) expect(group(title).open).toBe(false);
    await toggleGroup('Files and images');
    await act(async () => checkboxFor('Send long replies as files').click());
    await toggleGroup('Files and images');
    expect(group('Files and images').querySelector('summary')!.textContent).toContain('File replies');
    await toggleGroup('Approvals');
    await input(group('Approvals').querySelector<HTMLInputElement>('input[placeholder=U123]')!, 'U88');
    await toggleGroup('Approvals');
    expect(group('Approvals').querySelector('summary')!.textContent).toContain('Slack reviewers configured');
    await toggleGroup('Advanced');
    await input(group('Advanced').querySelector<HTMLInputElement>('input[type=number]')!, '7');
    await toggleGroup('Advanced');
    expect(group('Advanced').querySelector('summary')!.textContent).toContain('Concurrency');
    await click('Save changes');
    expect(requests.find(r => r.method === 'PUT')?.body).toMatchObject({
      file_replies: true, dm_approver: 'U88', concurrency: 7, access: 'listed',
    });
  });

  it('names the collapsed group for invalid Slack settings before creating any records', async () => {
    await newAgent();
    await expand('Connect Slack');
    await toggleGroup('Approvals');
    const reviewer = group('Approvals').querySelector<HTMLInputElement>('input[placeholder=U123]')!;
    await input(reviewer, 'C123');
    await toggleGroup('Approvals');
    await click('Create agent');
    expect(host.textContent).toContain('Approvals → DM approver member ID');
    await toggleGroup('Approvals');
    await input(reviewer, 'W123');
    await toggleGroup('Advanced');
    await input(group('Advanced').querySelector<HTMLInputElement>('input[type=number]')!, '33');
    await toggleGroup('Advanced');
    await click('Create agent');
    expect(host.textContent).toContain('Choose 1–32 concurrent threads under Advanced.');
    expect(requests.some(r => r.method === 'POST')).toBe(false);
  });

  it('lets a reader expand a long description even when the source is gone', async () => {
    connection.description = 'Help the team with customer questions. '.repeat(6);
    definitions = [];
    await click('Refresh agents');
    await click('Scout');
    const preview = section('Description');
    expect(preview.querySelector('[title]')?.getAttribute('title')).toBe(connection.description);
    await expand('Description');
    expect(preview.closest('.disclosure')!.querySelector('.disclosure-body')?.textContent).toBe(connection.description);
    expect(buttons('Save changes')[0].disabled).toBe(true);
  });

  it('edits reusable behavior from a connected bot without silently updating Slack', async () => {
    await click('Scout');
    await click('Edit behavior');
    expect(host.querySelectorAll('.im-form input[type=password]')).toHaveLength(0);
    await click('Also relevant posts');
    await click('Save changes');
    expect(requests.filter(r => r.method === 'PUT')).toEqual([{ path: '/im/definitions/source', method: 'PUT',
      body: { name: definition.name, description: definition.description, response_mode: 'active', agent_config_id: 'agent' } }]);
    expect(host.querySelector('.im-form')?.textContent).toContain('follow-ups in that thread');
    await click('Review changes');
    expect(host.querySelector('[role=dialog]')?.textContent).toMatch(/Passive.*Active/);
    expect(requests.some(r => r.method === 'POST')).toBe(false);
  });

  it('shows connected aliases once, filters by shared behavior and keeps redacted rows out of search', async () => {
    definitions = [{ ...definition, owner_id: 'other', scope: 'global' }, { ...definition, id: 'local', name: 'Notes' }];
    await click('Refresh agents');
    const list = host.querySelector('ul[aria-label="IM agents"]')!;
    expect(list.children.length).toBe(3);
    const filter = host.querySelector<HTMLSelectElement>('select[aria-label="Filter agents"]')!;
    await act(async () => { filter.value = 'global'; filter.dispatchEvent(new Event('change', { bubbles: true })); });
    expect(list.children.length).toBe(1);
    expect(list.textContent).toContain('Scout');
    expect(list.textContent).not.toContain('Notes');
    await input(host.querySelector<HTMLInputElement>('input[aria-label="Search agents"]')!, 'private name');
    expect(host.textContent).toContain('No matching agents');
    await click('Clear filters');
    expect(buttons('Scout')).toHaveLength(1);
    expect(buttons('Notes')).toHaveLength(1);
  });
});

describe('IM account boundaries', () => {
  it.each(['im', 'im/scheduled'] as const)( 'shows members their own connections and schedules at %s', async tab => {
    await act(async () => { root.render(null); });
    invalidate(/.*/);
    requests.length = 0;
    role = 'member';
    definitions = [definition, { ...definition, id: 'shared', name: 'Published', scope: 'global', owner_id: 'other' },
      { ...definition, id: 'secret', name: 'Foreign definition', owner_id: 'other' }];
    await renderIM(tab);
    expect(host.querySelectorAll('nav a')).toHaveLength(2);
    expect(host.textContent).not.toMatch(/Foreign definition|Private name|Only admins/);
    expect(requests.map(r => r.path)).toEqual(expect.arrayContaining(['/agents', '/im/definitions', '/im/accounts', '/triggers/im']));
    if (tab === 'im') {
      expect(host.textContent).toContain('Scout');
      expect(buttons('Use').length).toBeGreaterThan(0);
    } else expect(host.textContent).toContain('Daily update');
  });

  it('drops open connection credentials and cached private definitions after an admin loses privileges', async () => {
    definitions = [{ ...definition, owner_id: 'other', name: 'Private definition' }];
    await click('Refresh agents');
    await click('Edit');
    await toggleGroup('Manage credentials');
    expect(host.querySelectorAll('input[type=password]')).toHaveLength(2);
    role = 'member';
    requests.length = 0;
    await renderIM('im');
    expect(host.querySelector('input[type=password]')).toBeNull();
    expect(host.textContent).not.toContain('Private definition');
    expect(requests.map(r => r.path)).toContain('/im/definitions');
  });

  it('reviews an exact global revision and applies only the two versions, retaining the local alias', async () => {
    definitions = [{ ...definition, owner_id: 'other', scope: 'global', name: 'Published', revision: 'd.2',
      description: 'Answer release questions', response_mode: 'active' }];
    await click('Refresh agents');
    expect(buttons('Review changes')).toHaveLength(1);
    expect(host.textContent).not.toContain('Foreign snapshot');
    await click('Edit');
    expect(host.querySelector('.im-form')?.textContent).toContain('follow-ups in that thread');
    const name = host.querySelector<HTMLInputElement>('input[placeholder=Researcher]')!;
    await input(name, 'Unsaved');
    expect(buttons('Review changes')[0].disabled).toBe(true);
    await input(name, mine.name);
    await click('Review changes');
    const modal = host.querySelector('[role=dialog]')!;
    expect(modal.textContent).toContain('v1 → v2');
    expect(modal.textContent).toMatch(/Research assistant.*Published.*Passive.*Active.*Researcher.*Answer release questions/);
    expect(modal.textContent).toContain('pending follow-ups');
    expect(modal.textContent).not.toContain('********');
    expect(requests.some(r => r.method === 'POST')).toBe(false);
    await click('Apply update');
    expect(requests.filter(r => r.method === 'POST')).toEqual([{
      path: '/im/accounts/a/apply-definition', method: 'POST', body: { definition_revision: 'd.2' },
    }]);
    expect(host.querySelector('.im-form')?.textContent).toContain('Slack behavior');
    expect(host.querySelector('.im-form')?.textContent).toContain('without a mention');
    expect(host.querySelector<HTMLInputElement>('input[placeholder=Researcher]')!.value).toBe(mine.name);
    expect(buttons('Review changes')).toHaveLength(0);
  });

  it('requires a disabled connection to change agents and warns about archived context and image verification', async () => {
    definitions = [{ ...definition, revision: 'd.2', agent_config_id: 'new' }];
    await click('Refresh agents');
    await click('Review changes');
    const modal = host.querySelector('[role=dialog]')!;
    expect(modal.textContent).toMatch(/Writer.*Reader.*Disable this connection first/);
    expect(modal.textContent).toMatch(/archives existing conversations.*chat memory.*clears image model verification/);
    expect(buttons('Apply update')[0].disabled).toBe(true);
    await click('Cancel');
    connection.enabled = false;
    connection.status = 'disabled';
    await click('Refresh agents');
    await click('Review changes');
    expect(buttons('Apply update')[0].disabled).toBe(false);
    await click('Apply update');
    expect(requests.filter(r => r.path.endsWith('/apply-definition'))).toHaveLength(1);
  });

  it('prevents use or application after a missing agent or superseded revision', async () => {
    definitions = [{ ...definition, revision: 'd.2' }];
    await click('Refresh agents');
    await click('Review changes');
    expect(buttons('Apply update')[0].disabled).toBe(false);
    definitions = [{ ...definition, revision: 'd.3', agent_config_id: '' }];
    await act(async () => { invalidate(/^im:definitions:/); });
    expect(buttons('Apply update')[0].disabled).toBe(true);
    expect(host.querySelector('[role=dialog]')?.textContent).toContain('changed');
    await click('Cancel');
    await click('Review changes');
    expect(buttons('Apply update')[0].disabled).toBe(true);
    expect(host.querySelector('[role=dialog]')?.textContent).toContain('needs an available agent');
    await click('Cancel');
    await renderIM('im');
    expect(buttons('Add connection')[0].disabled).toBe(true);
    expect(requests.some(r => r.method === 'POST')).toBe(false);
  });

  it('keeps a snapshot after the source becomes another user’s private definition', async () => {
    definitions = [{ ...definition, owner_id: 'other', name: 'Withdrawn', revision: 'd.2' }];
    await click('Refresh agents');
    expect(buttons('Review changes')).toHaveLength(0);
    await click('Edit');
    const editor = host.querySelector('.im-form')!;
    expect(editor.textContent).toContain('original agent is unavailable');
    expect(editor.textContent).toContain('Researcher');
    expect(editor.textContent).not.toContain('Withdrawn');
    await renderIM('im');
    expect(buttons('Use')).toHaveLength(0);
    expect(requests.some(r => r.method === 'POST')).toBe(false);
  });

  it('keeps the agent draft across Scheduled and blocks behavior edits until changes are resolved', async () => {
    await click('Edit');
    await input(host.querySelector<HTMLInputElement>('input[placeholder=Researcher]')!, 'Unsaved');
    expect(buttons('Edit behavior')[0].disabled).toBe(true);
    await renderIM('im/scheduled');
    await renderIM('im');
    expect(host.querySelector<HTMLInputElement>('input[placeholder=Researcher]')!.value).toBe('Unsaved');
  });

  it('guards an additional connection and prevents setup against a superseded behavior', async () => {
    await click('Add connection');
    const name = host.querySelector<HTMLInputElement>('.im-form input[placeholder=Researcher]')!;
    await input(name, 'Unsaved');
    confirm.mockResolvedValueOnce(false);
    await click('Cancel');
    expect(confirm).toHaveBeenCalledWith(DISCARD_PROMPT);
    expect(name.isConnected).toBe(true);
    definitions = [{ ...definition, revision: 'd.2' }];
    await act(async () => { invalidate(/^im:definitions:/); });
    expect(buttons('Create connection')[0].disabled).toBe(true);
    expect(requests.some(r => r.method === 'POST')).toBe(false);
  });

  it('preserves a read-only definition snapshot when changing channel permissions', async () => {
    await click('Edit');
    expect(buttons('Team')).toHaveLength(0);
    expect(buttons('Personal')).toHaveLength(0);
    expect(host.textContent).toContain('follow-ups in that thread');
    await input(host.querySelector<HTMLInputElement>('input[aria-label="Channel IDs"]')!, 'C1');
    expect(buttons('Also relevant posts')).toHaveLength(0);
    expect(buttons('Mentions and follow-ups')).toHaveLength(0);
    expect(host.querySelector('.im-form')?.textContent).toContain('Slack behavior');
    expect([...host.querySelectorAll<HTMLInputElement>('.im-form input')].some(el => el.value === mine.description)).toBe(false);
    await click('Save changes');
    expect(requests.find(r => r.method === 'PUT')?.body).toMatchObject({
      access: 'listed', channels: ['C1'],
    });
    for (const field of ['definition_id', 'definition_revision', 'description', 'agent_config_id', 'response_mode']) {
      expect(requests.find(r => r.method === 'PUT')?.body).not.toHaveProperty(field);
    }

  });

  it('applies the same Unicode limits to saved settings and manifest previews', async () => {
    connection.description = '🔭'.repeat(300);
    await click('Edit');
    await toggleGroup('Manage credentials');
    const name = host.querySelector<HTMLInputElement>('input[placeholder="Researcher"]')!;
    const checkButtons = (disabled: boolean) => {
      expect(buttons('Generate manifest')[0].disabled).toBe(disabled);
      expect(buttons('Save changes')[0].disabled).toBe(disabled);
    };
    await input(name, '🚀'.repeat(36));
    checkButtons(true);
    expect(host.textContent).toContain('Shorten the name to 35 characters');
    await input(name, ' ' + '🚀'.repeat(35) + ' ');
    checkButtons(false);
    await click('Generate manifest');
    await click('Close');
    await click('Save changes');
    for (const req of [requests.find(r => r.path === '/im/manifest'), requests.find(r => r.method === 'PUT')]) {
      expect(req?.body).toMatchObject({ name: '🚀'.repeat(35) });
      if (req?.method === 'PUT') expect(req.body).not.toHaveProperty('description');
      else expect(req?.body?.description).toBe('🔭'.repeat(300));
    }
  });

  it.each([
    ['passive', '', false, true], ['active', '', true, true],
    ['active', '🔭'.repeat(301), true, true], ['active', 'Answer release questions', false, false],
  ] as const)('validates %s snapshot details for saving and manifest previews (%#)', async (response_mode, description, save, manifest) => {
    const initial = { ...mine, description, response_mode };
    const main = { revision: 'agent.1', set_revision: 'set', model: 'm', skills: [], name: 'Example', id: 'agent', scope: 'global', memory: { memory_tools: true } };
    await act(async () => { root.render(<IMAccountForm initial={initial} accounts={[]} agents={[main]} onClose={vi.fn()} />); });
    await input(host.querySelector<HTMLInputElement>('input[placeholder=Researcher]')!, 'Renamed');
    await toggleGroup('Manage credentials');
    expect(buttons('Generate manifest')[0].disabled).toBe(manifest);
    expect(buttons('Save changes')[0].disabled).toBe(save);
  });

  it('retains a server exclusive to an allowed background agent on an active connection', async () => {
    const initial = { ...mine, response_mode: 'active' as const, mcp_servers: ['team'], task_agents: ['helper'] };
    const main = { revision: 'agent.1', set_revision: 'set', model: 'm', skills: [], id: 'agent', name: 'Planner', scope: 'global', memory: { memory_tools: true } };
    const helper = { ...main, id: 'helper', name: 'Analyst', tools: ['team', 'personal', 'global-slack'] };
    const other = { ...main, id: 'other', name: 'Writer', tools: ['unused'] };
    await act(async () => { root.render(<IMAccountForm initial={initial} accounts={[]} agents={[main, helper, other]} onClose={vi.fn()} />); });
    await expand('Shared MCP servers');
    expect(checkboxFor('Shared server').checked).toBe(true);
    expect(host.textContent).not.toMatch(/My documents|Slack global|Unused server|Remove unavailable servers/);
    await input(host.querySelector<HTMLInputElement>('input[placeholder=Researcher]')!, 'Renamed');
    await click('Save changes');
    expect(requests.find(r => r.method === 'PUT')?.body).toMatchObject({
      task_agents: ['helper'], mcp_servers: ['team'],
    });
  });

  it.each(['active', 'passive'] as const)('exposes only shared tools in %s mode even on an agent with private Slack access', async response_mode => {
    const initial = { ...mine, members: ['U2'], channels: ['C1'], response_mode };
    const agent = { revision: 'agent.1', set_revision: 'set', model: 'm', skills: [], name: 'Example', id: 'agent', scope: 'private', owner_id: 'me', memory: { memory_tools: true },
      tools: ['team', 'personal', 'foreign', 'private-slack', 'global-slack', 'wrong-slack'] };
    await act(async () => { root.render(<IMAccountForm initial={initial} accounts={[]} agents={[agent]} onClose={vi.fn()} />); });
    await expand('Shared MCP servers');
    const hidden = /Slack personal|Slack global|My documents|Foreign documents|Wrong Slack endpoint/;
    expect(host.textContent).not.toMatch(hidden);
    await act(async () => { checkboxFor('Shared server').click(); });
    expect(buttons('Mentions and follow-ups')).toHaveLength(0);
    expect(host.textContent).not.toMatch(hidden);
    expect(checkboxFor('Shared server').checked).toBe(true);
    expect(requests.filter(r => r.path.endsWith('/tools')).map(r => r.path)).toEqual(['/mcp-servers/team/tools']);
    await click('Save changes');
    expect(requests.find(r => r.method === 'PUT')?.body).toMatchObject({
      access: 'listed', members: ['U2'], channels: ['C1'], mcp_servers: ['team'],
    });
  });

  it('requires removing a server that is no longer shared before saving', async () => {
    const initial = { ...mine, mcp_servers: ['team', 'personal'] };
    const agent = { revision: 'agent.1', set_revision: 'set', model: 'm', skills: [], name: 'Example', id: 'agent', scope: 'global', memory: { memory_tools: true }, tools: ['team', 'personal'] };
    await act(async () => { root.render(<IMAccountForm initial={initial} accounts={[]} agents={[agent]} onClose={vi.fn()} />); });
    await input(host.querySelector<HTMLInputElement>('input[placeholder=Researcher]')!, 'Renamed');
    expect(buttons('Save changes')[0].disabled).toBe(true);
    expect(host.textContent).toContain('Remove unavailable servers under Advanced → Shared MCP servers before saving.');
    await toggleGroup('Advanced');
    await expand('Shared MCP servers');
    await click('Remove unavailable servers (1)');
    await click('Save changes');
    expect(requests.find(r => r.method === 'PUT')?.body).toMatchObject({ mcp_servers: ['team'] });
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
    const list = host.querySelector('.hub-view:not([hidden])')!;
    expect(list.textContent).not.toContain('including DMs');
    expect(list.textContent).not.toContain('All current and future channels on this connection share IM agent memory');
    expect(host.querySelector('a[href="#/im/scheduled"]')?.textContent).toBe('Scheduled 1');
    expect(requests.filter(r => r.path === '/triggers/im')).toHaveLength(1);
    expect(requests.some(r => r.path.includes('/runs'))).toBe(false);
    await click('Scout');
    await click('How access affects memory');
    expect(host.querySelector('.im-form')?.textContent).toContain('All current and future channels on this connection share IM agent memory');
    expect(host.querySelector<HTMLInputElement>('.im-form input[placeholder=Researcher]')?.value).toBe('Scout');
  });

  it('uses the same menu and owner-only warnings across wide and compact agent lists', async () => {
    const name = 'Support for the enterprise customer success team';
    others = [{ ...mine, id: 'second', name, uncertain: 2, queued: 3 }];
    await click('Refresh agents');
    const list = host.querySelector('ul[aria-label="IM agents"]')!;
    expect(list.children.length).toBe(3);
    expect(buttons('Research assistant')).toHaveLength(0);
    expect(buttons('Deliveries')[0].closest('[role=menu]')).not.toBeNull();
    expect(buttons('Verify (2)')[0].closest('[role=menu]')).toBeNull();
    const search = host.querySelector<HTMLInputElement>('input[aria-label="Search agents"]')!;
    await input(search, 'writer');
    await resize(639);
    expect(list.isConnected).toBe(true);
    expect(list.children.length).toBe(2);
    expect(list.textContent).toContain('3 queued');
    expect(buttons(name)).toHaveLength(1);
    expect(buttons('Actions for ' + name)).toHaveLength(1);
    expect(buttons('Deliveries')[0].closest('[role="menu"]')).not.toBeNull();
    expect(buttons('Deliveries')).toHaveLength(1);
    expect(buttons('Verify (2)')).toHaveLength(1);
    await input(search, '');
    expect(list.textContent).not.toMatch(/Private name|Foreign detail/);
    expect(buttons('Disable')).toHaveLength(2);
    await click('Verify (2)');
    expect(requests.some(r => r.path === '/im/accounts/second/deliveries')).toBe(true);
  });

  it.each([['Channel only', 'chat'], ['Save to Agent', 'agent']])('sends the %s choice for an automatic reply', async (action, scope) => {
    const preview = { ...proposal.preview, before: '', version: 'new', alternative: { path: 'agent/notes.md', version: 'v1' } };
    proposals = [{ ...proposal, preview }];
    await click('Refresh agents');
    await click('Review');
    expect(host.textContent).toContain('agent/notes.md');
    expect(host.querySelector('[role="dialog"] bdi[title="C8"]')?.textContent).toBe('#design');
    expect(host.textContent).toContain('Review by Friday');
    await click(action);
    expect(requests.filter(r => r.method === 'POST')).toEqual([{
      path: '/im/memory-proposals/proposal/decision', method: 'POST', body: { approve: true, memory_scope: scope },
    }]);
  });

  it.each(['Approve', 'Reject'])('reviews a delivered reply’s memory separately via %s', async action => {
    proposals = [proposal, { ...proposal, id: 'other', account_id: 'b', preview: { ...proposal.preview, path: 'chat/foreign.md' } }];
    expect(host.textContent).not.toContain('Memory proposals');
    await act(async () => invalidate('im:memory-proposals'));
    expect(host.textContent).toContain('Memory proposals 1');
    expect(host.textContent).toContain('chat/notes.md');
    expect(host.textContent).not.toMatch(/foreign.md|Review by Friday/);
    await click('Open conversation');
    expect(openSession).toHaveBeenCalledWith('thread');
    await click('Review');
    const dialog = host.querySelector('[role="dialog"]')!;
    expect(dialog.textContent).toContain('already replied in #design');
    expect(dialog.textContent).toContain('Other threads in this channel');
    expect(dialog.textContent).toContain('Draft');
    expect(dialog.textContent).toContain('Review by Friday');
    await click(action);
    expect(requests.filter(r => r.method === 'POST')).toEqual([{
      path: '/im/memory-proposals/proposal/decision', method: 'POST', body: { approve: action === 'Approve' },
    }]);
    expect(host.querySelector('[role="dialog"]')).toBeNull();
    expect(host.textContent).not.toContain('Memory proposals');
  });

  it('keeps the independently reviewed channel available after an agent version conflict', async () => {
    const preview = { ...proposal.preview, before: '', version: 'new', alternative: { path: 'agent/notes.md', version: 'v1' } };
    proposals = [{ ...proposal, preview }];
    conflict = true;
    await click('Refresh agents');
    expect(host.textContent).toContain('#design');
    await click('Review');
    await click('Save to Agent');
    expect(buttons('Save to Agent')[0].disabled).toBe(true);
    expect(buttons('Channel only')[0].disabled).toBe(false);
    expect(buttons('Reject')[0].disabled).toBe(false);
    expect(requests.filter(r => r.method === 'POST')).toHaveLength(1);
    conflict = false;
    await click('Channel only');
    expect(requests.filter(r => r.method === 'POST').map(r => r.body)).toEqual([
      { approve: true, memory_scope: 'agent' }, { approve: true, memory_scope: 'chat' },
    ]);
    expect(host.querySelector('[role="dialog"]')).toBeNull();
  });

  it('keeps rejection available after a stale memory decision and refreshes if another reviewer resolves it', async () => {
    proposals = [proposal];
    conflict = true;
    await click('Refresh agents');
    await click('Review');
    await click('Approve');
    expect(host.textContent).toContain('outdated proposal');
    expect(buttons('Approve')[0].disabled).toBe(true);
    expect(buttons('Reject')[0].disabled).toBe(false);
    proposals = [];
    await click('Reject');
    expect(host.textContent).not.toContain('Memory proposals');
    expect(requests.filter(r => r.path === '/im/memory-proposals')).toHaveLength(4);
  });

  it('hides memory proposals on Scheduled and blocks approval without a complete preview', async () => {
    proposals = [{ ...proposal, tool_name: 'memory_delete' }];
    await click('Refresh agents');
    await click('Review');
    expect(host.textContent).toContain('could not be previewed');
    expect(buttons('Approve')[0].disabled).toBe(true);
    await renderIM('im/scheduled');
    expect(host.textContent).not.toContain('Memory proposals');
    const reads = () => requests.filter(r => r.path === '/im/memory-proposals').length;
    const initial = reads();
    await act(async () => invalidate('im:memory-proposals'));
    expect(reads()).toBe(initial);
    await renderIM('im');
    expect(reads()).toBe(initial + 1);
    expect(host.textContent).toContain('Memory proposals 1');
    expect(host.querySelector('[role="dialog"]')).toBeNull();
    expect(requests.some(r => r.method === 'POST')).toBe(false);
  });

  it('drops the open memory preview at expiry without posting a decision', async () => {
    vi.useFakeTimers();
    try {
      proposals = [{ ...proposal, expires_at: new Date(Date.now() + 2000).toISOString() }];
      await click('Refresh agents');
      await click('Review');
      expect(host.textContent).toContain('Review by Friday');
      proposals = [];
      await act(async () => { await vi.advanceTimersByTimeAsync(3000); });
      expect(host.textContent).not.toContain('Review by Friday');
      expect(host.textContent).not.toContain('Memory proposals');
      expect(requests.some(r => r.method === 'POST')).toBe(false);
    } finally {
      vi.useRealTimers();
    }
  });

  it('keeps a full queue compact and closes a removed proposal instead of switching its decision target', async () => {
    connection.memory_pending = 14;
    proposals = Array.from({ length: 10 }, (_, i) => ({ ...proposal, id: String(i) }));
    await click('Refresh agents');
    expect(buttons('Review')).toHaveLength(0);
    expect(host.textContent).toContain('14 memory proposals');
    await click('Memory proposals 14');
    expect(buttons('Review')).toHaveLength(10);
    await click('Review');
    expect(host.textContent).toContain('Review by Friday');
    proposals.shift();
    await act(async () => invalidate('im:memory-proposals'));
    expect(host.querySelector('[role="dialog"]')).toBeNull();
    expect(buttons('Review')).toHaveLength(9);
    expect(requests.some(r => r.method === 'POST')).toBe(false);
  });

  it('reviews unpublished schedules from either tab without opening history or exposing other requests', async () => {
    approvals = [
      { session_id: 'hidden', im_schedule_account_id: 'a', tool_name: 'memory_write', run_id: 'r' },
      { session_id: 'elsewhere', im_schedule_account_id: 'b', tool_name: 'foreign_tool', run_id: 'r2' },
      { session_id: 'ordinary', tool_name: 'local_tool', run_id: 'r3' },
    ];
    await click('Refresh agents');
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

  it('keeps global controls out of both IM tabs and loads no settings definitions', async () => {
    await renderIM('im/scheduled');
    for (const label of ['Site-wide IM settings', 'Site-wide pause settings']) {
      expect(host.querySelector('button[aria-label="' + label + '"]')).toBeNull();
    }
    expect(host.textContent).not.toMatch(/Slack relay limit|Pause automatic Slack replies|Ordinary setting|Manage in Settings/);
    expect(requests.some(r => r.path === '/setting-defs')).toBe(false);
  });

  it('saves only selected peer connection IDs from this owner and workspace, separately from approvers', async () => {
    others = [
      { ...mine, id: 'same', bot_user_id: 'U3', name: 'Peer' },
      { ...mine, id: 'different', team_id: 'T2', bot_user_id: 'U4', name: 'Other workspace' },
    ];
    await click('Refresh agents');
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
    expect(checkboxFor('Send channel and scheduled approvals by DM')).toBeUndefined();
    expect(host.textContent).toContain('Channel memory reviews stay in the workbench.');
    expect(host.textContent).toContain('Sensitive requests require workbench review');
    const paste = new Event('paste', { bubbles: true, cancelable: true });
    Object.defineProperty(paste, 'clipboardData', { value: { getData: () => 'U7\nU8' } });
    await act(async () => { field.dispatchEvent(paste); });
    await click('Save changes');
    expect(host.textContent).toContain('Enter one Slack member ID');
    expect(requests.some(r => r.method === 'PUT')).toBe(false);
    await input(field, ' U7 ');
    const grant = checkboxFor('Send channel and scheduled approvals by DM');
    expect(grant.checked).toBe(false);
    await act(async () => { grant.click(); });
    expect(grant.checked).toBe(true);
    expect(host.textContent).not.toContain('Channel memory reviews stay in the workbench.');
    expect(host.textContent).toContain('Channel approvals go to the DM approver only.');
    await input(field, 'U9');
    expect(grant.checked).toBe(false);
    await act(async () => { grant.click(); });
    const tiered = checkboxFor('Use tiered approvals');
    expect(tiered.checked).toBe(false);
    const followups = checkboxFor('Allow one-time follow-ups');
    await act(async () => { tiered.click(); });
    expect(followups.checked).toBe(false);
    await act(async () => { followups.click(); });
    expect(host.textContent).toContain('source channel only');
    expect(host.textContent).toContain('confirms the full task in Slack (up to 1,800 characters)');
    expect(host.textContent).not.toContain('Approver member IDs');
    await click('Save changes');
    expect(requests.find(r => r.method === 'PUT')?.body).toMatchObject({ dm_approver: 'U9', followup_tools: true, tiered_approvals: true, unified_approvals: true, approvers: [], members: [] });
  });

  it('saves a separate guardrail contact without giving them approval rights', async () => {
    await click('Edit');
    const contact = host.querySelector<HTMLInputElement>('input[placeholder=U456]')!;
    await input(contact, 'U4 U5');
    await click('Save changes');
    expect(host.textContent).toContain('Approvals → Guardrail contact member ID');
    expect(requests.some(r => r.method === 'PUT')).toBe(false);
    await input(contact, ' U4 ');
    await click('Save changes');
    expect(requests.find(r => r.method === 'PUT')?.body).toMatchObject({ guardrail_contact: 'U4', dm_approver: '', approvers: [] });
  });

  it('loads and clears an existing DM approver', async () => {
    dmApprover = 'U7';
    await click('Edit');
    const field = host.querySelector<HTMLInputElement>('input[placeholder=U123]')!;
    expect(field.value).toBe('U7');
    await input(field, '');
    await click('Save changes');
    expect(requests.find(r => r.method === 'PUT')?.body).toMatchObject({ dm_approver: '', unified_approvals: false });
  });

  it('keeps a newly selected workspace and reloads the full list after creation during initial loading', async () => {
    let finish!: (rows: Awaited<ReturnType<typeof api.workspaces.list>>) => void;
    const existing = { id: 'old', name: 'Existing', revision: 'w.1', sandbox_id: 'box' };
    const created = { id: 'new', name: 'Created', revision: 'w.1', sandbox_id: 'box' };
    vi.spyOn(api.sandboxes, 'list').mockResolvedValue([{ id: 'box', revision: 's.1', type: 'docker', config: {}, name: 'Machine' }]);
    vi.spyOn(api.workspaces, 'list').mockReturnValueOnce(new Promise(resolve => { finish = resolve; }))
      .mockResolvedValue([existing, created]);
    await click('Edit');
    await click('Workspace');
    await click('New workspace…');
    await click('Create workspace');
    await act(async () => finish([existing]));
    const select = host.querySelector('option[value="new"]')?.closest('select');
    expect(select?.value).toBe('new');
    expect(select?.textContent).toContain('Existing');
  });

  it('offers only workflows with every step agent explicitly selected', async () => {
    await click('Edit');
    await expand('Background tasks');
    expect(host.textContent).toContain('Enable subagents in the agent settings.');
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

  it('keeps cached receipts when a different session finishes loading after switching back', async () => {
    let finish!: () => void;
    const history = vi.spyOn(api.im, 'history')
      .mockResolvedValueOnce({ deliveries: [{ id: 'msg', revision: 'msg.1', status: 'posted' }] })
      .mockImplementationOnce(() => new Promise(resolve => {
        finish = () => resolve({ deliveries: [{ id: 'msg', revision: 'msg.1', status: 'failed' }] });
      }));
    function Receipt({ id }: { id: string }) {
      return useIMHistory(id).history?.deliveries?.[0]?.status ?? 'Loading';
    }
    const show = (id: string) => act(async () => { root.render(<Receipt id={id} />); });
    await show('first');
    expect(host.textContent).toBe('posted');
    await show('second');
    expect(host.textContent).toBe('Loading');
    await show('first');
    expect(host.textContent).toBe('posted');
    await act(async () => { finish(); });
    expect(host.textContent).toBe('posted');
    expect(history).toHaveBeenCalledTimes(2);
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
    expect(bar.querySelector('.im-place')).not.toBeNull();
    await act(async () => { root.render(<IMSession {...props} history={undefined} error="offline" />); });
    expect(bar.textContent).toContain('Retry delivery history');
    await click('Retry delivery history');
    expect(reload).toHaveBeenCalledOnce();
    await act(async () => { root.render(<IMSession {...props} error={null} history={{ deliveries: [{ id: 'msg', revision: 'msg.1', status: 'failed' }] }} />); });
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

  it('loads visible runs in bounded batches and keeps full history for the open dialog', async () => {
    const history = vi.spyOn(api.im, 'history').mockImplementation(async (_, ids) => ids
      ? { summary: { status: 'paused', unknown: true }, runs: ids.map(id => ({ id })), deliveries: [] }
      : { runs: [{ id: 'earlier', original: 'Older request' }] });
    function Chat({ scope }: { scope: string }) {
      const data = useIMHistory('thread', scope);
      return <><span>{data.history?.runs?.length} turns</span><IMSession detached={false} {...data} /></>;
    }
    const show = (scope: string) => act(async () => { root.render(<Chat scope={scope} />); });
    await show('');
    expect(history).toHaveBeenCalledWith('thread', []);
    expect(host.textContent).toContain('Awaiting approval');
    expect(host.textContent).toContain('delivery unconfirmed');
    await show(Array.from({ length: 101 }, (_, i) => String(i)).join(','));
    expect(history.mock.calls.map(([, ids]) => ids?.length)).toEqual([0, 100, 1]);
    expect(host.textContent).toContain('101 turns');
    await show('other-branch');
    await act(async () => { invalidate('im:history:thread'); });
    expect(history).toHaveBeenLastCalledWith('thread', ['other-branch']);
    expect(host.textContent).toContain('1 turns');
    await click('Sources and deliveries');
    expect(history).toHaveBeenLastCalledWith('thread');
    expect(host.querySelector('[role=dialog]')?.textContent).toContain('Older request');
    expect(host.textContent).toContain('1 turns');
  });

  it('reviews outstanding fragments across pages from the banner and refreshes a stale version', async () => {
    const post = { id: 'part', revision: 'd.4', session_id: 'thread', account_id: 'a', status: 'unknown', kind: 'reply',
      part: 2, parts: 3, channel_id: 'C1', thread_ts: '1.20' };
    const history = vi.spyOn(api.im, 'history').mockImplementation(async (_, ids) => ({
      place: { account_id: 'a', channel_id: 'C1' }, summary: { unknown: true },
      deliveries: ids ? [] : [post, { ...post, id: 'posted', part: 1, status: 'posted' },
        { ...post, id: 'foreign', account_id: 'b', target_name: 'Hidden' }],
    }));
    function Chat() {
      return <IMSession detached={false} {...useIMHistory('thread', 'recent')} />;
    }
    await act(async () => { root.render(<Chat />); });
    expect(history).toHaveBeenCalledTimes(1);
    await click('Review deliveries');
    expect(history).toHaveBeenCalledWith('thread');
    expect(host.textContent).toContain('part 2/3');
    expect(host.textContent).not.toMatch(/Hidden|part 1/);
    const timestamp = () => host.querySelector<HTMLInputElement>('input[aria-label="Slack message timestamp"]')!;
    await input(timestamp(), '123.45');
    const resolve = vi.spyOn(api.im, 'resolve').mockRejectedValueOnce(Object.assign(new Error('Stale receipt'), { status: 409 }));
    history.mockResolvedValue({ place: { account_id: 'a' }, deliveries: [{ ...post, revision: 'd.5', archived: true }] });
    await click('Mark as posted');
    expect(resolve).toHaveBeenCalledWith('a', 'part', { action: 'posted', posted_ts: '123.45' }, post);
    expect(timestamp().value).toBe('');
    expect(buttons('Retry')).toHaveLength(0);
    expect(buttons('Abandon')).toHaveLength(1);
  });

  it('allows review in the expanded reply but never offers to resend an uncertain file share', async () => {
    const post = { id: 'file', account_id: 'a', revision: 'd.2', kind: 'reply', status: 'unknown', file: { stage: 'sharing' } };
    await act(async () => { root.render(<IMTurnReceipts outcome={{ deliveries: [post], reply: {} }} />); });
    expect(buttons('Abandon')).toHaveLength(0);
    await click('Slack delivery unconfirmed');
    expect(buttons('Mark as posted')).toHaveLength(1);
    expect(buttons('Retry')).toHaveLength(0);
    expect(host.textContent).toContain('Files cannot be resent');
  });

  it('keeps delivery and interruption warnings visible with the sources dialog closed', async () => {
    const history = {
      conversation: { gap: true }, runs: [{ id: 'r', status: 'interrupted' }],
      deliveries: [{ id: 'o', revision: 'o.1', run_id: 'r', status: 'unknown' }, { id: 'p', revision: 'p.1', run_id: 'r', status: 'failed' }],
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
    expect(host.querySelector('a[href="#/im"]')?.textContent).toBe('Verify in IM');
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

  it('distinguishes automatic replies from direct requests and scheduled runs', async () => {
    const history = { runs: [
      { id: 'auto', source: 'slack', proactive: true, initiator: 'U1', destination: 'thread', status: 'running' },
      { id: 'mention', source: 'slack', initiator: 'U2', destination: 'thread', status: 'completed' },
      { id: 'scheduled', source: 'schedule', proactive: true, initiator: 'U3', destination: 'root', status: 'completed' },
    ] };
    await act(async () => { root.render(<IMSession detached={false} history={history} error={null} reload={async () => {}} />); });
    expect(host.querySelector('.im-session-note[role=status]')?.textContent).toContain('Automatic reply → Slack thread');
    await click('Sources and deliveries');
    const rows = [...host.querySelectorAll('[role=dialog] details')].map(row => row.textContent);
    expect(rows[0]).toMatch(/Automatic reply → Slack thread.*Message author.*U1/);
    expect(rows[1]).toMatch(/Slack → Slack thread.*Initiator.*U2/);
    expect(rows[2]).toMatch(/Scheduled → New Slack post.*Recipient.*U3/);
  });

  it('separates relay origin, parent, original sender, approval expiry and actual receipt in a thread', async () => {
    const history = {
      place: { name: 'team', channel_id: 'C1' }, conversation: { thread_ts: '1.1' },
      runs: [{ id: 'r', source: 'peer', initiator: 'U7', sender_id: 'app-sender', parent_id: 'prior-run', generation: '2.2',
        original: 'Please check', destination: 'thread', status: 'completed' }],
      deliveries: [{ id: 'o', revision: 'o.1', run_id: 'r', kind: 'reply', status: 'posted', posted_ts: '3.3' }],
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
    paused = true;
    await click('Refresh agents');
    const active = () => host.querySelector('.hub-view:not([hidden])')!.textContent;
    const link = () => host.querySelector('.hub-view:not([hidden]) a[href$="?settings=general"]');
    expect(active()).toContain('Automatic Slack replies and schedules are paused site-wide');
    expect(active()).toContain('Mentions and DMs still work');
    expect(link()?.textContent).toBe('Manage in Settings');
    expect(link()?.getAttribute('href')).toBe('#/im?settings=general');
    await renderIM('im/scheduled');
    expect(active()).toContain('paused site-wide');
    expect(link()?.getAttribute('href')).toBe('#/im/scheduled?settings=general');
    paused = false;
    await click('Refresh schedules');
    expect(host.textContent).not.toContain('paused site-wide');
  });

  it('reports a failed pause status refresh and clears it on retry', async () => {
    settingsFailed = true;
    await click('Refresh agents');
    expect(host.querySelector('.hub-view:not([hidden])')!.textContent).toContain('Could not load site-wide pause status');
    settingsFailed = false;
    await click('Refresh agents');
    expect(host.textContent).not.toContain('Could not load site-wide pause status');
  });

  it('redacts foreign accounts and restricts regular connection actions to the owner', async () => {
    expect(host.textContent).toContain('plain text');
    expect(host.textContent).toContain('Scout');
    expect(host.textContent).not.toContain('Private name');
    expect(host.textContent).not.toContain('Foreign detail');
    expect(buttons('Edit')).toHaveLength(1);
    expect(buttons('Deliveries')).toHaveLength(1);
    expect(buttons('Disable')).toHaveLength(1);
  });

  it('shows DM handling before enabling and copies the Slack profile notice separately from the manifest', async () => {
    const writeText = vi.fn();
    vi.stubGlobal('navigator', { clipboard: { writeText } });
    await click('Edit');
    const form = host.querySelector('.im-form')!;
    expect(form.textContent).toContain('read and retain DMs');
    await click('How access affects memory');
    expect(form.textContent).toContain('Deleting a conversation keeps its shared memory');
    expect(form.querySelector('input[type=password]')).toBeNull();
    await toggleGroup('Manage credentials');
    expect(form.textContent).toContain('Saving here won’t update');
    expect(buttons('Copy privacy notice')).toHaveLength(0);
    await click('Generate manifest');
    const dialog = host.querySelector('[role=dialog]')!;
    const json = dialog.querySelector('pre[aria-label="Manifest JSON"] code')!.textContent!;
    expect(JSON.parse(json).display_information.description).toBe('Public DM privacy notice');
    await click('Copy privacy notice');
    expect(writeText).toHaveBeenCalledWith('Public DM privacy notice');
    expect(dialog.querySelector('[role=status]')?.textContent).toBe('Privacy notice copied');
    await click('Copy JSON');
    expect(writeText).toHaveBeenLastCalledWith(json);
    expect(dialog.querySelector('[role=status]')?.textContent).toBe('JSON copied');
    await click('Close');
    expect(form.querySelector('.im-manifest')).toBeNull();
    expect(requests.some(r => r.method === 'PUT')).toBe(false);
    await act(async () => { checkboxFor('Read images').click(); });
    expect(buttons('Copy privacy notice')).toHaveLength(0);
    expect(form.textContent).toContain('Before reading the first DM image');
  });

  it('dismisses the manifest on tab changes without reopening it or losing the connection draft', async () => {
    await click('Edit');
    await input(host.querySelector<HTMLInputElement>('input[placeholder=Researcher]')!, 'Renamed');
    await toggleGroup('Manage credentials');
    await click('Generate manifest');
    expect(host.querySelector('[role=dialog] .im-manifest')).not.toBeNull();
    await renderIM('im/scheduled');
    expect(host.querySelector('[role=dialog]')).toBeNull();
    await renderIM('im');
    expect(host.querySelector('[role=dialog]')).toBeNull();
    expect(host.querySelector<HTMLInputElement>('input[placeholder=Researcher]')!.value).toBe('Renamed');
    expect(buttons('Generate manifest')).toHaveLength(1);
    expect(requests.filter(r => r.path === '/im/manifest')).toHaveLength(1);
  });

  it('only sends app details and optional scopes for a manifest, preserves secret masks and grants MCP explicitly', async () => {
    await click('Edit');
    expect(host.querySelectorAll('input[type=password]')).toHaveLength(0);
    await toggleGroup('Installation details');
    expect(host.textContent).toContain('Workspace ID');
    expect(host.textContent).not.toContain('********');
    await toggleGroup('Manage credentials');
    expect(host.querySelectorAll('input[type=password]')).toHaveLength(2);
    await click('Generate manifest');
    expect(requests.find(r => r.path === '/im/manifest')?.body).toEqual({ name: 'Scout', description: 'Researcher', file_replies: false, image_reading: false });
    await click('Close');
    await expand('Shared MCP servers');
    expect(host.textContent).toContain('Shared server');
    expect(host.textContent).not.toContain('My documents');
    expect(host.textContent).not.toContain('Unused server');
    const checkbox = checkboxFor('Shared server');
    expect(checkbox.checked).toBe(false);
    await act(async () => { checkbox.click(); });
    await click('Save changes');
    expect(requests.find(r => r.method === 'PUT')?.body).toMatchObject({
      app_token: '********', bot_token: '********', mcp_servers: ['team'], access: 'listed', members: [],
    });
  });

  it('previews the server IM policy separately from the MCP read-only hint', async () => {
    await click('Edit');
    await expand('Shared MCP servers');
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
    await toggleGroup('Manage credentials');
    await click('Generate manifest');
    expect(host.querySelector('.im-manifest')).not.toBeNull();
    await click('Close');
    await act(async () => { checkboxFor('Send long replies as files').click(); });
    expect(host.querySelector('.im-manifest')).toBeNull();
    expect(host.textContent).toContain('reinstall the app');
    await click('Generate manifest');
    expect(requests.filter(r => r.path === '/im/manifest')[1]?.body).toEqual({ name: 'Scout', description: 'Researcher', file_replies: true, image_reading: false });
    await click('Close');
    await click('Save changes');
    const saved = requests.find(r => r.method === 'PUT')?.body;
    expect(saved).toMatchObject({ file_replies: true });
    expect(saved).not.toHaveProperty('can_upload');
  });

  it('only displays a granted file scope for the same credentials', async () => {
    canUpload = true;
    acceptsImages = true;
    images = { image_reading: true, vision_verified: true, can_read_files: true };
    await act(async () => { invalidate('agents'); });
    await click('Edit');
    await toggleGroup('Files and images');
    await act(async () => { checkboxFor('Send long replies as files').click(); });
    expect(host.textContent).toContain('Granted');
    expect(host.textContent).toContain('Credentials verified');
    await toggleGroup('Manage credentials');
    await input(host.querySelector<HTMLInputElement>('input[type=password]')!, 'updated');
    connection.uncertain = 1;
    await act(async () => { invalidate('im:accounts'); });
    expect(host.textContent).toContain('1 delivery to review');
    expect(host.textContent).toContain('Verify on save');
    expect(host.textContent).not.toContain('Credentials verified');
    expect(host.querySelector<HTMLInputElement>('input[type=password]')!.value).toBe('updated');
    expect(host.textContent).not.toContain('Granted');
    expect(host.textContent).toContain('Not checked');
    expect(host.textContent).not.toContain('reinstall the app');
  });

  it('can generate a read-only Slack file manifest before Vision is available, without saving the feature', async () => {
    images = { can_read_files: false };
    await click('Edit');
    await toggleGroup('Manage credentials');
    await click('Generate manifest');
    await click('Close');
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
    expect(group('Files and images').open).toBe(true);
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
    await toggleGroup('Manage credentials');
    await input(host.querySelector<HTMLInputElement>('input[type=password]')!, 'replacement');
    await toggleGroup('Manage credentials');
    expect(host.textContent).toContain('Credentials changed');
    expect(host.querySelector('.im-form input[type=password]')).toBeNull();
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

  it('creates a disabled draft by revision without sending any credentials or grants', async () => {
    await click('Add connection');
    const panel = host.querySelector('.im-form')!;
    expect(panel.textContent).toContain('Unique among your connections');
    const name = panel.querySelector<HTMLInputElement>('input[placeholder=Researcher]')!;
    expect(name.value).toBe(definition.name);
    expect(checkboxFor('Enable connection').checked).toBe(false);
    expect(host.querySelector<HTMLInputElement>('input[aria-label="Member IDs"]')?.value).toBe('');
    await expand('Shared MCP servers');
    expect(checkboxFor('Shared server').checked).toBe(false);
    await input(name, ' SCOUT ');
    expect(buttons('Create connection')[0].disabled).toBe(true);
    expect(panel.textContent).toContain('already have a connection');
    await input(name, '🌲'.repeat(36));
    expect(buttons('Create connection')[0].disabled).toBe(true);
    await input(name, ' Draft ');
    await click('Create connection');
    expect(requests.find(r => r.path === '/im/accounts' && r.method === 'POST')?.body).toEqual({
      name: 'Draft', definition_id: 'source', definition_revision: 'd.1',
    });
    expect(onTabChange).not.toHaveBeenCalled();
    expect(host.querySelector('.im-form')).toBeNull();
    expect(requests.some(r => r.method === 'PUT')).toBe(false);
  });

  it('keeps connection options in the editor until save and guards both exits', async () => {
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
    expect(row.textContent).toContain('Awaiting approval');
    expect(row.textContent).toContain('DM with U7');
    expect(row.textContent).toContain('notification timestamp');
    await expandRecord(0);
    expect(row.textContent).not.toMatch(/Scheduled post|Slack thread/);
    await click('Open request');
    expect(openSession).toHaveBeenCalledWith('request');
    const history = {
      place: { dm: true, channel_id: 'D1', user_id: 'U1' },
      runs: [{ id: 'r', source: 'slack', destination: 'thread', status: 'paused' }],
      deliveries: [{ id: 'notice', revision: 'notice.1', run_id: 'r', kind: 'approval_dm', dm: true, target_name: 'U7', status: 'posted', approval_status: 'approved' }],
    };
    await act(async () => { root.render(<IMSession detached={false} history={history} error={null} reload={async () => {}} />); });
    await click('Sources and deliveries');
    expect(host.textContent).toContain('DM with U1');
    expect(host.querySelector('.im-source-detail')?.textContent).toContain('Approval DM to U7');
    expect(host.querySelector('.im-source-detail')?.textContent).toContain('Approved');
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

  it('keeps receipt verification but removes retry for archived text deliveries', async () => {
    files = [{ status: 'unknown', stage: 'fallback', archived: true }];
    await click('Deliveries');
    const row = host.querySelector<HTMLElement>('.im-record')!;
    expect(row.textContent).toContain('Archived conversation');
    expect(row.textContent).toContain('Mark as posted');
    expect(row.textContent).toContain('Abandon');
    expect(row.textContent).not.toContain('Retry');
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
      path: '/im/accounts/a/deliveries/file-0', body: { action: 'posted', posted_ts: '123.456' },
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
      path: '/im/accounts/a/deliveries/m', body: { action: 'retry' },
    });
    await input(host.querySelector<HTMLInputElement>('input[aria-label="Slack message timestamp"]')!, '123.456');
    await click('Mark as posted');
    expect(requests.filter(r => r.method === 'POST')[1]?.body).toEqual({ action: 'posted', posted_ts: '123.456' });
    await click('Retry', 1);
    expect(requests.filter(r => r.method === 'POST')[2]).toMatchObject({
      path: '/im/accounts/a/deliveries/f', body: { action: 'retry' },
    });
    expect(confirm).toHaveBeenCalledTimes(2);
  });
});

describe('Scheduled Slack messages', () => {
  const show = () => renderIM('im/scheduled');
  it('shows a loading state and retries a failed first connection read on a Scheduled deep link', async () => {
    act(() => root.render(null));
    invalidate('im:accounts');
    let finish!: (response: Response) => void;
    const pending = new Promise<Response>(resolve => { finish = resolve; });
    vi.stubGlobal('fetch', (url: Request, opts: RequestInit) => url.url.endsWith('/im/accounts') ? pending : fetchMock(url, opts));
    await show();
    const active = () => host.querySelector('.hub-view:not([hidden])')?.textContent;
    expect(active()).toContain('Loading…');
    expect(active()).not.toContain('No scheduled messages');
    await act(async () => { finish(Response.json({ error: { message: 'Offline' } }, { status: 503 })); });
    expect(active()).toContain('Could not load IM connections: Offline');
    expect(buttons('Retry')).toHaveLength(1);
    vi.stubGlobal('fetch', fetchMock);
    await click('Retry');
    expect(active()).toContain('Daily update');
    expect(active()).not.toMatch(/Offline|Foreign schedule/);
  });

  it('keeps a schedule draft when refreshing IM connections fails and retries in place', async () => {
    await show();
    await click('New schedule');
    const field = host.querySelector<HTMLInputElement>('input[placeholder="Morning update"]')!;
    await input(field, 'Local draft');
    vi.stubGlobal('fetch', (url: Request, opts: RequestInit) => url.url.endsWith('/im/accounts')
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
    expect(dialog.querySelector<HTMLInputElement>('input[type=datetime-local]')!.step).toBe('1');
    await select('Follow-up type', 'fixed');
    expect(dialog.textContent).toContain('sent as written');
    expect(dialog.textContent).not.toContain('Skip empty reports');
    await select('Follow-up type', 'dynamic');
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
    const warning = vi.spyOn(toast, 'warn').mockImplementation(() => {});
    await click('Retry request');
    expect(warning).toHaveBeenCalledWith('This follow-up has already changed. Check Scheduled for its current status.');
    const posts = requests.filter(r => r.method === 'POST');
    expect(posts).toHaveLength(2);
    expect(posts[0].body).toEqual({
      account_id: 'a', session_id: 'original', session_gen: 'gen1', name: 'Check CI', brief: 'Check the build',
      run_at: '2027-11-07T06:15:00.000Z', time_zone: 'America/New_York', enabled: true, silent: true,
      request_id: expect.stringMatching(/^[a-f0-9-]{36}$/),
    });
    expect(posts[1]).toEqual(posts[0]);
  });

  it('sends a fixed message with second precision and no silent mode', async () => {
    vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2027-11-01T12:00Z'));
    const history = {
      place: { account_id: 'a', channel_id: 'C1', name: 'team' },
      conversation: { session_id: 'original', session_gen: 'gen1', thread_ts: '1.100' },
    };
    await act(async () => {
      root.render(<IMSession detached={false} accounts={[mine]} history={history} error={null} reload={async () => {}} derived={false} />);
    });
    await click('Schedule follow-up');
    await act(async () => { checkboxFor('Skip empty reports').click(); });
    await select('Follow-up type', 'fixed');
    await input(host.querySelector<HTMLInputElement>('input[placeholder="Check CI status"]')!, 'Standup');
    const message = host.querySelector<HTMLInputElement>('input[placeholder^="Message to send"]')!;
    await input(message, 'x'.repeat(1801));
    await select('Time zone', 'UTC');
    await input(host.querySelector<HTMLInputElement>('input[type=datetime-local]')!, '2027-11-01T12:00:41');
    expect(buttons('Schedule')[0].disabled).toBe(true);
    await input(message, 'Join the standup');
    await click('Schedule');
    expect(requests.find(r => r.method === 'POST')?.body).toMatchObject({
      fixed_message: true, brief: 'Join the standup', silent: false, run_at: '2027-11-01T12:00:41.000Z',
    });
  });

  it('registers follow-up drafts as dialogs, guards Escape and forgets a discarded dialog when switching tabs', async () => {
    vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2027-11-01T12:00Z'));
    onceStatus = '';
    await act(async () => { invalidate('im:schedules'); });
    const registry = { set: vi.fn(), any: () => false };
    const render = (tab: IMTab) => act(async () => {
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

  it('retains the channel destination when editing a one-time Slack request', async () => {
    vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2027-11-01T12:00Z'));
    onceStatus = '';
    channelPost = true;
    await act(async () => { invalidate('im:schedules'); });
    await show();
    const schedule = host.querySelector('.im-schedule')!;
    expect(schedule.querySelector('.im-title button')!.textContent).not.toContain('Once');
    expect(schedule.querySelector('.im-title')!.textContent).toContain('Once');
    expect(schedule.querySelector('.list-clip.im-caption')!.textContent).toContain('New channel post');
    await click('Open request thread');
    expect(openSession).toHaveBeenCalledWith('original');
    await click('Edit follow-up');
    expect(host.textContent).toContain('Posts a new message to the channel.');
    await input(host.querySelector<HTMLInputElement>('input[placeholder="Check CI status"]')!, 'Channel CI');
    await click('Save changes');
    expect(requests.find(r => r.method === 'PUT')?.body).toMatchObject({ post_to_channel: true, session_id: 'original' });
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
    vi.stubGlobal('fetch', async (url: Request, opts: RequestInit) => {
      if (url.method === 'PUT') await pending;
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
      name: 'Updated CI', brief: 'Summarize', account_id: 'a', session_id: 'original', session_gen: 'gen1',
      run_at: '2027-11-07T06:15:00.000Z', time_zone: 'America/New_York', enabled: true, silent: false,
    });
    onceStatus = 'queued';
    await click('Refresh schedules');
    await click('Reschedule follow-up');
    expect(host.textContent).toContain('may start before you save');
    await input(host.querySelector<HTMLInputElement>('input[type=datetime-local]')!, '2027-11-02T12:00:43');
    await click('Save changes');
    expect(requests.filter(r => r.method === 'PUT')[1]?.body).toEqual({
      name: 'Check CI', brief: 'Summarize', account_id: 'a', session_id: 'original', session_gen: 'gen1',
      run_at: '2027-11-02T16:00:43.000Z', time_zone: 'America/New_York', enabled: true, silent: false,
    });
    await click('Cancel follow-up');
    expect(requests.find(r => r.method === 'DELETE')?.path).toBe('/triggers/im/once');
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
    expect(host.textContent).toContain('Reschedule from the original thread');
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
    await click('Refresh agents');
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
    expect(rows()).toEqual(['Daily update', 'Notes']);
    expect(host.textContent).toContain('Mondays at 09:00');
    expect(host.textContent).toContain('Failed');
    await resize(639);
    expect(host.querySelector('table[aria-labelledby="im-schedules-title"]')).toBeNull();
    expect(host.querySelector('ul[aria-labelledby="im-schedules-title"]')?.textContent).toContain('Mondays at 09:00');
    expect(host.querySelector('.im-schedule-meta .im-timing.inline-meta-gap time')).not.toBeNull();
    expect(rows()).toEqual(['Daily update', 'Notes']);
    await filter('connection', 'second');
    expect(rows()).toEqual(['Notes']);
    await filter('status', 'enabled');
    expect(rows()).toEqual([]);
    await filter('connection', '');
    expect(rows()).toEqual(['Daily update']);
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

  it('reflects a resume in Server settings without losing a draft on the other IM tab', async () => {
    paused = true;
    await click('Refresh agents');
    await click('Edit');
    await input(host.querySelector<HTMLInputElement>('input[placeholder=Researcher]')!, 'Unsaved');
    await show();
    const view = host.querySelector('.hub-view:not([hidden])')!;
    expect(view.textContent).toContain('Manage in Settings');
    expect(view.textContent).not.toMatch(/Private name|Foreign schedule/);
    await act(async () => { root.render(<>{hub('im/scheduled')}<SettingsPanel /></>); });
    const toggle = host.querySelector<HTMLButtonElement>('[role=switch]')!;
    expect(toggle.getAttribute('aria-checked')).toBe('true');
    await act(async () => { toggle.click(); });
    expect(requests.find(r => r.method === 'PUT')).toMatchObject({ path: '/settings/im_pause_proactive', body: { value: 'false' } });
    expect(host.textContent).not.toContain('Manage in Settings');
    await renderIM('im');
    expect(host.querySelector<HTMLInputElement>('input[placeholder=Researcher]')!.value).toBe('Unsaved');
    expect(confirm).not.toHaveBeenCalled();
  });

  it('creates a DM schedule with no channel, relay permission or server fields and an absolute deadline', async () => {
    await show();
    await click('New schedule');
    expect(host.textContent).toContain('All channel members can see the post.');
    expect(host.textContent).not.toContain('Active runs keep their destination.');
    const fill = (placeholder: string, text: string) => input(host.querySelector<HTMLInputElement>('input[placeholder="' + placeholder + '"]')!, text);
    await fill('Morning update', 'Morning news');
    await fill('C123', 'C1');
    await act(async () => { checkboxFor('Allow scheduled relays').click(); });
    await click('Direct message');
    expect(host.textContent).not.toContain('Allow scheduled relays');
    expect(host.textContent).toContain('Saving opens a Slack DM with an allowed member.');
    expect(host.textContent).not.toContain('All channel members can see the post.');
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
    expect(host.textContent).toContain('Active runs keep their destination.');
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
    expect(requests.find(r => r.method === 'PUT')?.body).toMatchObject({ enabled: false });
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
    expect(update?.body).toMatchObject({ name: 'Updated brief', schedule: '@daily', channel_id: 'C1', account_id: 'a' });
    expect(update?.body).not.toHaveProperty('target_name');
    expect(update?.body).not.toHaveProperty('id');
    confirm.mockResolvedValueOnce(false);
    await click('Delete');
    expect(requests.some(r => r.method === 'DELETE')).toBe(false);
    await click('Delete');
    expect(requests.find(r => r.method === 'DELETE')?.path).toBe('/triggers/im/sch');
  });

  it('pages in both directions by execution UUID, excludes the lookahead and resets on a manual run', async () => {
    const link = (rel: string) => host.querySelector<HTMLAnchorElement>(`nav[aria-label="Scheduled run pages"] a[rel=${rel}][href]`);
    const move = (rel: string) => act(async () => { link(rel)!.click(); });
    longHistory = true;
    await show();
    await click('Daily update');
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
    await click('Daily update');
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
    expect(requests.filter(r => r.path === '/im/sessions/posted?run_ids=done')).toHaveLength(1);
  });

  it('does not let a delayed Run now replace an editor opened while it was pending', async () => {
    await show();
    let finish!: () => void;
    fireDelay = new Promise<void>(resolve => { finish = resolve; });
    await click('Run now');
    await resize(320);
    expect(buttons('Actions for Daily update')[0].disabled).toBe(true);
    await click('New schedule');
    await act(async () => { finish(); });
    expect(host.querySelector('.im-form')).not.toBeNull();
    await click('Cancel');
    expect(buttons('Daily update')).toHaveLength(1);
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
    expect(fires[0].body).toEqual({ request_id: expect.stringMatching(/^[\da-f]{8}-[\da-f]{4}-4[\da-f]{3}-[89ab][\da-f]{3}-[\da-f]{12}$/) });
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
    expect(requests.find(r => r.path === '/im/accounts/a/deliveries/m')?.body).toEqual({ action: 'abandon' });
    await click('Back to schedules');
    await click('Run now');
    expect(requests.filter(r => r.path === '/triggers/im/sch/fire')[2].body).not.toEqual(fires[0].body);
  });
});

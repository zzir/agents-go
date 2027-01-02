// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, type ComponentProps, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { ReadOnlyContext } from '@/lib/access';
import { api } from '@/lib/api';
import { invalidate } from '@/lib/apiCache';
import { UnsavedContext } from '@/lib/unsaved';
import { SettingsPanel } from './SettingsPanel';

const confirm = vi.hoisted(() => vi.fn(async (_options: unknown) => true));
vi.mock('@primer/react', async () => {
  const Box = ({ children, className }: ComponentProps<'div'>) => <div className={className}>{children}</div>;
  return {
    ...(await import('@/components/splitButtonTestStub')).splitButtonStub,
    PageHeader: Object.assign(Box, { TitleArea: Box, Title: 'h2', Description: Box }),
    FormControl: Object.assign(Box, { Label: Box, Caption: Box }),
    Heading: ({ children }: { children?: ReactNode }) => <h3>{children}</h3>,
    Stack: Box, Flash: Box, Label: Box,
    Select: Object.assign(({ name, children, value, onChange }: ComponentProps<'select'>) =>
      <select name={name} value={value} onChange={onChange}>{children}</select>, { Option: 'option' }),
    Textarea: ({ value, onChange }: ComponentProps<'textarea'>) => <textarea value={value} onChange={onChange} />,
    TextInput: ({ type, value, onChange, block }: ComponentProps<'input'> & { block?: boolean }) =>
      <input type={type} value={value} onChange={onChange} data-block={block} />,
    ToggleSwitch: ({ onClick, checked, disabled }: ComponentProps<'button'> & { checked: boolean }) =>
      <button role="switch" aria-checked={checked} disabled={disabled} onClick={onClick} />,
    Checkbox: (p: ComponentProps<'input'>) => <input type="checkbox" {...p} />,
    useConfirm: () => confirm,
  };
});
vi.mock('@/lib/toast', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

const defs: Awaited<ReturnType<typeof api.settings.defs>> = [
  { group: 'prompt', key: 'system_prompt', kind: 'text', label: 'System prompt' },
  { group: 'tracing', key: 'trace_retention_days', kind: 'int', label: 'Retention', default: '30' },
  { group: 'tracing', key: 'trace_payload_retention_days', kind: 'int', label: 'Payload retention' },
  { group: 'tracing', key: 'trace_include_sensitive_data', kind: 'bool', label: 'Trace sensitive data', default: 'true' },
  { group: 'logging', key: 'log_sensitive_data', kind: 'bool', label: 'Log sensitive data', default: 'false' },
  { group: 'limits', key: 'approval_ttl_minutes', kind: 'int', label: 'Approval timeout', default: '1440' },
  { group: 'limits', key: 'max_tasks_per_session', kind: 'int', label: 'Background tasks', default: '6' },
  { group: 'limits', key: 'sandbox_idle_minutes', kind: 'int', label: 'Sandbox idle stop', default: '30' },
  { group: 'im', key: 'im_pause_proactive', kind: 'bool', default: 'false', label: 'Pause automatic Slack replies and schedules' },
  { group: 'im', key: 'im_relay_limit', kind: 'int', default: '6', max: 100, label: 'Slack relay limit' },
  { group: 'storage', key: 's3_bucket', kind: 'string', label: 'S3 bucket' },
  { group: 'storage', key: 's3_secret_access_key', kind: 'secret', label: 'S3 secret' },
  { group: 'storage', key: 's3_path_style', kind: 'bool', label: 'Path-style addressing', default: 'false' },
];
let host: HTMLElement;
let root: ReturnType<typeof createRoot>;
const edits = new Set<string>();
const registry = {
  set: (id: string, dirty: boolean) => { if (dirty) edits.add(id); else edits.delete(id); },
  any: () => edits.size > 0,
};
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  confirm.mockReset();
  invalidate(/.*/);
  vi.spyOn(api.settings, 'defs').mockResolvedValue(defs);
  vi.spyOn(api.settings, 'list').mockResolvedValue([]);
  vi.spyOn(api, 'server').mockResolvedValue({ version: 'v1', credentials_sealed: false, timezone: 'UTC' });
  vi.spyOn(api.attachments, 'config').mockResolvedValue({ downscale_px: 128, max_bytes: 1024, max_count: 2, enabled: true });
  vi.spyOn(api.attachments, 'storage').mockResolvedValue({ revision: 's.1', endpoint: '', region: 'auto', bucket: '', public_base_url: '', access_key_id: '', secret_access_key: '', path_style: false });
  host = document.createElement('div');
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});
const mount = (member: boolean) => act(async () => {
  root.render(<ReadOnlyContext value={member}><UnsavedContext value={registry}><SettingsPanel /></UnsavedContext></ReadOnlyContext>);
});
const sections = () => [...host.querySelectorAll('details')];
const click = (element: HTMLElement) => act(async () => element.click());

describe('Server settings', () => {
  it.each([false, true])('uses the same Server settings title for admins and members (member %s)', async member => {
    await mount(member);
    expect(host.querySelector('h2')?.textContent).toBe('Server settings');
  });

  it('uses block inputs throughout storage and keeps limits numeric and instructions multiline', async () => {
    vi.mocked(api.settings.defs).mockResolvedValue([
      ...defs,
      { group: 'storage', key: 's3_endpoint', kind: 'string', label: 'Endpoint' },
      { group: 'storage', key: 's3_public_base_url', kind: 'string', label: 'Public base URL' },
    ]);
    await mount(false);
    const [instructions, privacy, limits, , storage] = sections();
    expect(instructions.querySelector('textarea')).not.toBeNull();
    expect(privacy.querySelectorAll('input[type="number"]')).toHaveLength(2);
    expect(limits.querySelectorAll('input[type="number"]')).toHaveLength(3);
    expect(storage.querySelectorAll('input[data-block="true"]')).toHaveLength(4);
  });

  it('separates trace retention from payload cleanup and keeps short limits in one wrapping group', async () => {
    vi.mocked(api.settings.list).mockResolvedValue([{ revision: 'key.1', key: 'trace_payload_retention_days', value: '1' }]);
    await mount(false);
    const [, privacy, limits] = sections();
    expect(Array.from(privacy.querySelectorAll('summary .inline-meta-stack > *'), el => el.textContent)).toEqual([
      'New traces include prompts, replies and tool arguments', 'Keep traces for 30 days', 'Clear payloads after 1 idle day',
    ]);
    expect(Array.from(limits.querySelectorAll('.settings-group-summary > *'), el => el.textContent)).toEqual([
      'Approval timeout 24 hr', '6 tasks per session', 'Idle stop after 30 min',
    ]);
  });

  it('shows members the policies in force and the upload capability without storage keys or disabled forms', async () => {
    vi.mocked(api.settings.list).mockResolvedValue([
      { revision: 'key.1', key: 'system_prompt', value: 'Shared prompt text' },
      { revision: 'key.1', key: 'trace_retention_days', value: '0' },
      { revision: 'key.1', key: 'log_sensitive_data', value: 'true' },
      { revision: 'key.1', key: 'sandbox_idle_minutes', value: '0' },
      { revision: 'key.1', key: 'im_pause_proactive', value: 'true' },
      { revision: 'key.1', key: 'im_relay_limit', value: '0' },
      { revision: 'key.1', key: 's3_bucket', value: 'private-bucket' },
    ]);
    await mount(true);
    expect(sections()).toHaveLength(5);
    expect(sections().every(s => !s.open)).toBe(true);
    const summaries = sections().map(s => s.querySelector('summary')!.textContent);
    expect(summaries[1]).toMatch(/prompts, replies and tool arguments.*Kept indefinitely.*Sensitive debug logs on/);
    expect(summaries[2]).toMatch(/24 hr.*6 tasks.*Idle stop off/);
    expect(summaries[3]).toMatch(/IM.*Paused.*Relays off/);
    const im = sections()[3].querySelector('.server-policies')!;
    expect(im.textContent).toMatch(/Pause automatic Slack replies and schedulesOn.*Slack relay limitRelays off/);
    expect(summaries[4]).toContain('Available to agents that accept images');
    expect(host.textContent).toMatch(/Admins manage.*Shared prompt text.*Same as traces/);
    expect(host.textContent).not.toMatch(/S3|private-bucket|Appearance/);
    expect(host.querySelector('button, input, textarea, fieldset')).toBeNull();
    expect(host.textContent).toContain('unsealed');
    const info = host.querySelector('dl.server-info')!;
    expect([...info.querySelectorAll('dt')].map(el => el.textContent)).toEqual(['Version', 'Timezone', 'Credentials at rest']);
    expect([...info.querySelectorAll('dd')].map(el => el.textContent)).toEqual(['v1', 'UTC', 'Unsealed']);
  });

  it.each(['#/im', '#/im/scheduled'])('opens just IM from %s and keeps relay drafts when collapsed', async view => {
    const save = vi.spyOn(api.settings, 'create').mockImplementation(async (key, value) => ({ key, value, revision: 's.1' }));
    const original = location.href;
    try {
      history.replaceState(null, '', view + '?settings=general');
      await mount(false);
    } finally {
      history.replaceState(null, '', original);
    }
    const im = sections()[3];
    expect(sections().filter(s => s.open)).toEqual([im]);
    const summary = im.querySelector('summary')!;
    expect(summary.textContent).toMatch(/IM.*Active.*6 relays/);
    const relay = im.querySelector<HTMLInputElement>('input[type=number]')!;
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(relay, '0');
      relay.dispatchEvent(new Event('input', { bubbles: true }));
    });
    await click(summary);
    expect(im.open).toBe(false);
    expect(registry.any()).toBe(true);
    await mount(false);
    expect(im.open).toBe(false);
    await click(summary);
    expect(relay.value).toBe('0');
    expect(summary.textContent).toContain('6 relays');
    vi.mocked(api.settings.list).mockResolvedValue([{ revision: 'key.1', key: 'im_relay_limit', value: '0' }]);
    await click(im.querySelector('[aria-label="Save Slack relay limit"]')!);
    expect(save).toHaveBeenCalledWith('im_relay_limit', '0');
    expect(summary.textContent).toContain('Relays off');
    expect(registry.any()).toBe(false);
  });

  it('confirms a site-wide pause and reflects only the saved state in the switch and summary', async () => {
    const save = vi.spyOn(api.settings, 'create').mockImplementation(async (key, value) => ({ key, value, revision: 's.1' }));
    await mount(false);
    const im = sections()[3];
    const summary = im.querySelector('summary')!;
    await click(summary);
    const toggle = im.querySelector<HTMLButtonElement>('[role=switch]')!;
    confirm.mockResolvedValueOnce(false);
    await click(toggle);
    expect(confirm).toHaveBeenCalledWith(expect.objectContaining({
      title: expect.stringContaining('all Slack bots'),
      content: expect.stringMatching(/follow-ups.*unsent messages.*Mentions and DMs still work/),
      confirmButtonType: 'danger',
    }));
    expect(save).not.toHaveBeenCalled();
    expect(toggle.getAttribute('aria-checked')).toBe('false');
    expect(summary.textContent).toContain('Active');
    save.mockRejectedValueOnce(new Error('Unavailable'));
    await click(toggle);
    expect(toggle.getAttribute('aria-checked')).toBe('false');
    expect(summary.textContent).toContain('Active');
    vi.mocked(api.settings.list).mockResolvedValue([{ revision: 'key.1', key: 'im_pause_proactive', value: 'true' }]);
    await click(toggle);
    expect(save).toHaveBeenLastCalledWith('im_pause_proactive', 'true');
    expect(im.querySelector('[role=switch]')?.getAttribute('aria-checked')).toBe('true');
    expect(summary.textContent).toContain('Paused');
    expect(im.open).toBe(true);
  });

  it('keeps a distinct Save action in the numeric row and applies switches immediately', async () => {
    const save = vi.spyOn(api.settings, 'create').mockImplementation(async (key, value) => ({ key, value, revision: 's.1' }));
    await mount(false);
    const privacy = sections()[1];
    await click(privacy.querySelector('summary')!);
    const row = privacy.querySelector('.server-fields .server-setting-number')!;
    const input = row.querySelector('input')!;
    expect(row.querySelector('button')).toBeNull();
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, '21');
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });
    expect(save).not.toHaveBeenCalled();
    expect(registry.any()).toBe(true);
    await click(privacy.querySelector('[role=switch]')!);
    expect(confirm).not.toHaveBeenCalled();
    expect(save).toHaveBeenCalledWith('trace_include_sensitive_data', 'false');
    expect(input.value).toBe('21');
    vi.mocked(api.settings.list).mockResolvedValue([{ revision: 'key.1', key: 'trace_retention_days', value: '21' }]);
    await click(row.querySelector('[aria-label="Save Retention"]')!);
    expect(save).toHaveBeenLastCalledWith('trace_retention_days', '21');
    expect(privacy.querySelector('.server-fields .server-setting-number button')).toBeNull();
    expect(registry.any()).toBe(false);
    expect(privacy.querySelector('summary')!.textContent).toContain('21 days');
  });

  it.each(['trace_include_sensitive_data', 'log_sensitive_data'])('confirms enabling %s and keeps the old value on cancellation or failure', async key => {
    const save = vi.spyOn(api.settings, 'set').mockRejectedValue(new Error('Unavailable'));
    vi.mocked(api.settings.list).mockResolvedValue([{ revision: 'key.1', key, value: 'false' }]);
    await mount(false);
    const privacy = sections()[1];
    await click(privacy.querySelector('summary')!);
    const control = privacy.querySelectorAll<HTMLButtonElement>('[role=switch]')[key === 'log_sensitive_data' ? 1 : 0];
    confirm.mockResolvedValueOnce(false);
    await click(control);
    expect(confirm).toHaveBeenCalledWith(expect.objectContaining({ content: expect.stringContaining('all users') }));
    expect(save).not.toHaveBeenCalled();
    expect(control.getAttribute('aria-checked')).toBe('false');
    await click(control);
    expect(save).toHaveBeenCalledWith(key, 'true', expect.objectContaining({ revision: 'key.1' }));
    expect(control.getAttribute('aria-checked')).toBe('false');
    expect(control.disabled).toBe(false);
    expect(registry.any()).toBe(false);
  });

  it('keeps unrecognized keys visible but restricts deletion to admins', async () => {
    vi.mocked(api.settings.list).mockResolvedValue([{ revision: 'key.1', key: 'old_key', value: '********', unknown: true }]);
    const remove = vi.spyOn(api.settings, 'delete').mockResolvedValue(undefined);
    await mount(true);
    expect(host.textContent).toContain('old_key');
    expect([...host.querySelectorAll('h3')].map(el => el.textContent)).toEqual(['Server information', 'Unrecognized']);
    const deleteButton = () => [...host.querySelectorAll('button')].find(b => b.textContent === 'Delete');
    expect(deleteButton()).toBeUndefined();
    await mount(false);
    await click(deleteButton()!);
    expect(remove).toHaveBeenCalledWith('old_key', expect.objectContaining({ revision: 'key.1' }));
  });

  it('keeps drafts registered when closed and updates the summary only on save', async () => {
    const save = vi.spyOn(api.settings, 'create').mockImplementation(async (key, value) => ({ key, value, revision: 's.1' }));
    await mount(false);
    const [instructions, privacy] = sections();
    const summary = instructions.querySelector('summary')!;
    expect(privacy.querySelector('summary')!.textContent).toContain('30 days');
    expect(privacy.querySelectorAll('[role=switch]')).toHaveLength(2);
    await click(summary);
    const text = instructions.querySelector('textarea')!;
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(text, 'Draft');
      text.dispatchEvent(new Event('input', { bubbles: true }));
    });
    await click(summary);
    expect(instructions.open).toBe(false);
    expect(registry.any()).toBe(true);
    expect(summary.textContent).toContain('No shared instructions');
    await click(summary);
    expect(instructions.querySelector('textarea')!.value).toBe('Draft');
    vi.mocked(api.settings.list).mockResolvedValue([{ revision: 'key.1', key: 'system_prompt', value: 'Draft' }]);
    await click(instructions.querySelector('button')!);
    expect(save).toHaveBeenCalledWith('system_prompt', 'Draft');
    expect(summary.textContent).toContain('Applied');
    expect(registry.any()).toBe(false);
  });

  it('distinguishes a failed upload status check from disabled uploads and lets members retry', async () => {
    vi.mocked(api.attachments.config).mockRejectedValueOnce(new Error('Offline'));
    await mount(true);
    const storage = sections()[4];
    const summary = storage.querySelector('summary')!;
    expect(summary.textContent).toContain('Status unavailable');
    await click(summary);
    expect(storage.textContent).toContain('Offline');
    await click(storage.querySelector('button')!);
    expect(summary.textContent).toContain('Available to agents that accept images');
    expect(storage.querySelector('input')).toBeNull();
  });

  it('tests and saves storage together and refreshes the upload status after clearing', async () => {
    vi.mocked(api.settings.list).mockResolvedValue([
      { revision: 'key.1', key: 's3_bucket', value: 'images' }, { revision: 'key.1', key: 's3_secret_access_key', value: '********' },
    ]);
    vi.mocked(api.attachments.storage).mockResolvedValue({ revision: 's.1', endpoint: '', region: 'auto', bucket: 'images', public_base_url: '', access_key_id: '', secret_access_key: '********', path_style: false });
    const test = vi.spyOn(api.attachments, 'storageTest').mockResolvedValue(undefined);
    const save = vi.spyOn(api.attachments, 'storageSave').mockResolvedValue({ downscale_px: 128, max_bytes: 1024, max_count: 2, enabled: true });
    await mount(false);
    const storage = sections()[4];
    await click(storage.querySelector('summary')!);
    const button = (text: string) => [...storage.querySelectorAll('button')].find(b => b.textContent === text)!;
    expect(button('Save').closest('[role=menu]')).toBeNull();
    expect(button('Test').closest('[role=menu]')).not.toBeNull();
    expect(button('Clear').closest('[role=menu]')).not.toBeNull();
    expect(button('Clear').dataset.variant).toBe('danger');
    expect(storage.querySelector('[role=switch]')).toBeNull();
    const pathStyle = storage.querySelector<HTMLInputElement>('input[type=checkbox]')!;
    await click(pathStyle);
    expect(registry.any()).toBe(true);
    await click(pathStyle);
    expect(registry.any()).toBe(false);
    await click(pathStyle);
    const payload = { endpoint: '', region: 'auto', access_key_id: '', public_base_url: '', bucket: 'images', secret_access_key: '********', path_style: true };
    await click(button('Test'));
    expect(test).toHaveBeenCalledWith(payload, { revision: 's.1' });
    expect(save).not.toHaveBeenCalled();
    await click(button('Save'));
    expect(save).toHaveBeenCalledWith({ ...payload, action: 'replace' }, { revision: 's.1' });
    vi.mocked(api.attachments.config).mockResolvedValue({ enabled: false, max_bytes: 0, max_count: 0, downscale_px: 0 });
    vi.mocked(api.settings.list).mockResolvedValue([]);
    await click(button('Clear'));
    expect(save).toHaveBeenLastCalledWith({ action: 'clear' }, { revision: 's.1' });
    expect(storage.querySelector('summary')!.textContent).toContain('Not configured');
  });

  it('disables both halves of the upload button while testing the bucket', async () => {
    let finish!: () => void;
    vi.spyOn(api.attachments, 'storageTest').mockReturnValue(new Promise(resolve => {
      finish = () => resolve(undefined);
    }));
    await mount(false);
    const storage = sections()[4];
    await click(storage.querySelector('summary')!);
    const button = (text: string) => [...storage.querySelectorAll('button')].find(b => b.textContent === text)!;
    const arrow = storage.querySelector<HTMLButtonElement>('[aria-label="More image upload actions"]')!;
    await click(button('Test'));
    expect(button('Testing…').disabled).toBe(true);
    expect(arrow.disabled).toBe(true);
    expect(button('Clear').disabled).toBe(true);
    await act(async () => finish());
    expect(button('Save').disabled).toBe(false);
    expect(arrow.disabled).toBe(false);
  });
});

it('offers global decision agents only for review and allows the current agent for titles', async () => {
  vi.mocked(api.settings.defs).mockResolvedValue([
    { group: 'system_agents', key: 'system_title_agent', label: 'Title', kind: 'string', default: 'current' },
    { group: 'system_agents', key: 'system_memory_agent', label: 'Curator', kind: 'string', default: 'off' },
    { group: 'system_agents', key: 'system_command_review_agent', label: 'Command reviewer', kind: 'string', default: 'off' },
    { group: 'system_agents', key: 'system_guardrail_agent', label: 'Guardrail reviewer', kind: 'string', default: 'off' },
  ]);
  vi.spyOn(api.agents, 'list').mockResolvedValue([
    { revision: 'agent.1', set_revision: 'set', skills: [], id: 'shared', name: 'Shared', model: 'model', scope: 'global', provider_id: 'p' },
    { revision: 'agent.1', set_revision: 'set', skills: [], id: 'mine', name: 'Private', model: 'model', scope: 'private', provider_id: 'p' },
    { revision: 'agent.1', set_revision: 'set', skills: [], id: 'review', name: 'Reviewer', model: 'judge', scope: 'global', provider_id: 'p', behavior: { purpose: 'decision' } },
  ]);
  await mount(false);
  const [title, curator, commands, guardrails] = host.querySelectorAll('select');
  expect(Array.from(title.options, o => o.value)).toEqual(['', 'off', 'current', 'shared']);
  expect(Array.from(curator.options, o => o.value)).toEqual(['', 'off', 'shared']);
  for (const field of [commands, guardrails]) {
    expect(Array.from(field.options, o => o.value)).toEqual(['', 'off', 'shared', 'review']);
    expect(field.options[3].textContent).toContain('Decision');
  }
  expect(host.querySelector<HTMLDetailsElement>('details details')!.open).toBe(false);
});

it('groups system roles, counts effective saved settings and routes empty setup to agents', async () => {
  vi.mocked(api.settings.defs).mockResolvedValue([
    { group: 'system_agents', key: 'system_command_review_agent', label: 'Command reviewer', kind: 'string', default: 'off' },
    { group: 'system_agents', key: 'system_title_agent', label: 'Title', kind: 'string', default: 'current' },
  ]);
  vi.spyOn(api.agents, 'list').mockResolvedValue([]);
  const save = vi.spyOn(api.settings, 'create').mockImplementation(async (key, value) => ({ key, value, revision: 's.1' }));
  await mount(false);
  const group = sections()[0];
  expect(group.open).toBe(false);
  expect(group.querySelector('summary')!.textContent).toContain('1 of 2 enabled');
  expect([...group.querySelectorAll('h3')].map(h => h.textContent)).toEqual(['Session management', 'Review']);
  expect(group.textContent).toContain('No global agents');
  expect(group.textContent).not.toContain('Run reviewer test');
  const title = group.querySelector<HTMLSelectElement>('[name=system_title_agent]')!;
  act(() => {
    title.value = 'off';
    title.dispatchEvent(new Event('change', { bubbles: true }));
  });
  expect(group.querySelector('summary')!.textContent).toContain('1 of 2 enabled');
  vi.mocked(api.settings.list).mockResolvedValue([{ revision: 'key.1', key: 'system_title_agent', value: 'off' }]);
  await click(group.querySelector('[aria-label="Save Title"]')!);
  expect(save).toHaveBeenCalledWith('system_title_agent', 'off');
  expect(group.querySelector('summary')!.textContent).toContain('0 of 2 enabled');
  const original = location.href;
  try {
    await click([...group.querySelectorAll('button')].find(b => b.textContent === 'Manage agents')!);
    expect(location.hash).toContain('settings=agents');
  } finally {
    history.replaceState(null, '', original);
  }
});

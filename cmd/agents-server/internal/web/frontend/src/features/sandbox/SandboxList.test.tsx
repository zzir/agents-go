// @vitest-environment jsdom
import { act, type ComponentProps, type ReactNode } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ReadOnlyContext } from '@/lib/access';
import { api } from '@/lib/api';
import { toast } from '@/lib/toast';
import { SandboxPanel } from './SandboxPanel';

vi.mock('@primer/react', async () => {
  const Box = ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  return {
    ...(await import('@/components/splitButtonTestStub')).splitButtonStub,
    PageHeader: Object.assign(Box, { Title: Box, TitleArea: Box, Actions: Box, Description: Box }),
    Stack: Box, Label: 'span', Link: 'button', useConfirm: () => async () => true,
    TextInput: ({ value, onChange }: ComponentProps<'input'>) => <input value={value} onChange={onChange} />,
  };
});
vi.mock('@primer/react/experimental', () => ({
  Blankslate: Object.assign(({ children }: { children: ReactNode }) => <div>{children}</div>, { Visual: 'span', Heading: 'h3', Description: 'span' }),
}));
const selected = vi.hoisted(() => ({ row: null as object | null }));
vi.mock('@/lib/hooks', () => ({
  useApi: () => ({ data: [] }),
  useCrud: () => ({ editing: selected.row, cancel: vi.fn(), items: [
    { id: '1', name: 'Local', type: 'docker', config: { image: 'node:22' } },
    { id: '2', name: 'Build', type: 'docker', config: {
      image: 'registry.example/build:latest', host: 'ssh://dev@box', runtime: 'runsc',
      network: 'bridge', ssh_insecure_host_key: true, ssh_password: 'hidden-password',
    } },
    { id: '3', name: 'Cloud', type: 'e2b', config: { template_id: 'base', api_key: 'hidden-key' } },
    { id: '4', name: 'Custom', type: 'e2b', config: {
      template_id: 'custom', api_url: 'https://api.example', auto_pause: false, allow_internet: true,
    } },
  ] }),
}));

let host: HTMLElement;
let root: Root;
beforeEach(() => {
  selected.row = null;
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  host = document.createElement('div');
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

function list(readOnly = false) {
  act(() => root.render(<ReadOnlyContext value={readOnly}><SandboxPanel /></ReadOnlyContext>));
  return host.querySelector('ul[aria-label="Sandboxes"]')!;
}

describe('Sandbox list', () => {
  it.each([
    { type: 'docker', config: { host: 'ssh://dev@box', ssh_password: 'hidden-password', ssh_insecure_host_key: true } },
    { type: 'e2b', config: { api_key: 'hidden-key', headers: { Authorization: 'hidden-header' } } },
  ])('keeps credentials masked in read-only $type details', sandbox => {
    selected.row = { id: 'shared', name: 'Build', ...sandbox };
    list(true);
    expect(host.querySelector('dl')?.textContent).toContain('Build');
    expect(host.textContent).toContain('********');
    expect(host.innerHTML).not.toContain('hidden-');
    expect(host.querySelector('input, textarea, select, [role=switch]')).toBeNull();
    if (sandbox.type === 'docker') expect(host.textContent).toContain('Host key verificationDisabled');
  });

  it('keeps the image or template on its own line, separate from wrapping policy and host warnings', () => {
    const rows = list();
    const [local, remote, cloud, custom] = rows.querySelectorAll('li');
    const details = (row: Element) => [...row.querySelectorAll('.sandbox-facts > *')].map(el => el.textContent);
    for (const row of [local, remote, cloud, custom]) {
      expect(row.querySelector('.resource-row-sub .sandbox-source code .list-clip')).not.toBeNull();
      expect(row.querySelector('.resource-row-meta code')).toBeNull();
      expect(row.querySelector('.resource-row-meta .sandbox-facts')).not.toBeNull();
    }
    expect(local.textContent).toContain('Local Docker');
    expect(local.querySelector('code')?.textContent).toBe('node:22');
    expect(details(local)).toEqual(['No network']);
    expect(remote.textContent).toContain('Remote Docker');
    expect(remote.querySelector('code')?.textContent).toBe('registry.example/build:latest');
    expect(remote.querySelector('.sandbox-warning')?.textContent).toBe('Host key verification disabled');
    expect(remote.querySelector('.sandbox-endpoint .list-clip')?.textContent).toBe('dev@box');
    expect(details(remote)).toEqual(['dev@box', 'Runtime runsc', 'Network bridge', 'Host key verification disabled']);
    expect(cloud.querySelector('code')?.textContent).toBe('base');
    expect(details(cloud)).toEqual(['api.e2b.app', 'Pause on expiry', 'No internet']);
    expect(details(custom)).toEqual(['https://api.example', 'Delete on expiry', 'Internet enabled']);
    expect(rows.innerHTML).not.toContain('hidden-');
  });

  it('searches the runtime and endpoint case-insensitively without matching credentials', () => {
    list(true);
    const input = host.querySelector('input')!;
    const search = (text: string) => {
      act(() => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, text);
        input.dispatchEvent(new Event('input', { bubbles: true }));
      });
      return [...host.querySelectorAll('.resource-row-title')].map(el => el.textContent);
    };
    expect(search('RUNSC')).toEqual(['Build']);
    expect(search('Host key verification disabled')).toEqual(['Build']);
    expect(search('No network')).toEqual(['Local']);
    expect(search('Internet enabled')).toEqual(['Custom']);
    expect(search('api.example')).toEqual(['Custom']);
    expect(search('hidden-')).toEqual([]);
    expect(host.textContent).toContain('No matching sandboxes');
    expect(search('')).toHaveLength(4);
  });

  it('offers Test sandbox and Duplicate only in the admin menu and keeps View for members', () => {
    const admin = list().querySelector('li')!;
    const items = [...admin.querySelectorAll('[role="menu"] [role="menuitem"]')].map(el => el.textContent);
    expect(items).toEqual(expect.arrayContaining(['Test sandbox', 'Edit', 'Duplicate']));
    expect(admin.querySelector('[aria-label="Test Local"]')).toBeNull();
    expect(host.textContent).toContain('New sandbox');
    const member = list(true).querySelector('li')!;
    expect(member.querySelector('[role="menu"]')?.textContent).toBe('View');
    expect(host.textContent).not.toContain('New sandbox');
  });

  it('tracks each running test after menu selection and allows a retry on failure', async () => {
    let finish!: (value: unknown) => void;
    const test = vi.spyOn(api.sandboxes, 'test')
      .mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }))
      .mockResolvedValueOnce({ ok: false, detail: 'unreachable' });
    const success = vi.spyOn(toast, 'success').mockImplementation(() => {});
    const error = vi.spyOn(toast, 'error').mockImplementation(() => {});
    const [local, build] = list().querySelectorAll('li');
    const action = (row: Element) => [...row.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')]
      .find(item => item.textContent === 'Test sandbox')!;
    act(() => action(local).click());
    expect(local.querySelector('[role="status"]')?.textContent).toBe('Testing Local…');
    expect(action(local).disabled).toBe(true);
    act(() => action(local).click());
    expect(test).toHaveBeenCalledExactlyOnceWith('1');
    await act(async () => action(build).click());
    expect(test).toHaveBeenLastCalledWith('2');
    expect(error).toHaveBeenCalledWith('Sandbox "Build" failed: unreachable');
    expect(action(build).disabled).toBe(false);
    expect(action(local).disabled).toBe(true);
    await act(async () => finish({ ok: true }));
    expect(success).toHaveBeenCalledWith('Sandbox "Local" is working');
    expect(action(local).disabled).toBe(false);
    expect(local.querySelector('[role="status"]')?.textContent).toBe('');
  });
});

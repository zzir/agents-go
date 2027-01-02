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
    ...(await import('@/components/resourceCardTestStub')).cardPrimerStub,
    PageHeader: Object.assign(Box, { Title: Box, TitleArea: Box, TrailingVisual: Box, Actions: Box, Description: Box }),
    CounterLabel: ({ children }: { children: ReactNode }) => <span data-counter>{children}</span>,
    Stack: Box, Label: 'span', Link: 'button', useConfirm: () => async () => true,
    TextInput: ({ value, onChange }: ComponentProps<'input'>) => <input value={value} onChange={onChange} />,
  };
});
vi.mock('@primer/react/experimental', async () => ({
  Blankslate: Object.assign(({ children }: { children: ReactNode }) => <div>{children}</div>, { Visual: 'span', Heading: 'h3', Description: 'span' }),
  Card: (await import('@/components/resourceCardTestStub')).CardStub,
}));
const selected = vi.hoisted(() => ({ row: null as object | null, startEdit: vi.fn(), startAdd: vi.fn() }));
vi.mock('@/lib/hooks', () => ({
  useApi: () => ({ data: [] }),
  useCrud: () => ({ editing: selected.row, startEdit: selected.startEdit, startAdd: selected.startAdd, cancel: vi.fn(), items: [
    { id: '1', name: 'Local', type: 'docker', config: { image: 'node:22' } },
    { id: '2', name: 'Build', type: 'docker', config: {
      image: 'registry.example/build:latest', host: 'ssh://dev@box', runtime: 'runsc',
      network: 'bridge', ssh_insecure_host_key: true, ssh_password: 'hidden-password',
    } },
    { id: '3', name: 'Cloud', type: 'e2b', config: { template_id: 'base', api_key: 'hidden-key', headers: { Authorization: 'hidden-header' } } },
    { id: '4', name: 'Custom', type: 'e2b', config: {
      template_id: 'custom', api_url: 'https://api.example', auto_pause: false, allow_internet: true,
    } },
  ] }),
}));

let host: HTMLElement;
let root: Root;
beforeEach(() => {
  selected.row = null;
  selected.startEdit.mockClear();
  selected.startAdd.mockClear();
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
    expect(host.querySelector('[data-counter]')).toBeNull();
    expect(host.querySelector('dl')?.textContent).toContain('Build');
    expect(host.textContent).toContain('********');
    expect(host.innerHTML).not.toContain('hidden-');
    expect(host.querySelector('input, textarea, select, [role=switch]')).toBeNull();
    if (sandbox.type === 'docker') expect(host.textContent).toContain('Host key verificationDisabled');
  });

  it.each([false, true])('opens a sandbox from its name and leaves the card body inert when readOnly is %s', readOnly => {
    const card = list(readOnly).querySelectorAll('li')[1];
    const name = card.querySelector<HTMLButtonElement>('.resource-card-heading button')!;
    expect(name.textContent).toBe('Build');
    expect(name.dataset.fullCardHitArea).toBe('false');
    act(() => card.querySelector('code')!.click());
    act(() => card.querySelector<HTMLElement>('.sandbox-warning')!.click());
    expect(selected.startEdit).not.toHaveBeenCalled();
    act(() => name.click());
    expect(selected.startEdit).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: '2' }));
  });

  it('previews a clipped image without hiding the host warning, exposing credentials or opening the editor', () => {
    vi.spyOn(Element.prototype, 'clientWidth', 'get').mockReturnValue(120);
    vi.spyOn(Element.prototype, 'scrollWidth', 'get').mockReturnValue(300);
    const card = list().querySelectorAll('li')[1];
    const preview = () => document.querySelector('[role="dialog"][aria-label="Image"]');
    expect(preview()).toBeNull();
    act(() => card.querySelector<HTMLButtonElement>('.sandbox-source button')!.click());
    const dialog = preview()!;
    expect(dialog).not.toBeNull();
    expect(dialog.textContent).toContain('registry.example/build:latest');
    expect(card.querySelector('.resource-card-meta .sandbox-warning')?.textContent).toBe('Host key verification disabled');
    expect(dialog.innerHTML).not.toContain('hidden-');
    act(() => dialog.querySelector<HTMLButtonElement>('[aria-label="Close preview"]')!.click());
    expect(preview()).toBeNull();
    expect(selected.startEdit).not.toHaveBeenCalled();
  });

  it('keeps the image or template on its own line, separate from wrapping policy and host warnings', () => {
    const rows = list();
    const [local, remote, cloud, custom] = rows.querySelectorAll('li');
    const details = (row: Element) => [...row.querySelectorAll('.resource-card-meta > span')].map(el => el.textContent);
    for (const row of [local, remote, cloud, custom]) {
      expect(row.querySelector('p .sandbox-source code .list-clip')).not.toBeNull();
      expect(row.querySelector('.resource-card-meta code')).toBeNull();
    }
    expect(local.querySelector('.resource-card-heading')?.textContent).toContain('Local Docker');
    expect(local.querySelector('.sandbox-source')?.textContent).toContain('Image');
    expect(local.querySelector('code')?.textContent).toBe('node:22');
    expect(details(local)).toEqual(['No network']);
    expect(remote.querySelector('.resource-card-heading')?.textContent).toContain('Remote Docker');
    expect(remote.querySelector('code')?.textContent).toBe('registry.example/build:latest');
    expect(remote.querySelector('.sandbox-warning')?.textContent).toBe('Host key verification disabled');
    expect(remote.querySelector('.resource-card-meta .list-clip')?.textContent).toBe('dev@box');
    expect(details(remote)).toEqual(['dev@box', 'Runtime runsc', 'Network bridge', 'Host key verification disabled']);
    expect(cloud.querySelector('.resource-card-heading')?.textContent).toContain('E2B');
    expect(cloud.querySelector('.sandbox-source')?.textContent).toContain('Template');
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
      return [...host.querySelectorAll('.resource-card-heading button')].map(el => el.textContent);
    };
    expect(search('RUNSC')).toEqual(['Build']);
    expect(host.querySelector('[data-counter]')?.textContent).toBe('1');
    expect(search('Host key verification disabled')).toEqual(['Build']);
    expect(search('No network')).toEqual(['Local']);
    expect(search('Internet enabled')).toEqual(['Custom']);
    expect(search('api.example')).toEqual(['Custom']);
    expect(search('hidden-')).toEqual([]);
    expect(host.textContent).toContain('No matching sandboxes');
    expect(host.querySelector('[data-counter]')?.textContent).toBe('0');
    expect(search('')).toHaveLength(4);
    expect(host.querySelector('[data-counter]')?.textContent).toBe('4');
  });

  it('offers Test sandbox and Duplicate only in the admin menu and keeps View for members', () => {
    const admin = list().querySelector('li')!;
    const items = [...admin.querySelectorAll<HTMLButtonElement>('[role="menu"] [role="menuitem"]')];
    expect(items.map(el => el.textContent)).toEqual(['Test sandbox', 'Edit', 'Duplicate']);
    act(() => items.find(item => item.textContent === 'Duplicate')!.click());
    expect(selected.startAdd).toHaveBeenCalledOnce();
    expect(selected.startEdit).not.toHaveBeenCalled();
    expect(admin.querySelector('[aria-label="Test Local"]')).toBeNull();
    expect(host.textContent).toContain('New sandbox');
    const member = list(true).querySelector('li')!;
    expect(member.querySelector('[role="menu"]')?.textContent).toBe('View');
    expect(host.textContent).not.toContain('New sandbox');
    act(() => member.querySelector<HTMLButtonElement>('[role="menuitem"]')!.click());
    expect(selected.startEdit).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: '1' }));
  });

  it('tracks each running test after menu selection and allows a retry on failure', async () => {
    let finish!: (value: { ok: boolean }) => void;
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
    expect(test).toHaveBeenCalledExactlyOnceWith('1', expect.objectContaining({ id: '1' }));
    await act(async () => action(build).click());
    expect(test).toHaveBeenLastCalledWith('2', expect.objectContaining({ id: '2' }));
    expect(error).toHaveBeenCalledWith('Sandbox "Build" failed: unreachable');
    expect(action(build).disabled).toBe(false);
    expect(action(local).disabled).toBe(true);
    await act(async () => finish({ ok: true }));
    expect(success).toHaveBeenCalledWith('Sandbox "Local" is working');
    expect(action(local).disabled).toBe(false);
    expect(local.querySelector('[role="status"]')?.textContent).toBe('');
  });
});

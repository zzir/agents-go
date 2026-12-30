// @vitest-environment jsdom
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';
import { act, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';

// Primer ships CSS the node loader cannot import: the pieces the scaffold
// lays out are bare elements here.
vi.mock('@primer/react', async () => {
  const box = () => ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  const PageHeader = Object.assign(box(), { TitleArea: box(), Title: box(), Actions: box(), Description: box() });
  return {
    ...(await import('@/components/splitButtonTestStub')).splitButtonStub,
    PageHeader, Stack: box(), Label: box(),
    Flash: (p: Record<string, unknown>) => <div role="alert">{p.children as ReactNode}</div>,
    TextInput: ({ size = 'medium' }: { size?: string }) => <input data-size={size} />,
    useConfirm: () => async () => true,
  };
});
vi.mock('@primer/react/experimental', () => {
  const box = () => ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  const Blankslate = Object.assign(({ children }: { children?: ReactNode }) => <div data-blankslate>{children}</div>, { Heading: box(), Visual: box(), Description: box() });
  return { Blankslate, SkeletonText: () => <div /> };
});
import { CrudPanel } from './CrudPanel';
import { ReadOnlyContext } from '@/lib/access';

const g = globalThis as Record<string, unknown>;
let savedActEnv: unknown;
beforeAll(() => { savedActEnv = g.IS_REACT_ACT_ENVIRONMENT; g.IS_REACT_ACT_ENVIRONMENT = true; });
afterAll(() => { if (savedActEnv === undefined) delete g.IS_REACT_ACT_ENVIRONMENT; else g.IS_REACT_ACT_ENVIRONMENT = savedActEnv; });

type Props = Partial<Parameters<typeof CrudPanel>[0]>;

async function mount(props: Props, rows: ReactNode = null, readOnly = false) {
  const el = document.createElement('div');
  document.body.appendChild(el);
  const root = createRoot(el);
  await act(async () => root.render(
    <ReadOnlyContext value={readOnly}>
      <CrudPanel title="Agents" addLabel="New agent" onAdd={() => undefined} form={null} isEmpty empty="No agents yet." {...props}>{rows}</CrudPanel>
    </ReadOnlyContext>,
  ));
  return {
    toolbar: () => [...el.querySelectorAll<HTMLElement>('.list-toolbar input, .list-toolbar button[data-component]')],
    buttons: () => [...el.querySelectorAll('button')],
    alert: () => el.querySelector('[role="alert"]'),
    blankslate: () => el.querySelector('[data-blankslate]'),
    row: () => el.querySelector('[data-row]'),
    retry: () => [...el.querySelectorAll('button')].find(b => b.textContent === 'Retry'),
    unmount: () => act(async () => { root.unmount(); el.remove(); }),
  };
}

describe('CrudPanel header actions', () => {
  it('keeps the search field and both halves of New at the standard Primer size', async () => {
    const search = { value: '', placeholder: 'Search agents', onChange: vi.fn() };
    const p = await mount({ search, addMenu: <button>Import</button> });
    expect(p.toolbar().map(control => control.dataset.size)).toEqual(['medium', 'medium', 'medium']);
    await p.unmount();
  });

  it('keeps a single Add button without alternative actions', async () => {
    const onAdd = vi.fn();
    const p = await mount({ onAdd });
    expect(p.buttons().map(b => b.textContent)).toEqual(['New agent']);
    await act(async () => p.buttons()[0].click());
    expect(onAdd).toHaveBeenCalledTimes(1);
    await p.unmount();
  });

  it('keeps previous rows and disables refresh during a read', async () => {
    const search = { value: '', placeholder: 'Search agents', onChange: vi.fn() };
    const onRetry = vi.fn();
    const p = await mount({ onRetry, search, loading: true, isEmpty: false }, <li data-row />);
    const refresh = p.buttons().find(b => b.getAttribute('aria-label') === 'Refresh agents')!;
    expect(refresh.disabled).toBe(true);
    expect(p.row()).not.toBeNull();
    expect(p.blankslate()).toBeNull();
    await p.unmount();
  });

  it('clears an unmatched search without creating a resource', async () => {
    const search = { value: 'other', placeholder: 'Search agents', onChange: vi.fn() };
    const p = await mount({ search, emptyReason: 'search', empty: 'No matching agents' });
    act(() => p.blankslate()!.querySelector('button')!.click());
    expect(search.onChange).toHaveBeenCalledWith('');
    await p.unmount();
  });

  it('hides both add actions in read-only panels and open forms', async () => {
    const addMenu = <button>Import</button>;
    const list = await mount({ addMenu }, null, true);
    expect(list.buttons()).toHaveLength(0);
    await list.unmount();
    const editor = await mount({ addMenu, form: <input /> });
    expect(editor.buttons()).toHaveLength(0);
    await editor.unmount();
  });

  it('keeps Back direct and only adds a Delete menu with permission', async () => {
    const onCancel = vi.fn();
    const onDelete = vi.fn();
    const props = { form: <input />, onCancel };
    const view = await mount(props, null, true);
    expect(view.buttons().map(b => b.textContent)).toEqual(['Back']);
    expect(view.buttons()[0].closest('.settings-editor')?.querySelector('input:disabled')).not.toBeNull();
    await view.unmount();
    const admin = await mount({ ...props, onDelete }, null, true);
    const [back, arrow, remove] = admin.buttons();
    expect(arrow.getAttribute('aria-label')).toBe('More actions for Agents');
    expect(remove.closest('[role=menu]')).not.toBeNull();
    expect(remove.dataset.variant).toBe('danger');
    await act(async () => back.click());
    expect(onCancel).toHaveBeenCalledOnce();
    expect(onDelete).not.toHaveBeenCalled();
    await act(async () => remove.click());
    expect(onDelete).toHaveBeenCalledOnce();
    await admin.unmount();
  });
});

describe('CrudPanel load error', () => {
  it('says the read failed, offers Retry, and never shows the empty state', async () => {
    const onRetry = vi.fn();
    const p = await mount({ error: '502 bad gateway', onRetry });
    expect(p.alert()?.textContent).toBe('Could not load agents: 502 bad gatewayRetry');
    expect(p.blankslate()).toBeNull();
    await act(async () => { p.retry()!.click(); });
    expect(onRetry).toHaveBeenCalledTimes(1);
    await p.unmount();
  });

  it('keeps stale rows under the line', async () => {
    const p = await mount({ error: 'offline', isEmpty: false }, <li data-row />);
    expect(p.alert()).not.toBeNull();
    expect(p.row()).not.toBeNull();
    await p.unmount();
  });

  it('names the list by its noun when the title is not the plural', async () => {
    const p = await mount({ title: 'Memory', noun: 'memories', error: 'offline' });
    expect(p.alert()?.textContent).toContain('Could not load memories: offline');
    await p.unmount();
  });

  it('shows the empty state when the read succeeded with nothing', async () => {
    const p = await mount({});
    expect(p.alert()).toBeNull();
    expect(p.blankslate()?.textContent).toBe('No agents yet.');
    await p.unmount();
  });
});

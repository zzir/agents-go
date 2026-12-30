// @vitest-environment jsdom
import { describe, it, expect, beforeAll, afterAll, afterEach, vi } from 'vitest';
import { act, Children, cloneElement, createRef, isValidElement, useEffect, useState, type ReactElement, type ReactNode, type ComponentProps, type ElementType } from 'react';
import { createRoot } from 'react-dom/client';
import { createPortal } from 'react-dom';
import type { IMSessionSource } from '@/lib/im';

// Primer ships CSS the node loader cannot import; the list's pieces are plain
// elements here — a row is an <li> holding exactly what the row renders.
vi.mock('@primer/react/experimental', () => ({ SkeletonText: () => null }));
vi.mock('@primer/react', () => {
  const Item = ({ children, className, selected, onSelect }: { children?: ReactNode; className?: string; selected?: boolean; onSelect?: () => void }) =>
    selected === undefined ? <li className={className} onClick={onSelect}>{children}</li> : <button aria-pressed={selected} onClick={onSelect}>{children}</button>;
  const ActionList = ({ children }: { children?: ReactNode }) => <ul>{children}</ul>;
  ActionList.Item = Item;
  ActionList.Group = ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  ActionList.GroupHeading = ({ children }: { children?: ReactNode }) => <h3>{children}</h3>;
  ActionList.TrailingAction = ({ label, onClick, ref }: ComponentProps<'button'> & { label?: string }) =>
    <button type="button" ref={ref} aria-label={label} onClick={onClick} />;
  ActionList.LinkItem = ({ as: Trigger, className, children, active, ...props }: {
    as: ElementType; className: string; children: ReactNode; active: boolean;
  }) => {
    const trailing = (child: ReactNode) => isValidElement(child) && child.type === ActionList.TrailingAction;
    const content = Children.toArray(children);
    return <li className={className} data-active={active || undefined}>
      <Trigger {...props}
        onKeyPress={(e: KeyboardEvent) => { if (e.key === ' ') e.preventDefault(); }}>
        {content.filter(c => !trailing(c))}
      </Trigger>
      {content.filter(trailing)}
    </li>;
  };
  ActionList.LeadingVisual = ({ children }: { children?: ReactNode }) => <span>{children}</span>;
  ActionList.Divider = () => <hr />;
  const ActionMenu = ({ children, anchorRef, open }: { children?: ReactNode; anchorRef?: unknown; open?: boolean }) =>
    anchorRef ? open && createPortal(<div role="menu">{children}</div>, document.body) : <>{children}</>;
  ActionMenu.Button = (props: ComponentProps<'button'>) => <button {...props} />;
  ActionMenu.Overlay = ({ children }: { children?: ReactNode }) => <>{children}</>;
  const TextInput = ({ value, ref, onChange, onKeyDown, placeholder }: ComponentProps<'input'>) =>
    <input ref={ref} value={value} onChange={onChange} onKeyDown={onKeyDown} placeholder={placeholder} />;
  TextInput.Action = () => null;
  return {
    ActionList, ActionMenu, TextInput, Button: 'button',
    Tooltip: ({ text, children, ref, 'aria-label': label }: {
      text: string; children: ReactElement<ComponentProps<'button'>>; ref: ComponentProps<'button'>['ref']; 'aria-label'?: string;
    }) => <>{cloneElement(children, { ref })}{text && <span role="tooltip" aria-label={label}>{text}</span>}</>,
    Spinner: () => null,
    Dialog: () => null,
    FormControl: ({ children }: { children?: ReactNode }) => <div>{children}</div>,
    IconButton: ({ 'aria-label': label, onClick, ref }: ComponentProps<'button'>) =>
      <button type="button" ref={ref} aria-label={label} onClick={onClick} />,
    useConfirm: () => async () => false,
  };
});
vi.mock('@primer/octicons-react', () => Object.fromEntries(
  ['AlertIcon', 'ClockIcon', 'CommentDiscussionIcon', 'KebabHorizontalIcon', 'PencilIcon', 'PinIcon', 'PinSlashIcon', 'PlusIcon', 'RepoForkedIcon', 'SearchIcon', 'TrashIcon', 'WorkflowIcon', 'XCircleFillIcon']
    .map(n => [n, () => null]),
));
type ListOptions = { limit?: number; q?: string; origin?: string };
const { rows, listCalls } = vi.hoisted(() => ({
  rows: { value: [] as { id: string; name: string; pinned: boolean; status?: string; origin?: string; im_source?: IMSessionSource; first?: string }[] },
  listCalls: [] as ListOptions[],
}));
vi.mock('@/lib/api', () => ({ api: { sessions: { list: async (opts: ListOptions = {}) => {
  listCalls.push(opts);
  const matches = rows.value.filter(row => (opts.origin === 'all' || (row.origin || 'chat') === opts.origin) &&
    (!opts.q || row.name.includes(opts.q) || row.first?.includes(opts.q)));
  return matches.slice(0, opts.limit ? opts.limit + matches.filter(r => r.pinned).length : undefined);
} } } }));
vi.mock('@/lib/toast', () => ({ toast: { error: () => {} } }));
vi.mock('@/lib/hooks', async importOriginal => ({
  useDebouncedValue: (await importOriginal<typeof import('@/lib/hooks')>()).useDebouncedValue,
  // Re-fetches when the deps move, as the real hook does; no cache.
  useApi: (fetcher: () => Promise<unknown>, deps: unknown[] = []) => {
    const [data, setData] = useState<unknown>(null);
    useEffect(() => {
      let alive = true;
      fetcher().then(d => { if (alive) setData(d); });
      return () => { alive = false; };
      // eslint-disable-next-line react-hooks/exhaustive-deps
    }, deps);
    return { data, loading: data === null, error: null, reload: () => {}, mutateData: () => {} };
  },
}));
import { SessionList, type SessionListActions } from '@/features/sessions/SessionList';

const g = globalThis as Record<string, unknown>;
let savedActEnv: unknown;
beforeAll(() => { savedActEnv = g.IS_REACT_ACT_ENVIRONMENT; g.IS_REACT_ACT_ENVIRONMENT = true; });
afterAll(() => { if (savedActEnv === undefined) delete g.IS_REACT_ACT_ENVIRONMENT; else g.IS_REACT_ACT_ENVIRONMENT = savedActEnv; });
afterEach(() => { vi.useRealTimers(); vi.unstubAllGlobals(); });

const noop = () => {};

async function typeQuery(input: HTMLInputElement, value: string) {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
}

async function mount(props: Partial<Parameters<typeof SessionList>[0]> = {}) {
  const host = document.createElement('div');
  document.body.appendChild(host);
  const root = createRoot(host);
  const render = (next: typeof props = {}) => act(async () => {
    root.render(<SessionList activeId={null} onSelect={noop} onNew={noop} {...props} {...next} />);
  });
  await render();
  return { host, render, unmount: () => { act(() => root.unmount()); host.remove(); } };
}

describe('SessionList', () => {
  it('keeps the session actions together in the sidebar and phone drawer', async () => {
    rows.value = [];
    const { host, render, unmount } = await mount();
    const labels = () => Array.from(host.querySelectorAll('.sidebar-actions button[aria-label]'), el => el.getAttribute('aria-label'));
    await render({ collapseButton: <button aria-label="Collapse sidebar" /> });
    expect(labels()).toEqual(['Collapse sidebar', 'All sessions', 'Search', 'New']);
    await render({ collapseButton: <button aria-label="Close sidebar" /> });
    expect(labels()).toEqual(['Close sidebar', 'All sessions', 'Search', 'New']);
    expect(host.querySelector('.sidebar-actions .sidebar-origin-suffix')?.textContent).toBe(' sessions');
    await render();
    expect(labels()).toEqual(['All sessions', 'Search', 'New']);
    unmount();
  });

  it('calls an empty list what it is', async () => {
    rows.value = [];
    const { host, unmount } = await mount();
    expect(host.querySelector('.compact-empty strong')?.textContent).toBe('No sessions yet');
    unmount();
  });

  it('omits empty groups and waits for a settled search before reporting no matches', async () => {
    vi.useFakeTimers();
    rows.value = [{ id: 'p', name: 'Pinned match', pinned: true }];
    const { host, unmount } = await mount();
    const headings = () => [...host.querySelectorAll('h3')].map(h => h.textContent);
    expect(headings()).toEqual(['Pinned']);
    expect(host.querySelector('.compact-empty strong')).toBeNull();
    await act(async () => host.querySelector<HTMLButtonElement>('[aria-label="Search"]')!.click());
    const input = host.querySelector('input')!;
    await typeQuery(input, 'match');
    await act(async () => { vi.advanceTimersByTime(250); });
    expect(headings()).toEqual(['Pinned']);
    expect(host.querySelector('.compact-empty strong')).toBeNull();
    await typeQuery(input, 'missing');
    expect(host.querySelector('[role="status"]')?.textContent).toBe('Searching…');
    await act(async () => { vi.advanceTimersByTime(250); });
    expect(headings()).toEqual([]);
    expect(host.querySelector('.compact-empty strong')?.textContent).toBe('No matching sessions');
    await act(async () => host.querySelector<HTMLButtonElement>('.compact-empty button')!.click());
    expect(document.activeElement).toBe(input);
    expect(input.value).toBe('');
    expect(headings()).toEqual(['Pinned']);
    unmount();
  });

  it('keeps selection independent of activity as statuses arrive', async () => {
    rows.value = [
      { id: 'a', name: 'Alpha', pinned: true, status: 'running' },
      { id: 'b', name: 'Beta', pinned: false, status: 'requires_action' },
    ];
    const { host, render, unmount } = await mount({ activeId: 'a' });
    const current = () => host.querySelectorAll('.session-row[data-active] > [aria-current="page"]');
    expect(current()).toHaveLength(1);
    expect(current()[0].querySelector('.session-running')).not.toBeNull();
    expect(host.querySelector('.session-row:not([data-active]) .session-awaiting')).not.toBeNull();
    await render({ statuses: { a: 'requires_action', b: 'running' } });
    expect(current()).toHaveLength(1);
    expect(current()[0].querySelector('.session-awaiting')).not.toBeNull();
    expect(host.querySelector('.session-row:not([data-active]) .session-running')).not.toBeNull();
    await render({ activeId: null });
    expect(host.querySelector('[data-active], [aria-current]')).toBeNull();
    unmount();
  });

  it.each([
    { kind: 'chat', extra: {}, suffix: '' },
    { kind: 'busy', extra: { status: 'running' }, suffix: ' — running' },
    { kind: 'IM', extra: { origin: 'im', im_source: { agent: 'Scout', place: '#team' } }, suffix: '\nScout · Slack · #team' },
  ])('fades only clipped $kind titles and preserves the tooltip and focus on resize', async ({ extra, suffix }) => {
    let measure!: () => void;
    const disconnect = vi.fn();
    vi.stubGlobal('ResizeObserver', class {
      constructor(callback: () => void) { measure = callback; }
      observe() {}
      disconnect = disconnect;
    });
    rows.value = [{ id: 'x', name: 'Long name', pinned: false, ...extra }];
    const { host, unmount } = await mount();
    const title = host.querySelector('.session-title')!;
    const button = host.querySelector<HTMLButtonElement>('.session-row > button')!;
    button.focus();
    Object.defineProperty(title, 'scrollWidth', { value: 200 });
    Object.defineProperty(title, 'clientWidth', { value: 100, configurable: true });
    act(measure);
    expect(button.hasAttribute('data-title-clipped')).toBe(true);
    expect(title.textContent).toBe('Long name');
    expect(host.querySelector('[role="tooltip"]')?.textContent).toBe('Long name' + suffix);
    Object.defineProperty(title, 'clientWidth', { value: 210 });
    act(measure);
    expect(button.hasAttribute('data-title-clipped')).toBe(false);
    expect(host.querySelector('[role="tooltip"]')?.textContent).toBe(suffix ? 'Long name' + suffix : undefined);
    expect(document.activeElement).toBe(button);
    unmount();
    expect(disconnect).toHaveBeenCalled();
  });

  it('keeps IM sources out of titles even when duplicate names span pinned and recent sessions', async () => {
    rows.value = [
      { id: 'a', name: 'Review', pinned: true, origin: 'im', im_source: { agent: 'Scout', place: '#team' } },
      { id: 'b', name: 'Review', pinned: false, origin: 'im', im_source: { agent: 'Scout', dm: true, place: 'Taylor' }, status: 'requires_action' },
      { id: 'c', name: 'Review', pinned: false, origin: 'chat' },
      { id: 'd', name: 'Only one', pinned: false, origin: 'im', im_source: { agent: 'Scout', place: 'news' } },
    ];
    const onSelect = vi.fn();
    const { host, unmount } = await mount({ onSelect });
    const [channel, dm, chat, unique] = host.querySelectorAll('.session-row');
    expect(channel.querySelector('button')?.textContent).toBe('Review');
    expect(channel.querySelector('[aria-label="Actions for Review (Scout · Slack · #team)"]')).not.toBeNull();
    expect(channel.querySelector('[role="tooltip"]')?.textContent).toBe('Review\nScout · Slack · #team');
    expect(dm.querySelector('button')?.textContent).toBe('Review — awaiting your approval');
    expect(dm.querySelector('[aria-label="Actions for Review (Scout · Slack · DM with Taylor)"]')).not.toBeNull();
    expect(dm.querySelector('.sr-only')?.textContent).toBe(' — awaiting your approval');
    expect(dm.querySelector('[role="tooltip"]')?.getAttribute('aria-label')).toBe('Scout · Slack · DM with Taylor');
    expect(chat.querySelector('[role="tooltip"]')).toBeNull();
    expect(chat.querySelector('button')?.textContent).toBe('Review');
    expect(unique.querySelector('button')?.textContent).toBe('Only one');
    expect(unique.querySelector('[role="tooltip"]')?.textContent).toBe('Only one\nScout · Slack · #news');
    expect(host.querySelector('button button')).toBeNull();
    const trigger = dm.querySelector('button')!;
    // LinkItem normally prevents Space. Keep the native button activation
    // intact (jsdom needs the final click dispatched explicitly).
    trigger.focus();
    expect(document.activeElement).toBe(trigger);
    for (const [key, charCode] of [[' ', 32], ['Enter', 13]] as const) {
      const press = new KeyboardEvent('keypress', { key, charCode, bubbles: true, cancelable: true });
      expect(trigger.dispatchEvent(press)).toBe(true);
    }
    expect(onSelect).not.toHaveBeenCalled();
    await act(async () => trigger.click());
    expect(onSelect).toHaveBeenCalledExactlyOnceWith('b');
    unmount();
  });

  it('keeps keyboard focus in the IM menu while another session changes status', async () => {
    rows.value = [
      { id: 'a', name: 'Review', pinned: false, origin: 'im', im_source: { agent: 'Scout', place: '#team' } },
      { id: 'b', name: 'Build', pinned: false },
    ];
    const onSelect = vi.fn();
    const { host, render, unmount } = await mount({ onSelect });
    const trigger = host.querySelector<HTMLButtonElement>('.session-row button')!;
    trigger.focus();
    await render({ statuses: { b: 'running' } });
    expect(document.activeElement).toBe(trigger);
    await act(async () => host.querySelector<HTMLButtonElement>('[aria-label="Actions for Review (Scout · Slack · #team)"]')!.click());
    expect(onSelect).not.toHaveBeenCalled();
    const rename = [...document.querySelectorAll('[role="menu"] li')].find(li => li.textContent === 'Rename') as HTMLElement;
    rename.tabIndex = -1;
    rename.focus();
    expect(document.activeElement).toBe(rename);
    await render({ statuses: { b: 'requires_action' } });
    expect(host.querySelector('.session-awaiting')).not.toBeNull();
    expect(document.activeElement).toBe(rename);
    await render({ statuses: { a: 'running' } });
    expect(host.querySelector('.session-running')).not.toBeNull();
    expect(document.activeElement).toBe(rename);
    unmount();
  });

  it('returns to the actions button after cancelling deletion from the menu', async () => {
    rows.value = [{ id: 'a', name: 'Review', pinned: false }];
    const { host, unmount } = await mount({});
    const anchor = host.querySelector<HTMLButtonElement>('[aria-label="Actions for Review"]')!;
    act(() => anchor.click());
    const item = [...document.querySelectorAll<HTMLElement>('[role="menu"] li')].find(li => li.textContent === 'Delete')!;
    item.tabIndex = -1;
    item.focus();
    await act(async () => item.click());
    expect(document.activeElement).toBe(anchor);
    unmount();
  });

  it('scopes pinned and recent sessions without opening one, and remembers the scope per user', async () => {
    rows.value = [
      { id: 'a', name: 'Web', pinned: true },
      { id: 'b', name: 'DM', pinned: true, origin: 'im' },
      { id: 'c', name: 'Channel', pinned: false, origin: 'im' },
    ];
    const onSelect = vi.fn();
    const { host, unmount } = await mount({ activeId: 'a', onSelect, userId: 'first' });
    const im = [...host.querySelectorAll('button')].find(b => b.textContent === 'IM sessions')!;
    await act(async () => im.click());
    expect(listCalls[listCalls.length - 1]).toMatchObject({ origin: 'im', limit: 100 });
    expect(im.getAttribute('aria-pressed')).toBe('true');
    expect([...host.querySelectorAll('.session-row')].map(li => li.textContent)).toEqual(['DM', 'Channel']);
    expect(onSelect).not.toHaveBeenCalled();
    unmount();
    const restored = await mount({ userId: 'first' });
    expect(restored.host.querySelector('.sidebar-actions button')?.textContent).toBe('IM sessions');
    restored.unmount();
    const other = await mount({ userId: 'second' });
    expect(other.host.querySelector('.sidebar-actions button')?.textContent).toBe('All sessions');
    other.unmount();
  });

  it('keeps first-message results, scopes a live search and restores focus on Escape', async () => {
    vi.useFakeTimers();
    rows.value = [{ id: 'a', name: 'Unrelated title', pinned: false, origin: 'im', first: 'deploy now' }];
    const ref = createRef<SessionListActions>();
    const { host, unmount } = await mount({ ref });
    const search = host.querySelector<HTMLButtonElement>('[aria-label="Search"]')!;
    await act(async () => search.click());
    const input = host.querySelector('input')!;
    expect(document.activeElement).toBe(input);
    await typeQuery(input, 'deploy');
    expect(host.querySelector('[role="status"]')?.textContent).toBe('Searching…');
    await act(async () => { vi.advanceTimersByTime(250); });
    await act(async () => [...host.querySelectorAll('button')].find(b => b.textContent === 'IM sessions')!.click());
    expect(input.placeholder).toBe('Search IM sessions…');
    expect(listCalls[listCalls.length - 1]).toMatchObject({ q: 'deploy', origin: 'im' });
    expect(host.querySelector('.session-row')?.textContent).toBe('Unrelated title');
    await act(async () => { input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })); });
    expect(host.querySelector('input')).toBeNull();
    expect(document.activeElement).toBe(search);
    expect(listCalls[listCalls.length - 1]).toEqual({ q: undefined, origin: 'im', limit: 100 });
    await act(async () => ref.current?.reveal('chat'));
    expect(listCalls[listCalls.length - 1]?.origin).toBe('chat');
    await act(async () => ref.current?.reveal('im'));
    expect(listCalls[listCalls.length - 1]?.origin).toBe('im');
    unmount();
  });

  it('keeps failed sessions accessible without an icon and retains the other activity icons', async () => {
    rows.value = [
      { id: 'a', name: 'Alpha', pinned: false, status: 'running' },
      { id: 'b', name: 'Beta', pinned: false, status: 'requires_action' },
      { id: 'c', name: 'Gamma', pinned: false, status: 'failed' },
      { id: 'slack', name: 'Post', pinned: false, status: 'awaiting_requester' },
      { id: 'd', name: 'Delta', pinned: false },
    ];
    const { host, unmount } = await mount();
    const text = (name: string) => [...host.querySelectorAll('.session-row > button')].find(b => b.textContent?.startsWith(name))?.textContent;
    expect(text('Alpha')).toBe('Alpha — running');
    expect(text('Beta')).toBe('Beta — awaiting your approval');
    expect(text('Post')).toBe('Post — waiting for the requester in Slack');
    expect(text('Gamma')).toBe('Gamma — failed');
    const failed = host.querySelectorAll('.session-row')[2];
    expect(failed.querySelector('[role="tooltip"]')?.textContent).toBe('Gamma — failed');
    expect(failed.querySelector('.sr-only')?.textContent).toBe(' — failed');
    expect(failed.querySelector('[aria-hidden="true"]')).toBeNull();
    expect(host.querySelectorAll('.session-running')).toHaveLength(1);
    expect(host.querySelectorAll('.session-requester')).toHaveLength(1);
    expect(host.querySelectorAll('.session-awaiting')).toHaveLength(1);
    expect(text('Delta')).toBe('Delta');
    // The words are for a screen reader: the sr-only class is what keeps them
    // off the screen, and the app defines it itself (globals.css).
    expect(host.querySelector('li .sr-only')).not.toBeNull();
    expect([...host.querySelectorAll('li .sr-only')].every(e => e.classList.contains('sr-only'))).toBe(true);
    unmount();
  });

  it('updates the focused IM tooltip when a run fails and clears the failure on retry', async () => {
    rows.value = [{ id: 'a', name: 'Review', pinned: false, origin: 'im', im_source: { place: 'team' }, status: 'running' }];
    const { host, render, unmount } = await mount();
    const trigger = host.querySelector<HTMLButtonElement>('.session-row > button')!;
    const tooltip = () => host.querySelector('[role="tooltip"]')?.textContent;
    trigger.focus();
    await render({ statuses: { a: 'failed' } });
    expect(tooltip()).toBe('Review — failed\nSlack · #team');
    expect(trigger.querySelector('[aria-hidden="true"]')).toBeNull();
    expect(trigger.querySelector('.sr-only')?.textContent).toBe(' — failed');
    await render({ statuses: { a: 'running' } });
    expect(tooltip()).toBe('Review — running\nSlack · #team');
    expect(trigger.querySelector('.session-running')).not.toBeNull();
    expect(document.activeElement).toBe(trigger);
    unmount();
  });

  // What session.status announced since the list was read wins over the row.
  it('shows the status last announced over the one the list carried', async () => {
    rows.value = [
      { id: 'a', name: 'Alpha', pinned: false, status: 'running' },
      { id: 'b', name: 'Beta', pinned: false, status: 'idle' },
    ];
    const { host, unmount } = await mount({ statuses: { a: 'idle', b: 'requires_action' } });
    const text = (name: string) => [...host.querySelectorAll('.session-row > button')].find(b => b.textContent?.startsWith(name))?.textContent;
    expect(text('Alpha')).toBe('Alpha');
    expect(text('Beta')).toBe('Beta — awaiting your approval');
    unmount();
  });

  // The list is read a page at a time: a page that fills its limit ends in
  // "Show more", which asks for a longer prefix; a short page is the end.
  it('loads more only while a page is full, by asking for a longer prefix', async () => {
    rows.value = [{ id: 'p', name: 'Pinned', pinned: true }];
    for (let i = 0; i < 150; i++) rows.value.push({ id: 's' + i, name: 'Session ' + i, pinned: false });
    listCalls.length = 0;
    const { host, unmount } = await mount();
    expect(listCalls[0]).toEqual({ limit: 100, q: undefined, origin: 'all' });
    expect(host.querySelectorAll('li').length).toBe(101);
    const more = host.querySelector('.sidebar-more button') as HTMLButtonElement | null;
    expect(more?.textContent).toBe('Show more');
    await act(async () => { more!.click(); });
    await act(async () => {});
    expect(listCalls[listCalls.length - 1]).toEqual({ limit: 200, q: undefined, origin: 'all' });
    expect(host.querySelectorAll('li').length).toBe(151);
    // 150 of 200 asked for: the end.
    expect(host.querySelector('.sidebar-more button')).toBeNull();
    await act(async () => [...host.querySelectorAll('button')].find(b => b.textContent === 'Chat sessions')!.click());
    expect(listCalls[listCalls.length - 1]).toEqual({ limit: 100, q: undefined, origin: 'chat' });
    expect(host.querySelectorAll('.session-row').length).toBe(101);
    unmount();
  });
});

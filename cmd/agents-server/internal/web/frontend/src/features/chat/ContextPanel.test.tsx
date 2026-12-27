// @vitest-environment jsdom
import { describe, it, expect, beforeAll, afterAll, vi } from 'vitest';
import { act, type ButtonHTMLAttributes, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';

// Primer ships CSS the node loader cannot import; the panel's pieces are plain
// elements here, and the confirm dialog answers whatever the test decides.
const { answer, confirmSpy, deleteSpy, fileGet, report, context } = vi.hoisted(() => {
  const answer = { value: false };
  const report = {
    input_tokens: 100, output_tokens: 10, cached_tokens: 0, cache_write_tokens: 0, session_input_tokens: 100, session_output_tokens: 10,
    compaction_enabled: false, compaction_tokens: 0,
    prompt: { instructions_chars: 40, memory_chars: 1200, memory_layers: [
      { scope: 'agent', indexed: true, chars: 400, omitted: 2 },
      { scope: 'user', indexed: false, chars: 800, omitted: 0 },
    ], context_guidance_chars: 400, plan_preamble_chars: 640, background_chars: 320 },
  };
  return {
    answer, report, context: vi.fn(async (): Promise<unknown> => report),
    fileGet: vi.fn(async () => ({ key: 'notes', content: 'remember this' })),
    confirmSpy: vi.fn(async () => answer.value), deleteSpy: vi.fn(async () => null),
  };
});
vi.mock('@primer/react', () => ({
  Link: ({ children, onClick }: { children?: ReactNode; onClick?: () => void }) => <button type="button" onClick={onClick}>{children}</button>,
  Button: ({ children, onClick, disabled }: ButtonHTMLAttributes<HTMLButtonElement>) => <button disabled={disabled} onClick={onClick}>{children}</button>,
  IconButton: (props: ButtonHTMLAttributes<HTMLButtonElement>) => <button aria-label={props['aria-label']} onClick={props.onClick} disabled={props.disabled} />,
  Flash: ({ children }: { children?: ReactNode }) => <div>{children}</div>,
  useConfirm: () => confirmSpy,
}));
vi.mock('@primer/react/experimental', () => {
  const Blankslate = ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  Blankslate.Description = ({ children }: { children?: ReactNode }) => <p>{children}</p>;
  return { Blankslate };
});
vi.mock('@primer/octicons-react', () => ({ MeterIcon: () => null, SyncIcon: () => null, FileDirectoryIcon: () => null, FileIcon: () => null, TrashIcon: () => null, ChevronRightIcon: () => null }));
vi.mock('@/layout/SidePanel', () => ({ SidePanel: ({ children }: { children?: ReactNode }) => <div>{children}</div> }));
vi.mock('@/components/Loading', () => ({ Loading: () => <div>loading</div> }));
const notes = vi.hoisted(() => vi.fn(async (): Promise<unknown> => ({ enabled: false })));
const decideNotes = vi.hoisted(() => vi.fn(async () => null));
const summary = vi.hoisted(() => vi.fn(async (): Promise<unknown> => ({ enabled: false })));
vi.mock('@/lib/api', () => ({
  api: {
    sessions: { summary, notes, decideNotes, context },
    memories: {
      delete: deleteSpy,
      files: async () => ({ can_delete: true, files: [
        { id: 'm1', key: 'notes', bytes: 12, written_by: 'model', updated_at: 't1', version: 'v1' },
        { id: 'm2', key: 'approved-plan.md', bytes: 24, written_by: 'plan_approval', updated_at: 't2', version: 'v2' },
      ] }),
      get: fileGet,
    },
  },
}));
import { ContextPanel } from '@/features/chat/ContextPanel';

const g = globalThis as Record<string, unknown>;
let savedActEnv: unknown;
beforeAll(() => { savedActEnv = g.IS_REACT_ACT_ENVIRONMENT; g.IS_REACT_ACT_ENVIRONMENT = true; });
afterAll(() => { if (savedActEnv === undefined) delete g.IS_REACT_ACT_ENVIRONMENT; else g.IS_REACT_ACT_ENVIRONMENT = savedActEnv; });

async function mount(onSettingsOpen: (tab: string) => void = vi.fn(), onCompact?: () => Promise<void>) {
  const host = document.createElement('div');
  document.body.appendChild(host);
  const root = createRoot(host);
  const render = (sessionId = 's1', running = false) => act(async () => {
    root.render(<ContextPanel sessionId={sessionId} running={running} onClose={() => {}} onSettingsOpen={onSettingsOpen} onCompact={onCompact} />);
  });
  await render();
  return { host, render, unmount: () => { act(() => root.unmount()); host.remove(); } };
}

describe('ContextPanel', () => {
  it('deletes a session memory only through the confirm dialog', async () => {
    const { host, unmount } = await mount();
    const del = host.querySelector('button[aria-label="Delete memory notes"]') as HTMLButtonElement | null;
    expect(del).not.toBeNull();
    expect(host.querySelector('button[aria-label="Delete memory approved-plan.md"]')).toBeNull();
    expect(fileGet).not.toHaveBeenCalled();
    await act(async () => { host.querySelector<HTMLButtonElement>('button[aria-label="notes"]')!.click(); });
    expect(fileGet).toHaveBeenCalledWith('m1');
    expect(host.textContent).toContain('remember this');
    answer.value = false;
    await act(async () => { del!.click(); });
    expect(confirmSpy).toHaveBeenCalledTimes(1);
    expect(deleteSpy).not.toHaveBeenCalled();
    answer.value = true;
    await act(async () => { del!.click(); });
    expect(deleteSpy).toHaveBeenCalledWith('m1', 'v1');
    unmount();
  });

  // Every layer the build sends is a row under its group: the three the panel
  // once left out included. The group opens on click; closed, its layers stay
  // in the list, hidden.
  it('lists the guidance, plan preamble and background layers under Prompt', async () => {
    const { host, unmount } = await mount();
    const text = host.textContent || '';
    for (const label of ['Context guidance', 'Plan mode preamble', 'Background suffix']) {
      expect(text).toContain(label);
    }
    const layers = host.querySelectorAll('.ctx-row-sub');
    expect(layers).toHaveLength(6);
    const memory = [...host.querySelectorAll('.ctx-row-name .inline-meta-stack')];
    expect(memory.map(row => Array.from(row.children, field => field.textContent))).toEqual([
      ['Memory agent/', 'Index + paths, 2 omitted'], ['Memory user/', 'Contents'],
    ]);
    expect(host.querySelector('.ctx-memory-cap .inline-meta-dot')?.textContent).toBe('2 files · 36 B');
    expect([...layers].every(l => l.hasAttribute('hidden'))).toBe(true);
    const group = host.querySelector<HTMLButtonElement>('button.ctx-row-group')!;
    expect(group.textContent).toContain('Prompt');
    expect(group.getAttribute('aria-expanded')).toBe('false');
    await act(async () => { group.click(); });
    expect(group.getAttribute('aria-expanded')).toBe('true');
    expect([...host.querySelectorAll('.ctx-row-sub')].some(l => l.hasAttribute('hidden'))).toBe(false);
    unmount();
  });

  it('links the missing-window hint to the Agents tab', async () => {
    const open = vi.fn();
    const { host, unmount } = await mount(open);
    const link = [...host.querySelectorAll('button')].find(b => b.textContent === 'Settings → Agents');
    expect(link).toBeDefined();
    await act(async () => { link!.click(); });
    expect(open).toHaveBeenCalledWith('agents');
    unmount();
  });

  it('distinguishes a failed read from a successfully empty report and retries in place', async () => {
    context.mockRejectedValueOnce(new Error('network unavailable')).mockResolvedValueOnce({ ...report, input_tokens: 0, prompt: undefined });
    const { host, unmount } = await mount();
    expect(host.textContent).toContain('Could not load context: network unavailable');
    expect(host.textContent).not.toContain('Nothing in context yet');
    const retry = [...host.querySelectorAll('button')].find(b => b.textContent === 'Retry')!;
    await act(async () => { retry.click(); });
    expect(host.textContent).not.toContain('Could not load');
    expect(host.textContent).toContain('Nothing in context yet');
    unmount();
  });

  it('retains results after a failed refresh and drops them immediately on a session switch', async () => {
    context.mockResolvedValueOnce({ ...report, model: 'first-model' })
      .mockRejectedValueOnce(new Error('refresh failed'))
      .mockReturnValueOnce(new Promise(() => {}));
    const { host, render, unmount } = await mount();
    await render('s1', true);
    expect(host.textContent).toContain('refresh failed');
    expect(host.textContent).toContain('first-model');
    expect(host.textContent).toContain('last available report');
    await render('s2');
    expect(host.textContent).toBe('loading');
    unmount();
  });

  it('keeps the window, compaction count and character estimates separate even after a drop', async () => {
    context.mockResolvedValueOnce({
      ...report, context_window: 500, growth: [300, 100], cached_tokens: 40, compaction_enabled: true,
      compaction_threshold: 400, compaction_tokens: 125, conversation_tokens: 763, prompt: undefined,
    });
    const { host, unmount } = await mount();
    expect(host.querySelector('.ctx-meter')?.getAttribute('aria-label')).toContain('20% of the context window used');
    expect(host.querySelector<HTMLElement>('.ctx-tick')?.style.left).toBe('80%');
    expect([...host.querySelectorAll('.ctx-stats dd')].map(cell => cell.textContent)).toEqual(['40', '60', '400']);
    expect(host.textContent).toContain('125 / 400');
    expect(host.textContent).toContain('~760');
    expect(host.textContent).toContain('-200');
    expect(host.querySelector('.ctx-spark')?.getAttribute('aria-label')).toContain('from 300 to 100');
    unmount();
  });

  it('keeps unavailable MCP sources unknown and uses only known layers for shares', async () => {
    context.mockResolvedValueOnce({ ...report, conversation_tokens: 60, prompt: { tools: [
      { source: 'mcp:offline', chars: 0, unavailable: true },
      { source: 'sandbox', count: 3, chars: 160 },
      { source: 'mcp:empty', count: 0, chars: 0 },
    ] } });
    const { host, unmount } = await mount();
    const rows = [...host.querySelectorAll('.ctx-row')];
    const offline = rows.find(row => row.textContent?.includes('mcp:offline'))!;
    expect(offline.textContent).toContain('unknown');
    expect(offline.querySelector('.ctx-row-pct')).toBeNull();
    expect(host.querySelector('.ctx-row-group .ctx-row-pct')?.textContent).toBe('40%');
    expect(offline.querySelector('.inline-meta-stack')).toBeNull();
    expect(host.querySelector('.ctx-row-name .inline-meta-stack bdi')?.textContent).toBe('sandbox');
    expect(host.querySelector('.ctx-row-name .inline-meta-stack span')?.textContent).toBe('3 tools');
    expect(rows.find(row => row.textContent?.includes('mcp:empty'))?.querySelector('.inline-meta-stack span')?.textContent).toBe('0 tools');
    expect(host.textContent).toContain('Only known sources');
    unmount();
  });

  it('shows a character estimate without inventing a measured call or a free count', async () => {
    context.mockResolvedValueOnce({ ...report, context_window: 500, input_tokens: 0, conversation_tokens: 198, prompt: undefined });
    const { host, unmount } = await mount();
    expect(host.textContent).toContain('No measured input yet');
    expect(host.textContent).toContain('~200');
    expect(host.querySelector('.ctx-stats')).toBeNull();
    expect(host.querySelector('.ctx-meter')).toBeNull();
    unmount();
  });

  it.each([
    ['hybrid', 'Reset now'], ['reset', 'Reset now'], ['summary', 'Compact now'],
  ])('uses the pass scale without a window and guards the %s action during a run', async (mode, label) => {
    const data = { ...report, compaction_enabled: true, compaction_mode: mode, compaction_threshold: 400, compaction_tokens: 300 };
    context.mockResolvedValueOnce(data).mockResolvedValueOnce(data);
    const compact = vi.fn(async () => {});
    const { host, render, unmount } = await mount(undefined, compact);
    expect(host.querySelectorAll('.ctx-meter')).toHaveLength(1);
    expect(host.querySelector('.ctx-meter')?.getAttribute('aria-label')).toContain('75% of the way');
    const action = [...host.querySelectorAll('button')].find(b => b.textContent === label)!;
    await act(async () => { action.click(); });
    await render('s1', true);
    expect(action.disabled).toBe(true);
    await act(async () => { action.click(); });
    expect(compact).toHaveBeenCalledTimes(1);
    unmount();
  });
});

it('distinguishes failed reads from disabled summary and memory features and retries each independently', async () => {
  summary.mockRejectedValueOnce(new Error('Summary offline')).mockResolvedValueOnce({ enabled: true });
  notes.mockRejectedValueOnce(new Error('Notes offline')).mockResolvedValueOnce({ enabled: true });
  const { host, unmount } = await mount();
  const retry = async () => act(async () => [...host.querySelectorAll('button')].find(b => b.textContent === 'Retry')!.click());
  expect(host.textContent).toContain('Could not load session summary');
  expect(host.textContent).toContain('Could not load memory suggestions');
  await retry();
  expect(host.textContent).toContain('Summarize');
  expect(host.textContent).toContain('Notes offline');
  await retry();
  expect(host.textContent).toContain('Organize session notes');
  expect(host.textContent).not.toContain('offline');
  unmount();
});

it('refreshes a stale display summary only on request', async () => {
  summary.mockResolvedValueOnce({ enabled: true, summary: { text: 'Earlier', stale: true } })
    .mockResolvedValueOnce({}).mockResolvedValueOnce({ enabled: true, summary: { text: 'Updated' } });
  const { host, unmount } = await mount();
  expect(host.textContent).toContain('New messages since this summary');
  await act(async () => [...host.querySelectorAll('button')].find(b => b.textContent === 'Refresh')!.click());
  expect(summary).toHaveBeenCalledWith('s1', true);
  expect(host.textContent).toContain('Updated');
  unmount();
});

function reviewActions(host: HTMLElement, scope: string) {
  return Array.from(host.querySelectorAll(`[role="group"][aria-label="${scope} review"] button`), b => b.textContent);
}

it('shows the proposed diff before sending a session note decision', async () => {
  const pending = { enabled: true, proposal: { id: 'proposal', preview: { path: 'session/notes.md', after: 'Keep this decision' } } };
  notes.mockResolvedValueOnce({ enabled: true }).mockResolvedValueOnce(pending).mockResolvedValueOnce(pending);
  const { host, unmount } = await mount();
  const click = async (name: string) => act(async () => [...host.querySelectorAll('button')].find(b => b.textContent === name)!.click());
  await click('Organize session notes');
  expect(host.textContent).toContain('Keep this decision');
  expect(reviewActions(host, 'Session notes')).toEqual(['Save notes', 'Discard']);
  expect(decideNotes).not.toHaveBeenCalled();
  await click('Save notes');
  expect(decideNotes).toHaveBeenCalledWith('s1', 'proposal', true, 'session');
  unmount();
});

it('explains a refused notes file without carrying the notice to a different chat', async () => {
  const enabled = { enabled: true };
  const message = 'Remove credentials from the target file before curating.';
  notes.mockResolvedValueOnce(enabled).mockRejectedValueOnce(Object.assign(new Error(message), { status: 400 }))
    .mockResolvedValueOnce(enabled).mockResolvedValueOnce(enabled);
  const { host, render, unmount } = await mount();
  await act(async () => [...host.querySelectorAll('button')].find(b => b.textContent === 'Organize session notes')!.click());
  expect(host.textContent).toContain(message);
  await render('s2', false);
  expect(host.textContent).not.toContain(message);
  unmount();
});

it('requires a fresh personal diff after another session changes the file', async () => {
  const available = { enabled: true, personal: true };
  const preview = { path: 'user/MEMORY.md', before: '- Old', after: '- New', replaces: true };
  const stale = { ...available, proposal: { id: 'old', stale: true, preview } };
  const pending = { ...available, proposal: { id: 'fresh', preview } };
  notes.mockResolvedValueOnce(stale).mockResolvedValueOnce(pending).mockResolvedValueOnce(pending);
  decideNotes.mockClear();
  const { host, unmount } = await mount();
  const click = async (name: string) => act(async () => [...host.querySelectorAll('button')].find(b => b.textContent === name)!.click());
  expect(host.textContent).toContain('file changed');
  expect(host.textContent).not.toContain('Replace preference');
  expect(reviewActions(host, 'Personal memory')).toEqual(['Refresh proposal', 'Discard']);
  await click('Refresh proposal');
  expect(notes).toHaveBeenCalledWith('s1', 'user');
  expect(host.textContent).toContain('across chats');
  expect(reviewActions(host, 'Personal memory')).toEqual(['Replace preference', 'Discard']);
  expect(decideNotes).not.toHaveBeenCalled();
  await click('Replace preference');
  expect(decideNotes).toHaveBeenCalledWith('s1', 'fresh', true, 'user');
  unmount();
});

it('distinguishes a disabled personal grant and a current checkpoint', async () => {
  notes.mockResolvedValueOnce({ enabled: true }).mockResolvedValueOnce({ up_to_date: true })
    .mockResolvedValueOnce({ enabled: true, personal: true });
  const { host, unmount } = await mount();
  expect(host.textContent).not.toContain('Suggest personal preferences');
  await act(async () => [...host.querySelectorAll('button')].find(b => b.textContent === 'Organize session notes')!.click());
  expect(host.textContent).toContain('No new messages to review');
  expect(host.textContent).toContain('Suggest personal preferences');
  unmount();
});

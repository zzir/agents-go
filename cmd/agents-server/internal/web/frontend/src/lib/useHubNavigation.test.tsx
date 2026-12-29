// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { UnsavedForm } from '@/components/UnsavedForm';
import { UnsavedContext } from '@/lib/unsaved';
import { writeHash, type Hub } from '@/lib/route';
import { useUnsavedRegistry } from './useUnsavedRegistry';
import { useHubNavigation } from './useHubNavigation';

const confirm = vi.hoisted(() => vi.fn<() => Promise<boolean>>());
vi.mock('@primer/react', () => ({ useConfirm: () => confirm }));

let root: Root;
let navigate: ReturnType<typeof useHubNavigation>['navigate'];
let openWorkflows: () => void;
let openIM: () => void;
const onSelect = vi.fn();
const applyHash = vi.fn();

function DialogDraft() {
  const { registry } = useUnsavedRegistry('dialog');
  return <UnsavedContext value={registry}><UnsavedForm dirty><input /></UnsavedForm></UnsavedContext>;
}

function Probe({ tab, dirty = true, settings = null, dialog, edited }: {
  tab: Hub; dirty?: boolean; settings?: string | null; dialog?: boolean; edited?: boolean;
}) {
  const nav = useHubNavigation({ sessionId: null, panel: null, hub: tab, settings }, onSelect, applyHash);
  ({ navigate, openWorkflows, openIM } = nav);
  return <UnsavedContext value={nav.registry}>
    {settings !== null && <UnsavedContext value={nav.settingsEdits}>
      <div hidden><UnsavedForm dirty={edited}><input /></UnsavedForm></div>
    </UnsavedContext>}
    {dialog && <DialogDraft />}
    <div hidden><UnsavedForm dirty={dirty}><input /></UnsavedForm></div>
  </UnsavedContext>;
}

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  root = createRoot(document.createElement('div'));
  confirm.mockReset().mockResolvedValue(false);
  onSelect.mockClear();
  applyHash.mockClear();
});
afterEach(() => {
  act(() => root.unmount());
  vi.unstubAllGlobals();
  history.replaceState(null, '', '/');
});

describe('hub navigation', () => {
  it.each([
    ['runs', 'definitions'],
    ['triggers', 'definitions'],
    ['im/scheduled', 'im'],
  ] as const)('returns from %s to the first tab on a repeated entry click', (tab, home) => {
    act(() => root.render(<Probe tab={tab} />));
    act(() => home === 'im' ? openIM() : openWorkflows());
    expect(onSelect).toHaveBeenCalledWith(home);
    expect(confirm).not.toHaveBeenCalled();
  });

  it('checks dialog drafts before returning to the first tab', async () => {
    act(() => root.render(<Probe tab="triggers" dialog />));
    await act(async () => openWorkflows());
    expect(confirm).toHaveBeenCalledOnce();
    expect(onSelect).not.toHaveBeenCalled();
    confirm.mockResolvedValueOnce(true);
    await act(async () => openWorkflows());
    expect(onSelect).toHaveBeenCalledWith('definitions');
  });

  it.each([
    ['definitions', 'triggers', 'im'],
    ['runs', 'definitions', 'im/scheduled'],
    ['im', 'im/scheduled', 'definitions'],
    ['im/scheduled', 'im', 'runs'],
  ] as const)('keeps drafts within %s and asks before changing hubs', async (tab, adjacent, other) => {
    const move = vi.fn();
    act(() => root.render(<Probe tab={tab} />));
    navigate(adjacent, move);
    expect(move).toHaveBeenCalledOnce();
    expect(confirm).not.toHaveBeenCalled();
    writeHash(null, null, adjacent, null, false);
    act(() => root.render(<Probe tab={adjacent} />));
    await act(async () => navigate(other, move));
    expect(confirm).toHaveBeenCalledOnce();
    expect(move).toHaveBeenCalledOnce();
    confirm.mockResolvedValueOnce(true);
    await act(async () => navigate(other, move));
    expect(move).toHaveBeenCalledTimes(2);
  });

  function go(hash: string) {
    history.replaceState(null, '', hash);
    window.dispatchEvent(new PopStateEvent('popstate'));
    window.dispatchEvent(new HashChangeEvent('hashchange'));
  }

  it('asks once when a move discards drafts in both Settings and the hub', async () => {
    act(() => root.render(<Probe tab="runs" settings="general" edited />));
    await act(async () => go('#/session/s/tasks/t'));
    expect(confirm).toHaveBeenCalledOnce();
    expect(applyHash).not.toHaveBeenCalled();
    expect(location.hash).toBe('#/workflows/runs?settings=general');
    confirm.mockResolvedValueOnce(true);
    await act(async () => go('#/session/s/tasks/t'));
    expect(applyHash).toHaveBeenCalledOnce();
    expect(location.hash).toBe('#/session/s/tasks/t');
  });

  it('ignores a background hub draft when only Settings closes, then guards leaving the hub', async () => {
    act(() => root.render(<Probe tab="im" settings="general" />));
    await act(async () => go('#/im'));
    expect(confirm).not.toHaveBeenCalled();
    expect(applyHash).toHaveBeenCalled();
    act(() => root.render(<Probe tab="im" />));
    await act(async () => go('#/workflows'));
    expect(confirm).toHaveBeenCalledOnce();
    expect(location.hash).toBe('#/im');
  });

  it('keeps edits across Settings sections and checks hidden drafts on exit to the same hub', async () => {
    act(() => root.render(<Probe tab="runs" settings="general" edited dirty={false} />));
    await act(async () => go('#/workflows/runs?settings'));
    expect(confirm).not.toHaveBeenCalled();
    act(() => root.render(<Probe tab="runs" settings="" edited dirty={false} />));
    await act(async () => go('#/workflows/runs'));
    expect(confirm).toHaveBeenCalledOnce();
    expect(location.hash).toBe('#/workflows/runs?settings');
  });

  it.each([
    ['definitions', 'runs'],
    ['im', 'im/scheduled'],
  ] as const)('guards only a portal draft on Back from %s to another tab, retaining page edits', async (tab, adjacent) => {
    const move = vi.fn();
    act(() => root.render(<Probe tab={tab} dialog />));
    await act(async () => navigate(adjacent, move));
    expect(confirm).toHaveBeenCalledOnce();
    expect(move).not.toHaveBeenCalled();
    confirm.mockResolvedValueOnce(true);
    await act(async () => navigate(adjacent, move));
    act(() => root.render(<Probe tab={adjacent} />));
    navigate(tab, move);
    expect(move).toHaveBeenCalledTimes(2);
    await act(async () => navigate(null, move));
    expect(confirm).toHaveBeenCalledTimes(3);
    expect(move).toHaveBeenCalledTimes(2);
  });

  it('leaves for a conversation immediately after saving', () => {
    act(() => root.render(<Probe tab="definitions" />));
    act(() => root.render(<Probe tab="definitions" dirty={false} />));
    const move = vi.fn();
    navigate(null, move);
    expect(confirm).not.toHaveBeenCalled();
    expect(move).toHaveBeenCalledOnce();
  });
});

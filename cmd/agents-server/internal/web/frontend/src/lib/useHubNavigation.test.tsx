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

function DialogDraft() {
  const { registry } = useUnsavedRegistry('dialog');
  return <UnsavedContext value={registry}><UnsavedForm dirty><input /></UnsavedForm></UnsavedContext>;
}

function Probe({ tab, dirty = true, settings = null, dialog }: { tab: Hub; dirty?: boolean; settings?: string | null; dialog?: boolean }) {
  const nav = useHubNavigation(tab, settings);
  navigate = nav.navigate;
  return <UnsavedContext value={nav.registry}>
    {dialog && <DialogDraft />}
    <div hidden><UnsavedForm dirty={dirty}><input /></UnsavedForm></div>
  </UnsavedContext>;
}

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  root = createRoot(document.createElement('div'));
  confirm.mockReset().mockResolvedValue(false);
});
afterEach(() => {
  act(() => root.unmount());
  vi.unstubAllGlobals();
  history.replaceState(null, '', '/');
});

describe('hub navigation', () => {
  it.each([
    ['definitions', 'triggers', 'im'],
    ['runs', 'definitions', 'im/scheduled'],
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

  it('restores the current view on canceled Back and asks once for a pair of browser events', async () => {
    act(() => root.render(<Probe tab="runs" settings="general" />));
    history.replaceState(null, '', '#/session/s/task/t');
    const move = vi.fn();
    await act(async () => {
      navigate(null, move);
      navigate(null, move);
    });
    expect(confirm).toHaveBeenCalledOnce();
    expect(move).not.toHaveBeenCalled();
    expect(location.hash).toBe('#/workflows/runs?settings=general');
    confirm.mockResolvedValueOnce(true);
    history.replaceState(null, '', '#/session/s/task/t');
    await act(async () => navigate(null, move));
    expect(move).toHaveBeenCalledOnce();
    expect(location.hash).toBe('#/session/s/task/t');
  });

  it('guards only a portal draft on Back to another tab, retaining page edits', async () => {
    const move = vi.fn();
    act(() => root.render(<Probe tab="definitions" dialog />));
    await act(async () => navigate('runs', move));
    expect(confirm).toHaveBeenCalledOnce();
    expect(move).not.toHaveBeenCalled();
    confirm.mockResolvedValueOnce(true);
    await act(async () => navigate('runs', move));
    act(() => root.render(<Probe tab="runs" />));
    navigate('definitions', move);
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

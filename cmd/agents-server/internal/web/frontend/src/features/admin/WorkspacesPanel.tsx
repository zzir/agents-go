import type { StoreWorkspace } from '@/lib/api/types';
import { OverflowText } from '@/components/OverflowText';
import { useCallback, useMemo } from 'react';
import { ActionList, useConfirm } from '@primer/react';
import type { Column } from '@primer/react/experimental';
import { FileDirectoryIcon } from '@primer/octicons-react';
import { RowMenu, actionsColumn } from '@/components/ListTable';
import { api } from '@/lib/api';
import { useApi } from '@/lib/hooks';
import { useOwnerLabels } from '@/lib/owners';
import { formatTime } from '@/lib/time';
import { toast } from '@/lib/toast';
import { InlineMeta } from '@/components/InlineMeta';
import { OwnerCell, ownerLabel } from '@/features/admin/OwnerCell';
import { AdminListPage } from '@/features/admin/AdminListPage';

type WorkspaceRow = Omit<StoreWorkspace, 'id'> & { id: string; sandbox: string; rebuildable: boolean };

// Shorten Docker hints to their volume name. Other sandboxes supply an instance reference.
const volumeOf = (hint?: string) => hint?.match(/^docker volume (\S+) on /)?.[1] ?? '';

// Every owner's workspaces joined with the sandbox each runs on.
const listWorkspaces = async (): Promise<WorkspaceRow[]> => {
  const [sandboxes, rows] = await Promise.all([api.sandboxes.list(), api.workspaces.listAll()]);
  const of = (id?: string) => (sandboxes ?? []).find(sb => sb.id === id);
  return (rows ?? []).map(p => ({
    ...p,
    id: p.id || '',
    sandbox: of(p.sandbox_id)?.name || p.sandbox_id || '',
    rebuildable: !!of(p.sandbox_id)?.supports?.rebuild,
  }));
};

// WorkspacesPanel: every owner's working trees and where their files live, newest
// first. Stop and rebuild (where the backend has one) sit beside delete;
// reading a tree (preview, export) is offered nowhere here.
export function WorkspacesPanel() {
  const { data: workspaces, error, reload } = useApi<WorkspaceRow[]>(listWorkspaces, [], 'admin:workspaces:joined');
  const confirm = useConfirm();
  const { ownerOf, labelFor } = useOwnerLabels();

  // Stop and rebuild answer, or an upstream error worth reading. Rebuild
  // discards the container, so it confirms first (invariant 41).
  const act = useCallback(async (p: WorkspaceRow, what: 'stop' | 'rebuild') => {
    if (what === 'rebuild' && !(await confirm({
      title: `Rebuild the container for “${p.name}”?`,
      content: 'The container is discarded and created again from the image. Files in the working tree survive; anything installed into the container does not, and commands running in it right now will fail.',
      confirmButtonContent: 'Rebuild',
      confirmButtonType: 'danger',
    }))) return;
    try {
      if (what === 'stop') {
        const res = await api.workspaces.sandboxStop(p.id, p);
        toast.success(res.stopped ? `Sandbox for “${p.name}” stopped` : `Sandbox for “${p.name}” will stop when the work using it finishes`);
      } else {
        await api.workspaces.rebuildContainer(p.id, p);
        toast.success(`Container for “${p.name}” rebuilt`);
      }
    } catch (e) {
      toast.error(e instanceof Error ? e.message : `Failed to ${what} the sandbox.`);
    }
  }, [confirm]);

  const remove = useCallback(async (p: WorkspaceRow) => {
    if (!(await confirm({
      title: `Delete “${p.name}”?`,
      content: `This permanently deletes the working tree${p.storage_hint ? ` (${p.storage_hint})` : ''}. There is no backup. Deletion is blocked while sessions are linked.`,
      confirmButtonContent: 'Delete',
      confirmButtonType: 'danger',
    }))) return;
    try {
      await api.workspaces.delete(p.id, p);
      reload();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : 'Failed to delete the workspace.');
    }
  }, [confirm, reload]);

  const columns = useMemo<Column<WorkspaceRow>[]>(() => [
    { header: 'Workspace', id: 'name', rowHeader: true, width: 'growCollapse', minWidth: 120, renderCell: p => <OverflowText>{p.name}</OverflowText> },
    { header: 'Owner', id: 'owner', width: 'growCollapse', minWidth: 100, maxWidth: 220, renderCell: p => <OwnerCell ownerId={p.owner_id} ownerOf={ownerOf} labelFor={labelFor} /> },
    { header: 'Sandbox', id: 'sandbox', width: 'growCollapse', minWidth: 90, maxWidth: 180, renderCell: p => <OverflowText>{p.sandbox}</OverflowText> },
    { header: 'Storage', id: 'storage', width: 'growCollapse', minWidth: 140, renderCell: p => <OverflowText fullText={p.storage_hint}>{volumeOf(p.storage_hint) || p.storage_hint || '—'}</OverflowText> },
    { header: 'Sessions', id: 'sessions', width: 'auto', minWidth: 90, renderCell: p => <span className="list-nowrap">{p.session_count ?? 0}</span> },
    // The list is newest first, so the date it sorts on is on the row.
    { header: 'Created', id: 'created', width: 'auto', minWidth: 130, renderCell: p => <span className="list-nowrap">{p.created_at ? formatTime(p.created_at) : ''}</span> },
    actionsColumn<WorkspaceRow>(p => (
      <RowMenu label={`Actions for ${p.name}`}>
        <ActionList.Item onSelect={() => { void act(p, 'stop'); }}>Stop sandbox</ActionList.Item>
        {/* Rebuild replaces the compute and keeps the tree — offered only
            where the sandbox row declares it (`supports.rebuild`). */}
        {p.rebuildable && (
          <ActionList.Item variant="danger" onSelect={() => { void act(p, 'rebuild'); }}>Rebuild container</ActionList.Item>
        )}
        <ActionList.Item variant="danger" onSelect={() => { void remove(p); }}>Delete</ActionList.Item>
      </RowMenu>
    )),
  ], [remove, act, ownerOf, labelFor]);

  return (
    <AdminListPage
      titleId="admin-workspaces-title"
      title="Workspaces"
      description="Deleting a workspace permanently deletes its files and the volume or sandbox that stores them."
      what="workspaces"
      rows={workspaces}
      error={error}
      onRetry={reload}
      columns={columns}
      compact={p => <InlineMeta mode="dot">
        <bdi>{ownerLabel(labelFor, p.owner_id)}</bdi>
        {p.sandbox && <bdi>{p.sandbox}</bdi>}
      </InlineMeta>}
      match={(p, q) => `${p.name || ''} ${ownerLabel(labelFor, p.owner_id)} ${p.sandbox} ${p.storage_hint || ''}`.toLowerCase().includes(q)}
      empty={{ icon: FileDirectoryIcon, heading: 'No workspaces', text: 'Working trees list here as members create them.' }}
    />
  );
}

export default WorkspacesPanel;

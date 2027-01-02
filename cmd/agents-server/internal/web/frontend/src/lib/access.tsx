import { createContext, useContext } from 'react';

// ReadOnlyContext is true in a settings dialog opened by a member: the server
// refuses them every write, so panels offer none. Scoped panels gate per row
// with canEditRow.
export const ReadOnlyContext = createContext(false);

export function useReadOnly(): boolean {
  return useContext(ReadOnlyContext);
}

// A row of the five scoped entities: scope decides who sees it, owner_id
// names its creator — permanent, kept across scope flips.
export interface ScopedRow {
  revision?: string;
  scope?: string;
  owner_id?: string;
}

// The owner edits what they created; an admin additionally edits any global
// row, NOT another user's private row.
export function canEditRow(isAdmin: boolean, meId: string | undefined, row: ScopedRow): boolean {
  if (!!meId && row.owner_id === meId) return true;
  return isAdmin && row.scope === 'global';
}

// Delete additionally lets an admin remove any row, foreign private included.
export function canDeleteRow(isAdmin: boolean, meId: string | undefined, row: ScopedRow): boolean {
  return isAdmin || canEditRow(isAdmin, meId, row);
}

// Whether the caller may demote (unpublish) this row: the admin, or its
// author. Promotion is admin-only.
export function canDemoteRow(isAdmin: boolean, meId: string | undefined, row: ScopedRow): boolean {
  return isAdmin || (!!meId && row.owner_id === meId);
}

// Whether `holder` (the config being edited) may REFERENCE `row`, the picker-side
// mirror of the server's RefVisible: a global holder only global rows, a private
// holder those plus its owner's own.
export function canReference(holder: ScopedRow, row: ScopedRow): boolean {
  if (holder.scope === 'global') return row.scope === 'global';
  return row.scope === 'global' || (!!row.owner_id && row.owner_id === holder.owner_id);
}

// Administrators can inspect other private agents but cannot run them.
export function canRunAgent(meId: string | undefined, agent: ScopedRow & { behavior?: { purpose?: string } }): boolean {
  return !agent.behavior?.purpose && canReference({ owner_id: meId }, agent);
}

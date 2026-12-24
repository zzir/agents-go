import type { ScopedRow } from '@/lib/access';

export interface ListFilter {
  mine: boolean;
  meId?: string;
  query: string;
}

// Search only the displayed fields, never the entire config.
export function searchRows<T>(rows: T[], query: string, text: (row: T) => string): T[] {
  const q = query.trim().toLowerCase();
  return q ? rows.filter(r => text(r).toLowerCase().includes(q)) : rows;
}

export function filterRows<T extends ScopedRow>(rows: T[], f: ListFilter, text: (row: T) => string): T[] {
  const visible = f.mine ? rows.filter(r => !!f.meId && r.owner_id === f.meId) : rows;
  return searchRows(visible, f.query, text);
}

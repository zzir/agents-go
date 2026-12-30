import { useMemo, useRef, useState, type CSSProperties, type ReactNode, type RefObject } from 'react';
import { ActionList, ActionMenu, Button, IconButton, Link } from '@primer/react';
import { DataTable, Table, type Column, type UniqueRow } from '@primer/react/experimental';
import { HubEmpty } from '@/components/HubEmpty';
import { KebabHorizontalIcon, SearchIcon } from '@primer/octicons-react';
import { Disclosure } from '@/components/Disclosure';
import { ListToolbar } from '@/components/ListToolbar';
import { LoadError } from '@/components/LoadError';
import { Loading } from '@/components/Loading';
import { ListPagination } from '@/components/ListPagination';
import { useCompactTable } from '@/components/useCompactTable';
import { PAGE_SIZE, usePage } from '@/lib/hooks';
import './list-table.css';

interface ListTableProps<T extends UniqueRow> {
  // Labels the table; the element with this id is the page's heading.
  labelledBy: string;
  rows: T[];
  // A column's `minWidth` (px) floors its track and their sum floors the table,
  // which then scrolls sideways inside Primer's ScrollableRegion.
  columns: Column<T>[];
  // On narrow screens show a summary under the row header, or fewer columns
  // when the rows still need to be compared as a table.
  compact?: ((row: T) => ReactNode) | Column<T>[];
  // Client-side search over the rows; the page resets with the query.
  search?: { placeholder: string; match: (row: T, q: string) => boolean };
  actions?: ReactNode;
  // A cursor proves one more page exists, without knowing the full count.
  // Search only covers the rows loaded so far.
  cursor?: { loadMore?: () => Promise<boolean>; busy: boolean };
  // What stands in for the table while there is nothing at all.
  empty: ReactNode;
  loading?: boolean;
  // A failed read, said above the rows with Retry — never the empty state,
  // never a toast (invariant 79). `what` is the list's plural noun.
  what?: string;
  error?: string | null;
  onRetry?: () => void;
}

// The floor for a table whose columns declare no minimum: below it 4–6
// nowrap columns collapse onto each other.
const DEFAULT_MIN_WIDTH = 560;

function tableMinWidth<T extends UniqueRow>(columns: Column<T>[]): number {
  let sum = 0;
  for (const c of columns) {
    const w = typeof c.minWidth === 'number' ? c.minWidth : parseFloat(String(c.minWidth ?? ''));
    if (Number.isFinite(w)) sum += w;
  }
  return Math.max(sum, DEFAULT_MIN_WIDTH);
}

// Reuse the table's row header, cells and menu so expanding a summary never
// loses a field or exposes actions that are unavailable in the full table.
function CompactList<T extends UniqueRow>({ labelledBy, rows, columns, summary }: {
  labelledBy: string;
  rows: T[];
  columns: Column<T>[];
  summary: (row: T) => ReactNode;
}) {
  const title = columns.find(c => c.rowHeader);
  const menu = columns.find(c => c.id === 'actions');
  const fields = columns.filter(c => c !== title && c !== menu);
  return (
    <ul className="Box list-compact" aria-labelledby={labelledBy}>
      {rows.map(row => (
        <li className="Box-row" key={row.id}>
          <Disclosure variant="plain" label={(
            <span className="list-summary">
              {title?.renderCell?.(row)}
              <span className="list-summary-meta">{summary(row)}</span>
            </span>
          )}>
            <dl>
              {fields.map(c => (
                <div key={c.id}>
                  <dt>{typeof c.header === 'function' ? c.header() : c.header}</dt>
                  <dd>{c.renderCell?.(row)}</dd>
                </div>
              ))}
            </dl>
          </Disclosure>
          {menu?.renderCell?.(row)}
        </li>
      ))}
    </ul>
  );
}

// Keep search and actions in the same toolbar as the resource lists.
export function ListTable<T extends UniqueRow>({ labelledBy, rows, columns, compact, search, actions, cursor, empty, loading, what, error, onRetry }: ListTableProps<T>) {
  const [query, setQuery] = useState('');
  const filter = useRef<HTMLInputElement>(null);
  const q = query.trim().toLowerCase();
  const filtered = useMemo(() => q && search ? rows.filter(r => search.match(r, q)) : rows, [rows, q, search]);
  const page = usePage(filtered, PAGE_SIZE);
  const pageCount = page.count + (!q && cursor?.loadMore ? 1 : 0);
  const changePage = async (index: number) => {
    if (index === page.count) {
      if (!await cursor?.loadMore?.()) return;
      // The user may have started a new search during the request.
      if (filter.current?.value.trim()) return;
    }
    page.setIndex(index);
    filter.current?.scrollIntoView?.({ block: 'start' });
  };
  const minWidth = useMemo(() => tableMinWidth(columns), [columns]);
  // The actions column uses the width of its button and two gutters.
  const { container, compact: narrow } = useCompactTable(Math.max(640, minWidth + 60));
  const summary = narrow && typeof compact === 'function' ? compact : null;
  const visibleColumns = narrow && Array.isArray(compact) ? compact : columns;

  const failed = error ? <LoadError what={what ?? 'the list'} error={error} onRetry={onRetry} /> : null;
  let body: ReactNode;
  if (failed && filtered.length === 0) {
    body = null;
  } else if (loading && rows.length === 0) {
    body = summary
      ? <div className="Box list-table-empty"><Loading kind="list" /></div>
      : <Table.Skeleton aria-labelledby={labelledBy} columns={visibleColumns} cellPadding="spacious" rows={4} />;
  } else if (rows.length === 0) {
    body = <div className="list-table-empty">{empty}</div>;
  } else if (filtered.length === 0) {
    body = (
      <div className="list-table-empty">
        <HubEmpty icon={SearchIcon} title="No matching results" actions={
          <Button size="small" onClick={() => { setQuery(''); page.setIndex(0); filter.current?.focus(); }}>Clear search</Button>
        }>{cursor?.loadMore ? 'Try another search or search older entries.' : 'Try another search.'}</HubEmpty>
      </div>
    );
  } else if (summary) {
    body = <CompactList labelledBy={labelledBy} rows={page.items} columns={columns} summary={summary} />;
  } else {
    body = <DataTable aria-labelledby={labelledBy} data={page.items} columns={visibleColumns} cellPadding="spacious" />;
  }

  return (
    <>
      {(search || actions) && (
        <ListToolbar inputRef={filter} search={search && {
          placeholder: search.placeholder, value: query,
          onChange: value => { setQuery(value); page.setIndex(0); },
        }}>
          {cursor && rows.length > 0 && (cursor.busy || (q && cursor.loadMore)) && (
            <span className="list-table-status" role="status">
              {cursor.busy ? 'Loading…' : (
                <Link as="button" type="button" onClick={() => void cursor.loadMore?.()}>Search older entries</Link>
              )}
            </span>
          )}
          {actions}
        </ListToolbar>
      )}
      {failed}
      {body && (
        <Table.Container ref={container} className="list-table"
          style={{ '--list-table-min': visibleColumns === columns ? `${minWidth}px` : '0px' } as CSSProperties}>
          {body}
          <ListPagination label={`Pages for ${what ?? 'this list'}`} index={page.index} count={pageCount}
            busy={cursor?.busy} onChange={changePage} />
        </Table.Container>
      )}
    </>
  );
}

// Align menus to the end of a table row or the start of an inline action bar.
export function RowMenu({ label, anchorRef, disabled, align = 'end', width = 'small', children }: {
  label: string;
  anchorRef?: RefObject<HTMLButtonElement | null>;
  disabled?: boolean;
  align?: 'start' | 'end';
  width?: 'auto' | 'small';
  children: ReactNode;
}) {
  return (
    <ActionMenu anchorRef={anchorRef}>
      <ActionMenu.Anchor>
        <IconButton icon={KebabHorizontalIcon} variant="invisible" size="small" aria-label={label} disabled={disabled} />
      </ActionMenu.Anchor>
      <ActionMenu.Overlay width={width} align={align}>
        <ActionList>{children}</ActionList>
      </ActionMenu.Overlay>
    </ActionMenu>
  );
}

// The trailing actions column: unlabeled, sized to its one button.
export function actionsColumn<T extends UniqueRow>(render: (row: T) => ReactNode): Column<T> {
  return { header: '', id: 'actions', width: 'auto', align: 'end', renderCell: render };
}

import type { ReactNode } from 'react';
import { DataTable, Table, type Column, type UniqueRow } from '@primer/react/experimental';
import { ChevronDownIcon } from '@primer/octicons-react';
import { actionsColumn } from '@/components/ListTable';
import { OverflowText } from '@/components/OverflowText';
import { InlineMeta } from '@/components/InlineMeta';
import { ResourceDescription } from '@/components/ResourceRow';
import { Loading } from '@/components/Loading';
import { useCompactTable } from '@/components/useCompactTable';
import './resource-row.css';

export interface ResourceTableProps<T extends UniqueRow> {
  rows: T[];
  getRowId?: (row: T) => string;
  nameHeader: string;
  name: (row: T) => ReactNode;
  leading?: (row: T) => ReactNode;
  details: { header: string; width: string; renderCell: (row: T) => string }[];
  actions: (row: T) => ReactNode;
}

// The same filtered records and actions appear in both layouts, without pagination.
export function ResourceTable<T extends UniqueRow & { description?: string }>({
  labelledBy, loading, rows, getRowId, nameHeader, name, leading, details, actions,
}: ResourceTableProps<T> & {
  labelledBy: string;
  loading?: boolean;
}) {
  const { container, compact } = useCompactTable();

  const identity = (row: T) => (
    <div className="resource-identity">
      {leading?.(row)}
      <div className="resource-row-main">
        {name(row)}
        {compact ? (
          <InlineMeta mode="dot" className="resource-summary">
            {details.map(({ header, renderCell }) => {
              const text = renderCell(row);
              return text && <OverflowText key={header}>{text}</OverflowText>;
            })}
          </InlineMeta>
        ) : row.description && <ResourceDescription>{row.description}</ResourceDescription>}
      </div>
    </div>
  );
  const columns: Column<T>[] = [
    { header: nameHeader, id: 'name', rowHeader: true, width: 'growCollapse', renderCell: identity },
    ...details.map(({ header, width, renderCell }) => ({
      header, width, id: header, renderCell: (row: T) => <OverflowText>{renderCell(row)}</OverflowText>,
    })),
    actionsColumn(actions),
  ];

  const compactRow = (row: T) => {
    const menu = actions(row);
    // Built-in rules have no menu or detail page to reveal their description.
    const expand = !menu && row.description;
    return (
      <li key={getRowId ? getRowId(row) : row.id} className="Box-row" aria-description={expand ? undefined : row.description}>
        {expand ? (
          <details className="resource-description">
            <summary>{identity(row)}<ChevronDownIcon /></summary>
            <div>{row.description}</div>
          </details>
        ) : <>{identity(row)}{menu}</>}
      </li>
    );
  };

  return (
    <div ref={container} className="resource-list resource-table">
      {compact ? (
        loading ? <div className="Box"><Loading kind="list" /></div> : (
          <ul className="Box resource-compact" aria-labelledby={labelledBy}>
            {rows.map(compactRow)}
          </ul>
        )
      ) : (
        <Table.Container>
          {loading
            ? <Table.Skeleton aria-labelledby={labelledBy} columns={columns} cellPadding="spacious" rows={4} />
            : <DataTable aria-labelledby={labelledBy} data={rows} columns={columns} getRowId={getRowId} cellPadding="spacious" />}
        </Table.Container>
      )}
    </div>
  );
}

import { Pagination } from '@primer/react';

interface ListPaginationProps {
  label: string;
  index: number;
  count: number;
  busy?: boolean;
  onChange: (index: number) => void;
}

// Lists use zero-based indices. Cursor-backed lists only need to know
// whether one more page exists, so no page numbers or total are shown.
export function ListPagination({ label, index, count, busy, onChange }: ListPaginationProps) {
  if (count < 2) return null;
  return (
    <Pagination className="list-pagination" aria-label={label} aria-busy={busy}
      currentPage={index + 1} pageCount={count} showPages={false}
      hrefBuilder={() => window.location.hash}
      onPageChange={(event, number) => {
        event.preventDefault();
        if (!busy) onChange(number - 1);
      }} />
  );
}

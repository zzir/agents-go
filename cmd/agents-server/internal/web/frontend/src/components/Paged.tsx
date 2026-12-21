import { useRef, type ReactNode } from 'react';
import { ListPagination } from '@/components/ListPagination';

/** A workflow list and its pager share a scroll target in both layouts. */
export function Paged({ page, label, busy, children }: {
  page: { index: number; count: number; setIndex: (index: number) => void };
  label: string;
  busy?: boolean;
  children: ReactNode;
}) {
  const top = useRef<HTMLDivElement>(null);
  return (
    <div className="hub-paged" ref={top}>
      {children}
      <ListPagination label={label} index={page.index} count={page.count} busy={busy}
        onChange={index => {
          page.setIndex(index);
          top.current?.scrollIntoView?.({ block: 'start' });
        }} />
    </div>
  );
}

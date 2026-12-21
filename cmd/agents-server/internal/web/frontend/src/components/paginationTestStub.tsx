import type { PaginationProps } from '@primer/react';

// Keep the same navigation contract in jsdom without loading Primer's CSS.
export function PaginationStub({ currentPage, pageCount, onPageChange, showPages, hrefBuilder, ...rest }: PaginationProps) {
  return (
    <nav {...rest} data-show-pages={String(showPages)}>
      <a rel="prev" href={currentPage > 1 ? hrefBuilder?.(currentPage - 1) : undefined}
        onClick={currentPage > 1 ? e => onPageChange?.(e, currentPage - 1) : undefined}>Previous</a>
      <a rel="next" href={currentPage < pageCount ? hrefBuilder?.(currentPage + 1) : undefined}
        onClick={currentPage < pageCount ? e => onPageChange?.(e, currentPage + 1) : undefined}>Next</a>
    </nav>
  );
}

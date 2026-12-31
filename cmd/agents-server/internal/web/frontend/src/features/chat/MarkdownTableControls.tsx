import { useLayoutEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { Button, Dialog, IconButton } from '@primer/react';
import { ChevronDownIcon, ChevronLeftIcon, ChevronRightIcon, ChevronUpIcon, ScreenFullIcon } from '@primer/octicons-react';

const LONG_CELL_LINES = 5;

function CellToggle() {
  const [expanded, setExpanded] = useState(false);
  return (
    <button type="button" className="md-cell-toggle" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
      {expanded ? <>Show less <ChevronUpIcon size={12} /></> : <>Show more <ChevronDownIcon size={12} /></>}
    </button>
  );
}

// Observe only long text candidates. Links must remain reachable by keyboard,
// and the height of an image or equation says nothing about its line count.
function CellControls({ table }: { table: HTMLTableElement }) {
  const [long, setLong] = useState<Set<HTMLElement>>(() => new Set());
  useLayoutEffect(() => {
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(entries => {
      let changed = false;
      for (const { target } of entries) {
        const cell = target as HTMLElement;
        const line = parseFloat(getComputedStyle(cell).lineHeight);
        const over = cell.scrollHeight > LONG_CELL_LINES * line + 1;
        if (over === cells.has(cell)) continue;
        if (over) cells.add(cell);
        else cells.delete(cell);
        changed = true;
      }
      if (changed) setLong(new Set(cells));
    });
    const cells = new Set<HTMLElement>();
    for (const cell of table.querySelectorAll<HTMLElement>('.md-cell')) {
      if (!cell.querySelector('a, img, input, .katex, math, svg')) observer.observe(cell);
    }
    return () => observer.disconnect();
  }, [table]);
  return [...long].map(cell => {
    const td = cell.closest('td')!;
    return createPortal(<CellToggle />, td, `${td.closest('tr')!.rowIndex}-${td.cellIndex}`);
  });
}

function tableSize(table: HTMLTableElement) {
  const rows = table.tBodies[0]?.rows.length ?? 0;
  const columns = table.tHead?.rows[0]?.cells.length ?? 0;
  return `${rows} ${rows === 1 ? 'row' : 'rows'} · ${columns} ${columns === 1 ? 'column' : 'columns'}`;
}

function ExpandedTable({ source, onClose }: { source: HTMLTableElement; onClose: () => void }) {
  const scroller = useRef<HTMLDivElement>(null);
  const [copy, setCopy] = useState<HTMLTableElement | null>(null);
  useLayoutEffect(() => {
    // Copy the sanitized, labeled DOM without moving the reader's original table.
    const refresh = () => {
      const table = source.cloneNode(true) as HTMLTableElement;
      table.querySelectorAll('.md-cell-toggle').forEach(button => button.remove());
      scroller.current!.replaceChildren(table);
      setCopy(table);
    };
    refresh();
    // IM names may resolve while the dialog is open.
    const observer = new MutationObserver(refresh);
    observer.observe(source, { subtree: true, characterData: true });
    return () => observer.disconnect();
  }, [source]);
  return (
    <div className="markdown-body md-table md-table-expanded" onKeyDownCapture={event => {
      // A navigation tooltip can consume Escape before it reaches the dialog.
      if (event.key === 'Escape') {
        event.stopPropagation();
        onClose();
      }
    }}>
      <div ref={scroller} className="md-table-scroll" role="region" aria-label="Table contents" tabIndex={0} />
      {copy && <TableNavigation table={copy} expanded />}
    </div>
  );
}

function TableNavigation({ table, expanded = false }: { table: HTMLTableElement; expanded?: boolean }) {
  const scroll = table.parentElement!;
  const opener = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const [edges, setEdges] = useState({ left: false, right: false });
  useLayoutEffect(() => {
    const update = () => {
      const max = scroll.scrollWidth - scroll.clientWidth;
      const left = max > 1 && scroll.scrollLeft > 0.5;
      const right = max > 1 && max - scroll.scrollLeft > 0.5;
      setEdges(prev => prev.left === left && prev.right === right ? prev : { left, right });
    };
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(update);
    observer?.observe(table);
    observer?.observe(scroll);
    scroll.addEventListener('scroll', update, { passive: true });
    update();
    return () => {
      observer?.disconnect();
      scroll.removeEventListener('scroll', update);
    };
  }, [scroll, table]);
  const move = (direction: number) => {
    const pinned = expanded ? table.rows[0].cells[0].offsetWidth : 0;
    scroll.scrollBy({ left: direction * (scroll.clientWidth - pinned) * 0.75 });
  };
  return (
    <>
      {(edges.left || edges.right) && (
        <div className="md-table-actions" data-more={edges.right}>
          <IconButton type="button" size="small" variant="invisible" aria-label="Scroll left" icon={ChevronLeftIcon}
            disabled={!edges.left} onClick={() => move(-1)} />
          <IconButton type="button" size="small" variant="invisible" aria-label="Scroll right" icon={ChevronRightIcon}
            disabled={!edges.right} onClick={() => move(1)} />
          {!expanded && <>
            <span>{tableSize(table)}</span>
            <Button type="button" ref={opener} size="small" variant="invisible" leadingVisual={ScreenFullIcon}
              aria-haspopup="dialog" onClick={() => setOpen(true)}>Expand table</Button>
          </>}
        </div>
      )}
      {open && <Dialog title={`Table · ${tableSize(table)}`} width={1240} className="md-table-dialog" returnFocusRef={opener}
        position={{ narrow: 'fullscreen', regular: 'center' }} onClose={() => setOpen(false)}>
        <ExpandedTable source={table} onClose={() => setOpen(false)} />
      </Dialog>}
    </>
  );
}

export function MarkdownTableControls({ table }: { table: HTMLTableElement }) {
  return <><CellControls table={table} /><TableNavigation table={table} /></>;
}

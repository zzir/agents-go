import { useLayoutEffect, useRef, useState, type MouseEvent } from 'react';

// Links and disclosure headers already have an action for reading the full text.
export function previewOverflow({ currentTarget: el }: MouseEvent<HTMLElement>) {
  if (el.scrollWidth > el.clientWidth) el.title = el.textContent || '';
  else el.removeAttribute('title');
}

// Share one observer across the cells in a long table.
const measurements = new WeakMap<Element, () => void>();
const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(entries => {
  for (const { target } of entries) measurements.get(target)?.();
});

// A clipped read-only value can be expanded without a mouse or a detail page.
export function OverflowText({ children, className = '', fullText }: {
  children?: string;
  className?: string;
  fullText?: string;
}) {
  const ref = useRef<HTMLSpanElement>(null);
  const [clipped, setClipped] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const full = fullText || children;
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el || expanded || el.closest('button, a, summary, [role="button"]')) return;
    const measure = () => {
      const text = el.firstElementChild || el;
      setClipped(text.scrollWidth > text.clientWidth || full !== children);
    };
    measure();
    measurements.set(el, measure);
    observer?.observe(el);
    return () => {
      measurements.delete(el);
      observer?.unobserve(el);
    };
  }, [children, full, expanded]);

  return (
    <span ref={ref} className={`list-clip ${className}`} onMouseEnter={clipped ? undefined : previewOverflow}>
      {clipped ? (
        <button type="button" className="list-value" title={expanded ? undefined : full}
          aria-expanded={expanded} onClick={() => setExpanded(!expanded)}
          onKeyDown={e => {
            if (expanded && e.key === 'Escape') {
              e.stopPropagation();
              setExpanded(false);
            }
          }}>
          {expanded ? full : children}
        </button>
      ) : children}
    </span>
  );
}

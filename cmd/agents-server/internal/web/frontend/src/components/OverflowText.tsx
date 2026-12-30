import { useLayoutEffect, useRef, useState, type MouseEvent } from 'react';

// Links and disclosure headers already have an action for reading the full text.
export function previewOverflow({ currentTarget: el }: MouseEvent<HTMLElement>) {
  if (el.scrollWidth > el.clientWidth) el.title = el.textContent || '';
  else el.removeAttribute('title');
}

// Share one observer across list and table values.
const measurements = new WeakMap<Element, () => void>();
const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(entries => {
  for (const { target } of entries) measurements.get(target)?.();
});

// Inline disclosures and card previews share the same overflow measurement.
export function useTextOverflow<T extends HTMLElement>(value: string | undefined, {
  fullText = value, expanded, multiline = false,
}: {
  fullText?: string;
  expanded?: boolean;
  multiline?: boolean;
} = {}) {
  const ref = useRef<T>(null);
  const [clipped, setClipped] = useState(false);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el || expanded || el.parentElement?.closest('button, a, summary, [role="button"]')) return;
    const measure = () => {
      const text = el.firstElementChild || el;
      const overflows = text.scrollWidth > text.clientWidth || (multiline && text.scrollHeight > text.clientHeight);
      setClipped(overflows || fullText !== value);
    };
    measure();
    measurements.set(el, measure);
    observer?.observe(el);
    return () => {
      measurements.delete(el);
      observer?.unobserve(el);
    };
  }, [value, fullText, expanded, multiline]);
  return { ref, clipped };
}

// A clipped read-only value can be expanded without a mouse or a detail page.
export function OverflowText({ children, className = '', fullText }: {
  children?: string;
  className?: string;
  fullText?: string;
}) {
  const [expanded, setExpanded] = useState(false);
  const full = fullText || children;
  const { ref, clipped } = useTextOverflow<HTMLSpanElement>(children, { fullText: full, expanded });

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

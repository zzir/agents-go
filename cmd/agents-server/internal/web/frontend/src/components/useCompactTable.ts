import { useCallback, useState } from 'react';

// Measure the available column, including changes when a kept-alive tab reopens.
export function useCompactTable(breakpoint = 640) {
  const [compact, setCompact] = useState(false);
  const container = useCallback((el: HTMLDivElement | null) => {
    if (!el) return;
    const measure = (width: number) => {
      if (width > 0) setCompact(width < breakpoint);
    };
    measure(el.clientWidth);
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(([entry]) => measure(entry.contentRect.width));
    observer.observe(el);
    return () => observer.disconnect();
  }, [breakpoint]);
  return { container, compact };
}

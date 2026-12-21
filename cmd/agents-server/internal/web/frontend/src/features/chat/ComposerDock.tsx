import { useEffect, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from 'react';
import { IconButton } from '@primer/react';
import { ArrowDownIcon } from '@primer/octicons-react';
import { ChecklistChip } from '@/features/chat/ChecklistChip';
import { ThinkingDots } from '@/features/chat/ThinkingDots';

interface ComposerDockProps {
  // Whether the transcript follows its bottom (useScrollToBottom's isSticky).
  following: boolean;
  transcriptRef: RefObject<HTMLElement | null>;
  responding: boolean;
  onJump: () => void;
  children: ReactNode;
}

// The dock floats over the transcript. Reading back only changes the Jump
// button, leaving the draft and its tools in place (invariant 95).
export function ComposerDock({ following, transcriptRef, responding, onJump, children }: ComposerDockProps) {
  const dockRef = useRef<HTMLDivElement>(null);
  const startRef = useRef<HTMLDivElement>(null);
  const dockH = useRef(0);
  const [away, setAway] = useState(false);

  // Once a third of the visible transcript lies below the view, keep Jump
  // until the transcript follows the bottom again.
  useEffect(() => {
    if (following) { setAway(false); return; }
    const el = transcriptRef.current;
    if (!el || away) return;
    const check = () => {
      const dist = el.scrollHeight - el.scrollTop - el.clientHeight;
      if (dist > (el.clientHeight - dockH.current) / 3) setAway(true);
    };
    check();
    el.addEventListener('scroll', check, { passive: true });
    // Content arriving below moves the bottom away with no scroll event.
    const ro = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(check);
    ro?.observe(el);
    if (el.firstElementChild) ro?.observe(el.firstElementChild);
    return () => {
      el.removeEventListener('scroll', check);
      ro?.disconnect();
    };
  }, [following, away, transcriptRef]);

  // Keep room for the whole dock, up to the checklist chip when present.
  useLayoutEffect(() => {
    const el = dockRef.current;
    const start = startRef.current;
    const area = el?.parentElement;
    if (!el || !start || !area || typeof ResizeObserver === 'undefined') return;
    const measure = () => {
      dockH.current = start.offsetHeight ? el.getBoundingClientRect().bottom - start.getBoundingClientRect().top : el.offsetHeight;
      area.style.setProperty('--dock-h', `${dockH.current}px`);
    };
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    ro.observe(start);
    return () => { ro.disconnect(); area.style.removeProperty('--dock-h'); };
  }, []);

  return (
    <div ref={dockRef} className="composer-dock">
      <div className="composer-dock-float">
        <div ref={startRef} className="composer-dock-start"><ChecklistChip /></div>
        {!following && away && (
          <IconButton
            size="small"
            icon={responding ? ThinkingDots : ArrowDownIcon}
            aria-label={responding ? 'Responding — jump to latest' : 'Jump to latest'}
            className="dock-chip dock-jump"
            onClick={onJump}
          />
        )}
      </div>
      <div className="composer-dock-col">{children}</div>
    </div>
  );
}

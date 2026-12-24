import { useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { IconButton, CounterLabel } from '@primer/react';
import { XIcon } from '@primer/octicons-react';
import type { Icon } from '@primer/octicons-react';
import { useNarrow, useResizablePane } from '@/lib/hooks';

// One width for every Inspector lens: switching lenses keeps the size.
const WIDTH_KEY = 'inspectorWidth';
const DEFAULT_WIDTH = 440;
const MIN_WIDTH = 280;
const MAX_WIDTH = 960;
const MIN_CHAT_WIDTH = 360;

interface SidePanelProps {
  icon: Icon;
  title: string;
  /** Header badge: a count for list panels, a formatted value ("37%") where a bare number would read as one. */
  count?: number | string;
  onClose: () => void;
  children: ReactNode;
}

/** Generic resizable right-docked panel shell: icon/title/count header, close
 * button, scrollable body, drag-to-resize handle (mirrors the sidebar's). Any
 * detail view (trace runs, an image, a diff) opens in it. */
export function SidePanel({ icon: PanelIcon, title, count, onClose, children }: SidePanelProps) {
  const panel = useRef<HTMLDivElement>(null);
  const narrow = useNarrow();
  const [space, setSpace] = useState(0);
  useLayoutEffect(() => {
    const parent = panel.current?.parentElement;
    if (!parent || narrow) return;
    const measure = () => setSpace(parent.clientWidth);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(parent);
    return () => observer.disconnect();
  }, [narrow]);

  const overlay = narrow || (space > 0 && space < MIN_WIDTH + MIN_CHAT_WIDTH);
  const max = overlay || !space ? MAX_WIDTH : Math.min(MAX_WIDTH, space - MIN_CHAT_WIDTH);
  const { width, dragging, handleProps } = useResizablePane({ storageKey: WIDTH_KEY, min: MIN_WIDTH, max, defaultWidth: DEFAULT_WIDTH, edge: 'right' });

  // Keep the transcript mounted at its scroll position but out of the tab order.
  useLayoutEffect(() => {
    const chat = panel.current?.parentElement?.querySelector<HTMLElement>(':scope > .chat-content');
    if (!overlay || !chat) return;
    chat.inert = true;
    return () => { chat.inert = false; };
  }, [overlay]);

  return (
    <div ref={panel} className={overlay ? 'side-panel side-panel-overlay' : 'side-panel'} style={overlay ? undefined : { width }}
      role="region" aria-label={title}
      onKeyDown={e => {
        if (e.key === 'Escape' && !e.defaultPrevented && e.currentTarget.contains(e.target as Node)) {
          e.preventDefault();
          onClose();
        }
      }}>
      {!overlay && (
        <div
          className={'side-panel-handle pane-resize-handle' + (dragging ? ' dragging' : '')}
          role="slider"
          aria-orientation="horizontal"
          aria-label={`Resize ${title} panel`}
          aria-valuemin={MIN_WIDTH}
          aria-valuemax={max}
          aria-valuenow={width}
          aria-valuetext={`${title} panel width ${width} pixels`}
          tabIndex={0}
          {...handleProps}
        />
      )}
      <div className="side-panel-header">
        <div className="side-panel-title">
          <PanelIcon size={16} />
          <h2 className="side-panel-title-text" tabIndex={-1}>{title}</h2>
          {count !== undefined && <CounterLabel>{count}</CounterLabel>}
        </div>
        <IconButton icon={XIcon} variant="invisible" aria-label="Close" onClick={onClose} />
      </div>
      <div className="side-panel-body">
        {children}
      </div>
    </div>
  );
}

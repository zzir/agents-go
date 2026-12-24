import { useRef, useState } from 'react';
import { Dialog, IconButton, type DialogProps } from '@primer/react';
import { ScreenFullIcon, ScreenNormalIcon } from '@primer/octicons-react';

// Primer handles narrow screens. Resize the same dialog on desktop so its
// focus, edits and in-flight work survive both transitions.
export function useExpandableDialog({ title, label, narrow, size }: {
  title: string;
  label: string;
  narrow: boolean;
  size: { width: string; height: string };
}) {
  const [expanded, setExpanded] = useState(false);
  const dialogTitle = useRef<HTMLHeadingElement>(null);
  const desktopSize = expanded
    ? { width: '100dvw', height: '100dvh', maxWidth: 'none', maxHeight: 'none', borderRadius: 0, boxShadow: 'none' }
    : size;
  const dialogProps = {
    title,
    initialFocusRef: dialogTitle,
    height: 'auto',
    position: { narrow: 'fullscreen', regular: 'center' },
    style: narrow ? undefined : desktopSize,
    renderHeader: ({ dialogLabelId, onClose }) => (
      <Dialog.Header className="expandable-dialog-header" onKeyDown={event => {
        // Escape should reach the close handler even with a header tooltip visible.
        if (event.key !== 'Escape') return;
        event.stopPropagation();
        onClose('escape');
      }}>
        <Dialog.Title id={dialogLabelId} ref={dialogTitle} tabIndex={-1}>{title}</Dialog.Title>
        {!narrow && (
          <IconButton
            variant="invisible"
            icon={expanded ? ScreenNormalIcon : ScreenFullIcon}
            aria-label={expanded ? `Restore ${label}` : `Expand ${label}`}
            tooltipDirection={expanded ? 'sw' : 's'}
            onClick={() => setExpanded(value => !value)}
          />
        )}
        <Dialog.CloseButton onClose={() => onClose('close-button')} />
      </Dialog.Header>
    ),
  } satisfies Partial<DialogProps>;
  return { dialogProps, expanded };
}

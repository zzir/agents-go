import { useLayoutEffect, useRef, type ReactNode } from 'react';
import { Stack } from '@primer/react';

// Each view owns its scroller. Keep the list mounted, including site-setting
// drafts and any manual run request waiting for an acknowledgement.
export function HubPages({ hidden, notice, detail, children }: {
  hidden?: boolean; notice?: ReactNode; detail?: ReactNode; children: ReactNode;
}) {
  const backTo = useRef<HTMLElement | null>(null);
  const panel = useRef<HTMLDivElement>(null);
  const open = !!detail;
  useLayoutEffect(() => {
    if (open) panel.current?.focus();
    else backTo.current?.focus({ preventScroll: true });
  }, [open]);
  return (
    <>
      <div className="hub-view" hidden={hidden || open} onFocus={e => {
        if (e.currentTarget.contains(e.target)) backTo.current = e.target;
      }}>
        <div className="hub-content">
          <Stack gap="normal">{!open && notice}{children}</Stack>
        </div>
      </div>
      {open && <div className="hub-view" hidden={hidden} tabIndex={-1} ref={panel}>
        <div className="hub-content">
          <Stack gap="normal">{notice}{detail}</Stack>
        </div>
      </div>}
    </>
  );
}

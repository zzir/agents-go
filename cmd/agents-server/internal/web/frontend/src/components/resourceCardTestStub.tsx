import type { ComponentProps, ReactNode } from 'react';
import { createPortal } from 'react-dom';

const Root = ({ children, onClick }: ComponentProps<'div'>) => <div onClick={onClick}>{children}</div>;

// jsdom cannot hit-test the pseudo-element used by Primer's full-card button.
function Button({ fullCardHitArea = false, ...props }: ComponentProps<'button'> & { fullCardHitArea?: boolean }) {
  return <button type="button" data-full-card-hit-area={fullCardHitArea} {...props} />;
}

export const CardStub = Object.assign(Root, { Icon: () => null, Button, Description: 'p', Metadata: 'div', Action: 'div' });

export const cardPrimerStub = {
  Tooltip: ({ children, text, type }: { children: ReactNode; text: string; type: string }) =>
    <span data-tip={text} data-tip-type={type}>{children}</span>,
  AnchoredOverlay: ({ renderAnchor, open, onOpen, overlayProps, children }: {
    renderAnchor: (props: ComponentProps<'button'>) => ReactNode;
    open: boolean;
    onOpen: () => void;
    overlayProps: ComponentProps<'div'>;
    children: ReactNode;
  }) => <>
    {renderAnchor({ onClick: onOpen, 'aria-expanded': open })}
    {open && createPortal(<div role={overlayProps.role} aria-label={overlayProps['aria-label']}>{children}</div>, document.body)}
  </>,
};

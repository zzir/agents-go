import type { ReactNode } from 'react';
import type { Icon } from '@primer/octicons-react';
import { Blankslate } from '@primer/react/experimental';

export function HubEmpty({ icon: Icon, title, children, actions }: {
  icon: Icon; title: ReactNode; children?: ReactNode; actions?: ReactNode;
}) {
  return (
    <div className="Box">
      <Blankslate>
        <Blankslate.Visual><Icon size={24} /></Blankslate.Visual>
        <Blankslate.Heading>{title}</Blankslate.Heading>
        {children && <Blankslate.Description>{children}</Blankslate.Description>}
        {actions && <div className="hub-empty-actions mobile-actions">{actions}</div>}
      </Blankslate>
    </div>
  );
}

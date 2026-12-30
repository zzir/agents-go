import { useState, type ReactNode } from 'react';
import { IconButton } from '@primer/react';
import { ArrowLeftIcon } from '@primer/octicons-react';
import { InlineMeta } from '@/components/InlineMeta';

interface LensHeadProps {
  onBack: () => void;
  /** Names the list lens the arrow leads back to: "Back to tasks". */
  backLabel: string;
  /** What the list row shows before its label: the status dot, a kind mark. */
  marks?: ReactNode;
  id: string;
  /** Lead with a subject when available. Keep the ID and its action in details. */
  subject?: string;
  idAction?: ReactNode;
  /** Run outcomes and flags, just before the actions. */
  tags?: ReactNode;
  separateTags?: boolean;
  /** What the item is doing right now; gives way before the figures. */
  activity?: string;
  /** The row's right end, dot-joined: what the item took. */
  figures?: string[];
  /** After the figures: the item's buttons. */
  actions?: ReactNode;
  separateActions?: boolean;
  /** A tab row, when the lens has views. */
  children?: ReactNode;
}

/** Keep the back row aligned with IM. Secondary controls wrap below it (invariant 94). */
export function LensHead({ onBack, backLabel, marks, id, subject, idAction, tags, separateTags, activity, figures, actions, separateActions, children }: LensHeadProps) {
  const [expanded, setExpanded] = useState(false);
  const title = subject || id;
  return (
    <div className="lens-chrome">
      <div className="lens-head">
        <IconButton icon={ArrowLeftIcon} variant="invisible" size="small" aria-label={backLabel} tooltipDirection="se" onClick={onBack} />
        {marks}
        <button type="button" className="lens-head-id" title={title} aria-expanded={expanded}
          aria-label={`Details for ${title}`} onClick={() => setExpanded(!expanded)}>{title}</button>
        {activity && <span className="lens-head-activity" title={activity}>{activity}</span>}
        <span className="lens-head-spacer" />
        {!separateTags && tags}
        <InlineMeta mode="dot" className="lens-head-fig">{figures}</InlineMeta>
        {!separateActions && actions && <span className="lens-actions">{actions}</span>}
      </div>
      {expanded && <div className="lens-identity">
        {subject && <div>{subject}</div>}
        <code>{id}</code>{idAction}
        {activity && <div>{activity}</div>}
      </div>}
      {separateTags && <div className="lens-extra-tags">{tags}</div>}
      {separateActions ? (
        <div className="lens-controls">
          {children}
          <div className="lens-extra-actions">{actions}</div>
        </div>
      ) : children}
    </div>
  );
}

import { OverflowText } from '@/components/OverflowText';
import type { UserLabel } from '@/lib/owners';
import './admin.css';

// OwnerCell names a row's author the way every admin table does; a row with no
// author (a global row stamped before ownership) says so quietly.
export function OwnerCell({ ownerId, ownerOf, labelFor }: {
  ownerId?: string;
  ownerOf: (id?: string) => UserLabel | undefined;
  labelFor: (id?: string) => string;
}) {
  if (!ownerId) return <span className="list-clip owner-none">no author</span>;
  const owner = ownerOf(ownerId);
  // Name and email both, as the Members table shows a person: members can
  // share a name, and the email is the identity accounts merge on.
  if (owner?.name && owner.email) {
    return (
      <span className="list-person-text">
        <OverflowText>{owner.name}</OverflowText>
        <OverflowText className="account-muted">{owner.email}</OverflowText>
      </span>
    );
  }
  return <OverflowText>{owner?.name || owner?.email || labelFor(ownerId)}</OverflowText>;
}

// ownerLabel is the text form of the same, for search and confirmations.
export const ownerLabel = (labelFor: (id?: string) => string, ownerId?: string) =>
  ownerId ? labelFor(ownerId) : 'no author';

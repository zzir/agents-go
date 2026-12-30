import { IconButton } from '@primer/react';
import { SyncIcon } from '@primer/octicons-react';

export function RefreshButton({ label, loading, onRefresh }: {
  label: string; loading: boolean; onRefresh: () => void;
}) {
  return (
    <IconButton className="list-refresh" icon={SyncIcon} variant="invisible"
      aria-label={label} aria-busy={loading} disabled={loading} onClick={() => onRefresh()} />
  );
}

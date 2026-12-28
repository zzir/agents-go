import { Button, Flash } from '@primer/react';
import './load-error.css';

/** A list that failed to load says so above its rows, with Retry (invariant 79).
 * `what` is the list's plural noun ("agents", "MCP servers"). */
export function LoadError({ what, error, onRetry }: { what: string; error: string; onRetry?: () => void }) {
  return (
    <Flash variant="danger" className="load-error mobile-actions">
      <div className="load-error-text">
        <strong>Could not load {what}</strong><span className="sr-only">: </span>
        <div>{error}</div>
      </div>
      {onRetry && <Button size="small" onClick={() => onRetry()}>Retry</Button>}
    </Flash>
  );
}

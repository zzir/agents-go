import { Button } from '@primer/react';
import { LoadError } from '@/components/LoadError';
import { api } from '@/lib/api';
import { useApi } from '@/lib/hooks';
import { useMe } from '@/lib/me';
import { readyForChat } from '@/lib/providers';

// composerGate says whether the composer can send, from the agent list as
// useApi delivers it: null is a list not in hand, an empty array a workbench
// with no agent — the first-mile card's one case. `blocked` is the disabled
// textarea's placeholder.
export type ComposerGate =
  | { state: 'ready'; blocked?: undefined }
  | { state: 'loading' | 'error' | 'none'; blocked: string };

export function composerGate(agentConfigs: { id: string }[] | null, error: string | null): ComposerGate {
  if (agentConfigs === null) {
    return error
      ? { state: 'error', blocked: 'Agents could not be loaded — reload to retry' }
      : { state: 'loading', blocked: 'Loading agents…' };
  }
  if (agentConfigs.length === 0) return { state: 'none', blocked: 'Create an agent in Settings to start' };
  return { state: 'ready' };
}

// Only an empty workbench needs this lookup. Settings shares the same cache.
export function FirstMileCard({ onSettingsOpen }: { onSettingsOpen: (tab: string, source: 'setup') => void }) {
  const { me } = useMe();
  const { data, error, reload } = useApi(api.providers.list, [], 'providers');
  const ready = data?.some(p => readyForChat(p, me?.id));
  return (
    <div className="first-mile mobile-actions" role="region" aria-label="Getting started">
      <h2 className="first-mile-title">Set up your first session</h2>
      {error && <LoadError what="providers" error={error} onRetry={reload} />}
      {!data && !error && <span role="status">Loading providers…</span>}
      {data && <>
        <p className="first-mile-detail">{ready
          ? 'Choose a model and name your agent. Your first message starts the session.'
          : 'Use an API key or sign in to ChatGPT. Then name your agent and send your first message.'}</p>
        <Button variant="primary" onClick={() => onSettingsOpen(ready ? 'agents' : 'providers', 'setup')}>
          {ready ? 'Create an agent' : 'Connect a model'}
        </Button>
      </>}
    </div>
  );
}

import { useEffect, useState } from 'react';
import { Button, CounterLabel, Dialog, Flash, Link, Stack } from '@primer/react';
import { Disclosure } from '@/components/Disclosure';
import { InlineMeta } from '@/components/InlineMeta';
import { LoadError } from '@/components/LoadError';
import { canReviewMemory, MemoryChange } from '@/features/chat/MemoryChange';
import { api, type ApiSchemas } from '@/lib/api';
import { invalidate, useApi } from '@/lib/hooks';
import { MEMORY_MUTATIONS } from '@/lib/protocol';
import { formatTime } from '@/lib/time';
import { toast } from '@/lib/toast';

type Proposal = Required<ApiSchemas['store.IMMemoryProposal']>;
const key = 'im:memory-proposals';

function Review({ proposal, name, onClose }: { proposal: Proposal; name: string; onClose: () => void }) {
  const [saving, setSaving] = useState(false);
  const [stale, setStale] = useState(false);
  const [error, setError] = useState('');
  const preview = { ...proposal.preview, path: proposal.preview?.path || '' };
  const valid = MEMORY_MUTATIONS.has(proposal.tool_name) && canReviewMemory(proposal.tool_name, preview);
  const decide = async (approve: boolean) => {
    if (saving || (approve && (!valid || stale))) return;
    setSaving(true);
    setError('');
    try {
      await api.im.decideMemory(proposal.id, approve);
      onClose();
      toast.success(approve ? 'Memory updated.' : 'Proposal rejected.');
    } catch (e) {
      const status = (e as { status?: number }).status;
      if (status === 409) setStale(true);
      else if (status === 404) {
        onClose();
        toast.warn('This proposal is no longer available.');
      } else setError((e as Error).message);
    } finally {
      setSaving(false);
      invalidate(key);
      invalidate('im:accounts');
    }
  };
  return (
    <Dialog title="Review memory change" className="mobile-actions" width="large"
      onClose={() => { if (!saving) onClose(); }} position={{ narrow: 'fullscreen', regular: 'center' }}
      footerButtons={[
        { content: 'Reject', disabled: saving, onClick: () => void decide(false) },
        { content: 'Approve', buttonType: 'primary', disabled: saving || stale || !valid, onClick: () => void decide(true) },
      ]}>
      <Stack gap="normal">
        <div><strong><bdi>{name}</bdi></strong> already replied in Slack. This decision only affects memory.</div>
        {preview.path.startsWith('chat/') && <span>Other threads in this channel share this file.</span>}
        {valid ? <MemoryChange tool={proposal.tool_name} preview={preview} />
          : <Flash variant="warning">The change could not be previewed.</Flash>}
        {stale && <Flash variant="warning">Reject this outdated proposal to dismiss it.</Flash>}
        {error && <Flash variant="danger">{error}</Flash>}
      </Stack>
    </Dialog>
  );
}

export function IMMemoryProposals({ accounts, openSession }: {
  accounts: ApiSchemas['handler.IMAccount'][]; openSession: (id: string) => void;
}) {
  const { data, error, reload } = useApi(api.im.memoryProposals, [], key);
  const [selected, setSelected] = useState('');
  // Keep full memory previews only while the connection owner is viewing this list.
  useEffect(() => () => invalidate(key), []);
  useEffect(() => {
    const now = Date.now();
    const next = Math.min(...(data || []).map(p => Date.parse(p.expires_at)).filter(t => t > now));
    if (!Number.isFinite(next)) return;
    const timer = window.setTimeout(() => invalidate(key), Math.min(next - now + 1000, 2 ** 31 - 1));
    return () => window.clearTimeout(timer);
  }, [data]);
  if (error) return <LoadError what="memory proposals" error={error} onRetry={reload} />;
  const names = new Map(accounts.filter(a => a.owned).map(a => [a.id, a.name]));
  const proposals = data?.filter(p => p.id && p.account_id && names.has(p.account_id));
  if (!proposals?.length) return null;
  const total = accounts.reduce((sum, a) => sum + (a.owned ? a.memory_pending || 0 : 0), 0);
  const current = proposals.find(p => p.id === selected);
  return (
    <Disclosure defaultOpen={proposals.length <= 3}
      label={<>Memory proposals <CounterLabel>{Math.max(total, proposals.length)}</CounterLabel></>}>
      {proposals.map(p => (
        <div className="Box-row im-account im-line" key={p.id}>
          <div className="im-main">
            <InlineMeta>
              <strong><bdi>{names.get(p.account_id)}</bdi></strong>
              <code><bdi>{p.preview?.path || p.tool_name}</bdi></code>
            </InlineMeta>
            <div className="im-caption">
              {p.session_id && <Link as="button" type="button" onClick={() => openSession(p.session_id)}>Open conversation</Link>}
              {p.expires_at && <time dateTime={p.expires_at}>Expires {formatTime(p.expires_at)}</time>}
            </div>
          </div>
          <Button size="small" onClick={() => setSelected(p.id)}>Review</Button>
        </div>
      ))}
      {current && <Review key={current.id} proposal={current} name={names.get(current.account_id)!} onClose={() => setSelected('')} />}
    </Disclosure>
  );
}

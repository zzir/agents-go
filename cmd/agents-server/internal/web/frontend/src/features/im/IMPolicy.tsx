import type { HandlerImAccount, HandlerImIntervention, StoreImSitePolicy, StoreImSuspension } from '@/lib/api/types';
import { useState } from 'react';
import { Button, Checkbox, FormControl, TextInput, useConfirm } from '@primer/react';
import { api } from '@/lib/api';
import { invalidate, useApi } from '@/lib/hooks';
import { toast } from '@/lib/toast';

type Policy = StoreImSitePolicy;
type Control = HandlerImIntervention;

export function IMPolicy({ policy, accounts, holds }: {
  policy: Policy; accounts: HandlerImAccount[]; holds: StoreImSuspension[];
}) {
  const [open, setOpen] = useState(false);
  const [teams, setTeams] = useState(policy.teams?.join(', ') || '');
  const [providers, setProviders] = useState(policy.providers || []);
  const [limit, setLimit] = useState(String(policy.limit || 0));
  const [hours, setHours] = useState(String(policy.hours || 24));
  const [reason, setReason] = useState('');
  const [busy, setBusy] = useState(false);
  const confirm = useConfirm();
  const available = useApi(open ? api.providers.list : null, [], 'providers');
  async function save(change: () => Promise<unknown>) {
    setBusy(true);
    try {
      await change();
      invalidate('im:accounts');
      invalidate('im:schedules');
      setReason('');
      toast.success('Slack controls updated');
    } catch (e) { toast.error((e as Error).message); }
    finally { setBusy(false); }
  }
  function control(id: string, version: number, action: Control['action']) {
    const label = action === 'lift' ? 'Lift suspension' : action === 'release' ? 'Release installation' : 'Suspend';
    const content = action === 'lift' ? 'The owner must reconnect manually.' : action === 'release'
      ? 'Only disabled owners qualify. Delete credentials, schedules, delivery records and shared memory. Detached history stays private to the original owner. Suspensions remain.'
      : 'Stop work now and block this installation until an administrator lifts the suspension.';
    return <Button size="small" variant={action === 'lift' ? 'default' : 'danger'} disabled={busy || !reason.trim()}
      onClick={async () => {
        if (await confirm({ title: label + ' · ' + id.slice(0,8) + '?', content, confirmButtonContent: label }))
          void save(() => api.im.intervene({ id, version, action, reason }));
      }}>{label}</Button>;
  }
  return <details className="Box p-3 mb-3" onToggle={e => setOpen(e.currentTarget.open)}>
    <summary>Slack site controls</summary>
    {open && <div className="d-flex flex-column gap-3 mt-3">
      <FormControl><FormControl.Label>Allowed Slack team IDs for members</FormControl.Label>
        <TextInput block value={teams} onChange={e => setTeams(e.target.value)} />
        <FormControl.Caption>Separate IDs with commas. Leave blank for all workspaces. Removing access stops affected bots.</FormControl.Caption>
      </FormControl>
      <strong>Global providers for member bots</strong>
      {available.error && <span role="alert">Unable to load providers.</span>}
      {available.data?.filter(p => p.scope === 'global').map(p => <FormControl key={p.id}>
        <Checkbox checked={providers.includes(p.id!)} onChange={e => setProviders(e.target.checked ? [...providers, p.id!] : providers.filter(v => v !== p.id))}/>
        <FormControl.Label>{p.name}</FormControl.Label>
      </FormControl>)}
      <div className="im-actions">
        <FormControl><FormControl.Label>Requests per owner</FormControl.Label>
          <TextInput type="number" min={0} value={limit} onChange={e => setLimit(e.target.value)} /></FormControl>
        <FormControl><FormControl.Label>Window in hours</FormControl.Label>
          <TextInput type="number" min={1} max={8760} value={hours} onChange={e => setHours(e.target.value)} /></FormControl>
      </div>
      <div><Button disabled={busy || !available.data || !hours || !limit || (!!providers.length && +limit < 1)}
        onClick={() => void save(() => api.im.savePolicy({ version: policy.version, teams: teams.split(/[,\s]+/).filter(Boolean),
          providers: providers.filter(id => available.data?.some(p => p.id === id && p.scope === 'global')), limit: +limit, hours: +hours }))}>Save limits</Button></div>
      {(!!accounts.length || !!holds.length) && <FormControl><FormControl.Label>Reason for administrator action</FormControl.Label>
        <TextInput block value={reason} maxLength={240} onChange={e => setReason(e.target.value)} />
        <FormControl.Caption>Included in the audit log. Do not enter secrets.</FormControl.Caption>
      </FormControl>}
      {accounts.map(a => <div key={a.id} className="im-actions">
        <span>{a.id?.slice(0,8)} · {a.status}</span>
        {!holds.some(h => h.account_id === a.id) && control(a.id!, a.version!, 'suspend')}
        {!a.enabled && !a.owned && control(a.id!, a.version!, 'release')}
      </div>)}
      {holds.map(h => <div key={h.account_id} className="im-actions">
        <span>{h.account_id?.slice(0,8)} · Suspended</span>{control(h.account_id!, h.version!, 'lift')}
      </div>)}
    </div>}
  </details>;
}

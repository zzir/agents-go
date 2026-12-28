import { useRunnableAgents } from '@/lib/useRunnableAgents';
import { useLayoutEffect, useRef, useState } from 'react';
import { ActionList, ActionMenu, Button, Dialog, Heading, IconButton, Label, RelativeTime, Select, Stack, TextInput, Textarea, useConfirm } from '@primer/react';
import { ClockIcon, KebabHorizontalIcon, KeyIcon, PencilIcon, PlayIcon, StopIcon, TrashIcon, WebhookIcon, WorkflowIcon, ZapIcon } from '@primer/octicons-react';
import { api } from '@/lib/api';
import { invalidate, useApi, useCopy } from '@/lib/hooks';
import { nameOf, type Named } from '@/lib/named';
import { fc, seg } from '@/lib/form';
import { formatTime } from '@/lib/time';
import { toast } from '@/lib/toast';
import { sessionTitle } from '@/lib/sessionTitle';
import { BADGE } from '@/lib/badges';
import { Disclosure } from '@/components/Disclosure';
import { FormActions } from '@/components/FormActions';
import { HubEditor } from '@/components/HubEditor';
import { HubEmpty } from '@/components/HubEmpty';
import { previewOverflow } from '@/components/OverflowText';
import { InlineMeta } from '@/components/InlineMeta';
import { LoadError } from '@/components/LoadError';
import { Loading } from '@/components/Loading';
import { UnsavedForm } from '@/components/UnsavedForm';
import { AgentAvatar } from '@/components/AgentAvatar';
import { AgentPicker } from '@/components/AgentPicker';
import { scheduleSummary, zonePrefix } from '@/features/im/imTiming';
import { SessionPicker, UnboundHint, withPickedSession } from '@/features/sessions/SessionPicker';
import { CronField } from './CronField';
import { useServerInfo } from '@/features/settings/serverInfo';
import { UnsavedContext } from '@/lib/unsaved';
import { useUnsavedRegistry } from '@/lib/useUnsavedRegistry';
import './triggers.css';

// A trigger starts work without a session asking (a cron schedule, or a signed
// webhook call) into the session it names, with a brief written in advance; its
// target is a workflow execution or an agent turn run as a message of the session.
export interface Trigger {
  id: string;
  target: 'workflow' | 'agent';
  workflow_id?: string;
  agent_config_id?: string;
  session_id: string;
  kind: 'cron' | 'webhook';
  brief: string;
  schedule?: string;
  enabled: boolean;
  last_fired_at?: string;
  // When the schedule next fires (enabled cron triggers only).
  next_fire_at?: string;
  // The task (a workflow) or run (an agent turn) the last fire started.
  last_started_id?: string;
  last_error?: string;
  // The secret is in the response that minted it (create, rotate) and never
  // again; the hint is its tail.
  secret?: string;
  secret_hint?: string;
  hook_path?: string;
}

interface TriggerFields {
  target: 'workflow' | 'agent';
  workflow_id: string;
  agent_config_id: string;
  kind: 'cron' | 'webhook';
  schedule: string;
  session_id: string;
  brief: string;
}

// Switching back to the original target should ignore a pick now hidden.
function triggerValues(form: TriggerFields) {
  return {
    ...form,
    workflow_id: form.target === 'workflow' ? form.workflow_id : undefined,
    agent_config_id: form.target === 'agent' ? form.agent_config_id : undefined,
    schedule: form.kind === 'cron' ? form.schedule : '',
  };
}

// SecretBox shows a freshly minted webhook secret, once, with what a caller
// needs: the URL, the two headers, and a signing example.
export function SecretBox({ trigger }: { trigger: Trigger }) {
  // The row that rotated this secret may be well below the top of the list.
  const box = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => { box.current?.scrollIntoView({ block: 'nearest' }); }, [trigger]);
  const { copied, copy: copyText } = useCopy();
  const url = window.location.origin + (trigger.hook_path || '');
  const copy = (what: string, text: string) => copyText(text, what);
  const example = [
    `TS=$(date +%s)`,
    `BODY='{"event":"example"}'`,
    `SIG=$(printf '%s.%s' "$TS" "$BODY" | openssl dgst -sha256 -hmac '${trigger.secret}' | sed 's/^.* //')`,
    `curl -X POST '${url}' -H "X-Timestamp: $TS" -H "X-Signature-256: $SIG" -d "$BODY"`,
  ].join('\n');
  return (
    <div className="wf-secret-box" ref={box}>
      <div className="wf-secret-title">Signing secret — shown once. Copy it now.</div>
      <div className="wf-secret-row"><code>{trigger.secret}</code>
        <Button size="small" onClick={() => copy('secret', trigger.secret || '')}>{copied === 'secret' ? 'Copied' : 'Copy'}</Button></div>
      <div className="wf-secret-row"><code>POST {url}</code>
        <Button size="small" onClick={() => copy('url', url)}>{copied === 'url' ? 'Copied' : 'Copy'}</Button></div>
      <div className="wf-run-hint">
        Send <code>X-Timestamp</code> (UNIX seconds, within 5 minutes) and <code>X-Signature-256</code> =
        hex HMAC-SHA256(secret, timestamp + "." + body). The body is appended to the brief as the payload.
      </div>
      <pre className="wf-secret-example">{example}</pre>
      <Button size="small" onClick={() => copy('example', example)}>{copied === 'example' ? 'Copied' : 'Copy example'}</Button>
    </div>
  );
}

// useTriggerActions is what every trigger list does with a row (enable, fire,
// rotate, edit, delete), one busy flag per trigger, plus the secret a rotation
// just minted.
export function useTriggerActions(reload: () => void, sessionName: (id: string) => string) {
  const confirm = useConfirm();
  const [busy, setBusy] = useState<Set<string>>(() => new Set());
  const [minted, setMinted] = useState<Trigger | null>(null);
  const [editing, setEditing] = useState<Trigger | 'new' | null>(null);
  const run = async (what: string, fn: () => Promise<unknown>, done?: string) => {
    setBusy(prev => new Set(prev).add(what));
    try {
      await fn();
      if (done) toast.success(done);
      reload();
    } catch (e) {
      toast.error((e as Error).message || 'Request failed');
    } finally {
      setBusy(prev => { const next = new Set(prev); next.delete(what); return next; });
    }
  };
  return {
    busy: (what: string) => busy.has(what),
    run,
    minted,
    editing,
    setEditing,
    saved: (t: Trigger, created: boolean) => {
      if (created && t.kind === 'webhook') setMinted(t);
      setEditing(null);
      reload();
    },
    toggle: (t: Trigger) => run(t.id, () => api.triggers.update(t.id, { ...t, enabled: !t.enabled })),
    fire: (t: Trigger) => run(t.id, async () => {
      const fired = await api.triggers.fire(t.id) as { task_id?: string; run_id?: string };
      const what = fired.task_id ? `task ${fired.task_id.slice(0, 8)}` : `run ${(fired.run_id || '').slice(0, 8)}`;
      toast.success(`Fired — ${what} started in "${sessionName(t.session_id)}"`);
    }),
    rotate: (t: Trigger) => run(t.id, async () => { setMinted(await api.triggers.rotateSecret(t.id) as Trigger); }, 'Secret rotated — the old one no longer works'),
    remove: async (t: Trigger) => {
      if (!await confirm({
        className: 'mobile-actions', title: 'Delete trigger?',
        content: 'It stops firing at once. Work it already started keeps running.',
        confirmButtonContent: 'Delete', confirmButtonType: 'danger',
      })) return;
      run(t.id, () => api.triggers.delete(t.id), 'Trigger deleted');
    },
  };
}

// TriggerListState is what every trigger list shows while it has no rows: the
// loading placeholder, the load error, or the empty state.
export function TriggerListState({ loading, error, onRetry, count }: { loading: boolean; error: string | null; onRetry: () => void; count: number }) {
  if (loading && !error && count === 0) return <Loading kind="list" />;
  if (error) return <LoadError what="triggers" error={error} onRetry={onRetry} />;
  if (count === 0) {
    return (
      <HubEmpty icon={ZapIcon} title="No triggers yet">
        Create a trigger to choose when to run and which session receives the results.
      </HubEmpty>
    );
  }
  return null;
}

export function triggerTiming(t: Trigger, timezone?: string) {
  if (t.kind === 'webhook') return 'Webhook';
  const rule = t.schedule || '';
  const summary = scheduleSummary(rule);
  if (summary === 'Custom cron') return rule;
  if (/(^| )@every /.test(rule)) return summary;
  const zone = zonePrefix(rule).split('=')[1]?.trim() || timezone || 'Server time';
  return `${summary} ${zone}`;
}

export function triggerStatus(t: Trigger) {
  return t.last_error ? 'Last trigger failed' : t.last_fired_at ? 'Triggered' : 'Never triggered';
}

// The last trigger records whether starting work succeeded. A run can still
// fail later. Keep its outcome in Runs, separate from this receipt.
export function TriggerRow({ t, sessionName, targetName, targetAvatar, timezone, actions }:
  { t: Trigger; sessionName: string; targetName?: string; targetAvatar?: string; timezone?: string; actions: ReturnType<typeof useTriggerActions> }) {
  const busy = actions.busy(t.id);
  const serverZone = t.kind === 'cron' && !zonePrefix(t.schedule || '') && timezone;
  const dot = !t.enabled ? 'var(--fgColor-muted)' : t.last_error ? 'var(--fgColor-danger)' : t.last_fired_at ? 'var(--fgColor-success)' : 'var(--fgColor-muted)';
  const KindIcon = t.kind === 'cron' ? ClockIcon : WebhookIcon;
  const kind = t.kind === 'cron' ? 'Cron' : 'Webhook';
  const ToggleIcon = t.enabled ? StopIcon : PlayIcon;
  return (
    <Disclosure as="div" variant="plain" className="disclosure-row hub-row wf-trigger-row" label={<>
      <div className="resource-row-main">
        <div className="resource-row-head">
          <span className="form-status-dot" style={{ background: dot }} aria-hidden />
          <span className="resource-row-title wf-trigger-title">
            {!targetName ? <KindIcon size={14} /> : t.target === 'agent'
              ? <AgentAvatar name={targetName} avatar={targetAvatar} size={20} /> : <WorkflowIcon size={14} />}
            <bdi className="list-clip" onMouseEnter={previewOverflow}>{targetName || kind}</bdi>
          </span>
          {targetName && <Label className="wf-trigger-kind" variant={BADGE.type}>{kind}</Label>}
          {!t.enabled && <Label variant="secondary">Disabled</Label>}
        </div>
        <InlineMeta className="resource-row-sub wf-trigger-summary">
          <span className="wf-trigger-context" onMouseEnter={previewOverflow}>
            {t.kind === 'cron' && <span title={t.schedule}>{triggerTiming(t, timezone)} →&nbsp;</span>}
            {targetName && t.kind === 'webhook' && <span className="wf-trigger-webhook">Webhook →&nbsp;</span>}
            <bdi>{sessionName}</bdi>
          </span>
          <span className={t.last_error ? 'wf-trigger-error' : undefined}>
            {triggerStatus(t)}
            {t.last_fired_at && <> <RelativeTime datetime={t.last_fired_at} /></>}
          </span>
        </InlineMeta>
      </div>
      <div className="resource-row-actions" onClick={e => e.stopPropagation()}>
        <Button size="small" variant="invisible" leadingVisual={PlayIcon} className={!t.enabled ? 'wf-trigger-off' : undefined}
          disabled={busy || !t.enabled} onClick={() => actions.fire(t)}>Run now</Button>
        <ActionMenu>
          <ActionMenu.Anchor>
            <IconButton icon={KebabHorizontalIcon} size="small" variant="invisible" aria-label={`Actions for ${targetName || kind} in ${sessionName}`} disabled={busy} />
          </ActionMenu.Anchor>
          <ActionMenu.Overlay>
            <ActionList>
              <ActionList.Item onSelect={() => actions.setEditing(t)}>
                <ActionList.LeadingVisual><PencilIcon /></ActionList.LeadingVisual>
                Edit
              </ActionList.Item>
              <ActionList.Item onSelect={() => actions.toggle(t)}>
                <ActionList.LeadingVisual><ToggleIcon /></ActionList.LeadingVisual>
                {t.enabled ? 'Disable' : 'Enable'}
              </ActionList.Item>
              {t.kind === 'webhook' && <ActionList.Item onSelect={() => actions.rotate(t)}>
                <ActionList.LeadingVisual><KeyIcon /></ActionList.LeadingVisual>
                Rotate secret
              </ActionList.Item>}
              <ActionList.Divider />
              <ActionList.Item variant="danger" onSelect={() => actions.remove(t)}>
                <ActionList.LeadingVisual><TrashIcon size={20} /></ActionList.LeadingVisual>
                Delete
              </ActionList.Item>
            </ActionList>
          </ActionMenu.Overlay>
        </ActionMenu>
      </div>
    </>}>
      <div className="hub-row-detail wf-trigger-detail">
        <InlineMeta className="wf-trigger-meta">
          <span><KindIcon size={12} /> <code className="wf-trigger-when">{t.kind === 'cron' ? t.schedule : t.hook_path}</code></span>
          {serverZone && <span>Server time {serverZone}</span>}
          {t.kind === 'cron' && t.enabled && t.next_fire_at && (
            <span>Next <time dateTime={t.next_fire_at}>{formatTime(t.next_fire_at)}</time></span>
          )}
          {t.kind === 'webhook' && t.secret_hint && <span>Secret <code>{t.secret_hint}</code></span>}
        </InlineMeta>
        {t.brief && <div className="wf-trigger-brief">{t.brief}</div>}
        {t.last_fired_at && <InlineMeta className="wf-trigger-meta">
          <span>Last attempt <time dateTime={t.last_fired_at}>{formatTime(t.last_fired_at, 'long')}</time></span>
          {t.last_started_id && <span>{t.target === 'agent' ? 'Run' : 'Task'} <code>{t.last_started_id.slice(0, 8)}</code></span>}
        </InlineMeta>}
        {t.last_error && <div className="wf-trigger-meta wf-trigger-error">{t.last_error}</div>}
      </div>
    </Disclosure>
  );
}

// TriggerForm creates or edits one trigger: what to start (fixed when the form
// belongs to one workflow), what fires it, where, and the brief. onSaved gets
// the row (a new webhook's with its secret, once) and whether it was created.
export function TriggerForm({ fixedWorkflow, sessionId, initial, timezone, onSaved, onCancel }: {
  fixedWorkflow?: Named | null;
  sessionId: string | null;
  initial?: Trigger | null;
  timezone?: string;
  onSaved: (t: Trigger, created: boolean) => void;
  onCancel: () => void;
}) {
  const { data: workflows } = useApi<Named[]>(() => fixedWorkflow ? Promise.resolve([fixedWorkflow]) : api.workflows.list() as Promise<Named[]>);
  const { data: agents } = useRunnableAgents<Named>();
  const [busy, setBusy] = useState(false);
  const [original] = useState<TriggerFields>(() => initial ? {
    target: initial.target, workflow_id: initial.workflow_id || '', agent_config_id: initial.agent_config_id || '',
    kind: initial.kind, schedule: initial.schedule || '', session_id: initial.session_id, brief: initial.brief || '',
  } : {
    target: 'workflow', workflow_id: fixedWorkflow?.id || '', agent_config_id: '',
    kind: 'cron', schedule: '', session_id: sessionId || '', brief: '',
  });
  const [form, setForm] = useState(original);
  // Menu picks and segmented buttons don't dispatch native input events.
  const dirty = JSON.stringify(triggerValues(form)) !== JSON.stringify(triggerValues(original));
  const set = (patch: Partial<TriggerFields>) => setForm(f => ({ ...f, ...patch }));

  const agent = form.target === 'agent';
  const saveIssue = agent && !form.agent_config_id ? 'Choose an agent'
    : !agent && !form.workflow_id ? 'Choose a workflow'
    : !form.session_id ? 'Choose a session'
    : form.kind === 'cron' && !form.schedule.trim() ? 'Enter a schedule' : undefined;
  // "New session" is made here, on Save, named after what the trigger starts;
  // a refused trigger takes it back (invariant 69).
  const save = async () => {
    setBusy(true);
    const newSession = () => api.sessions.create({
      name: sessionTitle(agent ? nameOf(agents, form.agent_config_id) : nameOf(workflows, form.workflow_id), form.brief),
      ...(agent ? { agent_config_id: form.agent_config_id } : {}),
    });
    try {
      const saved = await withPickedSession(form.session_id, newSession, sessionId => {
        const fields = { ...triggerValues(form), session_id: sessionId };
        return (initial
          ? api.triggers.update(initial.id, { ...initial, ...fields })
          : api.triggers.create({ ...fields, enabled: true })) as Promise<Trigger>;
      });
      onSaved(saved, !initial);
      toast.success(initial ? 'Trigger saved' : 'Trigger added');
    } catch (e) {
      toast.error((e as Error).message || (initial ? 'Could not save the trigger' : 'Could not add the trigger'));
    } finally {
      setBusy(false);
    }
  };

  const fields = (
    <>
      <Stack as="section" className="hub-editor-section" gap="normal">
        <Heading as="h3" variant="small">Target</Heading>
        {!fixedWorkflow && seg('Start', form.target, [['workflow', 'Workflow'], ['agent', 'Agent turn']],
          target => set({ target: target as TriggerFields['target'] }))}
        <div className="hub-field-pair">
          {fixedWorkflow
            ? fc('Workflow', <TextInput block disabled value={fixedWorkflow.name || fixedWorkflow.id.slice(0, 8)} />)
            : agent
              ? fc('Agent', <AgentPicker block agents={agents || []} value={form.agent_config_id}
                  onChange={agent_config_id => set({ agent_config_id })} />, 'The agent uses the session’s sandbox.', { missing: !form.agent_config_id })
              : fc('Workflow', <Select block value={form.workflow_id} onChange={e => set({ workflow_id: e.target.value })}>
                  <Select.Option value="">Select a workflow…</Select.Option>
                  {(workflows || []).map(w => <Select.Option key={w.id} value={w.id}>{w.name || w.id.slice(0, 8)}</Select.Option>)}
                </Select>, null, { missing: !form.workflow_id })}
          {fc('Session', <SessionPicker value={form.session_id} onChange={session_id => set({ session_id })} />,
            agent ? 'The agent receives the brief as a message in this session.' : 'Each run reports its results to this session.', { missing: !form.session_id })}
        </div>
        <UnboundHint key={form.session_id} sessionId={form.session_id} what={agent ? 'the turn' : 'each run'} />
      </Stack>
      <Stack as="section" className="hub-editor-section" gap="normal">
        <Heading as="h3" variant="small">Timing</Heading>
        {initial
          ? fc('Trigger type', <TextInput block disabled value={form.kind === 'cron' ? 'Schedule' : 'Webhook'} />,
              'Create a new trigger to change its type.')
          : seg('Trigger type', form.kind, [['cron', 'Schedule'], ['webhook', 'Webhook']],
              kind => set({ kind: kind as TriggerFields['kind'] }),
              form.kind === 'webhook' ? 'Copy the signing secret after you create this trigger. It appears only once.' : null)}
        {form.kind === 'cron' && <CronField value={form.schedule} timezone={timezone} onChange={schedule => set({ schedule })} />}
      </Stack>
      <Stack as="section" className="hub-editor-section" gap="normal">
        <Heading as="h3" variant="small">Instructions</Heading>
        {fc('Brief', <Textarea block rows={6} value={form.brief}
          placeholder={agent ? 'What should the agent do each time?' : 'Include everything the workflow needs. It cannot read the session.'}
          onChange={e => set({ brief: e.target.value })} />,
          form.kind === 'webhook' ? 'The webhook payload is appended to the brief.' : null)}
      </Stack>
    </>
  );
  const actions = { saving: busy, saveDisabled: !dirty || !!saveIssue, saveIssue, onSave: () => void save(), onCancel };
  if (fixedWorkflow) {
    return (
      <UnsavedForm dirty={dirty}>
        <Stack gap="normal" className="wf-trigger-dialog">
          {fields}
          <FormActions {...actions} cancelDisabled={busy} saveLabel={initial ? 'Save changes' : 'Create trigger'} />
        </Stack>
      </UnsavedForm>
    );
  }
  return (
    <HubEditor parent="Triggers" title={initial ? 'Edit trigger' : 'New trigger'} dirty={dirty}
      saveLabel={initial ? 'Save changes' : 'Create trigger'} {...actions}>
      {fields}
    </HubEditor>
  );
}

// Reuse the Triggers view's rows and form for one workflow.
export function TriggersDialog({ workflowId, workflowName, sessionId, onClose }:
  { workflowId: string; workflowName: string; sessionId: string | null; onClose: () => void }) {
  const { data: triggers, loading, error, reload } = useApi<Trigger[]>(() => api.triggers.listFor(workflowId) as Promise<Trigger[]>, [workflowId]);
  const { data: sessions } = useApi<Named[]>(() => api.sessions.list() as Promise<Named[]>, [], 'sessions');
  const { data: server } = useServerInfo();
  const sessionName = (id: string) => nameOf(sessions, id);
  // This list is scoped to one workflow. Refresh the kept-alive global
  // Triggers tab as well after a write.
  const actions = useTriggerActions(() => { reload(); invalidate('triggers'); }, sessionName);
  const { editing } = actions;
  const list = triggers || [];
  // One draft at a time. Both the dialog and its owning page guard it.
  const { registry, guardedClose } = useUnsavedRegistry('dialog');
  const close = () => void guardedClose(onClose);
  const title = !editing ? 'Triggers' : editing === 'new' ? 'New trigger' : 'Edit trigger';

  return (
    <Dialog className="mobile-actions" title={`${title} · ${workflowName}`} onClose={close} width="xlarge"
      footerButtons={editing ? undefined : [{ buttonType: 'default', content: 'Close', onClick: close }]}>
      <UnsavedContext value={registry}>
        {editing ? (
          <TriggerForm fixedWorkflow={{ id: workflowId, name: workflowName }} sessionId={sessionId}
            initial={editing === 'new' ? null : editing} timezone={server?.timezone}
            onCancel={() => actions.setEditing(null)} onSaved={actions.saved} />
        ) : (
          <Stack gap="normal">
            <div className="wf-trigger-heading">
              <div className="wf-run-hint">Start this workflow on a schedule or from a webhook.</div>
              <Button size="small" variant="primary" onClick={() => actions.setEditing('new')}>New trigger</Button>
            </div>
            {actions.minted && <SecretBox trigger={actions.minted} />}
            <TriggerListState loading={loading} error={error} onRetry={reload} count={list.length} />
            {list.length > 0 && (
              <div className="Box">
                {list.map(t => <TriggerRow key={t.id} t={t} sessionName={sessionName(t.session_id)}
                  timezone={server?.timezone} actions={actions} />)}
              </div>
            )}
          </Stack>
        )}
      </UnsavedContext>
    </Dialog>
  );
}

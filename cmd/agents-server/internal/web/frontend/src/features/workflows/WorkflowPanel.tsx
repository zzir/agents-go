import { remember } from '@/lib/recent';
import { useRunnableAgents } from '@/lib/useRunnableAgents';
import { useEffect, useRef, useState } from 'react';
import { ActionList, Button, PageHeader, Textarea, Select, Stack, Dialog } from '@primer/react';
import { DialogTarget } from '@/components/DialogTarget';
import { HubPages } from '@/components/HubPages';
import { previewOverflow } from '@/components/OverflowText';
import { InlineMeta } from '@/components/InlineMeta';
import { RefreshButton } from '@/components/RefreshButton';
import { ListToolbar } from '@/components/ListToolbar';
import { useCompactTable } from '@/components/useCompactTable';
import { UnsavedContext } from '@/lib/unsaved';
import { useUnsavedRegistry } from '@/lib/useUnsavedRegistry';
import { UnsavedForm } from '@/components/UnsavedForm';
import { Paged } from '@/components/Paged';
import { HubEmpty } from '@/components/HubEmpty';
import { LoadError } from '@/components/LoadError';
import { Loading } from '@/components/Loading';
import { PlayIcon, SearchIcon, WorkflowIcon } from '@primer/octicons-react';
import { api } from '@/lib/api';
import { PAGE_SIZE, useApi, useCrud, usePage } from '@/lib/hooks';
import { ReadOnlyContext, canDeleteRow, canDemoteRow, canEditRow } from '@/lib/access';
import { useMe } from '@/lib/me';
import { RowActionsMenu, ScopeBadge } from '@/components/CrudPanel';
import { fc } from '@/lib/form';
import { nameOf } from '@/lib/named';
import { TEMPLATES, WorkflowForm, type WorkflowFormData, type AgentRef } from './WorkflowForm';
import { toast } from '@/lib/toast';
import { branches, EdgeGraph, type Workflow, type WorkflowStep } from './graph';
import { Disclosure } from '@/components/Disclosure';
import { TriggersDialog } from '@/features/workflows/TriggersDialog';
import { NEW_SESSION, SessionPicker, withPickedSession } from '@/features/sessions/SessionPicker';
import { workspaceLabel } from '@/lib/binding';
import { useSandboxes, useWorkspaces } from '@/lib/useWorkspaces';
import './workflow-panel.css';
import './hub.css';

// RunDialog asks for the brief and the session to report back to (the one the
// person came from by default) and starts the workflow, as the agent's tool does.
// A session with no workspace bound is offered one: without it, no file or command tools.
export function RunDialog({ workflow, sessionId, onClose }: { workflow: Pick<Workflow, 'id' | 'name'>; sessionId: string | null; onClose: () => void }) {
  const { me } = useMe();
  const { registry, guardedClose } = useUnsavedRegistry('dialog');
  const pickerRef = useRef<HTMLButtonElement>(null);
  const briefRef = useRef<HTMLTextAreaElement>(null);
  const [defaultTarget] = useState(sessionId || '');
  const [target, setTarget] = useState(defaultTarget);
  const [input, setInput] = useState('');
  const [busy, setBusy] = useState(false);
  const close = () => { if (!busy) void guardedClose(onClose); };
  const { data: targetSession } = useApi<{ workspace_id?: string } | null>(
    () => (target && target !== NEW_SESSION ? api.sessions.get(target) as Promise<{ workspace_id?: string }> : Promise.resolve(null)), [target]);
  const { data: sandboxDefs } = useSandboxes();
  const { data: workspaces } = useWorkspaces();
  const [workspaceId, setWorkspaceId] = useState('');
  const unbound = target === NEW_SESSION || (!!target && !!targetSession && !targetSession.workspace_id);
  const workspace = (workspaces || []).find(p => p.id === workspaceId);
  // "New session" is made here, on Run, default-named (the start names it after
  // the workflow and brief); a refused start takes it back (invariant 69).
  const run = async () => {
    if (busy || !target) return;
    setBusy(true);
    try {
      await withPickedSession(target, () => api.sessions.create(), sessionId => {
        const body: { session_id: string; input: string; workspace_id?: string } = { session_id: sessionId, input: input.trim() };
        if (unbound && workspace) {
          body.workspace_id = workspace.id;
        }
        return api.workflows.run(workflow.id, body);
      });
      if (me?.id) remember(me.id, 'workflow', workflow.id);
      toast.success(`Started "${workflow.name}" in the background — the result comes back to the session`);
      onClose();
    } catch (e) {
      toast.error((e as Error).message || 'Could not start the workflow');
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog className="mobile-actions" title="Run workflow" onClose={close} width="large"
      initialFocusRef={defaultTarget ? briefRef : pickerRef}
      footerButtons={[
        { buttonType: 'default', content: 'Cancel', disabled: busy, onClick: close },
        { buttonType: 'primary', content: busy ? 'Starting…' : 'Run', onClick: run, disabled: busy || !target },
      ]}>
      <UnsavedContext value={registry}>
        <UnsavedForm dirty={!!input || target !== defaultTarget || !!workspaceId}>
          <Stack gap="normal">
            <DialogTarget action="run" name={workflow.name} />
            {fc('Session', <SessionPicker anchorRef={pickerRef} value={target} onChange={setTarget} />, 'Results are posted to this session.', { required: true })}
            {unbound && (
              fc('Workspace', <Select block value={workspaceId} onChange={e => setWorkspaceId(e.target.value)}>
                <Select.Option value="">None — no file or command tools</Select.Option>
                {(workspaces || []).filter(p => (sandboxDefs || []).some(sb => sb.id === p.sandbox_id))
                  .map(p => <Select.Option key={p.id} value={p.id}>{workspaceLabel(p.name, nameOf(sandboxDefs, p.sandbox_id))}</Select.Option>)}
              </Select>, 'Choosing a workspace connects it to this session.')
            )}
            {fc('Brief', <Textarea ref={briefRef} block aria-label="Brief" rows={5} value={input} onChange={e => setInput(e.target.value)}
              placeholder="What should this workflow do?" />, 'This workflow runs in a separate session. Include any context it needs.')}
          </Stack>
        </UnsavedForm>
      </UnsavedContext>
    </Dialog>
  );
}

export function WorkflowPanel({ sessionId, hidden }: { sessionId: string | null; hidden: boolean }) {
  // Scoped rows: any member creates (the row lands private, theirs); editing
  // follows canEditRow per row. While /auth/me loads, no write affordances.
  const { me, loading: meLoading } = useMe();
  const isAdmin = me?.role === 'admin';
  const canCreate = !meLoading;
  const rowEditable = (w: Workflow) => canEditRow(isAdmin, me?.id, w);
  const { items: workflows, loading, error, adding, editing, startAdd, startEdit, cancel, save, saving, remove, reload } =
    useCrud<Workflow, WorkflowFormData>(api.workflows, 'workflows');
  const { data: agents } = useRunnableAgents<AgentRef>();
  // A template pre-fills the add form; cleared when the form closes.
  const [template, setTemplate] = useState<WorkflowFormData | null>(null);
  const [running, setRunning] = useState<Workflow | null>(null);
  const [triggersFor, setTriggersFor] = useState<Workflow | null>(null);

  // Dialogs live in portals. Browser Back can switch tabs behind a modal,
  // so after the navigation guard accepts that move, close the portal too.
  useEffect(() => {
    if (hidden) { setRunning(null); setTriggersFor(null); }
  }, [hidden]);

  const agentName = (id: string) => nameOf(agents, id);
  // A step in the list goes by its name, or its agent's when it has none —
  // the summary line and the drawn chart agree.
  const stepName = (s: WorkflowStep) => s.name || agentName(s.agent_config_id);
  const closeForm = () => { setTemplate(null); cancel(); };
  const searchRef = useRef<HTMLInputElement>(null);
  const [search, setSearch] = useState('');
  const query = search.trim().toLowerCase();
  const visible = query ? workflows.filter(w =>
    [w.name, w.description, ...(w.steps || []).map(stepName)].some(text => text?.toLowerCase().includes(query))
  ) : workflows;
  const page = usePage(visible, PAGE_SIZE);
  const { container, compact } = useCompactTable(560);
  const changeSearch = (value: string) => {
    setSearch(value);
    page.setIndex(0);
  };

  const detail = editing ? (
    <ReadOnlyContext value={!rowEditable(editing)}>
      <WorkflowForm editing saving={saving} agents={agents} compact={compact}
        initial={{ name: editing.name, description: editing.description || '', steps: editing.steps || [], budget: editing.budget || {} }}
        onSave={save} onCancel={cancel}
        onDelete={async () => { if (await remove(editing.id, editing.name)) cancel(); }} />
    </ReadOnlyContext>
  ) : adding && (
    <WorkflowForm saving={saving} agents={agents} compact={compact} initial={template} onSave={save} onCancel={closeForm} />
  );

  return (
    <HubPages hidden={hidden} detail={detail} contentRef={container}>
      <PageHeader className="hub-page-header">
        <PageHeader.TitleArea variant="medium">
          <PageHeader.Title as="h2">Workflows</PageHeader.Title>
        </PageHeader.TitleArea>
        <PageHeader.Actions>
          <RefreshButton label="Refresh workflows" loading={loading} onRefresh={reload} />
        </PageHeader.Actions>
        <PageHeader.Description>
          Set up steps for agents to run in the background.
        </PageHeader.Description>
      </PageHeader>

      <ListToolbar inputRef={searchRef} search={{ placeholder: 'Search workflows', value: search, onChange: changeSearch }}>
        {canCreate && <Button size="small" variant="primary" onClick={() => { setTemplate(null); startAdd(); }}>New workflow</Button>}
      </ListToolbar>
      {error && <LoadError what="workflows" error={error} onRetry={reload} />}
      {!!workflows.length && !visible.length && !error && (
        <HubEmpty icon={SearchIcon} title="No matching workflows" actions={
          <Button size="small" onClick={() => { changeSearch(''); searchRef.current?.focus(); }}>Clear search</Button>
        }>Try another name, description or step.</HubEmpty>
      )}
      {!workflows.length && !error && (loading ? <Loading kind="list" /> : (
        <HubEmpty icon={WorkflowIcon} title="No workflows yet" actions={canCreate && (
          <div className="wf-templates">
            {TEMPLATES.map(t => (
              <Button key={t.key} size="small" onClick={() => { setTemplate(t.form()); startAdd(); }}>{t.label}</Button>
            ))}
          </div>
        )}>
          {canCreate ? 'Start from a template or create a workflow from scratch.' : 'Available workflows will appear here.'}
        </HubEmpty>
      ))}
      {visible.length > 0 && <Paged key={query} page={page} label="Workflow pages">
        <div className="Box">
          {/* The row is the toggle (a div header: it nests the buttons, whose
              clicks are stopped at their box); it opens on what the line
              leaves out — the words the agent matches a request against, and
              the sequence drawn. */}
          {page.items.map(w => {
            const steps = w.steps || [];
            // The full sequence already fits in a wrapping summary on phones.
            const drawGraph = steps.length > 0 && (!compact || branches(steps));
            const sequence = steps.map(stepName).join(' → ');
            return (
              <Disclosure key={w.id} as="div" variant="plain" className="disclosure-row hub-row wf-definition" label={<>
                <div className="resource-row-main">
                  <div className="resource-row-head">
                    <span className="resource-row-title list-clip" onMouseEnter={previewOverflow}>{w.name}</span>
                    <ScopeBadge row={w} meId={me?.id} />
                  </div>
                  <InlineMeta className="resource-row-sub wf-sequence">
                    <span>{steps.length} {steps.length === 1 ? 'step' : 'steps'}</span>
                    {sequence && <bdi className="list-clip" onMouseEnter={previewOverflow}>{sequence}</bdi>}
                  </InlineMeta>
                </div>
                <div className="resource-row-actions" onClick={e => e.stopPropagation()}>
                  <Button onClick={() => setRunning(w)} size="small" variant="invisible" leadingVisual={PlayIcon}
                    title="Run it, with a brief, into a session of your choice">
                    Run
                  </Button>
                  <RowActionsMenu name={w.name}
                    onEdit={() => startEdit(w)} editReadOnly={!rowEditable(w)}
                    scope={{ row: w, setScope: api.workflows.setScope, canPromote: isAdmin, canDemote: canDemoteRow(isAdmin, me?.id, w), onDone: reload }}
                    // Delete without edit: the admin on a foreign private row
                    // (remove carries the confirm dialog).
                    onDelete={!rowEditable(w) && canDeleteRow(isAdmin, me?.id, w)
                      ? () => void remove(w.id, w.name) : undefined}>
                    <ActionList.Item onSelect={() => setTriggersFor(w)}>Triggers</ActionList.Item>
                  </RowActionsMenu>
                </div>
              </>}>
                {(w.description || drawGraph) && <div className="hub-row-detail">
                  {w.description && <div className="wf-row-desc">{w.description}</div>}
                  {drawGraph && <EdgeGraph steps={steps} compact={compact} always label={stepName} />}
                </div>}
              </Disclosure>
            );
          })}
        </div>
      </Paged>}

      {running && <RunDialog workflow={running} sessionId={sessionId} onClose={() => setRunning(null)} />}
      {triggersFor && <TriggersDialog workflowId={triggersFor.id} workflowName={triggersFor.name} sessionId={sessionId} onClose={() => setTriggersFor(null)} />}
    </HubPages>
  );
}


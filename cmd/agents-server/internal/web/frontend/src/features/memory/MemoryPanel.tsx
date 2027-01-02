import type { HandlerMemoryFile, HandlerMemoryScope } from '@/lib/api/types';
import { useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { ActionList, Breadcrumbs, Button, Flash, Label, PageHeader, Stack, TextInput, Textarea, TreeView, useConfirm } from '@primer/react';
import { ChevronLeftIcon, CodeIcon, EyeIcon, FileIcon, PencilIcon, SyncIcon, TrashIcon } from '@primer/octicons-react';
import { AgentAvatar } from '@/components/AgentAvatar';
import { collidingNames } from '@/components/AgentPicker';
import { FormActions } from '@/components/FormActions';
import { InlineMeta } from '@/components/InlineMeta';
import { LoadError } from '@/components/LoadError';
import { Loading } from '@/components/Loading';
import { SplitButton } from '@/components/SplitButton';
import { UnsavedForm } from '@/components/UnsavedForm';
import { api, type MemoryScopeRef } from '@/lib/api';
import { slackPlace } from '@/lib/im';
import { useApi } from '@/lib/hooks';
import { useAsyncMarkdown } from '@/lib/markdown';
import { fc } from '@/lib/form';
import { JsonField } from '@/lib/JsonField';
import { formatBytes, INDEX, MemoryFileItems, useDeleteMemory, type MemoryFile } from './MemoryTree';

type Scope = HandlerMemoryScope;
type Document = HandlerMemoryFile;

function Editor({ scope, initial, onSaved, onCancel }: {
  scope: MemoryScopeRef;
  initial: Document;
  onSaved: (id: string) => void;
  onCancel: () => void;
}) {
  const [key, setKey] = useState(initial.key ?? '');
  const [content, setContent] = useState(initial.content ?? '');
  const [metadata, setMetadata] = useState(initial.metadata ?? '');
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const confirm = useConfirm();
  const moving = !!initial.id && key !== initial.key;
  const dirty = key !== (initial.key ?? '') || content !== (initial.content ?? '') || metadata !== (initial.metadata ?? '');
  const save = async () => {
    if (moving && !await confirm({
      title: 'Move this memory file?',
      content: <pre className="memory-targets">{initial.key}{'\n→ '}{key}</pre>,
      confirmButtonContent: 'Move and save',
    })) return;
    setSaving(true);
    setError('');
    try {
      const data = { ...scope, key, content, metadata };
      const result = initial.id
        ? await api.memories.update(initial.id, { ...data, version: initial.version })
        : await api.memories.create(data);
      onSaved(result.id!);
    } catch (e) {
      const err = e as Error & { status?: number };
      setError(err.message + (err.status === 409 ? ' Your draft is still here. Copy your changes before reloading the latest file.' : ''));
    } finally {
      setSaving(false);
    }
  };
  return (
    <UnsavedForm dirty={dirty}>
      <Stack gap="normal">
        {fc('File path', <TextInput block monospace autoFocus={!initial.key} value={key} onChange={e => setKey(e.target.value)} placeholder="topics/releases.md" disabled={saving} />,
          'Use / to create folders. Change the path to rename or move a file within this memory.')}
        {fc('Content', <Textarea block autoFocus={!!initial.key} value={content} onChange={e => setContent(e.target.value)} rows={12} className="memory-source" disabled={saving} />,
          key === INDEX ? 'This index is sent in full. Up to 8 KiB.' : 'Markdown supported. Up to 64 KiB.')}
        <JsonField label="Metadata (JSON)" value={metadata} onChange={setMetadata} />
        {error && <Flash variant="danger">{error}</Flash>}
        <FormActions saving={saving} saveDisabled={!key || !content || !dirty} onSave={save} onCancel={saving ? null : onCancel} />
      </Stack>
    </UnsavedForm>
  );
}

function FileView({ file, scopeName, refreshing, onBack, onEdit, onDelete, onRefresh }: {
  file: MemoryFile;
  scopeName: ReactNode;
  refreshing: boolean;
  onBack: () => void;
  onEdit?: (doc: Document) => void;
  onDelete?: (path: string) => void;
  onRefresh: () => void;
}) {
  const { data, loading, error, reload } = useApi(() => api.memories.get(file.id), [file]);
  const [source, setSource] = useState(false);
  const html = useAsyncMarkdown(data?.content || '');
  const toggleView = () => setSource(!source);
  const ViewIcon = source ? EyeIcon : CodeIcon;
  const viewLabel = source ? 'Preview' : 'Source';
  const pending = refreshing || loading;
  const current = !pending && !error && data?.id === file.id && data.version === file.version && data.key === file.key;
  const dir = file.key.lastIndexOf('/') + 1;
  return (
    <>
      <header className="memory-file-header">
        <Button autoFocus className="memory-back" variant="invisible" leadingVisual={ChevronLeftIcon} onClick={onBack}>
          Files
        </Button>
        <Breadcrumbs className="memory-path">
          <Breadcrumbs.Item as="button" type="button" onClick={onBack} className="memory-path-root">{scopeName}</Breadcrumbs.Item>
          <Breadcrumbs.Item as="span" selected>
            <bdi><span className="memory-path-dir">{file.key.slice(0, dir)}</span><strong>{file.key.slice(dir)}</strong></bdi>{' '}
            <span className="memory-file-size">{formatBytes(file.bytes)}</span>
          </Breadcrumbs.Item>
        </Breadcrumbs>
        {current && (
          <div className="memory-file-actions">
            <SplitButton label={onEdit ? 'Edit' : viewLabel} leadingVisual={onEdit ? PencilIcon : ViewIcon}
              variant="default" onClick={onEdit ? () => onEdit(data) : toggleView} menuLabel="More file actions">
              {onEdit && (
                <ActionList.Item onSelect={toggleView}>
                  <ActionList.LeadingVisual><ViewIcon /></ActionList.LeadingVisual>
                  {viewLabel}
                </ActionList.Item>
              )}
              {onEdit && onDelete && <ActionList.Divider />}
              {onDelete && (
                <ActionList.Item variant="danger" onSelect={() => onDelete(file.key)}>
                  <ActionList.LeadingVisual><TrashIcon /></ActionList.LeadingVisual>
                  Delete file…
                </ActionList.Item>
              )}
            </SplitButton>
          </div>
        )}
      </header>
      <div className="memory-document">
        {pending ? <Loading kind="inline" />
          : error ? <LoadError what="file" error={error} onRetry={reload} />
          : !current ? <LoadError what="file" error="The file changed. Refresh the list to view it." onRetry={onRefresh} />
          : (
            <Stack gap="normal">
              {(!onEdit || file.key === INDEX) && (
                <div className="memory-file-info">
                  {!onEdit && <Label>Read-only</Label>}
                  {file.key === INDEX && <span>This index is included in full with every request.</span>}
                </div>
              )}
              {source ? <pre className="memory-source">{data.content}</pre> : <div className="markdown-body" dangerouslySetInnerHTML={{ __html: html }} />}
              {data.metadata && <details><summary>Metadata</summary><pre className="memory-source">{data.metadata}</pre></details>}
            </Stack>
          )}
      </div>
    </>
  );
}

const scopeKey = (s: Scope) => s.scope_kind + '/' + (s.scope_id ?? '');
const scopeId = (key: string) => `memory-scope-${encodeURIComponent(key)}`;

function MemoryBrowser({ scopes, active, select, refreshScopes }: {
  scopes: Scope[];
  active: Scope;
  select: (key: string) => void;
  refreshScopes: () => void;
}) {
  const scope = { scope_kind: active.scope_kind!, scope_id: active.scope_id ?? '' };
  const { data, loading, error, reload } = useApi(() => api.memories.files(scope), [scope.scope_kind, scope.scope_id]);
  const [selected, setSelected] = useState('');
  const [collapsed, setCollapsed] = useState(false);
  const [edit, setEdit] = useState<Document | null>(null);
  const tree = useRef<HTMLDivElement>(null);
  const returnTo = useRef<HTMLElement | null>(null);
  useLayoutEffect(() => {
    returnTo.current?.focus();
    returnTo.current = null;
  }, [selected]);
  const files = data?.files || [];
  const file = files.find(f => f.id === selected);
  const writable = !!(active.can_write && data?.can_write && !error);
  const hasIndex = files.some(f => f.key === INDEX);
  const remove = useDeleteMemory(scope, files, keys => {
    if (file && keys.includes(file.key)) setSelected('');
    void reload();
  });
  const refresh = () => { refreshScopes(); void reload(); };
  const onDelete = active.can_delete && data?.can_delete && !error && !edit ? remove : undefined;
  const back = () => {
    returnTo.current = tree.current?.querySelector<HTMLElement>('[aria-current="true"]') ?? null;
    setSelected('');
    setCollapsed(false);
  };
  const collisions = collidingNames(scopes.filter(s => s.scope_kind === 'agent').map(s => ({ id: s.scope_id!, name: s.name })));
  const scopeLabel = (s: Scope) => {
    const name = s.scope_kind === 'chat' ? slackPlace(s) : s.name;
    if (s.scope_kind === 'im_agent') return { name, suffix: s.scope_id!.slice(0, 8) };
    if (s.scope_kind !== 'agent' || !collisions.has(s.name!)) return { name };
    const hint = !s.agent_scope ? '' : s.agent_scope === 'global' ? 'Global ' : 'Private ';
    return { name, suffix: hint + s.scope_id!.slice(0, 8) };
  };
  const root = (s: Scope) => {
    const key = scopeKey(s);
    const { name, suffix } = scopeLabel(s);
    const current = key === scopeKey(active);
    const state = error ? 'error' : loading && !data ? 'loading' : 'done';
    const expand = (expanded: boolean) => {
      if (current) {
        setCollapsed(!expanded);
        if (!expanded) setSelected('');
      } else if (expanded) {
        select(key);
      }
    };
    return (
      <TreeView.Item key={key} id={scopeId(key)} aria-label={suffix ? `${name} · ${suffix}` : name} current={current && !file}
        expanded={current && !collapsed} onExpandedChange={expand}>
        <TreeView.LeadingVisual>
          {s.scope_kind === 'agent' ? <AgentAvatar name={s.name} avatar={s.avatar} /> : <TreeView.DirectoryIcon />}
        </TreeView.LeadingVisual>
        {suffix ? <InlineMeta mode="dot"><bdi>{name}</bdi>{suffix}</InlineMeta> : <bdi>{name}</bdi>}
        <TreeView.SubTree state={current ? state : 'initial'}>
          {current && files.length > 0 && (
            <MemoryFileItems files={files} selected={selected} onOpen={f => setSelected(f.id)} onDelete={onDelete} />
          )}
        </TreeView.SubTree>
      </TreeView.Item>
    );
  };
  const group = (kind: 'agent' | 'im_agent' | 'chat', title: string) => {
    const children = scopes.filter(s => s.scope_kind === kind);
    if (!children.length) return null;
    const locations = new Map<string, Scope[]>();
    if (kind === 'chat') {
      for (const child of children) {
        const group = locations.get(child.account_id!) || [];
        group.push(child);
        locations.set(child.account_id!, group);
      }
    }
    return (
      <TreeView.Item id={`memory-group-${kind}`} defaultExpanded={scope.scope_kind === kind}>
        <TreeView.LeadingVisual><TreeView.DirectoryIcon /></TreeView.LeadingVisual>
        {title}
        <TreeView.SubTree>
          {kind !== 'chat' ? children.map(root) : [...locations].map(([account, places]) => (
            <TreeView.Item key={account} id={`memory-account-${account}`} defaultExpanded={active.account_id === account}>
              <TreeView.LeadingVisual><TreeView.DirectoryIcon /></TreeView.LeadingVisual>
              <InlineMeta mode="dot">
                {places[0].account_name && <bdi>{places[0].account_name}</bdi>}
                {account.slice(0, 8)}
              </InlineMeta>
              <TreeView.SubTree>{places.map(root)}</TreeView.SubTree>
            </TreeView.Item>
          ))}
        </TreeView.SubTree>
      </TreeView.Item>
    );
  };
  const { name, suffix } = scopeLabel(active);
  const scopeName = (
    <>
      {active.scope_kind === 'agent' && <AgentAvatar name={active.name} avatar={active.avatar} />}
      <InlineMeta className="memory-scope">
        {active.account_name && <bdi>{active.account_name}</bdi>}
        <bdi>{name}</bdi>
        {suffix}
      </InlineMeta>
    </>
  );
  return (
    <div className="memory-panel">
      <PageHeader>
        <PageHeader.TitleArea><PageHeader.Title>Memory</PageHeader.Title></PageHeader.TitleArea>
        {!edit && <PageHeader.Actions>
          {writable ? (
            <SplitButton label="New file" onClick={() => setEdit({})} menuLabel="More memory actions">
              {!hasIndex && (
                <ActionList.Item onSelect={() => setEdit({ key: INDEX })}>
                  <ActionList.LeadingVisual><FileIcon /></ActionList.LeadingVisual>
                  Create MEMORY.md
                </ActionList.Item>
              )}
              <ActionList.Item onSelect={refresh} disabled={loading}>
                <ActionList.LeadingVisual><SyncIcon /></ActionList.LeadingVisual>
                Refresh
              </ActionList.Item>
            </SplitButton>
          ) : <Button leadingVisual={SyncIcon} onClick={refresh} disabled={loading}>Refresh</Button>}
        </PageHeader.Actions>}
      </PageHeader>
      {error && <LoadError what="files" error={error} onRetry={reload} />}
      <div className="Box memory-layout" data-open={!!file || !!edit}>
        <div ref={tree} className="memory-folders" inert={!!edit}>
          <TreeView aria-label="Memory files" truncate={false}>
            {scopes.filter(s => s.scope_kind === 'global' || s.scope_kind === 'user').map(root)}
            {group('agent', 'Agents')}
            {group('im_agent', 'IM Agents')}
            {group('chat', 'Chats')}
          </TreeView>
        </div>
        <section className="memory-detail" key={edit ? 'editor' : selected}>
          {(!file || edit) && (
            <div className="memory-toolbar">
              {scopeName}
              {(active.scope_kind === 'chat' || active.scope_kind === 'im_agent') && onDelete && !!files.length &&
                <Button size="small" variant="danger" onClick={() => void onDelete('/')}>{active.scope_kind === 'im_agent' ? 'Clear IM agent memory' : 'Clear chat memory'}</Button>}
              {data && !writable && <Label>Read-only</Label>}
            </div>
          )}
          {edit ? (
            <Editor scope={scope} initial={edit} onCancel={() => setEdit(null)} onSaved={id => {
              setEdit(null);
              setSelected(id);
              setCollapsed(false);
              void reload();
            }} />
          ) : file ? (
            <FileView key={file.version} file={file} scopeName={scopeName} refreshing={loading} onBack={back}
              onEdit={writable ? setEdit : undefined} onDelete={onDelete} onRefresh={refresh} />
          ) : data && !error && (
            <Stack gap="normal">
              <p>{scope.scope_kind === 'user' ? 'Only agents working for you can read your personal files.'
                : scope.scope_kind === 'im_agent' ? 'All current and future channels on this Slack connection share these files. Direct messages and other installations cannot read them.'
                : scope.scope_kind === 'chat' ? 'Every thread in this location shares these files. Future members may learn what is stored here, even after a conversation is deleted.'
                : scope.scope_kind === 'global' ? 'Every agent can read global files.'
                : 'All sessions using this agent can read these files.'}</p>
              <p>With memory tools enabled, the agent receives <code>MEMORY.md</code> and a list of paths. It can open other files as needed.</p>
              {!hasIndex && <p>Use <code>MEMORY.md</code> for key facts and links to topic files. Existing files stay available without an index.</p>}
            </Stack>
          )}
        </section>
      </div>
    </div>
  );
}

export function MemoryPanel() {
  const { data, loading, error, reload } = useApi(api.memories.scopes);
  const [selected, select] = useState('');
  // Changing scopes remounts the browser to isolate each scope's files and permissions.
  useLayoutEffect(() => {
    if (selected) document.getElementById(scopeId(selected))?.focus();
  }, [selected]);
  const scopes = data || [];
  const active = scopes.find(s => scopeKey(s) === selected) ?? scopes[0];
  return (
    <>
      {error && <LoadError what="memory scopes" error={error} onRetry={reload} />}
      {loading && !data && <Loading kind="list" />}
      {active && <MemoryBrowser key={scopeKey(active)} scopes={scopes} active={active} select={select} refreshScopes={reload} />}
    </>
  );
}

export default MemoryPanel;

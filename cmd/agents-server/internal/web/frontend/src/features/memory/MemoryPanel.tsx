import { useState } from 'react';
import { Button, Flash, Label, PageHeader, Stack, TextInput, Textarea, useConfirm } from '@primer/react';
import { ArrowLeftIcon, ChevronRightIcon, FileDirectoryIcon, PlusIcon, SyncIcon } from '@primer/octicons-react';
import { AgentAvatar } from '@/components/AgentAvatar';
import { collidingNames } from '@/components/AgentPicker';
import { FormActions } from '@/components/FormActions';
import { LoadError } from '@/components/LoadError';
import { Loading } from '@/components/Loading';
import { UnsavedForm } from '@/components/UnsavedForm';
import { api, type ApiSchemas, type MemoryScopeRef } from '@/lib/api';
import { slackPlace } from '@/lib/im';
import { useApi } from '@/lib/hooks';
import { useAsyncMarkdown } from '@/lib/markdown';
import { fc } from '@/lib/form';
import { JsonField } from '@/lib/JsonField';
import { INDEX, MemoryTree, useDeleteMemory, type MemoryFile } from './MemoryTree';

type Scope = ApiSchemas['handler.MemoryScope'];
type Document = ApiSchemas['handler.MemoryFile'];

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
        {fc('File path', <TextInput block monospace value={key} onChange={e => setKey(e.target.value)} placeholder="topics/releases.md" disabled={saving} />,
          'Use / to create folders. Change the path to rename or move a file within this memory.')}
        {fc('Content', <Textarea block value={content} onChange={e => setContent(e.target.value)} rows={12} className="memory-source" disabled={saving} />,
          key === INDEX ? 'This index is sent in full. Up to 8 KiB.' : 'Markdown supported. Up to 64 KiB.')}
        <JsonField label="Metadata (JSON)" value={metadata} onChange={setMetadata} />
        {error && <Flash variant="danger">{error}</Flash>}
        <FormActions saving={saving} saveDisabled={!key || !content || !dirty} onSave={save} onCancel={saving ? null : onCancel} />
      </Stack>
    </UnsavedForm>
  );
}

function FileView({ file, onEdit, onRefresh }: {
  file: MemoryFile;
  onEdit?: (doc: Document) => void;
  onRefresh: () => void;
}) {
  const { data, error, reload } = useApi(() => api.memories.get(file.id), [file.id]);
  const [source, setSource] = useState(false);
  const html = useAsyncMarkdown(data?.content || '');
  if (error) return <LoadError what="file" error={error} onRetry={reload} />;
  if (!data) return <Loading kind="inline" />;
  if (data.id !== file.id || data.version !== file.version || data.key !== file.key) {
    return <LoadError what="file" error="The file changed. Refresh the list to view it." onRetry={onRefresh} />;
  }
  return (
    <Stack gap="normal">
      <div className="memory-toolbar">
        <bdi className="memory-name">{file.key}</bdi>
        <Button size="small" onClick={() => setSource(!source)}>{source ? 'Preview' : 'Source'}</Button>
        {onEdit && <Button size="small" onClick={() => onEdit(data)}>Edit</Button>}
      </div>
      {file.key === INDEX && <span className="memory-caption">This index is included in full with every request.</span>}
      {source ? <pre className="memory-source">{data.content}</pre> : <div className="markdown-body" dangerouslySetInnerHTML={{ __html: html }} />}
      {data.metadata && <details><summary>Metadata</summary><pre className="memory-source">{data.metadata}</pre></details>}
    </Stack>
  );
}

const scopeKey = (s: Scope) => s.scope_kind + '/' + (s.scope_id ?? '');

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
  const files = data?.files || [];
  const file = files.find(f => f.id === selected);
  const writable = !!(active.can_write && data?.can_write && !error);
  const hasIndex = files.some(f => f.key === INDEX);
  const remove = useDeleteMemory(scope, files, keys => {
    if (file && keys.includes(file.key)) setSelected('');
    void reload();
  });
  const refresh = () => { refreshScopes(); void reload(); };
  const open = (f: MemoryFile) => setSelected(f.id);
  const collisions = collidingNames(scopes.filter(s => s.scope_kind === 'agent').map(s => ({ id: s.scope_id!, name: s.name })));
  const label = (s: Scope) => {
    if (s.scope_kind === 'chat') return slackPlace(s);
    if (s.scope_kind !== 'agent' || !collisions.has(s.name!)) return s.name;
    const hint = !s.agent_scope ? '' : s.agent_scope === 'global' ? 'Global · ' : 'Private · ';
    return s.name + ' · ' + hint + s.scope_id!.slice(0, 8);
  };
  const root = (s: Scope) => {
    const current = scopeKey(s) === scopeKey(active);
    return (
      <div key={scopeKey(s)}>
        <button type="button" className="memory-node memory-root" aria-label={label(s)} aria-expanded={current && !collapsed} onClick={() => {
          setCollapsed(current && !collapsed);
          setSelected('');
          select(scopeKey(s));
        }}>
          <ChevronRightIcon size={12} />
          {s.scope_kind === 'agent' ? <AgentAvatar name={s.name} avatar={s.avatar} /> : <FileDirectoryIcon size={16} />}
          <bdi>{label(s)}</bdi>
        </button>
        {current && !collapsed && (
          <div className="memory-children">
            {error && <LoadError what="files" error={error} onRetry={reload} />}
            {loading && !data && <Loading kind="inline" />}
            {data && !error && !files.length && <div className="memory-caption">No files yet</div>}
            <MemoryTree files={files} selected={selected} onOpen={open} onDelete={active.can_delete && data?.can_delete && !error ? remove : undefined} />
          </div>
        )}
      </div>
    );
  };
  const group = (kind: string, label: string) => {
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
      <details open={scope.scope_kind === kind}>
        <summary className="memory-node memory-root"><ChevronRightIcon size={12} /><FileDirectoryIcon size={16} />{label}</summary>
        <div className="memory-children">
          {kind !== 'chat' ? children.map(root) : [...locations].map(([account, places]) => (
            <details key={account} open={active.account_id === account}>
              <summary className="memory-node memory-root">
                <ChevronRightIcon size={12} /><FileDirectoryIcon size={16} />
                <bdi>{places[0].account_name} · {account.slice(0, 8)}</bdi>
              </summary>
              <div className="memory-children">{places.map(root)}</div>
            </details>
          ))}
        </div>
      </details>
    );
  };
  return (
    <div className="memory-panel">
      <PageHeader>
        <PageHeader.TitleArea><PageHeader.Title>Memory</PageHeader.Title></PageHeader.TitleArea>
        {!edit && <PageHeader.Actions>
          <Button size="small" leadingVisual={SyncIcon} onClick={refresh} disabled={loading}>Refresh</Button>
          {writable && <Button size="small" variant="primary" leadingVisual={PlusIcon} onClick={() => setEdit({})}>New file</Button>}
        </PageHeader.Actions>}
      </PageHeader>
      <div className="memory-layout" data-open={!!file || !!edit}>
        <fieldset className="memory-folders" aria-label="Memory files" disabled={!!edit}>
          {scopes.filter(s => s.scope_kind === 'global' || s.scope_kind === 'user').map(root)}
          {group('agent', 'Agents')}
          {group('chat', 'Chats')}
        </fieldset>
        <section className="memory-detail" key={edit ? 'editor' : selected}>
          <div className="memory-toolbar">
            {file && !edit && <Button size="small" leadingVisual={ArrowLeftIcon} onClick={() => setSelected('')}>Files</Button>}
            {active.scope_kind === 'agent' && <AgentAvatar name={active.name} avatar={active.avatar} />}
            <strong>{active.account_name && active.account_name + ' · '}{label(active)}</strong>
            {active.scope_kind === 'chat' && active.can_delete && data?.can_delete && !edit && !error && !!files.length &&
              <Button size="small" variant="danger" onClick={() => void remove('/')}>Clear chat memory</Button>}
            {data && !writable && <Label>Read-only</Label>}
          </div>
          {edit ? (
            <Editor scope={scope} initial={edit} onCancel={() => setEdit(null)} onSaved={id => {
              setEdit(null);
              setSelected(id);
              setCollapsed(false);
              void reload();
            }} />
          ) : file ? (
            loading ? <Loading kind="inline" /> : <FileView key={file.version} file={file} onEdit={writable ? setEdit : undefined} onRefresh={refresh} />
          ) : data && !error && (
            <Stack gap="normal">
              <p>{scope.scope_kind === 'user' ? 'Only agents working for you can read your personal files.'
                : scope.scope_kind === 'chat' ? 'Every thread in this location shares these files. Future members may learn what is stored here, even after a conversation is deleted.'
                : scope.scope_kind === 'global' ? 'Every agent can read global files.'
                : 'All sessions using this agent can read these files.'}</p>
              <p>With memory tools enabled, the agent receives <code>MEMORY.md</code> and a list of paths. It can open other files as needed.</p>
              {!hasIndex && <p>Use <code>MEMORY.md</code> for key facts and links to topic files. Existing files stay available without an index.</p>}
              {!hasIndex && writable && <div><Button size="small" onClick={() => setEdit({ key: INDEX })}>Create MEMORY.md</Button></div>}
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

import { useRef, useState, type ReactNode } from 'react';
import { Label, TreeView, useConfirm } from '@primer/react';
import { ChevronRightIcon, FileDirectoryIcon, FileIcon, TrashIcon } from '@primer/octicons-react';
import { api, type ApiSchemas, type MemoryScopeRef } from '@/lib/api';
import { toast } from '@/lib/toast';
import './memory.css';

export type MemoryFile = Required<ApiSchemas['handler.SessionMemoryInfo']>;
export const INDEX = 'MEMORY.md';

export function formatBytes(bytes: number) {
  return bytes < 1024 ? bytes + ' B' : (bytes / 1024).toFixed(1) + ' KiB';
}

export function useDeleteMemory(scope: MemoryScopeRef, files: MemoryFile[], onDeleted: (keys: string[]) => void) {
  const confirm = useConfirm();
  const busy = useRef(false);
  return async (path: string) => {
    // TreeView's action shortcut also bubbles to the parent folders.
    if (busy.current) return;
    const directory = path.endsWith('/');
    const agent = scope.scope_kind === 'im_agent';
    const clear = path === '/' && (scope.scope_kind === 'chat' || agent);
    const targets = clear ? files : files.filter(f => directory ? f.key.startsWith(path) : f.key === path);
    if (!targets.length) return;
    busy.current = true;
    try {
      if (!await confirm({
        title: clear ? agent ? 'Clear IM agent memory for this connection?' : 'Clear memory for this Slack location?' : directory ? `Delete ${targets.length} ${targets.length === 1 ? 'file' : 'files'}?` : 'Delete this file?',
        content: <div>This permanently removes the following from {agent ? 'IM agent' : scope.scope_kind} memory.
          {clear && (agent ? ' This affects every channel on the connection. Conversation history stays intact.'
            : ' This affects every thread in the location. Conversation history stays intact.')}
          <pre className="memory-targets">{targets.map(f => f.key).join('\n')}</pre>
        </div>,
        confirmButtonContent: 'Delete',
        confirmButtonType: 'danger',
      })) return;
      if (directory) {
        await api.memories.deleteDirectory(scope, path, targets.map(({ key, version }) => ({ key, version })));
      } else {
        await api.memories.delete(targets[0].id, targets[0].version);
      }
      onDeleted(targets.map(t => t.key));
    } catch (e) {
      toast.error((e as Error).message + ' Refresh the file list and try again.');
    } finally {
      busy.current = false;
    }
  };
}

interface MemoryTreeProps {
  files: MemoryFile[];
  selected?: string;
  onOpen: (file: MemoryFile) => void;
  onDelete?: (path: string) => void;
}

interface Folder {
  directories: Map<string, Folder>;
  files: MemoryFile[];
}

function buildTree(files: MemoryFile[]) {
  const root: Folder = { directories: new Map(), files: [] };
  for (const file of files) {
    let folder = root;
    for (const part of file.key.split('/').slice(0, -1)) {
      if (!folder.directories.has(part)) folder.directories.set(part, { directories: new Map(), files: [] });
      folder = folder.directories.get(part)!;
    }
    folder.files.push(file);
  }
  return root;
}

// Preserve the slash so an old file "a" and the folder "a/" remain distinct.
export function MemoryFileItems({ files, selected, onOpen, onDelete }: MemoryTreeProps) {
  const actions = (path: string) => onDelete && [{
    label: `Delete memory ${path}`, icon: TrashIcon, className: 'memory-delete',
    onClick: () => onDelete(path),
  }];
  const render = (folder: Folder, prefix: string): ReactNode => {
    const row = (file: MemoryFile) => {
      const name = file.key.slice(prefix.length);
      const title = `${file.key} · ${formatBytes(file.bytes)}` + (file.written_by === 'model' ? ' · Written by the model' : '');
      return (
        <TreeView.Item key={file.id} id={`memory-file-${file.id}`} aria-label={file.key} title={title}
          current={file.id === selected} onSelect={() => onOpen(file)} secondaryActions={actions(file.key)}>
          <TreeView.LeadingVisual><FileIcon /></TreeView.LeadingVisual>
          <bdi>{name}</bdi>
          {folder.directories.has(name) && <span className="memory-warning">A folder has this name. Rename the file to resolve the conflict.</span>}
          {file.key === INDEX && <TreeView.TrailingVisual label="Index"><Label>Index</Label></TreeView.TrailingVisual>}
        </TreeView.Item>
      );
    };
    return (
      <>
        {folder.files.filter(f => f.key === INDEX).map(row)}
        {[...folder.directories].map(([name, sub]) => {
          const path = prefix + name + '/';
          return (
            <TreeView.Item key={path} id={`memory-dir-${encodeURIComponent(path)}`} aria-label={path}
              defaultExpanded secondaryActions={actions(path)}>
              <TreeView.LeadingVisual><TreeView.DirectoryIcon /></TreeView.LeadingVisual>
              <bdi>{name}</bdi>
              <TreeView.SubTree>{render(sub, path)}</TreeView.SubTree>
            </TreeView.Item>
          );
        })}
        {folder.files.filter(f => f.key !== INDEX).map(row)}
      </>
    );
  };
  return render(buildTree(files), '');
}

// Session files expand in place, with the open document directly below its row.
export function SessionMemoryTree({ files, selected, onOpen, onDelete, children }: MemoryTreeProps & { children?: ReactNode }) {
  const [folded, setFolded] = useState<Set<string>>(new Set());
  const toggle = (path: string) => setFolded(old => {
    const next = new Set(old);
    if (!next.delete(path)) next.add(path);
    return next;
  });
  const remove = (path: string) => onDelete && path !== 'approved-plan.md' && (
    <button type="button" className="memory-remove" aria-label={`Delete memory ${path}`} title={`Delete ${path}`} onClick={() => onDelete(path)}>
      <TrashIcon size={14} />
    </button>
  );
  const render = (folder: Folder, prefix: string, depth: number) => {
    const indent = Math.min(5, depth) * 12;
    const row = (file: MemoryFile) => {
      const label = file.key.slice(prefix.length);
      const conflict = folder.directories.has(label);
      return (
        <li key={file.id}>
          <div className="memory-row" style={{ paddingLeft: indent }}>
            <button type="button" className="memory-node" title={file.key + (file.written_by === 'model' ? ' · Written by the model' : '')} aria-label={file.key} aria-current={file.id === selected || undefined} onClick={() => onOpen(file)}>
              <FileIcon size={14} />
              <bdi>{label}</bdi>
              <span>{formatBytes(file.bytes)}</span>
            </button>
            {remove(file.key)}
          </div>
          {file.id === selected && children}
          {conflict && <div className="memory-warning">A folder has this name. Rename the file to resolve the conflict.</div>}
        </li>
      );
    };
    return (
      <ul>
        {folder.files.filter(f => f.key === INDEX).map(row)}
        {[...folder.directories].map(([name, sub]) => {
          const path = prefix + name + '/';
          const open = !folded.has(path);
          return (
            <li key={path}>
              <div className="memory-row" style={{ paddingLeft: indent }}>
                <button type="button" className="memory-node" title={path} aria-label={path} aria-expanded={open} onClick={() => toggle(path)}>
                  <ChevronRightIcon size={12} /><FileDirectoryIcon size={14} /><bdi>{name}/</bdi>
                </button>
                {remove(path)}
              </div>
              {open && render(sub, path, depth + 1)}
            </li>
          );
        })}
        {folder.files.filter(f => f.key !== INDEX).map(row)}
      </ul>
    );
  };
  return <div className="memory-tree">{render(buildTree(files), '', 0)}</div>;
}

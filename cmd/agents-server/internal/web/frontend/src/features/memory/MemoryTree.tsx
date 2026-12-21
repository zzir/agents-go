import { useState, type ReactNode } from 'react';
import { useConfirm } from '@primer/react';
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
  return async (path: string) => {
    const directory = path.endsWith('/');
    const clear = path === '/' && scope.scope_kind === 'chat';
    const targets = clear ? files : files.filter(f => directory ? f.key.startsWith(path) : f.key === path);
    if (!targets.length) return;
    if (!await confirm({
      title: clear ? 'Clear memory for this Slack location?' : directory ? `Delete ${targets.length} ${targets.length === 1 ? 'file' : 'files'}?` : 'Delete this file?',
      content: <div>This permanently removes the following from {scope.scope_kind} memory.
        {clear && ' This affects every thread in the location. Conversation history stays intact.'}
        <pre className="memory-targets">{targets.map(f => f.key).join('\n')}</pre>
      </div>,
      confirmButtonContent: 'Delete',
      confirmButtonType: 'danger',
    })) return;
    try {
      if (directory) {
        await api.memories.deleteDirectory(scope, path, targets.map(({ key, version }) => ({ key, version })));
      } else {
        await api.memories.delete(targets[0].id, targets[0].version);
      }
      onDeleted(targets.map(t => t.key));
    } catch (e) {
      toast.error((e as Error).message + ' Refresh the file list and try again.');
    }
  };
}

interface MemoryTreeProps {
  files: MemoryFile[];
  selected?: string;
  onOpen: (file: MemoryFile) => void;
  onDelete?: (path: string) => void;
  session?: boolean;
  children?: ReactNode;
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

// A directory keeps its trailing slash. An old file called "a" and the
// folder "a/" must remain separately reachable, including for deletion.
export function MemoryTree({ files, selected, onOpen, onDelete, session, children }: MemoryTreeProps) {
  const [folded, setFolded] = useState<Set<string>>(new Set());
  const toggle = (path: string) => setFolded(old => {
    const next = new Set(old);
    if (!next.delete(path)) next.add(path);
    return next;
  });
  const remove = (path: string) => onDelete && !(session && path === 'approved-plan.md') && (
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
              {!session && file.key === INDEX && <span title="Sent in full with every request">Index</span>}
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

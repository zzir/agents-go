import { DiffLines } from '@/components/DiffLines';
import { InlineMeta } from '@/components/InlineMeta';
import { diffLines } from '@/lib/diff';
import type { MemoryPreview } from '@/lib/protocol';

function FileDiff({ before, after }: { before: string; after: string }) {
  if (before === after) return <span>No change to the file contents.</span>;
  // A session file can be a megabyte of newlines. Bound the number of DOM rows.
  if ((before.match(/\n/g)?.length || 0) + (after.match(/\n/g)?.length || 0) > 2000) {
    return (
      <pre className="ToolCallCard-memory-text">
        <del>{before}</del>{'\n'}<ins>{after}</ins>
      </pre>
    );
  }
  return (
    <div className="ToolCallCard-memory-text" aria-label="Proposed changes">
      <DiffLines lines={diffLines(before, after)} />
    </div>
  );
}

export function canReviewMemory(tool: string, preview?: MemoryPreview): boolean {
  if (!preview?.path || preview.error) return false;
  if (tool === 'memory_delete') return !!preview.paths?.length;
  if (tool === 'memory_move') return !!preview.destination;
  return true;
}

export function MemoryChange({ tool, preview, label }: { tool: string; preview: MemoryPreview; label?: string }) {
  const path = <span><bdi>{preview.path}</bdi>{preview.destination && <> → <bdi>{preview.destination}</bdi></>}</span>;
  return (
    <div className="ToolCallCard-memory">
      <InlineMeta as="div" className="ToolCallCard-memory-head">
        {label ? <details><summary>{label}</summary>{path}</details> : path}
        {!preview.error && preview.version && <span>{preview.version === 'new' ? 'New file' : 'Version ' + preview.version}</span>}
      </InlineMeta>
      {preview.path.startsWith('agent/') && <span>Everyone using this agent can read these files across sessions, including other Slack channels and DMs.</span>}
      {tool === 'memory_delete' ? (
        <>
          <strong>Delete {preview.paths!.length} {preview.paths!.length === 1 ? 'file' : 'files'}</strong>
          <pre className="ToolCallCard-memory-text">{preview.paths!.join('\n')}</pre>
        </>
      ) : tool !== 'memory_move' && <FileDiff before={preview.before ?? ''} after={preview.after ?? ''} />}
    </div>
  );
}

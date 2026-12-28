import { DiffLines } from '@/components/DiffLines';
import { InlineMeta } from '@/components/InlineMeta';
import { diffLines } from '@/lib/diff';
import type { IMMemoryScope, MemoryPreview } from '@/lib/protocol';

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
  if (preview.alternative) {
    const other = preview.path.startsWith('agent/') ? 'chat/' : 'agent/';
    return (tool === 'memory_append' || (tool === 'memory_write' && preview.version === 'new')) &&
      !!preview.version && !!preview.alternative.version && /^(agent|chat)\/.+/.test(preview.path) &&
      preview.alternative.path === other + preview.path.slice(preview.path.indexOf('/') + 1) &&
      !!preview.after && preview.after.startsWith(preview.before ?? '') && preview.after !== preview.before;
  }
  if (tool === 'memory_delete') return !!preview.paths?.length;
  if (tool === 'memory_move') return !!preview.destination;
  return true;
}

export function memoryActions(preview?: MemoryPreview): { label: string; scope: IMMemoryScope }[] {
  if (preview?.alternative) return [{ label: 'Channel only', scope: 'chat' }, { label: 'Save to Agent', scope: 'agent' }];
  return preview?.path.startsWith('agent/') ? [{ label: 'Approve Agent change', scope: 'agent' }] : [];
}

export function MemoryChange({ tool, preview, label, im }: { tool: string; preview: MemoryPreview; label?: string; im?: boolean }) {
  if (im && preview.alternative) {
    const alt = preview.alternative;
    return (
      <div className="ToolCallCard-memory">
        <strong>Choose where to save this addition</strong>
        <pre className="ToolCallCard-memory-text">{preview.after?.slice((preview.before ?? '').length)}</pre>
        <span>Suggested · {preview.version === 'new' ? 'Create' : 'Append to'} <bdi>{preview.path}</bdi></span>
        <span>Alternative · {alt.version === 'new' ? 'Create' : 'Append to'} <bdi>{alt.path}</bdi></span>
        <span>Agent memory reaches all current and future channels on this connection. Channel memory stays in this channel.</span>
      </div>
    );
  }
  const path = <span><bdi>{preview.path}</bdi>{preview.destination && <> → <bdi>{preview.destination}</bdi></>}</span>;
  return (
    <div className="ToolCallCard-memory">
      <InlineMeta as="div" className="ToolCallCard-memory-head">
        {label ? <details><summary>{label}</summary>{path}</details> : path}
        {!preview.error && preview.version && <span>{preview.version === 'new' ? 'New file' : 'Version ' + preview.version}</span>}
      </InlineMeta>
      {preview.path.startsWith('chat/') && <span>Other threads in this channel or DM share this file.</span>}
      {im && preview.path.startsWith('session/') && <span>Only this thread can use this file.</span>}
      {preview.path.startsWith('agent/') && <span>{im
        ? 'All current and future channels on this connection share this file.'
        : 'Everyone using this agent in ordinary chats can read these files. Slack cannot access them.'}</span>}
      {tool === 'memory_delete' ? (
        <>
          <strong>Delete {preview.paths!.length} {preview.paths!.length === 1 ? 'file' : 'files'}</strong>
          <pre className="ToolCallCard-memory-text">{preview.paths!.join('\n')}</pre>
        </>
      ) : tool !== 'memory_move' && <FileDiff before={preview.before ?? ''} after={preview.after ?? ''} />}
    </div>
  );
}

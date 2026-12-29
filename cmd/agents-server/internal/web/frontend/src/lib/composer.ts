// The mounted composer handles both external inserts and accepted sends.

import type { Drafts } from '@/lib/drafts';

type Composer = {
  drafts: Drafts;
  sessionId: string;
  insert: (text: string) => void;
  consume: (text: string, images: Set<string>, workflowId?: string) => void;
} | null;

let _listener: Composer = null;

export function registerComposer(fn: Composer): void { _listener = fn; }

// The first turn can replace the centered composer before onSend resolves.
export function consumeDraft(drafts: Drafts, sessionId: string, text: string, images: Set<string>, workflowId?: string): void {
  if (_listener?.drafts === drafts && _listener.sessionId === sessionId) _listener.consume(text, images, workflowId);
  if (drafts.loadDraft(sessionId) === text && drafts.loadWorkflow(sessionId)?.id === workflowId) drafts.clearDraft(sessionId);
  if (!images.size) return;
  const saved = drafts.loadAttachmentDraft(sessionId);
  const remaining = saved.filter(a => !images.has(a.id));
  if (remaining.length !== saved.length) drafts.saveAttachmentDraft(sessionId, remaining);
}

export function insertIntoComposer(text: string): boolean {
  if (!_listener) return false;
  _listener.insert(text);
  return true;
}

// putBackInComposer returns text a person typed to the box it came from: the
// open composer when it is that session's, else the session's saved draft.
export function putBackInComposer(drafts: Drafts, sessionId: string, text: string): void {
  if (_listener?.drafts === drafts && _listener.sessionId === sessionId) return _listener.insert(text);
  const draft = drafts.loadDraft(sessionId);
  drafts.saveDraft(sessionId, draft ? draft + '\n' + text : text, drafts.loadWorkflow(sessionId));
}

// quoteAsCodeBlock wraps terminal output in a Markdown fence longer than any
// backtick run inside; trailing whitespace per line (xterm cell padding) is stripped.
export function quoteAsCodeBlock(raw: string): string {
  const text = raw
    .split('\n')
    .map(l => l.replace(/\s+$/, ''))
    .join('\n')
    .replace(/^\n+|\n+$/g, '');
  const longestRun = text.match(/`+/g)?.reduce((m, r) => Math.max(m, r.length), 0) ?? 0;
  const fence = '`'.repeat(Math.max(3, longestRun + 1));
  return fence + '\n' + text + '\n' + fence + '\n';
}

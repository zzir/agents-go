import { Fragment, useId, useMemo, useRef, useState, type ReactNode } from 'react';
import { Button, IconButton } from '@primer/react';
import {
  CheckCircleIcon, CheckIcon, ChevronDownIcon, ChevronRightIcon, ChevronUpIcon, CopyIcon,
  DiffIcon, FileIcon, NoteIcon, XCircleIcon,
} from '@primer/octicons-react';
import { useCopy } from '@/lib/hooks';
import { useHighlightedCode } from '@/lib/markdown';
import { parseToolContent, type ToolContentPart } from '@/lib/toolContent';
import { ZoomOverlay } from '@/features/chat/ZoomOverlay';
import './ToolOutputBody.css';

const PREVIEW_LINES = 40;
const PREVIEW_CHARS = 8192;
const PAGE_LINES = 1024;
const PAGE_CHARS = 65536;

const languageNames = {
  bash: 'Bash', json: 'JSON', diff: 'Diff', go: 'Go', python: 'Python', rust: 'Rust',
  javascript: 'JavaScript', typescript: 'TypeScript', yaml: 'YAML', sql: 'SQL', css: 'CSS', html: 'HTML',
};
type Language = keyof typeof languageNames;
const fileLanguages: Record<string, Language> = {
  sh: 'bash', bash: 'bash', go: 'go', py: 'python', rs: 'rust', js: 'javascript', jsx: 'javascript', json: 'json',
  ts: 'typescript', tsx: 'typescript', yaml: 'yaml', yml: 'yaml', sql: 'sql', css: 'css', html: 'html',
  diff: 'diff', patch: 'diff',
};

function outputLanguage(text: string, file?: string): Language | undefined {
  if (file && (text.startsWith('error: read ') || text === '(empty file)')) return;
  const extension = file?.match(/\.([a-z]+)$/i)?.[1].toLowerCase();
  if (extension && Object.prototype.hasOwnProperty.call(fileLanguages, extension)) return fileLanguages[extension];
  if (/^\s*[[{]/.test(text)) {
    try { JSON.parse(text); return 'json'; } catch { /* A log may also start with a bracket. */ }
  }
}

// Approval text is always shown in full, even when too long to highlight.
export function ToolCode({ text, language }: { text: string; language?: Language }) {
  const html = useHighlightedCode(text.length <= PREVIEW_CHARS ? text : undefined, language);
  return <pre className="ToolCallCard-code">{html ? <span className="hljs" dangerouslySetInnerHTML={{ __html: html }} /> : text}</pre>;
}

// The omitted range is [head, tail). Long unbroken lines need a character
// budget too. Never cut between surrogate halves or inside a CRLF.
function boundary(text: string, at: number, step: number) {
  return /[\uDC00-\uDFFF]/.test(text[at]) || (text[at] === '\n' && text[at - 1] === '\r') ? at + step : at;
}

function headEnd(text: string, start: number, lines: number, chars: number) {
  const chunk = text.slice(start, start + chars);
  let pos = 0;
  for (let i = 0; i < lines; i++) {
    const next = chunk.indexOf('\n', pos);
    if (next < 0) return boundary(text, start + chunk.length, -1);
    pos = next + 1;
  }
  return start + pos;
}

function tailStart(text: string, end: number, lines: number, chars: number) {
  const start = Math.max(0, end - chars);
  const chunk = text.slice(start, end);
  let pos = chunk.length - (chunk.endsWith('\n') ? 1 : 0);
  for (let i = 0; i < lines; i++) {
    pos = pos ? chunk.lastIndexOf('\n', pos - 1) : -1;
    if (pos < 0) return boundary(text, start, 1);
  }
  return start + pos + 1;
}

function lineCount(text: string) {
  let lines = !text || text.endsWith('\n') ? 0 : 1;
  for (let i = text.indexOf('\n'); i >= 0; i = text.indexOf('\n', i + 1)) lines++;
  return lines;
}

function preview(text: string, live: boolean, lines: number) {
  if (live) return { head: 0, tail: tailStart(text, text.length, PREVIEW_LINES, PREVIEW_CHARS) };
  if (lines <= PREVIEW_LINES && text.length <= PREVIEW_CHARS) return { head: 0, tail: 0 };
  return {
    head: headEnd(text, 0, PREVIEW_LINES / 2, PREVIEW_CHARS / 2),
    tail: tailStart(text, text.length, PREVIEW_LINES / 2, PREVIEW_CHARS / 2),
  };
}

// Keep the media in order and share one text budget across all MCP parts.
// The copy action joins the text parts with the same newline used here.
function content(parts: ToolContentPart[], head: number, tail: number, more: ReactNode) {
  let offset = 0;
  return parts.map((part, i) => {
    if (part.type !== 'input_text') return <ContentPart key={i} part={part} />;
    if (!part.text) return null;
    const start = offset;
    const end = start + part.text.length;
    offset = end + 1;
    if (head >= tail || start >= tail || end < head) return <pre key={i}>{part.text}</pre>;
    if (start > head && end <= tail) return null;
    return (
      <Fragment key={i}>
        {start < head && <pre>{part.text.slice(0, head - start)}</pre>}
        {start <= head && more}
        {end > tail && <pre>{part.text.slice(tail - start)}</pre>}
      </Fragment>
    );
  });
}

type Receipt = 'confirmation' | 'launch';
type TextBlockProps = {
  text: string;
  label: 'Command' | 'Arguments' | 'Patch' | 'Output' | 'Task result';
  hint?: string;
  pendingApproval?: boolean;
  receipt?: Receipt;
  failed?: boolean;
  completed?: boolean;
  language?: Language;
  live?: boolean;
  parts?: ToolContentPart[];
  onRead?: () => void;
};

function marker({ label, failed, completed }: TextBlockProps) {
  if (failed) return <XCircleIcon size={14} />;
  switch (label) {
    case 'Command': return '$';
    case 'Arguments': return '{}';
    case 'Patch': return <DiffIcon size={14} />;
    case 'Output': return '↳';
    case 'Task result': return completed ? <CheckCircleIcon size={14} /> : <NoteIcon size={14} />;
  }
}

export function ToolTextBlock(props: TextBlockProps) {
  const { text, label, language, receipt, live = false, parts, onRead } = props;
  const { copy, copied } = useCopy();
  const id = useId();
  const [open, setOpen] = useState(false);
  const moreRef = useRef<HTMLButtonElement>(null);
  const lessRef = useRef<HTMLButtonElement>(null);
  const [expanded, setExpanded] = useState<{ text: string; head: number; tail: number; snapshot: boolean } | null>(null);
  // Only an explicit request for earlier logs pins a snapshot. The final
  // result can be much shorter and must not move the page under the reader.
  const view = expanded?.snapshot || expanded?.text === text ? expanded : null;
  const progress = live || !!view?.snapshot;
  const source = view?.text ?? text;
  const count = useMemo(() => progress ? 0 : lineCount(source), [progress, source]);
  const hasMedia = parts?.some(part => part.type !== 'input_text');
  if (!source && !hasMedia) return null;
  const { head, tail } = props.pendingApproval ? { head: 0, tail: 0 } : view ?? preview(source, progress, count);
  const syntax = !progress && !parts && source.length <= PREVIEW_CHARS && count <= PREVIEW_LINES ? language : undefined;
  const expand = () => {
    onRead?.();
    setExpanded(progress
      ? { text: source, head, tail: tailStart(source, tail, PAGE_LINES, PAGE_CHARS), snapshot: true }
      : { text: source, head: headEnd(source, head, PAGE_LINES, PAGE_CHARS), tail, snapshot: false });
    if (document.activeElement === moreRef.current) {
      requestAnimationFrame(() => lessRef.current?.focus({ preventScroll: true }));
    }
  };
  const collapse = () => {
    if (view?.snapshot && !live) setOpen(true);
    setExpanded(null);
    requestAnimationFrame(() => (moreRef.current ?? document.getElementById(id))?.focus());
  };
  const collapseButton = (top: boolean) => view && (
    <Button ref={top ? lessRef : undefined} size="small" variant="invisible" leadingVisual={progress ? ChevronDownIcon : ChevronUpIcon}
      aria-expanded aria-controls={id} onClick={collapse}>
      {live ? 'Resume live' : progress ? 'View result' : 'Show less'}
    </Button>
  );
  const more = head < tail && (
    <Button ref={moreRef} size="small" variant="invisible" leadingVisual={progress ? ChevronUpIcon : ChevronDownIcon}
      aria-expanded={false} aria-controls={id} onClick={expand}>
      {progress ? 'Show earlier output' : count > PAGE_LINES || source.length > PAGE_CHARS
        ? 'Show more' : count === 1 ? 'Show full line' : 'Show all ' + count.toLocaleString('en-US') + ' lines'}
    </Button>
  );
  const liveTail = progress && !view && head < tail;
  // A workflow launch includes both the start message and a task record.
  const plainReceipt = !progress && !hasMedia && !props.failed;
  const quiet = plainReceipt && receipt === 'confirmation' && !syntax && count === 1 && source.length <= 160;
  const launch = plainReceipt && receipt === 'launch';
  const foldable = !props.pendingApproval && (launch || (label === 'Arguments' && (count > 5 || source.length > 240)));
  const visible = !foldable || open;
  const hint = launch ? source.slice(0, 100).split(/\r?\n| as background task /, 1)[0] : props.hint?.slice(0, 100);
  const meta = [syntax && languageNames[syntax], count > 1 && count.toLocaleString('en-US') + ' lines'].filter(Boolean).join(' · ');
  const title = launch ? 'Launch receipt' : label;
  const description = [props.failed && 'Error', title, meta].filter(Boolean).join(' · ');
  const copyLabel = label === 'Patch' ? 'Copy code' : 'Copy ' + label.toLowerCase();
  return (
    <div className={'ToolCallCard-row' + (quiet ? ' ToolCallCard-receipt' : '')} data-row={label}
      data-failed={props.failed || undefined} data-completed={props.completed || undefined}>
      {view && visible && <div className="ToolCallCard-bar">
        {progress && <span>{live ? 'Paused' : 'Snapshot'}</span>}
        {collapseButton(true)}
      </div>}
      <span className="ToolCallCard-mark" role="img" aria-label={label} title={description}>
        {marker(props)}
      </span>
      <div className="ToolCallCard-body">
        {foldable && (
          <button type="button" className="ToolCallCard-fold" aria-controls={id} aria-expanded={open}
            title={description} onClick={() => { if (!open) onRead?.(); setOpen(!open); }}>
            {open ? <ChevronDownIcon size={12} /> : <ChevronRightIcon size={12} />}
            <span>{title}</span>
            {hint && <bdi>{hint}</bdi>}
            {meta && <span className="ToolCallCard-info">· {meta}</span>}
          </button>
        )}
        <div className="ToolCallCard-content" id={id} tabIndex={-1} hidden={!visible}>
          {visible && <>
            {syntax ? <ToolCode text={source} language={syntax} />
              : content(!progress && parts ? parts : [{ type: 'input_text', text: source }], head, tail, liveTail ? null : more)}
            {collapseButton(false)}
          </>}
        </div>
      </div>
      {source && <IconButton icon={copied ? CheckIcon : CopyIcon} size="small" variant="invisible"
        aria-label={copied ? 'Copied!' : copyLabel} onClick={() => void copy(source)} />}
      {liveTail && <div className="ToolCallCard-bar">
        <span>Latest</span>
        {more}
      </div>}
    </div>
  );
}

export function ToolOutputBody({ output, live, file, receipt, failed, onRead }: {
  output: string; live?: boolean; file?: string; receipt?: Receipt; failed?: boolean; onRead?: () => void;
}) {
  const parts = useMemo(() => live ? null : parseToolContent(output), [live, output]);
  const text = useMemo(() => parts ? parts.flatMap(p => p.type === 'input_text' && p.text ? [p.text] : []).join('\n') : output,
    [parts, output]);
  const language = useMemo(() => !live && !parts && text.length <= PREVIEW_CHARS ? outputLanguage(text, file) : undefined,
    [file, live, parts, text]);
  return <ToolTextBlock label="Output" text={text} receipt={receipt} failed={failed}
    language={language} parts={parts ?? undefined} live={live} onRead={onRead} />;
}

function ContentPart({ part }: { part: Exclude<ToolContentPart, { type: 'input_text' }> }) {
  switch (part.type) {
    case 'input_image':
      return part.image_url
        ? <ToolImage src={part.image_url} />
        : <span className="ToolCallCard-file">image {part.file_id || ''}</span>;
    case 'input_file': {
      const name = part.filename || part.file_id || 'file';
      if (part.file_url) {
        return <Button as="a" href={part.file_url} target="_blank" rel="noopener noreferrer" size="small" leadingVisual={FileIcon}>{name}</Button>;
      }
      if (part.file_data) {
        return <Button as="a" href={'data:application/octet-stream;base64,' + part.file_data} download={name} size="small" leadingVisual={FileIcon}>{name}</Button>;
      }
      return <span className="ToolCallCard-file"><FileIcon size={14} /> {name}</span>;
    }
  }
}

// ToolImage is the picture at a size that fits the card, opening at its
// natural size on click.
function ToolImage({ src }: { src: string }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <img className="ToolCallCard-image" src={src} alt="tool result" onClick={() => setOpen(true)} />
      {open && (
        <ZoomOverlay onClose={() => setOpen(false)}>
          <img src={src} alt="tool result" />
        </ZoomOverlay>
      )}
    </>
  );
}

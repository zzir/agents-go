import { Fragment, useId, useMemo, useRef, useState, type ReactNode } from 'react';
import { Button, IconButton } from '@primer/react';
import { CheckIcon, ChevronDownIcon, ChevronUpIcon, CopyIcon, FileIcon } from '@primer/octicons-react';
import { useCopy } from '@/lib/hooks';
import { parseToolContent, type ToolContentPart } from '@/lib/toolContent';
import { ZoomOverlay } from '@/features/chat/ZoomOverlay';
import './ToolOutputBody.css';

const PREVIEW_LINES = 40;
const PREVIEW_CHARS = 8192;
const PAGE_LINES = 1024;
const PAGE_CHARS = 65536;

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

type TextBlockProps = {
  text: string;
  label: string;
  live?: boolean;
  parts?: ToolContentPart[];
  onRead?: () => void;
};

export function ToolTextBlock({ text, label, live = false, parts, onRead }: TextBlockProps) {
  const { copy, copied } = useCopy();
  const id = useId();
  const moreRef = useRef<HTMLButtonElement>(null);
  const lessRef = useRef<HTMLButtonElement>(null);
  const [expanded, setExpanded] = useState<{ text: string; head: number; tail: number; snapshot: boolean } | null>(null);
  // Only an explicit request for earlier logs pins a snapshot. The final
  // result can be much shorter and must not move the page under the reader.
  const view = expanded?.snapshot || expanded?.text === text ? expanded : null;
  const progress = live || !!view?.snapshot;
  const source = view?.text ?? text;
  const count = useMemo(() => progress ? 0 : lineCount(source), [progress, source]);
  if (!source && !parts) return null;
  const { head, tail } = view ?? preview(source, progress, count);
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
  const progressLabel = view ? (live ? 'Paused' : 'Snapshot') : (tail ? 'Latest' : 'Live');
  return (
    <div className="ToolCallCard-output">
      <div className="ToolCallCard-output-label">
        <span>{label}</span>
        {progress ? <span>{progressLabel}</span>
          : count > 1 && <span>{count.toLocaleString('en-US')} lines</span>}
        <div className="ToolCallCard-output-actions">
          {collapseButton(true)}
          {source && (
            <IconButton icon={copied ? CheckIcon : CopyIcon} size="small" variant="invisible"
              aria-label={copied ? 'Copied!' : 'Copy ' + label.toLowerCase()}
              onClick={() => void copy(source)} />
          )}
        </div>
      </div>
      <div className="ToolCallCard-content" id={id} tabIndex={-1}>
        {content(!progress && parts ? parts : [{ type: 'input_text', text: source }], head, tail, more)}
        {collapseButton(false)}
      </div>
    </div>
  );
}

export function ToolOutputBody({ output, live, onRead }: { output: string; live?: boolean; onRead?: () => void }) {
  const parts = useMemo(() => live ? null : parseToolContent(output), [live, output]);
  const text = useMemo(() => parts ? parts.flatMap(p => p.type === 'input_text' && p.text ? [p.text] : []).join('\n') : output,
    [parts, output]);
  return <ToolTextBlock label="Output" text={text} parts={parts ?? undefined} live={live} onRead={onRead} />;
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

import { memo, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { displayMarkdownText, useAsyncMarkdown } from '@/lib/markdown';
import { MarkdownTableControls } from './MarkdownTableControls';

interface Props {
  text: string;
  displayText?: (text: string) => string;
  className?: string;
}

// Keep the sanitized DOM stable across parent renders, including selections
// and table scroll positions. Only settled messages get interactive controls.
export const MarkdownContent = memo(function MarkdownContent({ text, displayText, className }: Props) {
  const html = useAsyncMarkdown(text);
  const markup = useMemo(() => ({ __html: html }), [html]);
  const ref = useRef<HTMLDivElement>(null);
  const labels = useRef<ReturnType<typeof displayMarkdownText>>(null);
  const [tables, setTables] = useState<HTMLTableElement[]>([]);
  useLayoutEffect(() => {
    if (html.includes('class="md-table"')) {
      setTables([...ref.current!.querySelectorAll<HTMLTableElement>('.md-table > .md-table-scroll > table')]);
    } else {
      setTables(current => current.length ? [] : current);
    }
    return () => {
      labels.current?.();
      labels.current = null;
    };
  }, [html]);
  useLayoutEffect(() => {
    if (labels.current) labels.current(displayText);
    else if (displayText && ref.current) labels.current = displayMarkdownText(ref.current, displayText);
  }, [html, displayText]);
  return (
    <>
      <div className={className} ref={ref} dangerouslySetInnerHTML={markup} />
      {tables.map((table, i) => createPortal(
        <MarkdownTableControls table={table} />, table.closest('.md-table')!, i,
      ))}
    </>
  );
});

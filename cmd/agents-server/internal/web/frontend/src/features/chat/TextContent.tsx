import { useLayoutEffect, useMemo, useRef } from 'react';
import { displayMarkdownText, useAsyncMarkdown, splitMermaidBlocks } from '@/lib/markdown';
import { MermaidBlock } from '@/features/chat/MermaidBlock';

interface MermaidSegment {
  type: 'md' | 'mermaid';
  text: string;
}

function MdSegment({ text, displayText }: { text: string; displayText?: (text: string) => string }) {
  const html = useAsyncMarkdown(text);
  // A new wrapper would reset the labels on an unrelated parent render.
  const markup = useMemo(() => ({ __html: html }), [html]);
  const ref = useRef<HTMLDivElement>(null);
  const labels = useRef<ReturnType<typeof displayMarkdownText>>(null);
  // Only replacing the HTML invalidates the original text nodes.
  useLayoutEffect(() => () => {
    labels.current?.();
    labels.current = null;
  }, [html]);
  useLayoutEffect(() => {
    if (labels.current) labels.current(displayText);
    else if (displayText && ref.current) labels.current = displayMarkdownText(ref.current, displayText);
  }, [html, displayText]);
  return <div ref={ref} dangerouslySetInnerHTML={markup} />;
}

// One settled assistant text: markdown through the worker pipeline, with each
// fenced ```mermaid``` block rendered as a diagram in place.
export function TextContent({ content, displayText }: { content: string; displayText?: (text: string) => string }) {
  const segments: MermaidSegment[] = useMemo(() => splitMermaidBlocks(content), [content]);
  return (
    <div className="turn-text markdown-body">
      {segments.map((seg, i) =>
        seg.type === 'mermaid'
          ? <MermaidBlock key={`m${i}`} source={seg.text} />
          : <MdSegment key={`t${i}`} text={seg.text} displayText={displayText} />
      )}
    </div>
  );
}

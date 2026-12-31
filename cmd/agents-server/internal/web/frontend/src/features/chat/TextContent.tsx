import { useMemo } from 'react';
import { splitMermaidBlocks } from '@/lib/markdown';
import { MermaidBlock } from '@/features/chat/MermaidBlock';
import { MarkdownContent } from './MarkdownContent';

interface MermaidSegment {
  type: 'md' | 'mermaid';
  text: string;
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
          : <MarkdownContent key={`t${i}`} text={seg.text} displayText={displayText} />
      )}
    </div>
  );
}

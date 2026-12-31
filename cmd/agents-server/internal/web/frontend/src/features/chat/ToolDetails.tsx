import type { ReactNode } from 'react';
import { Button } from '@primer/react';
import { ArrowRightIcon } from '@primer/octicons-react';
import { ToolTextBlock } from './ToolOutputBody';

interface ToolDetailsProps {
  input?: ReactNode;
  output?: ReactNode;
  command?: boolean;
  task?: { summary?: string; status?: string };
  onRead?: () => void;
  onInspect?: () => void;
}

export function ToolDetails({ input, output, command, task, onRead, onInspect }: ToolDetailsProps) {
  const result = task?.summary && <ToolTextBlock label="Task result" text={task.summary} onRead={onRead}
    failed={task.status === 'failed'} completed={task.status === 'completed'} />;
  if (!input && !output && !result) return null;
  return (
    <>
      <div className="ToolCallCard-output">
        {input}
        {!command && result}
        {output}
        {command && result}
      </div>
      {result && onInspect && (
        <Button className="ToolCallCard-inspect" size="small" variant="invisible" trailingVisual={ArrowRightIcon} onClick={onInspect}>Inspect task</Button>
      )}
    </>
  );
}

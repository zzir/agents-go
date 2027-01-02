import { DiffLines } from '@/components/DiffLines';
import { diffLines } from '@/lib/diff';
import type { ManagementPreview } from '@/lib/protocol';
import { specFromStored } from '@/lib/workflowArgs';
import type { Workflow } from '@/features/workflows/graph';
import { WorkflowSpecBody } from './WorkflowSpecBody';

function text(value?: Record<string, unknown>) {
  return value ? JSON.stringify(value, null, 2).replace(/\\n/g, '\n') : '';
}

// Both sides come from the saved proposal. Never resolve mutable names on reload.
export function ManagementChange({ preview: p }: { preview: ManagementPreview }) {
  const workflow = p.resource === 'workflows' ? (p.after ?? p.before) : null;
  return <div className="ToolCallCard-wf">
    <strong>{p.action.toUpperCase()} · {p.resource.replace(/_/g, ' ')} · {p.scope}</strong>
    {p.target && <code>{p.target}</code>}
    {p.effects?.map((effect, i) => <p key={i}>{effect}</p>)}
    {workflow && <WorkflowSpecBody spec={specFromStored(workflow as unknown as Workflow, id => id)} />}
    <div className="ToolCallCard-wf-diff"><DiffLines lines={diffLines(text(p.before), text(p.after))} /></div>
    <span className="FormControl-caption">Approves this change once. All clients using a static token share the same identity.</span>
  </div>;
}

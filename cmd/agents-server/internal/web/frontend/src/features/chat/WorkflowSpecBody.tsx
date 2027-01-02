import { Label } from '@primer/react';
import { InlineMeta } from '@/components/InlineMeta';
import { EdgeGraph } from '@/features/workflows/graph';
import { specSteps, stepFlags, type WorkflowSpec } from '@/lib/workflowArgs';

export function WorkflowSpecBody({ spec }: { spec: WorkflowSpec }) {
  const b = spec.budget;
  const bounds = ([['steps', b.max_steps], ['tokens', b.max_tokens], ['minutes', b.max_minutes], ['laps', b.max_laps]] as const)
    .filter(([, v]) => v > 0).map(([unit, v]) => `${v} ${unit}`);
  return (
    <div className="ToolCallCard-wf">
      {spec.description && <div className="ToolCallCard-wf-desc">{spec.description}</div>}
      <ol className="ToolCallCard-wf-steps">
        {spec.steps.map((s, i) => (
          <li key={i} className="ToolCallCard-wf-step">
            <div className="ToolCallCard-wf-step-head">
              <span className="ToolCallCard-wf-step-name">{s.name || `Step ${i + 1}`}</span>
              <span className="ToolCallCard-wf-step-agent">{s.agent}</span>
              {stepFlags(s).map(f => <Label key={f} variant="secondary" size="small">{f}</Label>)}
            </div>
            {s.prompt && <pre className="ToolCallCard-wf-prompt">{s.prompt}</pre>}
          </li>
        ))}
      </ol>
      {spec.steps.length > 0 && <EdgeGraph steps={specSteps(spec)} always />}
      {bounds.length > 0 && <InlineMeta as="div" className="ToolCallCard-wf-budget"><span>Budget per run</span>{bounds}</InlineMeta>}
    </div>
  );
}

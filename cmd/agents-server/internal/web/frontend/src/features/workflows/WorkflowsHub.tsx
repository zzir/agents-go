import { useEffect, useState } from 'react';
import { HubNav } from '@/components/HubNav';
import { HistoryIcon, WorkflowIcon, ZapIcon } from '@primer/octicons-react';
import { WorkflowPanel } from '@/features/workflows/WorkflowPanel';
import { TriggersView } from '@/features/workflows/TriggersView';
import { RunsView } from '@/features/workflows/RunsView';
import './hub.css';

// The hub's three views: what a workflow IS, what fires it on its own, and every
// execution across sessions — authored once, then watched, which a dialog cannot host.
export type HubTab = 'definitions' | 'triggers' | 'runs';

interface WorkflowsHubProps {
  tab: HubTab;
  onTabChange: (tab: HubTab) => void;
  // The conversation the person was in: the default target of a Run and a
  // new trigger.
  sessionId: string | null;
  // Moves whenever any execution does, so the Runs view follows live work.
  tasksSig: string;
  onOpenRun: (sessionId: string, taskId: string) => void;
}

// WorkflowsHub is the middle column when the sidebar's Workflows entry is
// selected. Its header sits on the same 48px line as the chat top bar.
export function WorkflowsHub({ tab, onTabChange, sessionId, tasksSig, onOpenRun }: WorkflowsHubProps) {
  // Keep-alive (invariant 51): a view is mounted on first visit and kept hidden;
  // RunsView stays fresh off tasksSig while hidden, its ticker standing down.
  const [visited, setVisited] = useState<Set<HubTab>>(() => new Set([tab]));
  useEffect(() => {
    setVisited(prev => (prev.has(tab) ? prev : new Set(prev).add(tab)));
  }, [tab]);

  return (
    <div className="hub workflow-hub">
      <HubNav label="Workflows" active={tab} onChange={onTabChange} items={[
        { tab: 'definitions', label: 'Definitions', icon: WorkflowIcon },
        { tab: 'triggers', label: 'Triggers', icon: ZapIcon },
        { tab: 'runs', label: 'Runs', icon: HistoryIcon },
      ]} />
      <div className="hub-body">
        {visited.has('definitions') && <WorkflowPanel sessionId={sessionId} hidden={tab !== 'definitions'} />}
        {visited.has('triggers') && <TriggersView sessionId={sessionId} hidden={tab !== 'triggers'} />}
        {visited.has('runs') && (
          <div className="hub-view" hidden={tab !== 'runs'}>
            <div className="hub-content">
              <RunsView version={tasksSig} onOpenRun={onOpenRun} active={tab === 'runs'} onViewDefinitions={() => onTabChange('definitions')} />
            </div>
          </div>
        )}
      </div>
    </div>
  );
}

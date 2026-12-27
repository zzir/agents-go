import { createContext, useContext, useState, type ReactNode } from 'react';
import { Link } from '@primer/react';
import { openSettingsTab } from './settingsLink';

// Carry the suggested model across lazy tab loads without copying credentials.
type AgentSeed = { providerId: string; decision: boolean; model: string };
type Request = [AgentSeed | null, (seed: AgentSeed | null) => void];
const AgentSetupContext = createContext<Request>([null, () => {}]);
const ReviewerTarget = createContext<[string, (key: string) => void]>(['', () => {}]);

export function AgentSetup({ children }: { children: ReactNode }) {
  const request = useState<AgentSeed | null>(null);
  const target = useState('');
  return <AgentSetupContext value={request}><ReviewerTarget value={target}>{children}</ReviewerTarget></AgentSetupContext>;
}

export function useAgentSetup() {
  return useContext(AgentSetupContext);
}

export function useReviewerTarget() {
  return useContext(ReviewerTarget);
}

export function SystemAgentsLink({ setting }: { setting: 'system_guardrail_agent' | 'system_command_review_agent' }) {
  const [, request] = useReviewerTarget();
  return <Link as="button" type="button" onClick={() => {
    request(setting);
    openSettingsTab('general');
  }}>System Agents</Link>;
}

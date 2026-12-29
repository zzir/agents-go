import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from 'react';
import { Link } from '@primer/react';
import { openSettingsTab } from './settingsLink';

// Carry the suggested model across lazy tab loads without copying credentials.
type AgentSeed = { providerId: string; decision: boolean; model: string };
type FirstSession = { tab?: string; startSession: (agentId: string) => void };
type Request = [AgentSeed | null, (seed: AgentSeed | null) => void, FirstSession?];
const AgentSetupContext = createContext<Request>([null, () => {}]);
const ReviewerTarget = createContext<[string, (key: string) => void]>(['', () => {}]);

export function AgentSetup({ children, firstSession }: { children: ReactNode; firstSession?: FirstSession }) {
  const request = useState<AgentSeed | null>(null);
  const target = useState('');
  return <AgentSetupContext value={[...request, firstSession]}><ReviewerTarget value={target}>{children}</ReviewerTarget></AgentSetupContext>;
}

export function useAgentSetup() {
  return useContext(AgentSetupContext);
}

// Enter an empty panel once. Cancel stays on its list. Continue only after
// the saved form unmounts, and never move a person who left during the write.
export function useSetupStep(active: boolean, pending: boolean, openEmpty: (() => void) | undefined, next: (id: string) => void) {
  const first = useRef(true);
  const [created, setCreated] = useState('');
  useEffect(() => {
    if (!active || pending || !first.current) return;
    first.current = false;
    openEmpty?.();
  }, [active, pending, openEmpty]);
  useEffect(() => {
    if (!created) return;
    setCreated('');
    if (active && !pending) next(created);
  }, [created, active, pending, next]);
  return active ? setCreated : undefined;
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

import { createContext, useContext, useState, type ReactNode } from 'react';

// Keep just the selected endpoint id until the Agents tab (lazy, then kept
// mounted) can consume it. Closing Settings drops any outstanding request.
type Request = [providerId: string | null, setProviderId: (id: string | null) => void];
const AgentSetupContext = createContext<Request>([null, () => {}]);

export function AgentSetup({ children }: { children: ReactNode }) {
  const request = useState<string | null>(null);
  return <AgentSetupContext value={request}>{children}</AgentSetupContext>;
}

export function useAgentSetup() {
  return useContext(AgentSetupContext);
}

import type { SandboxLite, Workspace } from './binding';
import { api } from './api';
import { useApi } from './hooks';

export function useWorkspaces(enabled = true) {
  return useApi<Workspace[]>(enabled ? () => api.workspaces.list() : null, [], 'workspaces');
}

export function useSandboxes(enabled = true) {
  return useApi<SandboxLite[]>(enabled ? () => api.sandboxes.list() : null, [], 'sandboxes');
}

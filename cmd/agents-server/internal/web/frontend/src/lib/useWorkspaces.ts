import { api } from './api';
import type { SandboxLite, Workspace } from './binding';
import { useApi } from './hooks';

export function useWorkspaces(enabled = true) {
  return useApi(enabled ? () => api.workspaces.list() as Promise<Workspace[]> : null, [], 'workspaces');
}

export function useSandboxes(enabled = true) {
  return useApi(enabled ? () => api.sandboxes.list() as Promise<SandboxLite[]> : null, [], 'sandboxes');
}

import { api } from './api';
import type { SandboxLite, Workspace } from './binding';
import { useApi } from './hooks';

export function useWorkspaces() {
  return useApi(() => api.workspaces.list() as Promise<Workspace[]>, [], 'workspaces');
}

export function useSandboxes() {
  return useApi(() => api.sandboxes.list() as Promise<SandboxLite[]>, [], 'sandboxes');
}

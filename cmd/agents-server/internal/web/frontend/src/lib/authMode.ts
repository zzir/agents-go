import { authConfig, type AuthConfig } from '@/lib/api';
import { useApi } from '@/lib/hooks';

// useAuthMode is the server's auth mode ('token' or 'oauth'), '' until known.
// Token mode hides team controls such as Members and the owner filter.
export function useAuthMode(): string {
  const { data } = useApi<AuthConfig>(authConfig, [], 'auth:config');
  return data?.mode || '';
}

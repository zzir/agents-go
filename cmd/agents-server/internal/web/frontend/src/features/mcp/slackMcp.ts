import type { ApiSchemas } from '@/lib/api';

// Keep the hint in sync with mcpservers.OAuthScopes. Blank stays blank on save.
export const SLACK_DEFAULT_SCOPES = 'im:history search:read.im search:read.mpim search:read.private search:read.public';
export const SLACK_EMPTY_CATALOG = 'Slack returned no tools. Check the Slack app’s MCP setting and OAuth user scopes.';

export function isSlackOAuth(config?: ApiSchemas['store.HTTPMcpConfig']) {
  return config?.auth_mode === 'oauth' && slackMcpEndpoint(config.endpoint) === 'official';
}

// Only the official endpoint supports identity verification. Other URLs on
// Slack's MCP host must not fall through to the ordinary shared server rules.
export function slackMcpEndpoint(endpoint?: string) {
  if (!endpoint) return;
  try {
    const url = new URL(endpoint);
    if (url.hostname.replace(/\.+$/, '') !== 'mcp.slack.com') return;
    return url.origin === 'https://mcp.slack.com' && !url.username && !url.password &&
      (url.pathname === '/mcp' || url.pathname === '/mcp/') && !url.search && !url.hash ? 'official' : 'unsupported';
  } catch {
    return;
  }
}

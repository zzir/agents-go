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

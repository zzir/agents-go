import type { ApiSchemas } from '@/lib/api';

// Use the configured policy in the editor and before sending a first message.
export function toolPolicy(approval?: ApiSchemas['store.ApprovalGroup']): string {
  const { approval_mode: mode, approve_tools: listed, command_review: review } = approval ?? {};
  if (mode === 'always') return 'Ask before every tool call, including MCP tools.';
  const rule = mode === 'on_change' ? 'Ask before tools that can make changes.' : 'Tools can run automatically.';
  const extra = listed?.length ? ` Always ask for ${listed.length} listed tool${listed.length > 1 ? 's' : ''}.` : '';
  const auto = review === 'auto' && mode === 'on_change' && !listed?.includes('exec_command');
  return rule + extra + (auto ? ' Eligible commands may be approved automatically.' : '');
}

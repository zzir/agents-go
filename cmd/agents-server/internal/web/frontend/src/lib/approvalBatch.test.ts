// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest';
import { api } from '@/lib/api';
import { patchApprovalBatch } from '@/lib/approvalBatch';
import { appendToolCall, applyToolResult } from '@/lib/streamReducer';
import { findToolCall, type TimelineEntry, type ToolCall } from '@/lib/timeline';

const batch = { run_id: 'r1', approval_id: 'v1', tool_call_ids: ['a', 'b'] };
const pending = (id: string, version = 'v1'): ToolCall => ({
  tool_call_id: id, tool_name: 'exec_command', arguments: '{}', status: null, output: null,
  needs_approval: true, approvalRunId: 'r1', approval_id: version,
});
const messages: TimelineEntry[] = [{
  role: 'turn', runId: 'r1', parts: [{ type: 'tools', toolCalls: [pending('a'), pending('b'), pending('other')] }],
}];

afterEach(() => vi.unstubAllGlobals());

it('posts the exact pause and call ids and surfaces a stale decision as a conflict', async () => {
  const fetch = vi.fn().mockResolvedValue(new Response('{}', { status: 409 }));
  vi.stubGlobal('fetch', fetch);
  await expect(api.sessions.approveAll('s1', batch)).rejects.toMatchObject({ status: 409 });
  const request: Request = fetch.mock.calls[0][0];
  expect(new URL(request.url).pathname).toBe('/api/v1/sessions/s1/approvals/approve-all');
  expect(request.method).toBe('POST');
  expect(await request.json()).toEqual(batch);
});

it('only marks the selected calls and restores them after a failed request', () => {
  const marked = patchApprovalBatch(messages, batch, 'approved');
  expect(['a', 'b', 'other'].map(id => findToolCall(marked, id)?.status)).toEqual(['approved', 'approved', null]);
  expect(patchApprovalBatch(marked, batch, null)).toEqual(messages);
  expect(patchApprovalBatch(messages, { ...batch, run_id: 'r2' }, 'approved')).toBe(messages);
  expect(patchApprovalBatch(messages, { ...batch, approval_id: 'v2' }, 'approved')).toBe(messages);
});

it('does not roll back a completed call or reopen a previous pause when a call id is reused', () => {
  const marked = patchApprovalBatch(messages, batch, 'approved');
  const done = applyToolResult(marked, 'a', 'ok')!;
  const next = appendToolCall(done, pending('b', 'v2'), '')!;
  expect(patchApprovalBatch(next, batch, null)).toBe(next);
  expect(findToolCall(next, 'a')?.status).toBe('completed');
  expect(findToolCall(next, 'b')).toMatchObject({ approval_id: 'v2', status: null });
});

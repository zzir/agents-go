import type { BridgePendingCall } from '@/lib/api/types';
import type { ApproveAllRequest } from '@/lib/api';
import { type ApprovalIdentity, PER_CALL_APPROVALS } from '@/lib/protocol';
import { findToolCall, patchToolCall, type TimelineEntry, type ToolCall } from '@/lib/timeline';

// A pause shares a deadline across its calls. A later pause can reuse the run ID.
export function approvalExpiry(pending?: BridgePendingCall[], decision?: ApprovalIdentity) {
  if (!decision) return;
  return pending?.find(c => c.run_id === decision.run_id && c.approval_id === decision.approval_id)?.expires_at;
}

// A replay can mix pauses in one turn. Never salvage a partial batch from it.
export function approvalBatch(pending: ToolCall[]): ApproveAllRequest | null {
  if (pending.length < 2) return null;
  const { approvalRunId: run_id, approval_id } = pending[0];
  if (!run_id?.trim() || !approval_id?.trim()) return null;
  const seen = new Set<string>();
  const tool_call_ids: string[] = [];
  for (const call of pending) {
    const id = call.tool_call_id;
    if (call.approvalRunId !== run_id || call.approval_id !== approval_id ||
        !call.tool_name?.trim() || !id?.trim() || seen.has(id)) return null;
    seen.add(id);
    if (!PER_CALL_APPROVALS.has(call.tool_name)) tool_call_ids.push(id);
  }
  return tool_call_ids.length >= 2 ? { run_id, approval_id, tool_call_ids } : null;
}

// A result or a fresh pause may have arrived while the POST was in flight.
export function patchApprovalBatch(messages: TimelineEntry[], batch: ApproveAllRequest, status: 'approved' | null): TimelineEntry[] {
  const before = status === 'approved' ? null : 'approved';
  for (const id of batch.tool_call_ids) {
    const call = findToolCall(messages, id);
    if (!call || call.approvalRunId !== batch.run_id || call.approval_id !== batch.approval_id || call.status !== before) continue;
    messages = patchToolCall(messages, id, { status }, batch.run_id, batch.approval_id) ?? messages;
  }
  return messages;
}

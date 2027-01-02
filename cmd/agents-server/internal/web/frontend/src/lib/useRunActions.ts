import { useMemo } from 'react';
import { useConfirm } from '@primer/react';
import type { ChatViewActions } from '@/features/chat/ChatView';
import { resolveWorkflow, WORKFLOW_COMMAND } from '@/features/chat/SlashMenu';
import { api, getToken } from './api';
import { approvalExpiry, patchApprovalBatch } from './approvalBatch';
import { putBackInComposer } from './composer';
import type { WorkflowPick } from './drafts';
import { mayInject } from './im';
import { frameTooLarge } from './messageSize';
import { EV, newInputId, type ApprovalIdentity, type ChatRunRequest } from './protocol';
import { patchToolCall } from './timeline';
import { toast } from './toast';
import type { useSessionController } from './useSessionController';

type RunActions = Pick<ChatViewActions,
  'onSend' | 'onLocalSend' | 'onInject' | 'onCancel' | 'onApprove' | 'onReject' | 'onApproveAll' | 'onRegenerate'>;

// Measure before creating a session. A frame over the limit closes the connection.
const PLACEHOLDER_SESSION_ID = '00000000-0000-0000-0000-000000000000';

function tooLarge(payload: ChatRunRequest) {
  if (!frameTooLarge(EV.runCreate, payload)) return false;
  toast.error('Message is too large');
  return true;
}

export function useRunActions(session: ReturnType<typeof useSessionController>['run']) {
  const { activeSession: sid, activeSessionRef, withSession, switchBranch, meta, imKind, socket, drafts, getSession, updateSS } = session;
  const { wsRef, sendRun, sessionRunRef, queueInput, dropQueued, reloadSession } = socket;
  const bound = !!meta?.workspaceId;
  const pending = meta?.pending;
  const waiting = !!meta?.ownPending;
  const abandon = meta?.ownPending?.run_id;
  const confirm = useConfirm();

  // Streaming frames change the transcript, not these handlers.
  return useMemo<RunActions>(() => {
    const connected = () => {
      if (wsRef.current?.isConnected()) return true;
      toast.error('Connection lost, reconnecting — message not sent');
      return false;
    };

    async function runWorkflow(spec: string, agent: string, workspaceId?: string, pick?: WorkflowPick) {
      const token = getToken();
      if (!spec) {
        toast.error('Which workflow? /workflow <name> <brief>');
        return false;
      }
      let wf;
      try {
        const workflows = await api.workflows.list();
        if (!workflows.length) {
          toast.error('No workflows yet. Choose Workflows from your account menu or the icon rail to add one.');
          return false;
        }
        wf = resolveWorkflow(spec, workflows, pick);
      } catch (e) {
        toast.error((e as Error).message || 'Could not list workflows');
        return false;
      }
      if (!token || token !== getToken() || getSession(sid).branchPending) return false;
      return withSession(agent, workspaceId, async id => {
        if (token !== getToken()) return false;
        try {
          await api.workflows.run(wf.id, { session_id: id, input: wf.brief, ...(workspaceId && { workspace_id: workspaceId }) }, wf);
          toast.success(`Started "${wf.name}" in the background — the result comes back here`);
          if (!bound && !workspaceId) toast.info('This session has no workspace — the workflow has no file or command tools');
          void reloadSession(id);
          return true;
        } catch (e) {
          toast.error((e as Error).message || 'Could not start the workflow');
          return false;
        }
      });
    }

    function canDecide(id: string, decision: ApprovalIdentity) {
      if (id !== activeSessionRef.current || getSession(id).branchPending) return false;
      const expires = approvalExpiry(pending, decision);
      if (!expires || Date.parse(expires) > Date.now()) return true;
      toast.error('Approval expired — refreshing the conversation');
      void reloadSession(id);
      return false;
    }

    function decide(status: 'approved' | 'rejected', callId: string, value?: string, decision?: ApprovalIdentity) {
      if (!sid || !wsRef.current) return;
      if (!decision) {
        toast.error('Missing approval details — refresh before deciding');
        return;
      }
      if (!canDecide(sid, decision)) return;
      const sent = status === 'approved'
        ? wsRef.current.send(EV.toolApprove, { tool_call_id: callId, scope: imKind ? 'once' : value, ...decision })
        : wsRef.current.send(EV.toolReject, { tool_call_id: callId, reason: value || undefined, ...decision });
      if (!sent) {
        toast.error(`Not connected — ${status === 'approved' ? 'approval' : 'rejection'} not sent, try again`);
        return;
      }
      // Only change the card after a successful synchronous send. It may belong to the inspected task.
      updateSS(sid, s => {
        const patch = (messages: typeof s.messages) => patchToolCall(messages, callId, { status }, decision.run_id, decision.approval_id);
        const messages = patch(s.messages);
        if (messages) return { ...s, messages };
        if (!s.taskView) return s;
        const child = patch(s.taskView.messages);
        return child ? { ...s, taskView: { ...s.taskView, messages: child } } : s;
      });
    }

    return {
      async onSend(input, agent, workspaceId, attachments, pick) {
        if (getSession(sid).branchPending || !connected()) return false;
        if (WORKFLOW_COMMAND.test(input)) {
          return runWorkflow(input.replace(WORKFLOW_COMMAND, '').trim(), agent, workspaceId, pick);
        }
        const payload: ChatRunRequest = { session_id: sid || PLACEHOLDER_SESSION_ID, input_id: newInputId(), input, agent_config_id: agent };
        if (attachments?.length) payload.attachment_ids = attachments.map(a => a.id);
        if (workspaceId) payload.workspace_id = workspaceId;
        if (tooLarge(payload)) return false;
        return withSession(agent, workspaceId, id => sendRun({ ...payload, session_id: id }));
      },
      async onLocalSend(input) {
        if (!sid || (imKind !== 'thread' && imKind !== 'derived') || !input.trim()) return false;
        if (WORKFLOW_COMMAND.test(input)) {
          toast.info('Manual workflow runs are unavailable in Slack conversations');
          return false;
        }
        if (waiting && !abandon) {
          toast.info('Refresh the conversation before replacing the pending run');
          return false;
        }
        const payload: ChatRunRequest = { session_id: sid, input, intent: 'local', input_id: newInputId(), abandon_run_id: abandon };
        if (tooLarge(payload)) return false;
        if (abandon && !await confirm({
          title: 'Abandon the pending run?',
          content: 'Run ' + abandon + ' will stop. Its pending tool calls will be discarded and it cannot finish its reply. Your new reply will appear only in the workbench.',
          confirmButtonContent: 'Abandon and send locally', confirmButtonType: 'danger',
        })) return false;
        if (activeSessionRef.current !== sid) return false;
        return sendRun(payload);
      },
      onInject(text, queue, target) {
        const runId = getSession(sid).liveRunId;
        if (!sid || !runId || !mayInject(runId, queue, !!imKind, target)) {
          toast.info('The run changed — your message is still in the box');
          return false;
        }
        const item = { clientMsgId: newInputId(), runId, text, queue };
        queueInput(sid, item);
        api.runs.inject(runId, { queue, input: text, ...(target && { intent: target.intent, input_id: item.clientMsgId }) }).catch((e: Error & { status?: number }) => {
          // A run ending during the request may already have returned this item.
          if (!dropQueued(sid, item.clientMsgId)) return;
          putBackInComposer(drafts, sid, text);
          toast.error(e?.status === 409 ? `Not queued — ${e.message}` : 'Could not queue the message — it is back in the box');
        });
        return true;
      },
      onCancel(graceful) {
        const runId = sid && sessionRunRef.current[sid];
        return !!runId && !!wsRef.current?.send(EV.runCancel, { run_id: runId, mode: graceful ? 'graceful' : '' });
      },
      onApprove: (id, scope, decision) => decide('approved', id, scope, decision),
      onReject: (id, reason, decision) => decide('rejected', id, reason, decision),
      async onApproveAll(id, batch) {
        if (imKind || !canDecide(id, batch)) return;
        const mark = (status: 'approved' | null) => updateSS(id, s => {
          const messages = patchApprovalBatch(s.messages, batch, status);
          return messages === s.messages ? s : { ...s, messages };
        });
        mark('approved');
        try {
          await api.sessions.approveAll(id, batch);
        } catch (e) {
          mark(null);
          const err = e as Error & { status?: number };
          if (err.status === 409) void reloadSession(id);
          toast.error(err.status === 409 ? 'Approval changed — review the current pending calls' : err.message || 'Could not approve the pending calls');
        }
      },
      async onRegenerate(entryId, agent, workspaceId) {
        if (!sid || getSession(sid).branchPending || !connected()) return;
        try {
          const previous = await switchBranch(sid, entryId);
          const { branchPending, messages } = getSession(sid);
          if (branchPending || activeSessionRef.current !== sid) return;
          const tip = messages[messages.length - 1];
          if (tip?.role !== 'user' || tip.entryId !== entryId) {
            toast.info('The conversation changed — regenerate not started');
            return;
          }
          // Empty input answers the selected branch without appending another user message.
          const payload = { session_id: sid, input: '', agent_config_id: agent, ...(workspaceId && { workspace_id: workspaceId }) };
          if (wsRef.current?.send(EV.runCreate, payload)) return;
          try {
            await switchBranch(sid, previous);
            toast.error('Connection lost, reconnecting — regenerate not started');
          } catch {
            toast.error('Connection lost, reconnecting — the previous attempt is in the attempt switcher');
          }
        } catch (e) {
          toast.error((e as Error).message || 'Regenerate failed');
        }
      },
    };
  }, [sid, activeSessionRef, withSession, switchBranch, bound, waiting, abandon, pending, imKind, drafts, getSession, updateSS, wsRef,
    sendRun, sessionRunRef, queueInput, dropQueued, reloadSession, confirm]);
}

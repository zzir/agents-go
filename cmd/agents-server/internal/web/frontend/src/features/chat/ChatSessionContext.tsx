import type { BridgePendingCall } from '@/lib/api/types';
import { createContext, useContext, useId, useMemo, useRef, useState, type Context, type ReactNode } from 'react';
import type { ApproveAllRequest } from '@/lib/api';
import type { Checklist } from '@/lib/checklist';
import type { ApprovalIdentity, RunDiagnostic } from '@/lib/protocol';
import { backgroundItems, type BackgroundItem } from '@/lib/background';
import { isLive } from '@/lib/streamReducer';
import { taskRetryable, type TaskState } from '@/lib/taskEvents';

// The chat's session scope: four contexts split by how often each value moves —
// invariant 38. What moves per streaming delta stays a prop of the live TurnBlock.

export interface ChatSessionState {
  sessionId: string | null;
  im?: boolean;
  pending?: BridgePendingCall[];
  running: boolean;
  compacting: boolean;
  // Agent-config id → avatar path, for the parts that name an agent by id
  // (handoffs, trigger notes). Only configs WITH an avatar appear.
  agentAvatars: Record<string, string>;
  // Agent-config id → name, for a decision's "requested by".
  agentNames?: Record<string, string>;
  // Trouble the live run survived, badged on its process group.
  diagnostics?: RunDiagnostic[];
  // Set when the durable task list failed to load (the Tasks panel says so).
  tasksError?: string;
  // Whether the session is bound to a workspace (its forks and attempts share its files).
  workspaceBound?: boolean;
  // The newest todo_write on the timeline (lib/checklist.ts): the chip above
  // the composer shows it, and only its card opens by default.
  checklist?: Checklist | null;
}

export interface ChatActions {
  approve?: (toolCallId: string, scope?: string, decision?: ApprovalIdentity) => void;
  // Approves the given pending calls of one pause at once, resuming once.
  approveAll?: (sessionId: string, batch: ApproveAllRequest) => void;
  // reason, when given, is what the model reads as the rejected call's output.
  reject?: (toolCallId: string, reason?: string, decision?: ApprovalIdentity) => void;
  fork?: (messageId: string) => void;
  switchBranch?: (tipEntryId: string) => void;
  // Branches back to the user ENTRY id and runs again.
  regenerate?: (userEntryId: string) => void;
  openTrace: (runId: string, opener: HTMLButtonElement | null) => void;
  openContext?: () => void;
  // Folds the session now (POST /compact).
  compact?: () => void;
  inspectTask: (taskId: string) => void;
  retryTask: (taskId: string) => Promise<void>;
  stopTask: (taskId: string) => Promise<void>;
  dismissTask: (taskId: string) => Promise<void>;
  // Loads one trace span's payload, left out of the listing, from the session whose
  // stored rows hold it (the chat's own, or an inspected task's child).
  loadSpan?: (spanSessionId: string, runId: string, spanId: string) => Promise<void>;
  // Opens the Settings dialog on a tab (what an error card a Providers edit
  // would fix offers).
  openSettings?: (tab?: string) => void;
  // Fetches the task list again after it failed to load (invariant 79).
  retryTasks?: () => void;
}

export interface ChatTaskLookups {
  // toolCallId → whether the server would accept a retry of the task that call spawned.
  retryableByCallId: Record<string, boolean>;
  // toolCallId → live status (working/input_required) from run events; the
  // terminal status comes from the display projection on the call itself.
  liveTaskStatusByCallId: Record<string, string>;
  // toolCallId → the spawn label, for the card header before the terminal
  // projection lands.
  liveTaskLabelByCallId: Record<string, string>;
  // taskId → label, so task_status / task_stop cards name the task they act on.
  taskLabelById: Record<string, string>;
}

export interface ChatTasks {
  // The session's background work as one list.
  items: BackgroundItem[];
  lookups: ChatTaskLookups;
}

function sameEntries<V>(a: Record<string, V>, b: Record<string, V>): boolean {
  const ak = Object.keys(a);
  return ak.length === Object.keys(b).length && ak.every(k => a[k] === b[k]);
}

// deriveChatTasks builds the task context value from the socket's task state;
// given the previous value, each lookup (and the lookups object) keeps its
// identity while unchanged.
export function deriveChatTasks(tasks: Record<string, TaskState> | undefined, prev?: ChatTasks): ChatTasks {
  const next: ChatTaskLookups = { retryableByCallId: {}, liveTaskStatusByCallId: {}, liveTaskLabelByCallId: {}, taskLabelById: {} };
  for (const t of Object.values(tasks || {})) {
    if (t.toolCallId) {
      if (taskRetryable(t)) next.retryableByCallId[t.toolCallId] = true;
      if (isLive(t.status)) next.liveTaskStatusByCallId[t.toolCallId] = t.status;
      if (t.label) next.liveTaskLabelByCallId[t.toolCallId] = t.label;
    }
    if (t.taskId && t.label) next.taskLabelById[t.taskId] = t.label;
  }
  let lookups = next;
  if (prev) {
    const p = prev.lookups;
    if (sameEntries(next.retryableByCallId, p.retryableByCallId)) next.retryableByCallId = p.retryableByCallId;
    if (sameEntries(next.liveTaskStatusByCallId, p.liveTaskStatusByCallId)) next.liveTaskStatusByCallId = p.liveTaskStatusByCallId;
    if (sameEntries(next.liveTaskLabelByCallId, p.liveTaskLabelByCallId)) next.liveTaskLabelByCallId = p.liveTaskLabelByCallId;
    if (sameEntries(next.taskLabelById, p.taskLabelById)) next.taskLabelById = p.taskLabelById;
    if (next.retryableByCallId === p.retryableByCallId && next.liveTaskStatusByCallId === p.liveTaskStatusByCallId &&
      next.liveTaskLabelByCallId === p.liveTaskLabelByCallId && next.taskLabelById === p.taskLabelById) lookups = p;
  }
  return { items: backgroundItems(tasks), lookups };
}

// useDerivedChatTasks is deriveChatTasks with the previous value remembered,
// for the one caller that feeds the provider.
export function useDerivedChatTasks(tasks: Record<string, TaskState> | undefined): ChatTasks {
  const ref = useRef<{ tasks: Record<string, TaskState> | undefined; value: ChatTasks } | null>(null);
  if (!ref.current || ref.current.tasks !== tasks) {
    ref.current = { tasks, value: deriveChatTasks(tasks, ref.current?.value) };
  }
  return ref.current.value;
}

const SessionContext = createContext<ChatSessionState | null>(null);
const ActionsContext = createContext<ChatActions | null>(null);
const LookupsContext = createContext<ChatTaskLookups | null>(null);
const ItemsContext = createContext<BackgroundItem[] | null>(null);
const ReplayContext = createContext<{
  selected: string | null;
  select: React.Dispatch<React.SetStateAction<string | null>>;
} | null>(null);

interface ChatSessionProviderProps {
  session: ChatSessionState;
  actions: ChatActions;
  tasks: ChatTasks;
  children: ReactNode;
}

// The values must be memoized by the caller (ChatView): a fresh object per
// render would re-render every consumer on every delta.
export function ChatSessionProvider({ session, actions, tasks, children }: ChatSessionProviderProps) {
  const [selected, select] = useState<string | null>(null);
  const replay = useMemo(() => ({ selected, select }), [selected]);
  return (
    <SessionContext.Provider value={session}>
      <ActionsContext.Provider value={actions}>
        <LookupsContext.Provider value={tasks.lookups}>
          <ItemsContext.Provider value={tasks.items}>
            <ReplayContext.Provider value={replay}>{children}</ReplayContext.Provider>
          </ItemsContext.Provider>
        </LookupsContext.Provider>
      </ActionsContext.Provider>
    </SessionContext.Provider>
  );
}

function useRequiredContext<T>(ctx: Context<T | null>, hook: string): T {
  const value = useContext(ctx);
  if (value === null) throw new Error(hook + ' must be used inside ChatSessionProvider');
  return value;
}

export function useChatSession(): ChatSessionState {
  return useRequiredContext(SessionContext, 'useChatSession');
}

export function useChatActions(): ChatActions {
  return useRequiredContext(ActionsContext, 'useChatActions');
}

// The selected button owns the editor, even while its payload is loading.
export function useReplay() {
  const id = useId();
  const { selected, select } = useRequiredContext(ReplayContext, 'useReplay');
  return {
    open: selected === id,
    show: () => select(id),
    close: () => select(current => current === id ? null : current),
  };
}

// useChatTaskLookups is what a tool card reads: the per-call maps, moving only
// when their content does.
export function useChatTaskLookups(): ChatTaskLookups {
  return useRequiredContext(LookupsContext, 'useChatTaskLookups');
}

// useChatBackground is the session's background work as one list, moving on
// every task event.
export function useChatBackground(): BackgroundItem[] {
  return useRequiredContext(ItemsContext, 'useChatBackground');
}

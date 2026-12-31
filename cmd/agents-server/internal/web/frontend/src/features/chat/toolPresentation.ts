import { CHECKLIST_TOOL, parseChecklist, type ChecklistItem } from '@/lib/checklist';
import { fmtDuration } from '@/lib/time';
import type { ToolCall } from '@/lib/timeline';
import { parseWorkflowSpec, type WorkflowSpec } from '@/lib/workflowArgs';

// Keep fast failures measurable without filling the transcript with "0.0s".
export function toolDuration(ms: number, failed: boolean): string {
  if (ms < 100) return failed && ms > 0 ? ms + 'ms' : '';
  return fmtDuration(ms);
}

// History also records approval refusals as completed text results. Only use
// a past-tense action when the tool or its function span confirms execution.
export function executedAction(call: ToolCall) {
  if (call.status !== 'completed' || call.is_error) return;
  const task = call.task?.id || call.extra?.task_id;
  switch (call.tool_name) {
    case 'spawn_task': return task ? 'Delegated' : undefined;
    case 'exec_command': return (task || typeof call.extra?.exit_code === 'number') ? 'Ran' : undefined;
    case 'apply_patch': return call.timing && call.output?.startsWith('applied patch:') ? 'Edited' : undefined;
    case 'write_file': return call.timing && call.output?.startsWith('wrote ') ? 'Wrote' : undefined;
    case 'read_file': return call.timing && !call.output?.startsWith('error: read ') ? 'Read' : undefined;
    case 'list_files': return call.timing && !call.output?.startsWith('error: list ') ? 'Listed' : undefined;
    case 'search_files': return call.timing ? 'Searched' : undefined;
  }
}

export function confirmedCompletion(call: ToolCall) {
  if (call.task?.id || call.extra?.task_id) return call.task?.status === 'completed';
  if (call.tool_name === 'exec_command') return call.extra?.exit_code === 0 && !call.extra.timed_out;
  return !!executedAction(call);
}

export type ArgBody =
  | { kind: 'patch'; text: string; files: string[]; added: number; removed: number }
  | { kind: 'command'; text: string; background: boolean }
  | { kind: 'json' | 'raw'; text: string; file?: string; hint?: string }
  | { kind: 'todos'; text: string; todos: ChecklistItem[] }
  | { kind: 'workflow'; text: string; spec: WorkflowSpec }
  | { kind: 'memory'; text: string; path: string };

// A refused write can return normal text without setting is_error.
export function receiptKind(call: ToolCall, body: ArgBody) {
  if (call.status !== 'completed' || call.is_error || !call.output) return;
  if (call.task?.summary && (call.tool_name === 'spawn_task' || (body.kind === 'command' && body.background))) {
    return 'launch';
  }
  if (body.kind === 'todos' || (body.kind === 'workflow' && call.extra?.workflow_id)
    || (body.kind === 'memory' && /^(Wrote |Appended to )/.test(call.output))) return 'confirmation';
}

// primaryArg picks what a tool call's card shows: the raw field with real
// newlines for the tools reviewed at approval time (patch, command,
// checklist, definition), else pretty JSON.
export function primaryArg(toolName: string, args: string): ArgBody {
  try {
    const parsed = JSON.parse(args);
    if (toolName === 'apply_patch' && typeof parsed.patch === 'string') {
      return patchBody(parsed.patch);
    }
    if (toolName === 'save_workflow') {
      const spec = parseWorkflowSpec(args);
      if (spec) return { kind: 'workflow', text: '', spec };
    }
    if (toolName === 'exec_command' && typeof parsed.cmd === 'string') {
      const cmd = parsed.workdir ? `cd ${parsed.workdir} && ${parsed.cmd}` : parsed.cmd;
      return { kind: 'command', text: cmd, background: parsed.background === true || parsed.background === 1 };
    }
    if ((toolName === 'memory_write' || toolName === 'memory_append') && typeof parsed.text === 'string') {
      const path = typeof parsed.path === 'string' ? parsed.path
        : typeof parsed.key === 'string' ? (parsed.scope || 'session') + '/' + parsed.key : '';
      return { kind: 'memory', text: parsed.text, path };
    }
    if (toolName === CHECKLIST_TOOL) {
      const todos = parseChecklist(args);
      if (todos) return { kind: 'todos', text: '', todos };
    }
    const file = toolName === 'read_file' && typeof parsed.path === 'string' ? parsed.path : undefined;
    const hint = toolName === 'spawn_task'
      ? [parsed?.workflow, parsed?.agent_name, parsed?.label].find(value => typeof value === 'string' && value.trim())
      : undefined;
    return { kind: 'json', text: JSON.stringify(parsed, null, 2), file, hint };
  } catch {
    return { kind: 'raw', text: args };
  }
}

// Count explicit hunks only. A deleted file may have no lines in the patch.
function patchBody(patch: string): ArgBody {
  const files: string[] = [];
  let added = 0;
  let removed = 0;
  const lines = patch.split('\n');
  for (const line of lines) {
    const m = line.match(/^\*\*\* (?:Update|Add|Delete) File: (.+)$/);
    if (m) files.push(m[1].trim());
    if (line.startsWith('+')) added++;
    if (line.startsWith('-')) removed++;
  }
  // Delete and move directives carry the operation even without a text hunk.
  const keepPaths = files.length > 1 || lines.some(line => /^\*\*\* (Delete File|Move to): /.test(line));
  const text = lines.filter(line => {
    if (line.startsWith('*** Begin Patch') || line.startsWith('*** End Patch')) return false;
    return keepPaths || !line.startsWith('*** ');
  }).join('\n');
  return { kind: 'patch', text, files, added, removed };
}

// argSummary picks a one-line header title from the call args (mono for paths
// and commands, sans for prose); null when nothing fits. apply_patch and
// spawn_task resolve theirs in the component.
function argSummary(toolName: string, args: string): { text: string; mono: boolean } | null {
  try {
    const p = JSON.parse(args);
    switch (toolName) {
      case 'exec_command':
        return typeof p.cmd === 'string' && p.cmd ? { text: p.cmd.split('\n')[0], mono: true } : null;
      case 'search_files':
        return typeof p.query === 'string' && p.query ? { text: p.query, mono: true } : null;
      case 'read_file':
      case 'write_file':
        return typeof p.path === 'string' && p.path ? { text: p.path, mono: true } : null;
      case 'list_files':
        return { text: typeof p.path === 'string' && p.path ? p.path : 'working dir', mono: true };
      case 'todo_write': {
        const todos = Array.isArray(p.todos) ? p.todos : [];
        const done = todos.filter((td: { status?: string }) => td?.status === 'completed').length;
        return todos.length ? { text: `${done}/${todos.length} done`, mono: false } : null;
      }
      case 'save_workflow':
      case 'get_workflow':
        return typeof p.name === 'string' && p.name ? { text: p.name, mono: false } : null;
      case 'memory_write':
      case 'memory_append':
      case 'memory_edit':
      case 'memory_delete':
      case 'memory_view':
      case 'memory_move':
      case 'memory_read':
        if (typeof p.path === 'string' && p.path) {
          return { text: toolName === 'memory_move' && typeof p.to === 'string' ? p.path + ' → ' + p.to : p.path, mono: true };
        }
        return typeof p.key === 'string' && p.key ? { text: (typeof p.scope === 'string' && p.scope ? p.scope + '/' : '') + p.key, mono: true } : null;
      case 'memory_search':
        return typeof p.query === 'string' && p.query ? { text: p.query, mono: false } : null;
      case 'multi_tool_use.parallel': {
        const uses = Array.isArray(p.tool_uses) ? p.tool_uses : [];
        const names = uses
          .map((u: { recipient_name?: string; name?: string }) => (typeof u?.recipient_name === 'string' ? u.recipient_name.replace(/^functions\./, '') : u?.name))
          .filter(Boolean);
        return names.length ? { text: names.join(', '), mono: false } : null;
      }
      default:
        return null;
    }
  } catch {
    return null;
  }
}

// mcpArgSummary scans an MCP call's args for parameter names common across
// servers (path, query, command, …); null when nothing useful is found.
function mcpArgSummary(args: string): { text: string; mono: boolean } | null {
  try {
    const p = JSON.parse(args);
    if (typeof p !== 'object' || p === null) return null;
    const mono = ['path', 'uri', 'url', 'file', 'name', 'command', 'cmd', 'label'];
    const sans = ['query', 'q', 'search', 'prompt', 'message'];
    for (const k of mono) {
      if (typeof p[k] === 'string' && p[k]) return { text: p[k], mono: true };
    }
    for (const k of sans) {
      if (typeof p[k] === 'string' && p[k]) return { text: p[k], mono: false };
    }
    return null;
  } catch {
    return null;
  }
}

export function toolSummary(tool: string, args: string, body: ArgBody, taskLabelById: Record<string, string>) {
  if (body.kind === 'patch' && body.files.length) {
    const [first, ...rest] = body.files;
    return { text: rest.length ? first + ' +' + rest.length : first, mono: true };
  }
  if (tool.indexOf('__') > 0) return mcpArgSummary(args);
  if (tool === 'task_status' || tool === 'task_stop') {
    try {
      const id = JSON.parse(args).task_id;
      const text = typeof id === 'string' ? taskLabelById[id] : undefined;
      return typeof text === 'string' && text ? { text, mono: false } : null;
    } catch { return null; }
  }
  return argSummary(tool, args);
}

import type { ApiSchemas } from './api';
import type { InjectQueue } from './protocol';

export const IM_FORK = {
  title: 'Fork into a private conversation?',
  content: 'The new conversation copies the selected history and session memory. It can use your personal memory and regular permissions. It has no Slack connection, chat memory, IM agent memory or shared workspace.',
  confirmButtonContent: 'Fork privately',
};
export const IM_DELETE = 'Resolve any pending work and deliveries first. This removes local messages, session memory, traces and delivery records. Slack messages, chat memory and IM agent memory remain. Pending card edits will still sync. A new request in the Slack thread will start a fresh conversation.';

export type IMTarget = { runId: string; intent: 'local' | 'slack' };
export type IMRun = ApiSchemas['store.IMRun'];
export type IMHistory = ApiSchemas['handler.IMHistory'];
export type IMSessionSource = ApiSchemas['handler.imSessionSource'];

export function imPaused(settings: ApiSchemas['handler.SettingView'][] | null) {
  const value = settings?.find(s => s.key === 'im_pause_proactive')?.value;
  return /^(1|t|true)$/i.test(value?.trim() || '');
}

export function imSessionSource(source: IMSessionSource): string {
  const place = source.place && slackPlace({ name: source.place, dm: source.dm });
  return [source.agent, 'Slack', place, source.scheduled && 'Scheduled'].filter(Boolean).join(' · ');
}

// Client input IDs must survive wrapping by the server and distinguish the
// same message sent by different tabs. randomUUID requires a secure context.
export function newInputId(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('');
}

export function slackPlace(p?: ApiSchemas['store.IMPlace']): string {
  if (!p) return '';
  if (p.dm) return 'DM with ' + (p.name || p.user_id || p.channel_id);
  return p.name ? '#' + p.name.replace(/^#/, '') : p.channel_id || '';
}

// Never infer the destination from visible text or the last run on screen.
// After reload the durable row may arrive before its socket replay, or vice versa.
export function imTarget(id: string | null, live?: IMRun, history?: IMHistory): IMTarget | undefined {
  if (!id) return;
  const run = live?.id === id ? live : history?.runs?.find(r => r.id === id);
  if (run?.status !== 'running') return;
  if (run.destination === 'local' && (run.source === 'workbench' || run.source === 'session' || run.source === 'wake')) return { runId: id, intent: 'local' };
  if (run.destination === 'thread' && (run.source === 'slack' || run.source === 'peer' || run.source === 'wake') && run.channel_id && run.channel_id === history?.place?.channel_id) {
    return { runId: id, intent: 'slack' };
  }
}

export function mayInject(runId: string, queue: InjectQueue, im: boolean, target?: IMTarget): boolean {
  if (!im) return !target;
  return target?.runId === runId && (target.intent === 'local' || (target.intent === 'slack' && queue === 'steer'));
}

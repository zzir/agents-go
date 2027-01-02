import type { HandlerPlaygroundReq, HandlerPlaygroundResp } from '@/generated/api/types.gen';
import { identity, rawFetch } from './transport';

function completion(value: object): value is HandlerPlaygroundResp {
  return 'output' in value && 'duration_ms' in value && typeof value.duration_ms === 'number'
    && (!('ttft_ms' in value) || typeof value.ttft_ms === 'number')
    && (!('usage' in value) || !!value.usage && typeof value.usage === 'object' && !Array.isArray(value.usage));
}

// The playground uses POST and named SSE frames. A truncated stream never
// completes a generation, even when some output has already been displayed.
export async function generateStream(
  body: Omit<HandlerPlaygroundReq, 'stream'>,
  handlers: { onDelta?: (text: string) => void; onReasoning?: (text: string) => void },
  signal?: AbortSignal,
): Promise<HandlerPlaygroundResp> {
  const auth = identity();
  const res = await rawFetch('/playground/generate', {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ...body, stream: true }), signal,
  });
  if (!res.body || res.headers.get('content-type')?.split(';')[0].trim().toLowerCase() !== 'text/event-stream') {
    await res.body?.cancel();
    throw new Error('Expected a model event stream');
  }
  const reader = res.body.getReader();
  const decoder = new TextDecoder('utf-8', { fatal: true });
  let buffer = '';
  try {
    for (;;) {
      const { value, done } = await reader.read();
      auth.check();
      if (done) throw new Error('Stream ended unexpectedly');
      buffer += decoder.decode(value, { stream: true });
      for (;;) {
        const separator = /\r?\n\r?\n/.exec(buffer);
        if (!separator) break;
        const lines = buffer.slice(0, separator.index).split(/\r?\n/);
        buffer = buffer.slice(separator.index + separator[0].length);
        const event = lines.find(line => line.startsWith('event:'))?.slice(6).trim();
        if (!event || !['delta', 'reasoning', 'done', 'error'].includes(event)) continue;
        const data = lines.filter(line => line.startsWith('data:')).map(line => line.slice(5)).join('\n');
        const parsed: unknown = JSON.parse(data);
        if (!parsed || typeof parsed !== 'object') throw new Error('Invalid stream event');
        auth.check();
        if (event === 'done') {
          if (!completion(parsed)) throw new Error('Invalid generation response');
          return parsed;
        }
        if (event === 'error') {
          throw new Error('message' in parsed && typeof parsed.message === 'string' ? parsed.message : 'Model call failed');
        }
        if (!('text' in parsed) || typeof parsed.text !== 'string') throw new Error('Invalid text event');
        if (event === 'delta') handlers.onDelta?.(parsed.text);
        else handlers.onReasoning?.(parsed.text);
      }
    }
  } finally {
    await reader.cancel().catch(() => undefined);
    reader.releaseLock();
    auth.check();
  }
}

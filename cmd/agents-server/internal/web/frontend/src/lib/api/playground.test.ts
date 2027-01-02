// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { api, getToken, setToken } from '../api';

beforeEach(() => setToken('first', { persist: false }));
afterEach(() => vi.unstubAllGlobals());

function stream(...parts: string[]) {
  const cancel = vi.fn();
  const response = new Response(new ReadableStream({
    start(controller) {
      for (const part of parts) controller.enqueue(new TextEncoder().encode(part));
    },
    cancel,
  }), { headers: { 'Content-Type': 'text/event-stream; charset=utf-8' } });
  const send = vi.fn(async (_url: string, _init: RequestInit) => response);
  vi.stubGlobal('fetch', send);
  return { send, cancel };
}

const body = { agent_config_id: 'worker' };
const terminal = 'event: done\r\ndata: {"output":[],"duration_ms":15}\r\n\r\n';

it('reads split SSE frames with CRLF and releases the reader at the terminal event', async () => {
  const { send, cancel } = stream(': heartbeat\r\n\r\nevent:delta\r\ndata:{"text":\r\n', 'data:"ok"}\r\n\r', '\n' + terminal);
  const onDelta = vi.fn();
  const signal = new AbortController().signal;
  await expect(api.playground.generateStream(body, { onDelta }, signal)).resolves.toEqual({ output: [], duration_ms: 15 });
  expect(onDelta).toHaveBeenCalledWith('ok');
  expect(cancel).toHaveBeenCalledOnce();
  expect(send).toHaveBeenCalledOnce();
  const [url, init] = send.mock.calls[0];
  expect(url).toBe('/api/v1/playground/generate');
  expect(init.signal).toBe(signal);
  expect(new Headers(init.headers).get('authorization')).toBe('Bearer first');
  expect(JSON.parse(String(init.body))).toEqual({ ...body, stream: true });
});

it.each(['event: delta\ndata: {\n\n', 'event: done\ndata: {}\n\n', 'event: error\ndata: {"message":"failed"}\n\n'])(
  'rejects invalid or failed events before a later done frame', async frame => {
    const { send, cancel } = stream(frame + terminal);
    await expect(api.playground.generateStream(body, {})).rejects.toThrow();
    expect(send).toHaveBeenCalledOnce();
    expect(cancel).toHaveBeenCalledOnce();
  },
);

it('discards a terminal frame from the previous identity even within a single chunk', async () => {
  const { cancel } = stream('event: delta\ndata: {"text":"hello"}\n\n' + terminal);
  const onDelta = () => setToken('second', { persist: true });
  await expect(api.playground.generateStream(body, { onDelta })).rejects.toMatchObject({ code: 'account_changed' });
  expect(getToken()).toBe('second');
  expect(cancel).toHaveBeenCalledOnce();
});

it('refuses a stream closed before the terminal frame', async () => {
  vi.stubGlobal('fetch', async () => new Response('event: done\ndata: {}', { headers: { 'Content-Type': 'text/event-stream' } }));
  await expect(api.playground.generateStream(body, {})).rejects.toThrow('ended unexpectedly');
});

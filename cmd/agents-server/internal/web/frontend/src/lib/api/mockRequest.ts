// Let route fixtures exercise the generated client's actual Request.
export async function mockRequest(input: Request | string, init: RequestInit = {}) {
  if (typeof input === 'string') return { url: input, opts: init };
  const { pathname, search } = new URL(input.url);
  const opts: RequestInit = {
    method: input.method === 'GET' ? undefined : input.method,
    headers: input.headers,
    body: input.body ? await input.text() : undefined,
    signal: input.signal,
  };
  return { url: pathname + search, opts };
}

// @vitest-environment jsdom
import { act, type ComponentProps, type ReactNode } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { ReplayDialog } from './ReplayDialog';

const generate = vi.hoisted(() => vi.fn().mockResolvedValue({ output: [] }));
vi.mock('@/lib/api', () => ({
  api: { providers: { list: vi.fn() }, playground: { generateStream: generate } },
}));
vi.mock('@/lib/hooks', () => {
  const agents = [
    { id: 'a', name: 'First', provider_id: 'oa', model_settings: '{"reasoning":{"effort":"high"}}' },
    { id: 'b', name: 'Second', provider_id: 'ant' },
  ];
  const providers = [{ id: 'oa', type: 'openai' }, { id: 'ant', type: 'anthropic' }];
  return {
    useApi: (_fetch: unknown, _deps: unknown, key?: string) =>
      ({ data: key === 'agents' ? agents : key === 'providers' ? providers : [] }),
    useNarrow: () => false,
  };
});
vi.mock('@/components/AgentPicker', () => ({ AgentPicker: () => null }));
vi.mock('@primer/react', () => {
  const Box = ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  return {
    Dialog: Box, SegmentedControl: Object.assign(Box, { Button: Box }),
    Button: ({ children, onClick, disabled }: ComponentProps<'button'>) =>
      <button onClick={onClick} disabled={disabled}>{children}</button>,
    Select: Object.assign((props: ComponentProps<'select'>) => <select {...props} />, { Option: 'option' }),
    Textarea: () => null, TextInput: () => null,
  };
});

let host: HTMLDivElement;
let root: Root;
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  generate.mockClear();
  host = document.body.appendChild(document.createElement('div'));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

function effortFor(name: string) {
  act(() => root.render(<ReplayDialog data={{ name }} onClose={() => {}} />));
  return host.querySelector<HTMLSelectElement>('[aria-label="reasoning effort"]')!;
}

it('replays OpenAI none and max, distinguishing Not set from an explicit none', async () => {
  const effort = effortFor('First');
  const run = () => act(async () => host.querySelector('button')!.click());
  expect(effort.selectedOptions[0].textContent).toBe('Not set');
  expect(Array.from(effort.options, o => o.value)).not.toContain('ultra');
  await run();
  expect(generate.mock.lastCall![0].model_settings).toBeUndefined();
  for (const value of ['none', 'max', '']) {
    act(() => {
      effort.value = value;
      effort.dispatchEvent(new Event('change', { bubbles: true }));
    });
    await run();
    expect(generate.mock.lastCall![0].model_settings).toEqual(value ? { reasoning: { effort: value } } : {});
  }
});

it('uses the selected agent’s provider to omit none on Anthropic', () => {
  const options = Array.from(effortFor('Second').options, o => o.value);
  expect(options).toContain('max');
  expect(options).not.toContain('none');
});

it('renders the replay and original responses alongside input attachments', async () => {
  const attachment = { id: 'att', url: 'https://cdn.example/photo.png' };
  const data = {
    name: 'First',
    input: [{ role: 'user', content: [{ type: 'input_image', image_url: 'agents-attachment:att' }] }],
    output: [{ role: 'assistant', content: 'Original' }],
  };
  act(() => root.render(<ReplayDialog data={data} attachments={[attachment]} onClose={() => {}} />));
  generate.mockResolvedValueOnce({ output: [{ role: 'assistant', content: 'Replayed' }] });
  await act(async () => host.querySelector('button')!.click());
  expect(host.querySelector('.trace-payload-thumb')?.getAttribute('src')).toBe(attachment.url);
  const previews = host.querySelectorAll('.trace-replay-col-response .trace-payload-preview');
  expect(Array.from(previews, p => p.textContent)).toEqual(['Replayed', 'Original']);
});

it('shows the selected response metrics without dangling separators or unavailable timings', async () => {
  effortFor('First');
  const run = () => act(async () => host.querySelector('button')!.click());
  generate.mockResolvedValueOnce({
    output: [], duration_ms: 450, ttft_ms: 0, usage: { input_tokens: 3412, output_tokens: 0 },
  });
  await run();
  expect(Array.from(host.querySelectorAll('.trace-metrics dt'), el => el.textContent)).toEqual([
    'Duration', 'TTFT', 'Input tokens', 'Output tokens',
  ]);
  expect(Array.from(host.querySelectorAll('.trace-metrics dd'), el => el.textContent)).toEqual([
    '450 ms', '0 ms', (3412).toLocaleString(), '0',
  ]);
  generate.mockResolvedValueOnce({ output: [], duration_ms: 83, ttft_ms: -1 });
  await run();
  expect(host.querySelector('.trace-metrics')?.textContent).toBe('Duration83 ms');
});

// @vitest-environment jsdom
import { act, Children, type ComponentProps, type ReactElement, type ReactNode } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { ReplayDialog } from './ReplayDialog';
import replayStyles from './replayDialog.css?raw';

const generate = vi.hoisted(() => vi.fn().mockResolvedValue({ output: [] }));
vi.mock('@/lib/api', () => ({
  api: { providers: { list: vi.fn() }, playground: { generateStream: generate } },
}));
let narrow = false;
vi.mock('@/lib/hooks', () => {
  const agents = [
    { id: 'a', name: 'First', model: 'default-model', provider_id: 'oa', model_settings: '{"reasoning":{"effort":"high"}}' },
    { id: 'b', name: 'Second', model: 'other-model', provider_id: 'ant' },
  ];
  const providers = [{ id: 'oa', type: 'openai' }, { id: 'ant', type: 'anthropic' }];
  return {
    useApi: (_fetch: unknown, _deps: unknown, key?: string) =>
      ({ data: key === 'agents' ? agents : key === 'providers' ? providers : [] }),
    useNarrow: () => narrow,
  };
});
vi.mock('@/components/AgentPicker', () => ({
  AgentPicker: ({ className, onChange }: { className: string; onChange: (id: string) => void }) => (
    <button className={className} onClick={() => onChange('b')}>
      <span data-component="buttonContent"><span data-component="text">Second</span></span>
    </button>
  ),
}));
vi.mock('@primer/react', () => {
  const Dialog = ({ children, onClose, style, position, renderHeader }: {
    children: ReactNode; onClose: () => void; style?: ComponentProps<'div'>['style']; position: { narrow: string };
    renderHeader: (props: { dialogLabelId: string; onClose: () => void }) => ReactNode;
  }) => (
    <div role="dialog" style={style} data-position-narrow={position.narrow}>
      {renderHeader({ dialogLabelId: 'replay-title', onClose })}
      {children}
    </div>
  );
  Dialog.Header = 'header';
  Dialog.Title = 'h1';
  Dialog.CloseButton = ({ onClose }: { onClose: () => void }) => <button onClick={onClose}>Close</button>;
  const Button = ({ children, onClick, disabled, 'aria-label': label, 'aria-expanded': expanded }: ComponentProps<'button'>) =>
    <button onClick={onClick} disabled={disabled} aria-label={label} aria-expanded={expanded}>{children}</button>;
  return {
    Dialog, Button, IconButton: Button, CounterLabel: 'span',
    Flash: ({ children, role }: ComponentProps<'div'>) => <div role={role}>{children}</div>,
    SegmentedControl: Object.assign(({ children, onChange }: {
      children: ReactElement<{ selected: boolean; children: ReactNode }>[];
      onChange: (i: number) => void;
    }) => Children.map(children, ({ props }, i) => (
      <button aria-pressed={props.selected} onClick={() => onChange(i)}>{props.children}</button>
    )), { Button: 'button' }),
    Select: Object.assign(({ value, onChange, children, 'aria-label': label }: ComponentProps<'select'>) =>
      <select value={value} onChange={onChange} aria-label={label}>{children}</select>, { Option: 'option' }),
    Textarea: ({ value, onChange, 'aria-label': label }: ComponentProps<'textarea'>) =>
      <textarea aria-label={label} value={value} onChange={onChange} />,
    Checkbox: (props: ComponentProps<'input'>) => <input type="checkbox" {...props} />,
    TextInput: () => null,
  };
});

let host: HTMLDivElement;
let root: Root;
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  generate.mockClear();
  narrow = false;
  host = document.body.appendChild(document.createElement('div'));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

function button(name: string) {
  return Array.from(host.querySelectorAll('button')).find(b => (b.getAttribute('aria-label') || b.textContent) === name)!;
}
function click(name: string) {
  return act(async () => button(name).click());
}
function edit(editor: HTMLTextAreaElement, value: string) {
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(editor, value);
    editor.dispatchEvent(new Event('input', { bubbles: true }));
  });
}
function effortFor(name: string) {
  act(() => root.render(<ReplayDialog data={{ name }} onClose={() => {}} />));
  act(() => button('Options').click());
  return host.querySelector<HTMLSelectElement>('[aria-label="reasoning effort"]')!;
}

it('replays OpenAI none and max, distinguishing Not set from an explicit none', async () => {
  const effort = effortFor('First');
  expect(effort.selectedOptions[0].textContent).toBe('Not set');
  expect(Array.from(effort.options, o => o.value)).not.toContain('ultra');
  await click('Run');
  expect(generate.mock.lastCall![0].model_settings).toBeUndefined();
  for (const value of ['none', 'max', '']) {
    await click('Options');
    act(() => {
      effort.value = value;
      effort.dispatchEvent(new Event('change', { bubbles: true }));
    });
    await click('Run');
    expect(generate.mock.lastCall![0].model_settings).toEqual(value ? { reasoning: { effort: value } } : {});
  }
});

it('uses the selected agent’s provider to omit none on Anthropic', () => {
  const options = Array.from(effortFor('Second').options, o => o.value);
  expect(options).toContain('max');
  expect(options).not.toContain('none');
});

it('allows long agent labels to shrink inside the menu button before Options and Run', () => {
  const sheet = document.createElement('style');
  sheet.textContent = replayStyles;
  host.before(sheet);
  try {
    act(() => root.render(<ReplayDialog data={{ name: 'First' }} onClose={() => {}} />));
    const content = button('Second').querySelector('[data-component="buttonContent"]')!;
    expect(getComputedStyle(content).minWidth).toBe('0px');
    expect(getComputedStyle(content).flexShrink).toBe('1');
    expect(getComputedStyle(content.firstElementChild!).textOverflow).toBe('ellipsis');
  } finally {
    sheet.remove();
  }
});

it('shows the original first and switches to the new response without losing input attachments', async () => {
  const attachment = { id: 'att', url: 'https://cdn.example/photo.png' };
  const data = {
    name: 'First',
    input: [{ role: 'user', content: [{ type: 'input_image', image_url: 'agents-attachment:att' }] }],
    output: [{ role: 'assistant', content: 'Original' }],
  };
  act(() => root.render(<ReplayDialog data={data} attachments={[attachment]} onClose={() => {}} />));
  generate.mockResolvedValueOnce({ output: [{ role: 'assistant', content: 'Replayed' }] });
  const response = host.querySelector('.trace-replay-col-response')!;
  expect(response.querySelector('.replay-response-text')?.textContent).toBe('Original');
  await click('Run');
  expect(host.querySelector('.trace-payload-thumb')?.getAttribute('src')).toBe(attachment.url);
  expect(response.querySelector('.replay-response-text')?.textContent).toBe('Replayed');
  await click('Original');
  expect(response.querySelector('.replay-response-text')?.textContent).toBe('Original');
});

it('shows the selected response metrics without dangling separators or unavailable timings', async () => {
  effortFor('First');
  generate.mockResolvedValueOnce({
    output: [], duration_ms: 450, ttft_ms: 0, usage: { input_tokens: 3412, output_tokens: 0 },
  });
  await click('Run');
  expect(Array.from(host.querySelectorAll('.trace-metrics dt'), el => el.textContent)).toEqual([
    'Duration', 'TTFT', 'Input tokens', 'Output tokens',
  ]);
  expect(Array.from(host.querySelectorAll('.trace-metrics dd'), el => el.textContent)).toEqual([
    '450 ms', '0 ms', (3412).toLocaleString(), '0',
  ]);
  generate.mockResolvedValueOnce({ output: [], duration_ms: 83, ttft_ms: -1 });
  await click('Run');
  expect(host.querySelector('.trace-metrics')?.textContent).toBe('Duration83 ms');
});

it('expands in place before Close and preserves a draft and active stream on restore', async () => {
  const onClose = vi.fn();
  act(() => root.render(<ReplayDialog data={{ name: 'First', model: 'traced-model' }} onClose={onClose} />));
  const dialog = host.querySelector<HTMLElement>('[role="dialog"]')!;
  const expand = button('Expand replay');
  expect(expand.nextElementSibling).toBe(button('Close'));
  const editor = host.querySelector<HTMLTextAreaElement>('[aria-label="System instructions"]')!;
  edit(editor, 'Draft');
  expect(host.querySelector('.trace-replay-model')?.textContent).toBe('traced-model');
  let complete!: () => void;
  generate.mockImplementationOnce((_body, handlers) => {
    handlers.onDelta('Streaming');
    return new Promise(resolve => { complete = () => resolve({ output: [{ role: 'assistant', content: 'Done' }] }); });
  });
  await click('Run');
  const [request, , signal] = generate.mock.lastCall!;
  expect(request).toMatchObject({ model: 'traced-model', system_instructions: 'Draft' });
  await click('Expand replay');
  expect(dialog.style.width).toBe('100dvw');
  expect(button('Restore replay')).toBe(expand);
  expect(host.querySelector('[aria-busy="true"]')?.textContent).toBe('Streaming');
  await click('Restore replay');
  expect(dialog.style.width).toContain('1440px');
  expect(editor.isConnected).toBe(true);
  expect(editor.value).toBe('Draft');
  expect(signal.aborted).toBe(false);
  expect(onClose).not.toHaveBeenCalled();
  await act(async () => complete());
  expect(host.querySelector('.replay-response-text')?.textContent).toBe('Done');
  await click('Second');
  expect(host.querySelector('.trace-replay-model')?.textContent).toBe('other-model');
});

it('keeps the original when a cancelled stream finishes late', async () => {
  act(() => root.render(<ReplayDialog data={{ output: [{ role: 'assistant', content: 'Original response' }] }} onClose={() => {}} />));
  let finish!: () => void;
  generate.mockImplementationOnce(() => new Promise(resolve => {
    finish = () => resolve({ output: [{ role: 'assistant', content: 'Cancelled response' }] });
  }));
  await click('Run');
  await click('Cancel');
  expect(generate.mock.lastCall![2].aborted).toBe(true);
  await act(async () => finish());
  expect(host.querySelector('.replay-response-text')?.textContent).toBe('Original response');
  expect(host.querySelector('[aria-label="Replay attempt"]')).toBeNull();
});

it('keeps invalid JSON discoverable and sends the selected options after closing them', async () => {
  const data = {
    name: 'First', handoffs: [{ tool_name: 'transfer', agent_name: 'Agent' }],
    output_schema: { name: 'Example', schema: { type: 'object' } },
    model_settings: { temperature: 0, top_p: 0.8 },
  };
  act(() => root.render(<ReplayDialog data={data} onClose={() => {}} />));
  const options = host.querySelector<HTMLElement>('.trace-replay-options')!;
  expect(options.hidden).toBe(true);
  await click('Run');
  expect(generate.mock.lastCall![0]).toMatchObject({
    model_settings: data.model_settings, tools: [{ name: 'transfer' }], output_schema: data.output_schema,
  });
  await click('Options');
  act(() => options.querySelectorAll<HTMLInputElement>('input[type="checkbox"]').forEach(box => box.click()));
  act(() => options.querySelector<HTMLButtonElement>('.disclosure-header')!.click());
  const editor = options.querySelector('textarea')!;
  edit(editor, '[');
  await click('Options');
  expect(button('Run').disabled).toBe(true);
  expect(host.textContent).toContain('Open Options to fix it');
  await click('Options');
  edit(editor, '{"max_tokens":32}');
  await click('Run');
  expect(options.hidden).toBe(true);
  expect(generate.mock.lastCall![0]).toMatchObject({ model_settings: { max_tokens: 32 }, tools: undefined, output_schema: undefined });
});

it('opens full screen on phones, reveals failures on Run and keeps the input when changing panes', async () => {
  narrow = true;
  act(() => root.render(<ReplayDialog data={{ name: 'First' }} onClose={() => {}} />));
  expect(host.querySelector('[role="dialog"]')?.getAttribute('data-position-narrow')).toBe('fullscreen');
  expect(button('Expand replay')).toBeUndefined();
  const request = host.querySelector<HTMLElement>('.trace-replay-col-request')!;
  const response = host.querySelector<HTMLElement>('.trace-replay-col-response')!;
  expect(response.hidden).toBe(true);
  await click('JSON');
  const editor = request.querySelector<HTMLTextAreaElement>('[aria-label="Input items JSON"]')!;
  edit(editor, '{');
  expect(button('Run').disabled).toBe(true);
  await click('Options');
  await click('Response');
  expect(button('Options').getAttribute('aria-expanded')).toBe('false');
  expect(host.textContent).toContain('Open Request to fix it');
  await click('Request');
  edit(editor, '[{"role":"user","content":"Hi"}]');
  await click('Options');
  generate.mockRejectedValueOnce(new Error('Model unavailable'));
  await click('Run');
  expect(request.hidden).toBe(true);
  expect(response.hidden).toBe(false);
  expect(button('Options').getAttribute('aria-expanded')).toBe('false');
  expect(response.querySelector('[role="alert"]')?.textContent).toBe('Model unavailable');
  await click('Request');
  expect(request.hidden).toBe(false);
  expect(editor.value).toContain('Hi');
  expect(generate.mock.lastCall![0].input_items).toEqual([{ role: 'user', content: 'Hi' }]);
});

// @vitest-environment jsdom
import { act, Children, type ComponentProps, type ReactElement, type ReactNode } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { ReplayDialog } from './ReplayDialog';
import { TraceDetail } from './TracePanel';
import { ChatSessionProvider, deriveChatTasks, type ChatActions } from './ChatSessionContext';
import replayStyles from './replayDialog.css?raw';

const generate = vi.hoisted(() => vi.fn().mockResolvedValue({ output: [] }));
vi.mock('@/lib/me', () => ({ useMe: () => ({ me: { id: 'me' } }) }));
vi.mock('@/lib/api', () => ({
  api: { providers: { list: vi.fn() }, playground: { generateStream: generate } },
}));
let narrow = false;
vi.mock('@/lib/hooks', () => {
  const agents = [
    { id: 'a', name: 'First', model: 'default-model', provider_id: 'oa', model_settings: '{"reasoning":{"effort":"high"}}' },
    { id: 'b', name: 'Second', model: 'other-model', provider_id: 'chat' },
    { id: 'c', name: 'Old', provider_id: 'retired' },
    { id: 'g', name: 'Helper', scope: 'global', provider_id: 'oa' },
    { id: 'p', name: 'Helper', scope: 'private', provider_id: 'chat' },
  ].map(agent => ({ owner_id: 'me', ...agent }));
  const providers = [{ id: 'oa', type: 'openai' }, { id: 'chat', type: 'chat_completions' }, { id: 'retired', type: 'anthropic' }];
  return {
    useApi: (_fetch: unknown, _deps: unknown, key?: string) =>
      ({ data: key === 'agents' ? agents : key === 'providers' ? providers : [] }),
    useNarrow: () => narrow,
  };
});
vi.mock('@/components/Loading', () => ({ Loading: () => null }));
vi.mock('@/components/AgentPicker', () => ({
  AgentPicker: ({ className, value, onChange }: { className: string; value: string; onChange: (id: string) => void }) => (
    !value ? <button onClick={() => onChange('a')}>Select an agent</button> :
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
    Dialog, Button, IconButton: Button, CounterLabel: 'span', SelectPanel: () => null,
    Banner: ({ title, role }: ComponentProps<'section'>) => <section role={role}>{title}</section>,
    Flash: ({ children, role }: ComponentProps<'div'>) => <div role={role}>{children}</div>,
    SegmentedControl: Object.assign(({ children, onChange }: {
      children: ReactElement<{ selected: boolean; children: ReactNode }>[];
      onChange: (i: number) => void;
    }) => Children.map(children, ({ props }, i) => (
      <button aria-pressed={props.selected} onClick={() => onChange(i)}>{props.children}</button>
    )), { Button: 'button' }),
    Select: Object.assign(({ value, onChange, disabled, children, 'aria-label': label }: ComponentProps<'select'>) =>
      <select value={value} disabled={disabled} onChange={onChange} aria-label={label}>{children}</select>, { Option: 'option' }),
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
function effortFor(agent_config_id: string) {
  act(() => root.render(<ReplayDialog data={{ agent_config_id, input: [] }} onClose={() => {}} />));
  act(() => button('Options').click());
  return host.querySelector<HTMLSelectElement>('[aria-label="reasoning effort"]')!;
}

it.each(['a', 'b'])('replays none and max, distinguishing Not set from explicit none (%s)', async name => {
  const effort = effortFor(name);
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

function openReplay(name: string, data: Record<string, unknown>) {
  const events = [{ name: 'generation:' + name, type: 'generation', span_id: 'g', data }];
  act(() => root.render(
    <ChatSessionProvider session={{ sessionId: 's', running: false, compacting: false, agentAvatars: {} }}
      actions={{} as ChatActions} tasks={deriveChatTasks({})}>
      <TraceDetail isLive={false} markers={[]} segments={[{ runId: 'r', events }]} />
    </ChatSessionProvider>
  ));
  act(() => host.querySelector<HTMLElement>('.trace-span-clickable')!.click());
  act(() => host.querySelector<HTMLButtonElement>('.trace-payload-meta button')!.click());
  return button('Run');
}

it.each(['Helper', 'Second'])('uses the traced ID even when the name is ambiguous or has changed (%s)', async name => {
  const run = openReplay(name, { input: [], agent_config_id: 'p' });
  await act(async () => run.click());
  expect(generate.mock.lastCall![0].agent_config_id).toBe('p');
});

it.each([
  { name: 'First' },
  { name: 'Helper' },
  { name: 'Unknown' },
  { name: 'First', agent_config_id: 'deleted' },
])('requires an explicit choice for an unresolved trace ($name)', async trace => {
  const run = openReplay(trace.name, { ...trace, input: [], model: 'traced', model_settings: {} });
  expect(run.disabled).toBe(true);
  await act(async () => run.click());
  expect(generate).not.toHaveBeenCalled();
  await click('Select an agent');
  await act(async () => run.click());
  expect(generate.mock.lastCall![0]).toMatchObject({ agent_config_id: 'a', model: 'traced' });
  expect(generate.mock.lastCall![0].model_settings).toEqual({});
});

it('opens the traced agent with its original body options and strict schemas', async () => {
  const model_settings = { temperature: 0.5, extra_body: { max_completion_tokens: 64, thinking: { type: 'disabled' } } };
  const tool = { name: 'lookup', strict: true, parameters: { type: 'object' } };
  const handoff = { tool_name: 'transfer', description: 'Transfer', strict: true, parameters: { type: 'object' } };
  const data = { agent_config_id: 'b', input: [], model_settings, tools: [tool], handoffs: [handoff] };
  const run = openReplay('Second', data);
  await act(async () => run.click());
  expect(generate.mock.lastCall![0]).toMatchObject({
    agent_config_id: 'b', model_settings,
    tools: [tool, { name: 'transfer', strict: true, parameters: handoff.parameters }],
  });
  const effort = host.querySelector<HTMLSelectElement>('[aria-label="reasoning effort"]')!;
  act(() => {
    effort.value = 'high';
    effort.dispatchEvent(new Event('change', { bubbles: true }));
  });
  await act(async () => run.click());
  expect(generate.mock.lastCall![0].model_settings).toEqual({ ...model_settings, reasoning: { effort: 'high' } });
});

it('preserves empty traced settings when the agent has since acquired defaults', async () => {
  const data = { agent_config_id: 'a', name: 'First', input: [], system_instructions: '', model_settings: {} };
  act(() => root.render(<ReplayDialog data={data} onClose={() => {}} />));
  await click('Run');
  expect(generate.mock.lastCall![0]).toMatchObject({ input_items: [], system_instructions: '', model_settings: {} });
});

const capped = '[omitted: over the stored span limit (trace_span_data_kb)]';
const pruned = '[omitted: the stored payload was pruned]';
const missingImage = { role: 'user', content: [{ type: 'input_image', image_url: 'agents-attachment:gone' }] };

it.each([
  ['System instructions', { system_instructions: capped }],
  ['Input items', { input: [{ role: 'user', content: 'Hi' }, pruned] }],
  ['Input items', { input: undefined, output: [{ role: 'assistant', content: 'Answer' }] }],
  ['Input items', { input: null }],
  ['Model settings', { model_settings: pruned }],
  ['Tool definitions', { tools: [{ name: 'read' }, capped] }],
  ['Tool definitions', { tools: [{ name: 'read', parameters: pruned }] }],
  ['Handoffs', { handoffs: [pruned] }],
  ['Output schema', { output_schema: capped }],
  ['Attachments', { input: [missingImage] }],
] as const)('keeps replay unavailable for missing %s', async (field, partial) => {
  const data = { agent_config_id: 'a', input: [], ...partial };
  act(() => root.render(<ReplayDialog data={data} onClose={() => {}} />));
  expect(host.querySelector('[role="alert"]')?.textContent).toContain(field);
  expect(button('Run').disabled).toBe(true);
  await click('Review changes');
  expect(host.querySelector('[aria-label="Draft review"]')?.textContent).not.toContain('Replay unavailable');
  expect(host.textContent).not.toContain('No changes');
  await click('Run');
  expect(generate).not.toHaveBeenCalled();
});

it('keeps normal text intact and checks edited inputs before submission', async () => {
  const data = { agent_config_id: 'a', input: [], system_instructions: 'Explain ' + capped };
  act(() => root.render(<ReplayDialog data={data} onClose={() => {}} />));
  await click('JSON');
  const input = host.querySelector<HTMLTextAreaElement>('[aria-label="Input items JSON"]')!;
  for (const item of [pruned, missingImage]) {
    edit(input, JSON.stringify([item]));
    expect(button('Run').disabled).toBe(true);
  }
  edit(input, JSON.stringify([{ role: 'user', content: pruned }]));
  await click('Run');
  expect(generate.mock.lastCall![0].system_instructions).toEqual(data.system_instructions);
});

it.each(['capped', 'incomplete'])('can rerun a complete request with %s output without claiming the results match', async kind => {
  const answer = { role: 'assistant', content: 'OK' };
  const response = kind === 'capped' ? { output: [answer, capped] } : { output: [answer], status: 'incomplete' };
  const run = openReplay('First', { agent_config_id: 'a', input: [], ...response });
  expect(host.querySelector('[role="dialog"]')?.textContent).toContain('Original output');
  generate.mockResolvedValueOnce({ output: [answer] });
  await act(async () => run.click());
  expect(generate).toHaveBeenCalledOnce();
  expect(button('Diff')).toBeUndefined();
  await click('Original');
  expect(host.querySelector('[aria-label="Original response"]')?.textContent).toContain('OK');
  expect(host.textContent).not.toContain('Identical');
});

it('blocks replay through a retired backend', () => {
  effortFor('c');
  expect(host.textContent).toContain('reconfigure the unsupported backend in Model connections');
  expect(button('Run').disabled).toBe(true);
});

it('blocks non-object extra_body overrides and forwards valid ones unchanged', async () => {
  const effort = effortFor('b');
  act(() => host.querySelector<HTMLButtonElement>('.replay-options-advanced .disclosure-header')!.click());
  const editor = host.querySelector<HTMLTextAreaElement>('[aria-label="Model settings JSON"]')!;
  const run = button('Run');
  const setBody = (extra_body: unknown) => edit(editor, JSON.stringify({ extra_body }));
  for (const value of [[], 0, false, '']) {
    setBody(value);
    expect(host.textContent).toContain('extra_body must be a JSON object');
    expect(run.disabled).toBe(true);
    expect(effort.disabled).toBe(true);
  }
  for (const extra_body of [null, {}, { max_completion_tokens: 32, thinking: { type: 'disabled' } }]) {
    setBody(extra_body);
    expect(run.disabled).toBe(false);
    expect(effort.disabled).toBe(false);
    await act(async () => run.click());
    expect(generate.mock.lastCall![0].model_settings).toEqual({ extra_body });
  }
});

it('allows long agent labels to shrink inside the menu button before Options and Run', () => {
  const sheet = document.createElement('style');
  sheet.textContent = replayStyles;
  host.before(sheet);
  try {
    act(() => root.render(<ReplayDialog data={{ agent_config_id: 'a', name: 'First' }} onClose={() => {}} />));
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
    agent_config_id: 'a', name: 'First',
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
  effortFor('a');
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
  act(() => root.render(<ReplayDialog data={{ agent_config_id: 'a', name: 'First', input: [], model: 'traced-model' }} onClose={onClose} />));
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
  act(() => root.render(<ReplayDialog data={{ agent_config_id: 'a', name: 'First', input: [], output: [{ role: 'assistant', content: 'Original response' }] }} onClose={() => {}} />));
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
    agent_config_id: 'a', name: 'First', input: [], handoffs: [{ tool_name: 'transfer', agent_name: 'Agent' }],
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
  act(() => root.render(<ReplayDialog data={{ agent_config_id: 'a', name: 'First', input: [] }} onClose={() => {}} />));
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

it.each([false, true])('reviews the original input and draft without running the model (narrow=%s)', async phone => {
  narrow = phone;
  const data = {
    agent_config_id: 'a', system_instructions: 'Use prose', model_settings: {}, input_tokens: 2, output_tokens: 4,
    input: [{ role: 'user', content: 'Before' }], output: [{ role: 'assistant', content: 'Old answer' }],
    handoffs: [{ tool_name: 'transfer' }], output_schema: { schema: { type: 'object' } },
  };
  act(() => root.render(<ReplayDialog data={data} onClose={() => {}} />));
  await click('JSON');
  const input = host.querySelector<HTMLTextAreaElement>('[aria-label="Input items JSON"]')!;
  const instructions = host.querySelector<HTMLTextAreaElement>('[aria-label="System instructions"]')!;
  edit(input, JSON.stringify(data.input));
  await click('Review changes');
  const review = () => host.querySelector('[aria-label="Draft review"]')!;
  expect(review().textContent).toContain('No changes to the original request.');
  await click('Edit');
  edit(input, '[');
  await click('Review changes');
  expect(review().textContent).toContain('Fix invalid JSON');
  expect(button('Run').disabled).toBe(true);
  await click('Edit');
  edit(instructions, 'Use bullets');
  edit(input, '[{"role":"user","content":"After"}]');
  await click('Options');
  act(() => host.querySelectorAll<HTMLInputElement>('input[type="checkbox"]').forEach(box => box.click()));
  await click('Options');
  await click('Review changes');
  expect(review().querySelector('pre')?.textContent).toBe('Use prose');
  expect(review().querySelector('.trace-replay-inputs')?.textContent).toContain('Before');
  expect(review().querySelector('.diff-del')?.textContent).toContain('Use prose');
  expect(review().querySelector('.diff-add')?.textContent).toContain('Use bullets');
  expect(review().textContent).toContain('After');
  expect(review().textContent).toContain('transfer');
  expect(review().textContent).toContain('"output_schema": false');
  expect(generate).not.toHaveBeenCalled();
  generate.mockResolvedValueOnce({
    output: [{ role: 'assistant', content: 'New answer' }], usage: { input_tokens: 3, output_tokens: 1 },
  });
  await click('Run');
  expect(generate.mock.lastCall![0]).toMatchObject({
    system_instructions: 'Use bullets', input_items: JSON.parse(input.value),
    model_settings: {}, tools: undefined, output_schema: undefined,
  });
  if (phone) await click('Request');
  await click('Edit');
  expect(input.value).toContain('After');
  edit(instructions, 'Unsent edit');
  if (phone) await click('Response');
  await click('Diff');
  const diff = host.querySelector('[aria-label="Diff response"]')!;
  expect(diff.closest<HTMLElement>('.trace-replay-col')?.hidden).toBe(false);
  expect(diff.textContent).toContain('Use bullets');
  expect(diff.textContent).not.toContain('Unsent edit');
  expect(diff.textContent).toContain('New answer');
  expect(diff.textContent).toContain('2 → 3 (+1)');
  expect(diff.textContent).toContain('4 → 1 (-3)');
  expect(generate).toHaveBeenCalledTimes(1);
});

// @vitest-environment jsdom
import { act, type ComponentProps, type ReactNode } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { SandboxPanel } from './SandboxPanel';

// Keep native controls and the real settings groups, including closed details.
vi.mock('@primer/react', () => {
  const Box = ({ children }: { children: ReactNode }) => <div>{children}</div>;
  const Button = ({ children, disabled, onClick }: ComponentProps<'button'>) =>
    <button disabled={disabled} onClick={onClick}>{children}</button>;
  const Input = ({ name, value, disabled, onChange }: ComponentProps<'input'>) =>
    <input name={name} value={value} disabled={disabled} onChange={onChange} />;
  const Select = ({ children, value, disabled, onChange }: ComponentProps<'select'>) =>
    <select value={value} disabled={disabled} onChange={onChange}>{children}</select>;
  return {
    Stack: Box, Button, useConfirm: () => async () => true,
    FormControl: Object.assign(Box, { Label: 'label', Caption: 'span', Validation: 'span' }),
    TextInput: Object.assign(Input, { Action: Button }), Select: Object.assign(Select, { Option: 'option' }),
    Textarea: ({ value, onChange }: ComponentProps<'textarea'>) => <textarea value={value} onChange={onChange} />,
    ToggleSwitch: ({ disabled, 'aria-labelledby': label }: ComponentProps<'button'>) =>
      <button role="switch" disabled={disabled} aria-labelledby={label} />,
  };
});
vi.mock('@/components/CrudPanel', () => ({ CrudPanel: ({ form }: { form: ReactNode }) => form }));
vi.mock('@/lib/toast', () => ({ toast: { error: vi.fn() } }));
const draft = vi.hoisted(() => ({ editing: null as null | Record<string, unknown>, save: vi.fn() }));
vi.mock('@/lib/hooks', () => ({
  useCrud: () => ({ items: [], adding: !draft.editing, editing: draft.editing, save: draft.save }),
  useApi: () => ({ data: [{ sandbox_id: 'used' }] }),
}));

let host: HTMLDivElement;
let root: Root;
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  draft.editing = null;
  draft.save.mockClear();
  host = document.body.appendChild(document.createElement('div'));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

const render = () => act(() => root.render(<SandboxPanel />));
const save = () => act(() => host.querySelector<HTMLButtonElement>('.settings-editor-actions button:last-child')!.click());
function field(label: string) {
  return [...host.querySelectorAll('label')].find(el => el.textContent === label)?.parentElement
    ?.querySelector<HTMLInputElement | HTMLSelectElement>('input, select');
}
function change(label: string, value: string) {
  const el = field(label)!;
  act(() => {
    Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el), 'value')!.set!.call(el, value);
    el.dispatchEvent(new Event(el instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }));
  });
}

describe('Sandbox settings', () => {
  it('uses the same two-column layout for related fields on both backends', () => {
    render();
    const pairs = () => Array.from(host.querySelectorAll('.settings-field-pair'), row =>
      Array.from(row.querySelectorAll('label'), label => label.textContent));
    expect(pairs()).toEqual([['Name', 'Type'], ['Runtime', 'User'], ['Memory limit (MB)', 'CPU limit']]);
    change('Type', 'e2b');
    expect(pairs()).toEqual([['Name', 'Type'], ['API URL', 'Sandbox domain'], ['User', 'Lease (seconds)']]);
  });

  it('shows SSH only for SSH daemons and preserves drafts across backend changes', () => {
    render();
    expect(field('Image')!.closest('details')).toBeNull();
    expect(field('SSH private key file')).toBeUndefined();
    change('Daemon address', 'tcp://box:2376');
    expect(field('SSH private key file')).toBeUndefined();
    change('Daemon address', 'ssh://dev@box');
    const ssh = field('SSH private key file')!.closest('details')!;
    ssh.open = true;
    change('SSH private key file', '/keys/dev');
    ssh.open = false;
    change('Type', 'e2b');
    expect(field('SSH private key file')).toBeUndefined();
    expect(field('Image')).toBeUndefined();
    expect(field('API key')!.closest('details')).toBeNull();
    change('Template ID', 'base');
    change('Type', 'docker');
    expect(field('Template ID')).toBeUndefined();
    expect(field('SSH private key file')!.value).toBe('/keys/dev');
    save();
    expect(draft.save).toHaveBeenCalledWith(expect.objectContaining({
      type: 'docker', config: expect.objectContaining({ host: 'ssh://dev@box', ssh_key_file: '/keys/dev' }),
    }));
  });

  it.each([
    ['docker', 'CPU limit'],
    ['docker', 'Memory limit (MB)'],
    ['e2b', 'Headers (JSON object)'],
    ['e2b', 'Lease (seconds)'],
    ['e2b', 'Max read_file bytes'],
  ])('reveals and focuses an invalid %s %s on save', (type, label) => {
    render();
    if (type === 'e2b') change('Type', type);
    const input = field(label)!;
    const group = input.closest('details')!;
    group.open = true;
    change(label, 'invalid');
    group.open = false;
    save();
    expect(draft.save).not.toHaveBeenCalled();
    expect(group.open).toBe(true);
    expect(document.activeElement).toBe(input);
    expect(input.value).toBe('invalid');
  });

  it('allows editing an unbound sandbox when another sandbox is in use', () => {
    draft.editing = { id: 'free', name: 'Lab', type: 'docker', config: {} };
    render();
    expect(field('Type')!.disabled).toBe(false);
    expect(field('Daemon address')!.disabled).toBe(false);
  });

  it.each([
    { type: 'docker', locked: ['Type', 'Daemon address'] },
    { type: 'e2b', locked: ['Type', 'Template ID', 'API URL', 'Sandbox domain', 'Pause on expiry', 'Allow outbound network access'] },
  ])('locks only the %s identity while a workspace uses it', ({ type, locked }) => {
    const config = type === 'docker' ? { host: 'ssh://dev@box' } : { template_id: 'base' };
    draft.editing = { id: 'used', name: 'Lab', type, config };
    render();
    const disabled = [...host.querySelectorAll(':disabled')].map(el =>
      el.parentElement?.querySelector('label')?.textContent ?? document.getElementById(el.getAttribute('aria-labelledby')!)?.textContent);
    expect(disabled.sort()).toEqual([...locked].sort());
  });
});

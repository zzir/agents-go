// @vitest-environment jsdom
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, type ComponentProps, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import type { DialogProps } from '@primer/react';

// Primer ships CSS the node loader cannot import; the confirm answers what
// the test set.
const primer = vi.hoisted(() => ({ answer: true, confirm: vi.fn(async () => primer.answer) }));
vi.mock('@primer/react', () => {
  const Box = ({ children }: { children: ReactNode }) => <div>{children}</div>;
  return {
    Button: ({ children, disabled, onClick, 'aria-keyshortcuts': shortcuts }: ComponentProps<'button'>) =>
      <button type="button" aria-keyshortcuts={shortcuts} onClick={onClick} disabled={disabled}>{children}</button>,
    PageHeader: Object.assign(Box, { Title: 'h2', TitleArea: Box, TrailingVisual: Box }),
    Stack: Box, Label: 'span', Flash: 'div', useConfirm: () => primer.confirm,
    Dialog: ({ children, onClose, className, footerButtons }: DialogProps & { children: ReactNode }) =>
      <div role="dialog" className={className} onKeyDown={e => { if (e.key === 'Escape') onClose('escape'); }}>
        {children}
        {footerButtons?.map(b => <button key={b.buttonType} disabled={b.disabled} onClick={b.onClick}>{b.content}</button>)}
      </div>,
  };
});
import { ReadOnlyContext } from '@/lib/access';
import { FormDirtyContext } from '@/lib/unsaved';
import { FormActions } from './FormActions';
import { FormDialog } from './FormDialog';
import { HubEditor } from './HubEditor';

const g = globalThis as Record<string, unknown>;
let savedActEnv: unknown;
beforeAll(() => { savedActEnv = g.IS_REACT_ACT_ENVIRONMENT; g.IS_REACT_ACT_ENVIRONMENT = true; });
afterAll(() => { if (savedActEnv === undefined) delete g.IS_REACT_ACT_ENVIRONMENT; else g.IS_REACT_ACT_ENVIRONMENT = savedActEnv; });
beforeEach(() => { primer.confirm.mockClear(); primer.answer = true; });

async function clickCancel(dirty: boolean) {
  const onCancel = vi.fn();
  const el = document.createElement('div');
  const root = createRoot(el);
  await act(async () => root.render(
    <FormDirtyContext value={dirty}><FormActions onSave={() => undefined} onCancel={onCancel} /></FormDirtyContext>,
  ));
  const cancel = [...el.querySelectorAll('button')].find(b => b.textContent === 'Cancel')!;
  await act(async () => { cancel.click(); });
  await act(async () => root.unmount());
  return onCancel;
}

it('keeps an editor dialog open during save and restores all dismissal paths after failure', () => {
  const el = document.createElement('div');
  const root = createRoot(el);
  const onSave = vi.fn(), onClose = vi.fn();
  const render = (saving: boolean, saveDisabled = false) => act(() => root.render(
    <FormDialog title="New workspace" saving={saving} saveDisabled={saveDisabled} saveLabel="Create"
      savingLabel="Creating…" onSave={onSave} onClose={onClose}><input /></FormDialog>,
  ));
  const pressEscape = () => el.querySelector('input')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  render(false, true);
  expect(el.querySelector('[role=dialog].mobile-actions')).not.toBeNull();
  const [cancel, save] = el.querySelectorAll('button');
  expect(save.disabled).toBe(true);
  render(false);
  save.click();
  expect(onSave).toHaveBeenCalledOnce();
  render(true);
  expect(save.textContent).toBe('Creating…');
  expect(cancel.disabled).toBe(true);
  expect(save.disabled).toBe(true);
  cancel.click();
  pressEscape();
  expect(onClose).not.toHaveBeenCalled();
  render(false);
  expect(save.textContent).toBe('Create');
  cancel.click();
  pressEscape();
  expect(onClose).toHaveBeenCalledTimes(2);
  act(() => root.unmount());
});

describe('FormActions', () => {
  it('puts Delete first and Save last when all actions are present', () => {
    const el = document.createElement('div');
    const root = createRoot(el);
    act(() => root.render(<FormActions onDelete={vi.fn()} onCancel={vi.fn()} onSave={vi.fn()} />));
    expect([...el.querySelectorAll('button')].map(b => b.textContent)).toEqual(['Delete', 'Cancel', 'Save']);
    act(() => root.unmount());
  });

  it('reviews the first blocking field or saves the current editor from a text field', () => {
    const el = document.body.appendChild(document.createElement('div'));
    const root = createRoot(el);
    const save = vi.fn();
    const render = (saveIssue?: string, saving = false) => act(() => root.render(
      <HubEditor parent="Workflow" title="Create" dirty onSave={save} onCancel={vi.fn()} saveIssue={saveIssue} saving={saving}>
        <details><div className="form-field-invalid"><input /></div></details>
        <textarea />
      </HubEditor>,
    ));
    const press = (keys: KeyboardEventInit) => act(() => {
      el.querySelector('textarea')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, ...keys }));
    });
    render('Enter a name');
    expect(el.querySelector<HTMLButtonElement>('[aria-keyshortcuts]')!.disabled).toBe(true);
    press({ ctrlKey: true });
    expect(el.querySelector('details')!.open).toBe(true);
    expect(document.activeElement).toBe(el.querySelector('input'));
    render(undefined, true);
    press({ metaKey: true });
    render();
    press({});
    press({ ctrlKey: true, isComposing: true });
    press({ metaKey: true, repeat: true });
    expect(save).not.toHaveBeenCalled();
    press({ metaKey: true });
    press({ ctrlKey: true });
    expect(save).toHaveBeenCalledTimes(2);
    act(() => root.unmount());
    el.remove();
  });

  it('asks before discarding an edited form, and keeps it on no', async () => {
    primer.answer = false;
    const onCancel = await clickCancel(true);
    expect(primer.confirm).toHaveBeenCalledTimes(1);
    expect(onCancel).not.toHaveBeenCalled();
  });

  it('discards on yes', async () => {
    const onCancel = await clickCancel(true);
    expect(primer.confirm).toHaveBeenCalledTimes(1);
    expect(onCancel).toHaveBeenCalledTimes(1);
  });

  it('closes a pristine form without asking', async () => {
    const onCancel = await clickCancel(false);
    expect(primer.confirm).not.toHaveBeenCalled();
    expect(onCancel).toHaveBeenCalledTimes(1);
  });
});

describe('HubEditor', () => {
  it('keeps Back and Cancel guarded and puts Save last, including on a failed save', async () => {
    const el = document.createElement('div');
    const root = createRoot(el);
    const onCancel = vi.fn();
    const editor = (props: Partial<ComponentProps<typeof HubEditor>>) => act(() => root.render(
      <HubEditor parent="Workflow" title="Edit workflow" dirty onSave={vi.fn()}
        onDelete={vi.fn()} onCancel={onCancel} {...props}>Fields</HubEditor>,
    ));
    const buttons = () => [...el.querySelectorAll('button')];
    editor({ saving: true });
    expect(buttons().map(b => b.textContent)).toEqual(['Workflow', 'Delete', 'Cancel', 'Save']);
    expect(buttons().every(b => b.disabled)).toBe(true);
    editor({ cancelDisabled: true });
    expect(buttons().filter(b => b.disabled).map(b => b.textContent)).toEqual(['Workflow', 'Delete', 'Cancel']);
    editor({ error: 'Please try again' });
    expect(el.querySelector('.hub-save-bar [role="alert"]')?.textContent).toBe('Please try again');
    primer.answer = false;
    await act(async () => buttons()[0].click());
    expect(onCancel).not.toHaveBeenCalled();
    primer.answer = true;
    await act(async () => buttons()[2].click());
    expect(onCancel).toHaveBeenCalledTimes(1);
    expect(primer.confirm).toHaveBeenCalledTimes(2);
    act(() => root.unmount());
  });

  it('allows navigation and interactive disclosures in read-only details without registering edits', () => {
    const el = document.createElement('div');
    const root = createRoot(el);
    const onCancel = vi.fn();
    act(() => root.render(
      <ReadOnlyContext value>
        <HubEditor parent="Workflow" title="Release" dirty onSave={vi.fn()} onCancel={onCancel}>
          <button>Step details</button>
        </HubEditor>
      </ReadOnlyContext>,
    ));
    expect(el.textContent).toContain('Read-only');
    expect(el.querySelector('.hub-save-bar, :disabled')).toBeNull();
    act(() => el.querySelector('button')!.click());
    expect(onCancel).toHaveBeenCalledOnce();
    expect(primer.confirm).not.toHaveBeenCalled();
    act(() => root.unmount());
  });
});

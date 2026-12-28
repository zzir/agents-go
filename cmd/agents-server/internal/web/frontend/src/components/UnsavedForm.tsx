import { useContext, useEffect, useId, useState, type KeyboardEvent, type ReactNode } from 'react';
import { FormDirtyContext, UnsavedContext } from '@/lib/unsaved';

// Limit the shortcut to text fields in this editor. Let pickers, IMEs and
// portaled dialogs finish their own interaction first.
function submitDraft(event: KeyboardEvent<HTMLDivElement>) {
  if (event.key !== 'Enter' || !(event.metaKey || event.ctrlKey) || event.altKey || event.shiftKey ||
      event.defaultPrevented || event.repeat || event.nativeEvent.isComposing) return;
  const field = event.target;
  if (!(field instanceof HTMLTextAreaElement || field instanceof HTMLInputElement)) return;
  if (field instanceof HTMLInputElement && !['text', 'number', 'email', 'password', 'url', 'tel', 'search'].includes(field.type)) return;
  if (field.closest('[data-editor]') !== event.currentTarget || field.getAttribute('aria-expanded') === 'true') return;
  const actions = event.currentTarget.querySelector('.form-actions');
  const button = actions?.querySelector<HTMLButtonElement>('.form-review, button[aria-keyshortcuts]');
  if (!button || button.disabled || button.closest('[data-editor]') !== event.currentTarget) return;
  event.preventDefault();
  button.click();
}

/** Share the draft's dirty flag with the dialog and Cancel. Uncontrolled
 * forms fall back to input/change events. Unmount removes the registration. */
export function UnsavedForm({ children, className, dirty: controlled }: { children: ReactNode; className?: string; dirty?: boolean }) {
  const id = useId();
  const registry = useContext(UnsavedContext);
  const [edited, setEdited] = useState(false);
  const dirty = controlled ?? edited;
  useEffect(() => { registry?.set(id, dirty); }, [registry, id, dirty]);
  useEffect(() => () => registry?.set(id, false), [registry, id]);
  const mark = controlled === undefined ? () => setEdited(true) : undefined;
  return (
    <FormDirtyContext value={dirty}>
      <div data-editor="" className={className} onKeyDown={submitDraft} onInput={mark} onChange={mark}>{children}</div>
    </FormDirtyContext>
  );
}

import { useContext, useEffect, useId, useState, type ReactNode } from 'react';
import { FormDirtyContext, UnsavedContext } from '@/lib/unsaved';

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
      <div data-editor="" className={className} onInput={mark} onChange={mark}>{children}</div>
    </FormDirtyContext>
  );
}

import { useContext } from 'react';
import { Button, useConfirm } from '@primer/react';
import { useReadOnly } from '@/lib/access';
import { DISCARD_PROMPT, FormDirtyContext } from '@/lib/unsaved';

/** The Save/Cancel/Delete row every settings form ends with. Cancel asks first
 * when the form was edited (UnsavedForm tracks that). Absent in a read-only
 * dialog, where the form is a view closed from its header. */
export function FormActions({ onSave, onCancel, onDelete, size, saving, saveDisabled, saveLabel = 'Save', layout }: {
  layout?: 'editor';
  onSave: () => void;
  onCancel?: (() => void) | null;
  onDelete?: (() => void) | null;
  size?: 'small';
  // useCrud's in-flight flag: Save waits, so a double click cannot post twice.
  saving?: boolean;
  // The form is not complete yet (a required pick still empty).
  saveDisabled?: boolean;
  saveLabel?: string;
}) {
  const readOnly = useReadOnly();
  const dirty = useContext(FormDirtyContext);
  const confirm = useConfirm();
  if (readOnly) return null;
  const cancel = async () => {
    if (dirty && !(await confirm(DISCARD_PROMPT))) return;
    onCancel?.();
  };
  const save = <Button onClick={onSave} variant="primary" size={size} loading={saving} disabled={saving || saveDisabled}>{saveLabel}</Button>;
  const back = onCancel && <Button onClick={() => void cancel()} size={size}>Cancel</Button>;
  const remove = onDelete && <Button onClick={onDelete} variant="danger" size={size} className="form-actions-delete">Delete</Button>;
  // Render in visual order so tabbing ends on the primary action in a settings editor.
  return layout === 'editor'
    ? <div className="form-actions settings-editor-actions">{remove}{back}{save}</div>
    : <div className="form-actions">{save}{back}{remove}</div>;
}

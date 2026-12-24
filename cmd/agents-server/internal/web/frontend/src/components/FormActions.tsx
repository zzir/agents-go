import { useContext } from 'react';
import { Button, useConfirm } from '@primer/react';
import { useReadOnly } from '@/lib/access';
import { DISCARD_PROMPT, FormDirtyContext } from '@/lib/unsaved';

// Settings and hub editors share the same tab order, with the primary action last.
export function FormActions({ onSave, onCancel, onDelete, saving, saveDisabled, cancelDisabled, saveLabel = 'Save' }: {
  onSave: () => void;
  onCancel?: (() => void) | null;
  onDelete?: (() => void) | null;
  saving?: boolean;
  saveDisabled?: boolean;
  cancelDisabled?: boolean;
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
  return (
    <div className="form-actions">
      {onDelete && <Button onClick={onDelete} disabled={saving || cancelDisabled} variant="danger" className="form-actions-delete">Delete</Button>}
      {onCancel && <Button onClick={() => void cancel()} disabled={cancelDisabled}>Cancel</Button>}
      <Button onClick={onSave} variant="primary" loading={saving} disabled={saving || saveDisabled}>{saveLabel}</Button>
    </div>
  );
}

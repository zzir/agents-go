import { useContext, useId } from 'react';
import { Button, useConfirm } from '@primer/react';
import { focusField } from '@/lib/form';
import { useReadOnly } from '@/lib/access';
import { DISCARD_PROMPT, FormDirtyContext } from '@/lib/unsaved';

function reviewField(button: HTMLButtonElement) {
  const field = button.closest('[data-editor]')?.querySelector('.form-field-invalid');
  focusField(field?.querySelector<HTMLElement>('input:not(:disabled, [type="hidden"]), textarea:not(:disabled), select:not(:disabled), button:not(:disabled)'));
}

// Settings and hub editors share the same tab order, with the primary action last.
export function FormActions({ onSave, onCancel, onDelete, saving, saveDisabled, saveIssue, saveNotice, cancelDisabled, saveLabel = 'Save' }: {
  onSave: () => void;
  onCancel?: (() => void) | null;
  onDelete?: (() => void) | null;
  saving?: boolean;
  saveDisabled?: boolean;
  // Points to the first field needing attention. Each editor owns its save policy.
  saveIssue?: string;
  saveNotice?: string;
  cancelDisabled?: boolean;
  saveLabel?: string;
}) {
  const hintId = useId();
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
      <div className="form-feedback" id={hintId} role="status">
        {saving ? 'Saving…' : saveIssue
          ? <button type="button" className="form-review" onClick={e => reviewField(e.currentTarget)}>{saveIssue}</button>
          : saveNotice || (dirty && <span className="form-dirty">Unsaved changes</span>)}
      </div>
      {onCancel && <Button onClick={() => void cancel()} disabled={cancelDisabled || saving}>Cancel</Button>}
      <Button onClick={onSave} variant="primary" loading={saving} aria-describedby={saveIssue || saveNotice ? hintId : undefined} disabled={saving || saveDisabled}>{saveLabel}</Button>
    </div>
  );
}

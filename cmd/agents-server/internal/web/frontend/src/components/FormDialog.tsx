import type { ReactNode } from 'react';
import { Dialog, type DialogProps } from '@primer/react';

type FormDialogProps = Pick<DialogProps, 'width' | 'position' | 'initialFocusRef' | 'returnFocusRef'> & {
  title: string;
  saving: boolean;
  saveDisabled?: boolean;
  saveLabel?: string;
  savingLabel?: string;
  cancelLabel?: string;
  onSave: () => void;
  onClose: () => void;
  children: ReactNode;
};

// Escape, the close button and Cancel all use the editor's discard guard.
export function FormDialog({
  onClose, onSave, saving, saveDisabled, saveLabel = 'Save', savingLabel = 'Saving…', cancelLabel = 'Cancel', ...props
}: FormDialogProps) {
  const close = () => { if (!saving) onClose(); };
  return (
    <Dialog width="large" {...props} className="mobile-actions" onClose={close}
      footerButtons={[
        { content: cancelLabel, onClick: close, disabled: saving },
        { buttonType: 'primary', content: saving ? savingLabel : saveLabel, onClick: onSave, disabled: saving || saveDisabled },
      ]} />
  );
}

import type { ComponentProps, ReactNode } from 'react';
import { Button, Flash, Label, PageHeader, Stack, useConfirm } from '@primer/react';
import { ArrowLeftIcon } from '@primer/octicons-react';
import { useReadOnly } from '@/lib/access';
import { DISCARD_PROMPT } from '@/lib/unsaved';
import { FormActions } from './FormActions';
import { UnsavedForm } from './UnsavedForm';

type HubEditorProps = Omit<ComponentProps<typeof FormActions>, 'onCancel'> & {
  parent: string;
  title: string;
  className?: string;
  trailing?: ReactNode;
  error?: string;
  dirty: boolean;
  onCancel: () => void;
  children: ReactNode;
};

// The header and Back stay usable even in a read-only editor. Back and
// Cancel both guard just this form, leaving drafts on other tabs alone.
export function HubEditor({ parent, title, className, trailing, error, dirty, children, onCancel, ...actions }: HubEditorProps) {
  const readOnly = useReadOnly();
  const confirm = useConfirm();
  const busy = !readOnly && (actions.saving || actions.cancelDisabled);
  const back = async () => {
    if (readOnly || !dirty || await confirm(DISCARD_PROMPT)) onCancel();
  };
  return (
    <UnsavedForm className={className ? `hub-editor ${className}` : 'hub-editor'} dirty={!readOnly && dirty}>
      <Stack gap="normal" className="hub-editor-body">
        <div><Button size="small" variant="invisible" leadingVisual={ArrowLeftIcon} disabled={busy} onClick={back}>{parent}</Button></div>
        <PageHeader className="hub-page-header">
          <PageHeader.TitleArea variant="medium">
            <PageHeader.Title as="h2">{title}</PageHeader.Title>
            {(readOnly || trailing) && <PageHeader.TrailingVisual>
              {readOnly ? <Label>Read-only</Label> : trailing}
            </PageHeader.TrailingVisual>}
          </PageHeader.TitleArea>
        </PageHeader>
        {children}
        {!readOnly && <div className="hub-save-bar">
          {error && <Flash variant="danger" role="alert">{error}</Flash>}
          <FormActions {...actions} onCancel={onCancel} cancelDisabled={busy} />
        </div>}
      </Stack>
    </UnsavedForm>
  );
}

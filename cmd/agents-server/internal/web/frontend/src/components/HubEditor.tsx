import type { ComponentProps, ReactNode } from 'react';
import { Button, Label, PageHeader, Stack, useConfirm } from '@primer/react';
import { ArrowLeftIcon } from '@primer/octicons-react';
import { useReadOnly } from '@/lib/access';
import { DISCARD_PROMPT } from '@/lib/unsaved';
import { FormActions } from './FormActions';
import { UnsavedForm } from './UnsavedForm';

type HubEditorProps = ComponentProps<typeof FormActions> & {
  parent: string;
  title: string;
  dirty: boolean;
  onCancel: () => void;
  children: ReactNode;
};

// The header and Back stay usable even in a read-only editor. Back and
// Cancel both guard just this form, leaving drafts on other tabs alone.
export function HubEditor({ parent, title, dirty, children, onCancel, ...actions }: HubEditorProps) {
  const readOnly = useReadOnly();
  const confirm = useConfirm();
  const back = async () => {
    if (readOnly || !dirty || await confirm(DISCARD_PROMPT)) onCancel();
  };
  const fields = <Stack gap="normal">{children}</Stack>;
  return (
    <UnsavedForm className="hub-editor" dirty={!readOnly && dirty}>
      <Stack gap="normal">
        <div><Button size="small" variant="invisible" leadingVisual={ArrowLeftIcon} onClick={back}>{parent}</Button></div>
        <PageHeader className="hub-page-header">
          <PageHeader.TitleArea variant="medium">
            <PageHeader.Title as="h2">{title}</PageHeader.Title>
            {readOnly && <PageHeader.TrailingVisual><Label>Read-only</Label></PageHeader.TrailingVisual>}
          </PageHeader.TitleArea>
        </PageHeader>
        {readOnly ? <fieldset disabled className="readonly-form">{fields}</fieldset> : fields}
        {!readOnly && <div className="hub-save-bar">
          <FormActions {...actions} onCancel={onCancel} />
        </div>}
      </Stack>
    </UnsavedForm>
  );
}

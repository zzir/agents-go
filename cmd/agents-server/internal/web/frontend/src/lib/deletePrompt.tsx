import { DialogTarget } from '@/components/DialogTarget';

export function deletePrompt(title: string, name: string | undefined, consequence: string) {
  return {
    title,
    width: 'large' as const,
    content: <>{name && <DialogTarget action="delete" name={name} />}<p>{consequence}</p></>,
    confirmButtonContent: 'Delete',
    confirmButtonType: 'danger' as const,
  };
}

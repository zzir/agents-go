import { TrashIcon, WorkflowIcon } from '@primer/octicons-react';

export function DialogTarget({ name, action }: { name: string; action: 'run' | 'delete' }) {
  const Icon = action === 'delete' ? TrashIcon : WorkflowIcon;
  return (
    <div className="dialog-target" data-action={action}>
      <Icon size={16} />
      <strong><bdi>{name}</bdi></strong>
    </div>
  );
}

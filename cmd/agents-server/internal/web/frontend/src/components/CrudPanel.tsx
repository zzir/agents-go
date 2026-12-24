import { useId, type ReactNode } from 'react';
import { ActionList, Label, PageHeader, Stack, useConfirm } from '@primer/react';
import { ListToolbar, type ListSearch } from '@/components/ListToolbar';
import { ScopeFilter, useScopeFilter } from '@/components/ScopeFilter';
import { SplitButton } from '@/components/SplitButton';
import { Blankslate, type UniqueRow } from '@primer/react/experimental';
import { RowMenu } from '@/components/ListTable';
import { ResourceTable, type ResourceTableProps } from '@/components/ResourceTable';
import { LoadError } from '@/components/LoadError';
import { Loading } from '@/components/Loading';
import { UnsavedForm } from '@/components/UnsavedForm';
import { useReadOnly, type ScopedRow } from '@/lib/access';
import { BADGE } from '@/lib/badges';
import { useMe } from '@/lib/me';
import { scopeFlipPrompt } from '@/lib/scopeFlipPrompt';
import { toast } from '@/lib/toast';

/** The list-or-form scaffold keeps stale rows visible under LoadError (invariant 79).
 * Read-only panels hide creation and show details with Back and optional Delete. */
export function CrudPanel<T extends UniqueRow>({ title, as, description, addLabel, addMenu, search, filter, onAdd, onCancel, onDelete, form, loading, error, onRetry, noun, isEmpty, empty, emptyHint, table, children }: {
  title: string;
  addLabel: string;
  table?: ResourceTableProps<T>;
  // 'section' nests the panel inside a page (the Settings routes block).
  as?: 'page' | 'section';
  description?: ReactNode;
  // Optional ActionList items for other ways to add a row.
  addMenu?: ReactNode;
  // The toolbar's search box; the owner filter beside it comes from context.
  search?: ListSearch;
  // The panel's own filter control (a scope picker), first in the toolbar.
  filter?: ReactNode;
  onAdd: () => void;
  // Back returns from details to the list.
  onCancel?: () => void;
  // A viewer may have permission to delete a row without editing it.
  onDelete?: (() => void) | null;
  form: ReactNode | null;
  // useCrud's flag: an empty list is a skeleton, not "No X yet", until the
  // first fetch answers.
  loading?: boolean;
  // useCrud's error: why the last read failed, shown over the rows (stale
  // ones included) with Retry; never the empty state.
  error?: string | null;
  onRetry?: () => void;
  // The plural the error line names the list by; the title, lowercased, otherwise.
  noun?: string;
  isEmpty: boolean;
  // "No <things> yet." — and, under it, what to do about that.
  empty: ReactNode;
  emptyHint?: ReactNode;
  children?: ReactNode;
}) {
  const titleId = useId();
  const readOnly = useReadOnly();
  const ownerFilter = useScopeFilter();
  const hasToolbar = !!(search || filter || ownerFilter);
  const add = !form && !readOnly && (
    <SplitButton label={addLabel} onClick={onAdd} menuLabel={`More ways to add ${title.toLowerCase()}`}>
      {addMenu}
    </SplitButton>
  );
  const renderList = () => {
    if (isEmpty && error) return null;
    if (table && (!isEmpty || loading)) {
      return <ResourceTable labelledBy={titleId} loading={isEmpty && loading} {...table} />;
    }
    if (!isEmpty) return <ul className="Box resource-list" aria-label={title}>{children}</ul>;
    return (
      <div className="Box">
        {loading ? <Loading kind="list" /> : (
          <Blankslate>
            <Blankslate.Description>
              {empty}
              {emptyHint && <><br />{emptyHint}</>}
            </Blankslate.Description>
          </Blankslate>
        )}
      </div>
    );
  };
  const body = (
    <>
      <PageHeader>
        <PageHeader.TitleArea>
          <PageHeader.Title id={table ? titleId : undefined} as={as === 'section' ? 'h3' : undefined}>{title}</PageHeader.Title>
        </PageHeader.TitleArea>
        {!hasToolbar && add && <PageHeader.Actions>{add}</PageHeader.Actions>}
        {form && readOnly && onCancel && <PageHeader.Actions>
          <SplitButton label="Back" variant="default" onClick={onCancel} menuLabel={`More actions for ${title}`}>
            {onDelete && <ActionList.Item variant="danger" onSelect={onDelete}>Delete</ActionList.Item>}
          </SplitButton>
        </PageHeader.Actions>}
        {(description || readOnly) && <PageHeader.Description>
          {description ?? (form ? 'Read-only' : 'Read-only. Admins manage these resources. You can use them in your sessions.')}
        </PageHeader.Description>}
      </PageHeader>
      {!form && hasToolbar && (
        <ListToolbar search={search}>
          {filter}
          <ScopeFilter />
          {add}
        </ListToolbar>
      )}
      {form && (readOnly
        ? <fieldset disabled className="readonly-form settings-form settings-details">{form}</fieldset>
        : <UnsavedForm className="settings-form">{form}</UnsavedForm>)}
      {!form && error && <LoadError what={noun ?? title.toLowerCase()} error={error} onRetry={onRetry} />}
      {!form && renderList()}
    </>
  );
  if (as === 'section') return <div className="form-group">{body}</div>;
  return form ? <div className="settings-editor">{body}</div> : <Stack gap="normal">{body}</Stack>;
}

/** The row menu keeps resource shortcuts ahead of editing and ownership changes. */
export function RowActionsMenu({ name, firstAction, onEdit, editReadOnly, onDuplicate, scope, onTransfer, onDelete, children }: {
  name: string;
  firstAction?: ReactNode;
  // Resource-specific actions belong before scope and ownership changes.
  children?: ReactNode;
  onEdit?: () => void;
  editReadOnly?: boolean;
  // A new row seeded from this one — where duplicating is cheaper than
  // retyping (a second image on one machine).
  onDuplicate?: () => void;
  // The promote/demote item: confirmed (scopeFlipPrompt), then POST
  // /<entity>/:id/scope with the server's 400/409 as toasts;
  // canPromote/canDemote follow role and authorship.
  scope?: {
    row: ScopedRow & { id: string | number };
    setScope: (id: string | number, scope: 'global' | 'private') => Promise<null>;
    canPromote: boolean;
    canDemote: boolean;
    onDone: () => void;
  };
  // The admin's transfer to another account (PUT /<entity>/:id/owner).
  onTransfer?: () => void;
  // Delete where edit is not offered (the admin on a foreign private row).
  onDelete?: () => void;
}) {
  const ctx = useReadOnly();
  const confirm = useConfirm();
  const { me } = useMe();
  const global = scope?.row.scope === 'global';
  const showScope = !!scope && (global ? scope.canDemote : scope.canPromote);
  if (!firstAction && !children && !onEdit && !onDuplicate && !showScope && !onTransfer && !onDelete) return null;
  const flip = async () => {
    if (!scope) return;
    const target = global ? 'private' : 'global';
    const ownerId = scope.row.owner_id;
    if (!(await confirm(scopeFlipPrompt(name, target, { id: ownerId, label: ownerId && ownerId === me?.id ? 'you' : undefined })))) return;
    try {
      await scope.setScope(scope.row.id, target);
      scope.onDone();
    } catch (e) {
      toast.error((e as Error).message);
    }
  };
  return (
    <RowMenu label={`Actions for ${name}`}>
      {firstAction}
      {onEdit && <ActionList.Item onSelect={onEdit}>{(editReadOnly ?? ctx) ? 'View' : 'Edit'}</ActionList.Item>}
      {onDuplicate && <ActionList.Item onSelect={onDuplicate}>Duplicate</ActionList.Item>}
      {children}
      {showScope && <ActionList.Item onSelect={() => void flip()}>{global ? 'Make private' : 'Make global'}</ActionList.Item>}
      {onTransfer && <ActionList.Item onSelect={onTransfer}>Transfer…</ActionList.Item>}
      {onDelete && <ActionList.Item variant="danger" onSelect={onDelete}>Delete</ActionList.Item>}
    </RowMenu>
  );
}

/** A scoped row's visibility badge: "Global" for everyone, "Private" only for
 * a foreign row (the admin's cross-user view); an own private row is silent. */
export function ScopeBadge({ row, meId }: { row: ScopedRow; meId?: string }) {
  if (row.scope === 'global') return <Label variant={BADGE.scope}>Global</Label>;
  if (meId && row.owner_id && row.owner_id !== meId) return <Label variant={BADGE.scope}>Private</Label>;
  return null;
}

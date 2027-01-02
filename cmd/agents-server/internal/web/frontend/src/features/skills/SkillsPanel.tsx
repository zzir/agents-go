import { useState } from 'react';
import { ActionList, FormControl, TextInput, Textarea, Label, Stack, useConfirm } from '@primer/react';
import { RepoIcon } from '@primer/octicons-react';
import { RowMenu } from '@/components/ListTable';
import { OverflowText } from '@/components/OverflowText';
import { ResourceRow } from '@/components/ResourceRow';
import { FormActions } from '@/components/FormActions';
import { SettingsForm } from '@/components/SettingsForm';
import { DetailList } from '@/components/DetailList';
import { CrudPanel, ScopeBadge } from '@/components/CrudPanel';
import { useScopeFilter } from '@/components/ScopeFilter';
import { useTransfer } from '@/components/TransferDialog';
import { filterRows } from '@/lib/listFilter';
import { api } from '@/lib/api';
import { usePanelSearch } from '@/lib/panelSearch';
import { useCrud } from '@/lib/hooks';
import { ReadOnlyContext, canDeleteRow, canDemoteRow, canEditRow } from '@/lib/access';
import { toast } from '@/lib/toast';
import { listEmpty } from '@/features/settings/listEmpty';
import { scopeFlipPrompt } from '@/lib/scopeFlipPrompt';
import { type Skill, type SkillGroup, groupSkills, NEW_SKILL_TEMPLATE } from '@/lib/skills';
import { BADGE } from '@/lib/badges';
import { useMe } from '@/lib/me';

// What one import did, as the server reports it (skipped entries carry reasons).
interface ImportResult {
  repo: string;
  created?: string[];
  updated?: string[];
  unchanged?: string[];
  skipped?: string[];
  truncated?: boolean;
}

function importSummary(r: ImportResult): string {
  const parts = [
    r.created?.length && `${r.created.length} added`,
    r.updated?.length && `${r.updated.length} updated`,
    r.unchanged?.length && `${r.unchanged.length} unchanged`,
    r.skipped?.length && `${r.skipped.length} skipped`,
  ].filter(Boolean);
  return parts.length ? parts.join(', ') : 'nothing imported';
}

// The editor is one Textarea: the document is the skill, its frontmatter is
// the metadata — no separate name/description fields to drift.
function SkillEditor({ initial, onSave, onCancel, onDelete, saving }: {
  initial?: string;
  onSave: (content: string) => void;
  onCancel: () => void;
  onDelete?: () => void;
  saving: boolean;
}) {
  const [content, setContent] = useState(initial ?? NEW_SKILL_TEMPLATE);
  const fields = (
    <div className="settings-editor-fields">
      <Textarea
        aria-label="SKILL.md"
        autoFocus={initial === undefined}
        value={content}
        onChange={e => setContent(e.target.value)}
        block
        resize="none"
        className="skill-editor"
      />
    </div>
  );
  return (
    <SettingsForm draft={content}>
      {fields}
      <FormActions saveLabel={initial === undefined ? 'Create skill' : 'Save changes'}
        saving={saving} onSave={() => onSave(content)} onCancel={onCancel} onDelete={onDelete} />
    </SettingsForm>
  );
}

export function SkillsPanel() {
  const { me } = useMe();
  const isAdmin = me?.role === 'admin';
  const skillEditable = (sk: Skill) => canEditRow(isAdmin, me?.id, sk);
  const { items: skills, loading, error, reload, adding, editing, startAdd, startEdit, cancel, save, saving, remove } =
    useCrud<Skill, { content: string }>(api.skills, 'skills');
  const [query, setQuery] = usePanelSearch();
  const scopeFilter = useScopeFilter();
  const rows = filterRows(skills, { mine: !!scopeFilter?.mine, meId: me?.id, query }, sk => `${sk.name} ${sk.description || ''}`);
  const transfer = useTransfer({ kindLabel: 'Skills', setOwner: api.skills.setOwner, onDone: reload,
    note: () => 'Every skill imported from the same repository moves with it.' });
  const [importing, setImporting] = useState(false);
  const [importUrl, setImportUrl] = useState('');
  const [busy, setBusy] = useState(false);
  const [syncing, setSyncing] = useState<Set<string>>(new Set());
  const confirm = useConfirm();

  const expected = (repo: string, owner?: string) => skills
    .filter(sk => repo && sk.source_repo === repo && sk.owner_id === (owner || me?.id))
    .map(({ id, revision }) => {
      if (!revision) throw new Error('Reload skills before changing the repository');
      return { id, revision };
    });
  const runImport = async (url: string, ownerId?: string) => {
    const result = (await api.skills.import(url, expected(url, ownerId), ownerId)) as ImportResult;
    // One toast, not one per file: a repo with many bad SKILL.md's would
    // otherwise flood the stack.
    const skipped = result.skipped || [];
    if (skipped.length > 0) {
      const head = skipped.slice(0, 3).join('; ');
      toast.error(`Skipped ${skipped.length}: ${head}${skipped.length > 3 ? '; …' : ''}`);
    }
    if (result.truncated) toast.error('Repository listing was truncated — files past the cut were not seen');
    toast.info(importSummary(result));
  };

  const handleImport = async () => {
    const url = importUrl.trim();
    if (!url || busy) return;
    setBusy(true);
    try {
      await runImport(url);
      setImportUrl('');
      setImporting(false);
      reload();
    } catch (e) {
      toast.error((e as Error).message || 'Import failed');
    } finally {
      setBusy(false);
    }
  };

  // A sync names the GROUP it refreshes, not just the repo: the same repository
  // can be two groups, and a sync lands in the one clicked (decisions §5.31).
  const handleSync = async (group: SkillGroup) => {
    setSyncing(prev => new Set(prev).add(group.key));
    try {
      await runImport(group.repo, group.ownerId || undefined);
      reload();
    } catch (e) {
      toast.error((e as Error).message || 'Sync failed');
    } finally {
      setSyncing(prev => { const next = new Set(prev); next.delete(group.key); return next; });
    }
  };

  // An imported repo flips as ONE group, all-or-nothing (decisions §5.31); a
  // workbench-authored skill flips on its own row. Confirmed first (invariant 41).
  const setGroupScope = async (group: SkillGroup, scope: 'global' | 'private') => {
    const ownerId = group.ownerId || undefined;
    if (!(await confirm(scopeFlipPrompt(group.label, scope, { id: ownerId, label: ownerId && ownerId === me?.id ? 'you' : undefined })))) return;
    if (group.repo !== '') {
      try {
        await api.skills.setRepoScope(group.repo, scope, expected(group.repo, group.ownerId), group.ownerId || undefined);
      } catch (e) {
        toast.error((e as Error).message || 'Scope change failed');
      }
      reload();
      return;
    }
    // The Local bucket is not a group: each row flips on its own, so one
    // refusal (a name taken in the target scope) must not abort the rest.
    const targets = group.skills.filter(sk => sk.scope !== scope);
    const failed: string[] = [];
    for (const sk of targets) {
      try {
        await api.skills.setScope(sk.id, scope, sk);
      } catch (e) {
        failed.push(`${sk.name}: ${(e as Error).message}`);
      }
    }
    if (failed.length > 0) toast.error(`${failed.length} of ${targets.length} not changed — ` + failed.join('; '));
    reload();
  };

  // The list carries metadata only; the editor needs the document.
  const openEditor = async (sk: Skill) => {
    try {
      startEdit((await api.skills.get(sk.id)) as Skill);
    } catch (e) {
      toast.error((e as Error).message || 'Load failed');
    }
  };

  // Groups are (repo, owner): the same repo imported by two people is two
  // groups, each flipping on its own; a group not the caller's names its author.
  const grouped = groupSkills(rows);

  const closeImport = () => { setImporting(false); setImportUrl(''); };
  const readOnly = !!editing && !skillEditable(editing);
  const form = readOnly && editing ? (
    <DetailList values={{ Name: editing.name, Source: editing.source_repo || 'Local', 'SKILL.md': <code>{editing.content}</code> }} />
  ) : importing ? (
    <SettingsForm draft={importUrl}>
      <Stack gap="normal" className="settings-editor-fields">
        <FormControl required>
          <FormControl.Label>Source URL</FormControl.Label>
          <TextInput block autoFocus inputMode="url" placeholder="https://github.com/owner/repo"
            value={importUrl}
            onChange={e => setImportUrl(e.target.value)}
            onKeyDown={e => { if (e.key === 'Enter' && !e.nativeEvent.isComposing) void handleImport(); }}
          />
          <FormControl.Caption>Enter a public GitHub repository URL or a direct link to a raw SKILL.md file.</FormControl.Caption>
        </FormControl>
      </Stack>
      <FormActions saveLabel={busy ? 'Importing…' : 'Import'} saving={busy}
        saveDisabled={!importUrl.trim()} onSave={handleImport} onCancel={closeImport} />
    </SettingsForm>
  ) : adding ? (
    <SkillEditor saving={saving} onSave={content => save({ content })} onCancel={cancel} />
  ) : editing ? (
    <SkillEditor initial={editing.content || ''} saving={saving}
      onSave={content => save({ content })}
      onCancel={cancel}
      onDelete={canDeleteRow(isAdmin, me?.id, editing) ? async () => { if (await remove(editing.id, editing.name)) cancel(); } : undefined} />
  ) : null;

  const title = importing ? 'Import from GitHub' : adding ? 'New skill' : readOnly ? 'Skill details' : editing ? 'Edit skill' : 'Skills';
  return (
    <ReadOnlyContext value={readOnly}>
      <CrudPanel title={title} onAdd={startAdd} onCancel={importing ? closeImport : cancel} form={form}
        loading={loading} error={error} onRetry={reload} isEmpty={grouped.length === 0}
        search={{ value: query, onChange: setQuery, placeholder: 'Search skills' }}
        addMenu={(
          <ActionList.Item onSelect={() => setImporting(true)}>
            <ActionList.LeadingVisual><RepoIcon /></ActionList.LeadingVisual>
            Import from GitHub…
          </ActionList.Item>
        )}
        onDelete={editing && canDeleteRow(isAdmin, me?.id, editing)
          ? async () => { if (await remove(editing.id, editing.name)) cancel(); } : null}
        {...listEmpty({ noun: 'skills', addLabel: 'New skill', total: skills.length, query, mine: !!scopeFilter?.mine,
          hint: 'A skill is a SKILL.md file an agent reads on demand.',
          addHint: 'Select New skill to write one or open its menu to import from GitHub.' })}>
        {grouped.map(group => {
          // Sync re-imports the whole group, so it is offered only when every
          // row is the caller's; publishing is the admin's, unpublishing theirs
          // or the author's.
          const canSync = group.repo !== '' && group.skills.every(skillEditable);
          const owner = { scope: group.scope, owner_id: group.ownerId };
          const isRepo = group.repo !== '';
          // A Local bucket flips per row, so it offers both directions while it
          // holds rows to move; a repo group has one scope and one direction.
          const canPublish = isAdmin && (isRepo ? group.scope !== 'global' : group.skills.some(sk => sk.scope !== 'global'));
          const canUnpublish = isRepo
            ? group.scope === 'global' && canDemoteRow(isAdmin, me?.id, owner)
            : group.skills.some(sk => sk.scope === 'global' && canDemoteRow(isAdmin, me?.id, sk));
          // A repo group moves as one; the admin transfers it from its heading.
          const canTransfer = isAdmin && isRepo && group.skills.length > 0;
          const groupItems = (canSync ? 1 : 0) + (canPublish ? 1 : 0) + (canUnpublish ? 1 : 0) + (canTransfer ? 1 : 0);
          return (
            <li className="skills-group" key={group.key}>
              <div className="Box-row skills-group-head">
                <div className="resource-row-head">
                  <h3><OverflowText>{group.label}</OverflowText></h3>
                  {/* A repo publishes as one group. */}
                  {group.scope && <ScopeBadge row={owner} meId={me?.id} />}
                  <span className="resource-row-sub">{group.skills.length} skill{group.skills.length === 1 ? '' : 's'}</span>
                  {syncing.has(group.key) && <span className="resource-row-sub" role="status">Syncing…</span>}
                </div>
                {groupItems > 0 && (
                  <div className="skills-group-menu">
                    <RowMenu label={`Actions for ${group.label}`}>
                      {canSync && <ActionList.Item disabled={syncing.has(group.key)} onSelect={() => void handleSync(group)}>Sync</ActionList.Item>}
                      {canPublish && <ActionList.Item onSelect={() => void setGroupScope(group, 'global')}>{isRepo ? 'Make global' : 'Make all global'}</ActionList.Item>}
                      {canUnpublish && <ActionList.Item onSelect={() => void setGroupScope(group, 'private')}>{isRepo ? 'Make private' : 'Make all private'}</ActionList.Item>}
                      {canTransfer && <ActionList.Item onSelect={() => transfer.start({ revision: group.skills[0].revision, expected: expected(group.repo, group.ownerId), id: group.skills[0].id, name: group.label, scope: group.scope, owner_id: group.ownerId })}>Transfer…</ActionList.Item>}
                    </RowMenu>
                  </div>
                )}
              </div>
              <ul className="resource-list" aria-label={group.label}>
                {group.skills.map(sk => (
                  <ResourceRow key={sk.id} title={sk.name} onOpen={() => void openEditor(sk)}
                    badges={<>
                      {!group.scope && <ScopeBadge row={sk} meId={me?.id} />}
                      {sk.detached && <Label variant={BADGE.type}>edited</Label>}
                    </>}
                    sub={sk.description}
                  />
                ))}
              </ul>
            </li>
          );
        })}
      </CrudPanel>
      {transfer.dialog}
    </ReadOnlyContext>
  );
}

export default SkillsPanel;

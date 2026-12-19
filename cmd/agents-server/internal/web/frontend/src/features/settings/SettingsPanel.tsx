import { useState, useCallback, useEffect, type ChangeEvent, type ReactNode } from 'react';
import { Button, TextInput, Textarea, FormControl, Stack, PageHeader, Label, useConfirm } from '@primer/react';
import { LoadError } from '@/components/LoadError';
import { SecretInput } from '@/components/SecretInput';
import { ToggleRow } from '@/components/ToggleRow';
import { AppearanceSection } from '@/features/settings/AppearanceSection';
import { UnsavedForm } from '@/components/UnsavedForm';
import { useReadOnly } from '@/lib/access';
import { api } from '@/lib/api';
import { SECRET_MASK } from '@/lib/binding';
import { useApi } from '@/lib/hooks';
import { toast } from '@/lib/toast';
import { UNSEALED_TEXT, useServerInfo } from '@/features/settings/serverInfo';
import './settings.css';

// A stored row. `unknown` marks a key the server's registry no longer defines
// — listed so it can be deleted, since nothing else would ever show it.
interface Setting { key: string; value: string; unknown?: boolean }

// One entry of the server's settings registry (GET /setting-defs). The panel
// renders from this, so adding a global setting is a Go change alone.
interface SettingDef {
  key: string;
  kind: 'string' | 'text' | 'secret' | 'int' | 'bool';
  group: string;
  label: string;
  description?: string;
  placeholder?: string;
  default?: string;
  min?: number;
  max?: number;
}

const GROUP_TITLES: Record<string, string> = {
  im: 'Site-wide IM settings',
  prompt: 'Prompt',
  tracing: 'Tracing',
  logging: 'Logging',
  limits: 'Limits',
  storage: 'Attachment storage',
};

export function SettingsPanel({ imOnly }: { imOnly?: 'agents' | 'scheduled' } = {}) {
  const readOnly = useReadOnly();
  const confirm = useConfirm();
  const { data: defs, error: defsError, reload: retryDefs } = useApi<SettingDef[]>(() => api.settings.defs() as Promise<SettingDef[]>, [], 'settings:defs');
  const { data: settings, reload, error: settingsError } = useApi<Setting[]>(() => api.settings.list() as Promise<Setting[]>, [], 'settings');
  const [saving, setSaving] = useState<Record<string, boolean>>({});

  const getValue = useCallback((key: string): string => {
    return settings?.find(s => s.key === key)?.value ?? '';
  }, [settings]);

  const handleSave = async (key: string, value: string): Promise<boolean> => {
    if (key === 'im_pause_proactive' && value === 'true' && !await confirm({
      title: 'Pause scheduled Slack messages site-wide?',
      content: 'This requests a stop for active scheduled runs and their tasks, closes pending approvals and skips future runs. Unsent messages will not resume automatically. An in-flight post may still reach Slack. Members can still ask questions in Slack.',
      confirmButtonContent: 'Pause messages', confirmButtonType: 'danger',
    })) return false;
    setSaving(prev => ({ ...prev, [key]: true }));
    try {
      await api.settings.set(key, value);
      reload();
      return true;
    } catch (e) {
      // A rejected value now carries the server's reason ("… must be at most 32").
      toast.error((e as Error).message);
      return false;
    } finally {
      setSaving(prev => ({ ...prev, [key]: false }));
    }
  };

  // Confirms like every other delete (invariant 41).
  const handleDelete = async (key: string) => {
    if (!(await confirm({
      title: `Delete “${key}”?`,
      content: 'The stored value is removed. Nothing reads it, so nothing else changes.',
      confirmButtonContent: 'Delete',
      confirmButtonType: 'danger',
    }))) return;
    try {
      await api.settings.delete(key);
      reload();
    } catch (e) {
      toast.error((e as Error).message);
    }
  };

  const unknown = (settings || []).filter(s => s.unknown);
  // Group headers come from the def order the server serves, not a table here.
  const groups: { name: string; defs: SettingDef[] }[] = [];
  for (const def of defs || []) {
    if ((def.group === 'im') !== !!imOnly) continue;
    if (imOnly && (def.key === 'im_pause_proactive') !== (imOnly === 'scheduled')) continue;
    const last = groups[groups.length - 1];
    if (last && last.name === def.group) last.defs.push(def);
    else groups.push({ name: def.group, defs: [def] });
  }

  return (
    <Stack gap="spacious">
      {!imOnly && <>
        <PageHeader>
          <PageHeader.TitleArea>
            <PageHeader.Title>General</PageHeader.Title>
          </PageHeader.TitleArea>
          <PageHeader.Description>This browser&apos;s appearance, then settings that apply to all agents.</PageHeader.Description>
        </PageHeader>
        <AppearanceSection />
      </>}
      {defsError && <LoadError what="setting definitions" error={defsError} onRetry={retryDefs} />}
      {settingsError && <LoadError what="settings" error={settingsError} onRetry={reload} />}
      {/* A member sees the values and can change none: one fieldset over
          the rows disables every input and the Save each would show. */}
      <fieldset disabled={readOnly || !settings || !!settingsError} className="readonly-form settings-form">
      {groups.map(g => (
        <div key={g.name} className="form-group">
          {!imOnly && <PageHeader>
            <PageHeader.TitleArea>
              <PageHeader.Title as="h3">{GROUP_TITLES[g.name] || g.name}</PageHeader.Title>
            </PageHeader.TitleArea>
            {g.name === 'storage' && (
              <PageHeader.Description>Saved as one group — the fields below store together on Save, not one at a time.</PageHeader.Description>
            )}
          </PageHeader>}
          {g.name === 'storage' ? (
            <div className="settings-card">
              <StorageForm defs={g.defs} getValue={getValue} onSaved={reload} />
            </div>
          ) : (
            <Stack gap="spacious">
              {g.defs.map(def => (
                <SettingRow
                  key={def.key}
                  def={def}
                  value={getValue(def.key)}
                  saving={saving[def.key]}
                  onSave={v => handleSave(def.key, v)}
                />
              ))}
            </Stack>
          )}
        </div>
      ))}
      </fieldset>
      {!imOnly && unknown.length > 0 && <UnknownSection rows={unknown} onDelete={readOnly ? null : handleDelete} />}
      {!imOnly && <ServerSection />}
    </Stack>
  );
}

interface SettingRowProps {
  def: SettingDef;
  value: string;
  saving?: boolean;
  onSave: (value: string) => Promise<boolean>;
}

function SettingRow({ def, value, saving, onSave }: SettingRowProps) {
  const [draft, setDraft] = useState(value);
  const changed = draft !== value;
  useEffect(() => { setDraft(value); }, [value]);

  // A switch reads as applied on click, so a bool stores at once and reverts
  // on failure. The draft-and-Save step exists only for the typed kinds.
  if (def.kind === 'bool') {
    const store = (on: boolean) => {
      const v = String(on);
      setDraft(v);
      void onSave(v).then(ok => { if (!ok) setDraft(value); });
    };
    return <ToggleRow label={def.label} description={def.description} checked={boolOf(def, draft)} disabled={saving} onChange={store} />;
  }
  const caption = settingCaption(def);
  // The row stays mounted after its Save, so the draft against the stored
  // value is its dirty flag, not the edits since mount.
  return (
    <UnsavedForm dirty={changed}>
      <FormControl>
        <FormControl.Label>{def.label}</FormControl.Label>
        {caption && <FormControl.Caption>{caption}</FormControl.Caption>}
        <SettingInput def={def} draft={draft} setDraft={setDraft} />
        {changed && (
          <Button onClick={() => onSave(draft)} disabled={saving} variant="primary" size="small">
            {saving ? 'Saving…' : 'Save'}
          </Button>
        )}
      </FormControl>
    </UnsavedForm>
  );
}

// Unset reads as the registered default (Reader.Bool): the switch shows the
// default side until a value is stored.
const boolOf = (def: SettingDef, draft: string) => (draft || def.default) === 'true';

// The default goes in the caption, not a placeholder: it is what the server
// applies when the box is empty. A switch needs none; it shows the default side.
function settingCaption(def: SettingDef): string {
  return [def.description, def.default ? `Default: ${def.default}.` : null].filter(Boolean).join(' ');
}

function SettingInput({ def, draft, setDraft }: { def: SettingDef; draft: string; setDraft: (v: string) => void }) {
  switch (def.kind) {
    case 'text':
      // Grows with its content (to a cap) so a long prompt never becomes a
      // scroll trap inside the page.
      return (
        <Textarea
          value={draft}
          onChange={(e: ChangeEvent<HTMLTextAreaElement>) => setDraft(e.target.value)}
          rows={4}
          placeholder={def.placeholder}
          block
          className="textarea-grow"
          style={{ fontFamily: 'var(--fontStack-monospace)' }}
        />
      );
    case 'int':
      return (
        <TextInput
          type="number"
          value={draft}
          // A whole-number setting never goes negative and `min: 0` is omitted
          // from the JSON, so the floor is 0 unless a def raises it.
          min={def.min ?? 0}
          max={def.max}
          onChange={(e: ChangeEvent<HTMLInputElement>) => setDraft(e.target.value)}
          placeholder={def.placeholder || def.default}
          block
        />
      );
    case 'secret':
      return (
        <SecretInput
          value={draft}
          onChange={(e: ChangeEvent<HTMLInputElement>) => setDraft(e.target.value)}
          placeholder={`${SECRET_MASK} keeps the stored value`}
          block
        />
      );
    default:
      return (
        <TextInput
          value={draft}
          onChange={(e: ChangeEvent<HTMLInputElement>) => setDraft(e.target.value)}
          placeholder={def.placeholder}
          block
        />
      );
  }
}

// The storage-section keys mapped to the group endpoint's field names: the
// section saves as one FORM, never as per-key rows (invariant 58).
const STORAGE_FIELDS: Record<string, string> = {
  s3_endpoint: 'endpoint',
  s3_region: 'region',
  s3_bucket: 'bucket',
  s3_access_key_id: 'access_key_id',
  s3_secret_access_key: 'secret_access_key',
  s3_public_base_url: 'public_base_url',
  s3_path_style: 'path_style',
};

function StorageForm({ defs, getValue, onSaved }: { defs: SettingDef[]; getValue: (key: string) => string; onSaved: () => void }) {
  const confirm = useConfirm();
  const [draft, setDraft] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState<'save' | 'test' | 'clear' | null>(null);
  const stored = defs.map(d => getValue(d.key)).join('\u0000');
  useEffect(() => {
    const next: Record<string, string> = {};
    for (const d of defs) next[d.key] = getValue(d.key);
    setDraft(next);
    // Re-seed when the stored values change (initial load, save, clear).
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [stored]);

  // Dirty while the draft differs from what is stored (it re-seeds on save).
  const changed = defs.some(d => (draft[d.key] ?? getValue(d.key)) !== getValue(d.key));

  const body = (clear: boolean): Record<string, unknown> => {
    if (clear) return {};
    const out: Record<string, unknown> = {};
    for (const d of defs) {
      const field = STORAGE_FIELDS[d.key] ?? d.key;
      out[field] = d.kind === 'bool' ? boolOf(d, draft[d.key] ?? '') : (draft[d.key] ?? '').trim();
    }
    return out;
  };

  const run = async (kind: 'save' | 'test' | 'clear') => {
    setBusy(kind);
    try {
      if (kind === 'test') {
        await api.attachments.storageTest(body(false));
        toast.success('Bucket verified — upload, anonymous read and delete all passed');
      } else {
        await api.attachments.storageSave(body(kind === 'clear'));
        toast.success(kind === 'clear' ? 'Attachment storage cleared — image input is off' : 'Attachment storage saved');
        onSaved();
      }
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(null);
    }
  };

  // Clearing empties the whole section at once: confirmed like every other
  // destructive action (invariant 41).
  const clear = async () => {
    if (!(await confirm({
      title: 'Clear attachment storage?',
      content: 'The bucket settings and its access keys are removed, and image input turns off.',
      confirmButtonContent: 'Clear',
      confirmButtonType: 'danger',
    }))) return;
    await run('clear');
  };

  return (
    <UnsavedForm dirty={changed}>
    <Stack gap="spacious">
      {defs.map(def => def.kind === 'bool' ? (
        <ToggleRow key={def.key} label={def.label} description={def.description}
          checked={boolOf(def, draft[def.key] ?? '')} onChange={on => setDraft(prev => ({ ...prev, [def.key]: String(on) }))} />
      ) : (
        <FormControl key={def.key}>
          <FormControl.Label>{def.label}</FormControl.Label>
          {def.description && <FormControl.Caption>{def.description}</FormControl.Caption>}
          <SettingInput def={def} draft={draft[def.key] ?? ''} setDraft={v => setDraft(prev => ({ ...prev, [def.key]: v }))} />
        </FormControl>
      ))}
      <Stack direction="horizontal" gap="condensed" align="center">
        <Button variant="primary" size="small" onClick={() => run('save')} disabled={busy !== null}>
          {busy === 'save' ? 'Saving…' : 'Save'}
        </Button>
        <Button size="small" onClick={() => run('test')} disabled={busy !== null}>
          {busy === 'test' ? 'Testing…' : 'Test'}
        </Button>
        <Button variant="danger" size="small" onClick={clear} disabled={busy !== null}>
          {busy === 'clear' ? 'Clearing…' : 'Clear'}
        </Button>
        <span className="settings-card-note">Save writes every field above at once; Test probes the bucket without saving.</span>
      </Stack>
    </Stack>
    </UnsavedForm>
  );
}

// Rows the registry does not define (written before writes were validated, or
// left by a removed feature): shown, so a value nobody can see can still be cleared.
function UnknownSection({ rows, onDelete }: { rows: Setting[]; onDelete: ((key: string) => void) | null }) {
  return (
    <div className="form-group">
      <PageHeader>
        <PageHeader.TitleArea>
          <PageHeader.Title as="h3">Unrecognized</PageHeader.Title>
        </PageHeader.TitleArea>
        <PageHeader.Description>Stored keys this server does not define. Nothing reads them.</PageHeader.Description>
      </PageHeader>
      <div className="Box">
        {rows.map(r => (
          <div key={r.key} className="Box-row">
            <div className="resource-row-main">
              <div className="resource-row-head">
                <span className="resource-row-title">{r.key}</span>
                <Label variant="attention">unknown</Label>
              </div>
              <div className="resource-row-sub">{r.value}</div>
            </div>
            {onDelete && (
              <div className="resource-row-actions">
                <Button onClick={() => onDelete(r.key)} size="small" variant="danger">Delete</Button>
              </div>
            )}
          </div>
        ))}
      </div>
    </div>
  );
}

function ServerRow({ label, children, mono }: { label: string; children: ReactNode; mono?: boolean }) {
  return (
    <div className="Box-row">
      <div className="resource-row-main">
        <div className="resource-row-head">
          <span className="resource-row-title">{label}</span>
        </div>
        <div className="resource-row-sub" style={mono ? { fontFamily: 'var(--fontStack-monospace)' } : undefined}>{children}</div>
      </div>
    </div>
  );
}

// The facts in force at start-up. Not editable — but a rule you cannot see is
// one you can only meet as an unexplained refusal.
function ServerSection() {
  const { data: info } = useServerInfo();
  if (!info) return null;
  const sealed = info.credentials_sealed;
  return (
    <div className="form-group">
      <PageHeader>
        <PageHeader.TitleArea>
          <PageHeader.Title as="h3">Server</PageHeader.Title>
        </PageHeader.TitleArea>
        <PageHeader.Description>Set on the command line at start-up. Restart to change.</PageHeader.Description>
      </PageHeader>
      <div className="Box">
        <ServerRow label="Version" mono>{info.version}</ServerRow>
        <ServerRow label="Timezone" mono>{info.timezone || '—'}</ServerRow>
        <ServerRow label="Credentials at rest">
          {sealed === false
            ? <><Label variant="attention">unsealed</Label> {UNSEALED_TEXT.replace(/^Credentials at rest: unsealed — /, '')}</>
            : sealed
              ? <><Label variant="success">sealed</Label> Stored credentials are encrypted with the server&apos;s secret key.</>
              : '—'}
        </ServerRow>
      </div>
    </div>
  );
}

export default SettingsPanel;

import { useEffect, useState } from 'react';
import { Flash, Spinner } from '@primer/react';
import { FormDialog } from '@/components/FormDialog';
import type { ReactElement } from 'react';
import { api } from '@/lib/api';
import { toast } from '@/lib/toast';
import { EnvEditor, cleanEnv, envError } from '@/components/EnvEditor';
import type { EnvVar, Workspace, WorkspaceDetail } from '@/lib/binding';

/* The workspace's settings: the environment, loaded on open (a listing never
   carries one), masked both ways unless a value is rewritten. Saving a CHANGED
   environment replaces the container at the next run, so that save confirms first. */

interface WorkspaceEnvDialogProps {
  workspace: Workspace;
  sessionCount?: number;
  onClose: () => void;
}

/* The sandbox's settings, read-only: the image the container starts from and
   whether it has a network — the admin's to change, in Settings. */
interface SandboxSummary {
  image?: string;
  network?: string;
}

/* What the container is created with — the server's comparison for replacing it.
   Untouched rows compare equal because both sides still hold the mask. */
const containerEnv = (vars: EnvVar[]) =>
  JSON.stringify(cleanEnv(vars).map(v => [v.key, v.value]).sort((a, b) => a[0].localeCompare(b[0])));

export function WorkspaceEnvDialog({ workspace, sessionCount, onClose }: WorkspaceEnvDialogProps): ReactElement {
  const [vars, setVars] = useState<EnvVar[] | null>(null);
  const [sandbox, setSandbox] = useState<SandboxSummary | null>(null);
  const [revision, setRevision] = useState<string | undefined>(workspace.revision);
  const [loaded, setLoaded] = useState('');
  const [saving, setSaving] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let live = true;
    api.workspaces.get(workspace.id)
      .then(d => {
        if (!live) return;
        const env = ((d as WorkspaceDetail).env || []) as EnvVar[];
        setVars(env);
        setRevision((d as WorkspaceDetail).revision);
        setLoaded(containerEnv(env));
      })
      .catch((e: Error) => { if (live) setError(e.message || 'Could not load the environment'); });
    return () => { live = false; };
  }, [workspace.id]);

  useEffect(() => {
    let live = true;
    api.sandboxes.get(workspace.sandbox_id)
      .then(sb => {
        // A failure here costs a hint, not the dialog: the environment is
        // still editable without knowing the image.
        if (!live) return;
        setSandbox((sb as { config?: SandboxSummary }).config || {});
      })
      .catch(() => {});
    return () => { live = false; };
  }, [workspace.sandbox_id]);

  const changed = vars !== null && containerEnv(vars) !== loaded;
  const invalid = vars ? envError(vars) : null;

  const save = async () => {
    if (!vars || saving) return;
    setSaving(true);
    try {
      await api.workspaces.update(workspace.id, {
        name: workspace.name, sandbox_id: workspace.sandbox_id,
        env: cleanEnv(vars),
      }, { revision });
      toast.success(changed ? 'Saved — the container is recreated on the next run' : 'Saved');
      onClose();
    } catch (e) {
      // 409: someone else edited this workspace since it was loaded.
      toast.error((e as Error).message || 'Could not save the workspace');
      setSaving(false);
    }
  };

  if (confirming) {
    const used = sessionCount && sessionCount > 0
      ? ` This workspace is used by ${sessionCount} session${sessionCount === 1 ? '' : 's'}.`
      : '';
    return (
      <FormDialog title="Recreate the container?" width="xlarge" saving={saving}
        cancelLabel="Back" onClose={() => setConfirming(false)} onSave={save}>
        <p>
          The container for “{workspace.name}” is recreated at its <strong>next run</strong>.
        </p>
        <p className="env-editor-hint">
          Packages installed inside the container are lost; files under <code>/workspace</code> are not
          touched. Open terminals are closed; a run already in progress finishes on the container it
          started with.{used}
        </p>
      </FormDialog>
    );
  }

  return (
    <FormDialog title={`Environment — ${workspace.name}`} width="xlarge" saving={saving}
      saveDisabled={!vars || !!invalid} onClose={onClose} onSave={() => changed ? setConfirming(true) : void save()}>
      {error && <Flash variant="danger">{error}</Flash>}
      {!error && !vars && <Spinner size="small" />}
      {vars && (
        <>
          <EnvEditor vars={vars} onChange={setVars} disabled={saving} />
          {invalid && <Flash variant="danger">{invalid}</Flash>}
          {sandbox?.image && (
            <p className="env-editor-hint">
              Container image <code>{sandbox.image}</code>
              {sandbox.network ? '' : ' — this sandbox has no network, so nothing in the container can reach the internet'}
            </p>
          )}
        </>
      )}
    </FormDialog>
  );
}

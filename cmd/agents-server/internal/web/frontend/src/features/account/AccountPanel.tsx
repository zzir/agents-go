import { OverflowText } from '@/components/OverflowText';
import { useCallback, useMemo, useRef, useState, type FormEvent } from 'react';
import { ActionList, Button, Dialog, Flash, FormControl, Heading, IconButton, Label, PageHeader, Stack, TextInput, useConfirm } from '@primer/react';
import { Blankslate, type Column } from '@primer/react/experimental';
import { KeyIcon, XIcon } from '@primer/octicons-react';

import { AppearanceSection } from '@/features/settings/AppearanceSection';
import { InlineMeta } from '@/components/InlineMeta';
import { ToggleRow } from '@/components/ToggleRow';
import { UserAvatar, displayName } from '@/components/UserAvatar';
import { ListTable, RowMenu, actionsColumn } from '@/components/ListTable';
import { LoadError } from '@/components/LoadError';
import { api, authConfig, type ApiSchemas, type AuthConfig } from '@/lib/api';
import { useApi, useCopy } from '@/lib/hooks';
import { useMe } from '@/lib/me';
import { useDesktopNotifications } from '@/lib/useDesktopNotifications';
import { formatTime } from '@/lib/time';
import { parseOptionalPositive } from '@/lib/numericField';
import { toast } from '@/lib/toast';

type PatView = ApiSchemas['protocol.PatView'];
type PatRow = Omit<PatView, 'id'> & { id: string };

// Personal preferences belong to the browser. Only OAuth accounts have PATs.
export function AccountPanel() {
  const { data: cfg, error, reload } = useApi<AuthConfig>(authConfig, [], 'auth:config');
  const { me, error: meError } = useMe();
  const notifications = useDesktopNotifications();

  return (
    <Stack gap="spacious" className="settings-form">
      <Stack gap="normal">
        <PageHeader>
          <PageHeader.TitleArea>
            <PageHeader.Title>Preferences</PageHeader.Title>
          </PageHeader.TitleArea>
        </PageHeader>
        {error ? <LoadError what="account details" error={error} onRetry={reload} /> : null}
        {meError ? <Flash variant="danger">Failed to load who is signed in.</Flash> : null}
        {me ? (
          <div className="Box account-profile">
            <UserAvatar user={me} size={40} />
            <div className="account-profile-text">
              <span className="account-name">{displayName(me)}</span>
              <InlineMeta className="account-muted">{me.email}{cfg?.mode === 'token' && 'Token mode'}</InlineMeta>
            </div>
            <Label variant={me.role === 'admin' ? 'accent' : 'secondary'}>{me.role}</Label>
          </div>
        ) : null}
      </Stack>
      <Stack gap="normal">
        <Heading as="h3" variant="small">This browser</Heading>
        <div className="Box browser-preferences">
          <AppearanceSection />
          <ToggleRow label="Desktop notifications" checked={notifications.enabled}
            description={notifications.blocked || 'Notify me when a session fails or needs approval while this tab is in the background.'}
            disabled={!!notifications.blocked} onChange={notifications.setEnabled} />
        </div>
      </Stack>
      {cfg?.mode === 'oauth' && <PatSection />}
    </Stack>
  );
}

const listPats = async (): Promise<PatRow[]> => ((await api.auth.pats.list()) ?? []).map(p => ({ ...p, id: p.id || '' }));

// PatSection lists, mints and revokes personal access tokens. The minted
// plaintext is shown once, right here — it is not retrievable afterwards.
function PatSection() {
  const { data: pats, error, reload } = useApi<PatRow[]>(listPats, [], 'account:pats');
  const [minted, setMinted] = useState('');
  const [creating, setCreating] = useState(false);
  const confirm = useConfirm();
  const { copied, copy } = useCopy();

  const remove = useCallback(async (p: PatRow) => {
    if (!(await confirm({
      title: 'Revoke token?',
      content: `"${p.name}" stops working immediately. Anything using it will get 401s.`,
      confirmButtonContent: 'Revoke',
      confirmButtonType: 'danger',
    }))) return;
    try {
      await api.auth.pats.delete(p.id);
      reload();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : 'Failed to revoke the token.');
    }
  }, [confirm, reload]);

  const columns = useMemo<Column<PatRow>[]>(() => [
    { header: 'Name', id: 'name', rowHeader: true, width: 'growCollapse', minWidth: 160, renderCell: p => <OverflowText>{p.name}</OverflowText> },
    { header: 'Created', id: 'created', width: 'auto', minWidth: 120, renderCell: p => <span className="list-nowrap">{p.created_at ? formatTime(p.created_at) : ''}</span> },
    { header: 'Last used', id: 'used', width: 'auto', minWidth: 120, renderCell: p => <span className="list-nowrap">{p.last_used_at ? formatTime(p.last_used_at) : 'never'}</span> },
    { header: 'Expires', id: 'expires', width: 'auto', minWidth: 120, renderCell: p => <span className="list-nowrap">{p.expires_at ? formatTime(p.expires_at) : 'never'}</span> },
    actionsColumn<PatRow>(p => (
      <RowMenu label={`Actions for ${p.name}`}>
        <ActionList.Item variant="danger" onSelect={() => { void remove(p); }}>Revoke</ActionList.Item>
      </RowMenu>
    )),
  ], [remove]);

  return (
    <Stack gap="normal">
      <Stack gap="condensed">
        <Heading as="h3" variant="small" id="pat-title">Personal access tokens</Heading>
        <span className="account-muted">Tokens grant the same access as your session. Copy each token when you create it. You won’t see it again.</span>
      </Stack>
      {minted ? (
        <Flash variant="success">
          <Stack direction="horizontal" align="center" gap="condensed">
            <code className="account-secret">{minted}</code>
            <Button size="small" onClick={() => copy(minted)}>{copied ? 'Copied' : 'Copy'}</Button>
            <IconButton icon={XIcon} size="small" variant="invisible" aria-label="Dismiss" onClick={() => setMinted('')} />
          </Stack>
          <p className="account-muted" style={{ marginTop: 4, marginBottom: 0 }}>Save it now — it cannot be shown again.</p>
        </Flash>
      ) : null}
      <ListTable
        labelledBy="pat-title"
        rows={pats ?? []}
        columns={columns}
        compact={p => <InlineMeta>
          {p.last_used_at ? `Last used ${formatTime(p.last_used_at)}` : 'Never used'}
          {p.expires_at ? `Expires ${formatTime(p.expires_at)}` : 'Never expires'}
        </InlineMeta>}
        loading={pats === null}
        what="tokens"
        error={error}
        onRetry={reload}
        search={{ placeholder: 'Search tokens', match: (p, q) => (p.name || '').toLowerCase().includes(q) }}
        actions={<Button size="small" variant="primary" onClick={() => setCreating(true)}>New token</Button>}
        empty={(
          <Blankslate>
            <Blankslate.Visual><KeyIcon size={24} /></Blankslate.Visual>
            <Blankslate.Heading>No tokens yet</Blankslate.Heading>
          </Blankslate>
        )}
      />
      {creating && (
        <NewTokenDialog
          onClose={() => setCreating(false)}
          onMinted={token => { setMinted(token); setCreating(false); reload(); }}
        />
      )}
    </Stack>
  );
}

// NewTokenDialog collects a name and an optional lifetime; the plaintext goes
// back to the section, which is the one place it is ever shown.
function NewTokenDialog({ onClose, onMinted }: { onClose: () => void; onMinted: (token: string) => void }) {
  const [name, setName] = useState('');
  const [days, setDays] = useState('');
  const [daysError, setDaysError] = useState('');
  const [busy, setBusy] = useState(false);
  const nameRef = useRef<HTMLInputElement>(null);

  const create = useCallback(async () => {
    if (busy || !name.trim()) return;
    // Only an empty box mints a token that never expires (invariant 80).
    let expiresInDays: number;
    try {
      expiresInDays = parseOptionalPositive(days, 'Expires in days');
    } catch (e) {
      setDaysError(e instanceof Error ? e.message : 'Expires in days is not valid');
      return;
    }
    setBusy(true);
    try {
      const res = await api.auth.pats.create(name.trim(), expiresInDays);
      onMinted(res.token || '');
    } catch (e) {
      toast.error(e instanceof Error ? e.message : 'Failed to create the token.');
      setBusy(false);
    }
  }, [busy, name, days, onMinted]);

  return (
    <Dialog
      title="New personal access token"
      onClose={onClose}
      width="medium"
      initialFocusRef={nameRef}
      footerButtons={[
        { buttonType: 'default', content: 'Cancel', onClick: onClose },
        { buttonType: 'primary', content: 'Create token', disabled: busy || !name.trim(), onClick: () => { void create(); } },
      ]}
    >
      {/* A form, so Enter in a field submits like the footer button. */}
      <Stack as="form" gap="normal" onSubmit={(e: FormEvent) => { e.preventDefault(); void create(); }}>
        <FormControl required>
          <FormControl.Label>Name</FormControl.Label>
          <FormControl.Caption>What the token is for — it is how you will recognise it later.</FormControl.Caption>
          <TextInput ref={nameRef} block value={name} placeholder="ci-deploy" onChange={e => setName(e.target.value)} />
        </FormControl>
        <FormControl>
          <FormControl.Label>Expires in days</FormControl.Label>
          <FormControl.Caption>Leave empty for a token that never expires.</FormControl.Caption>
          <TextInput block value={days} type="text" inputMode="numeric" onChange={e => { setDays(e.target.value); setDaysError(''); }} />
          {daysError && <FormControl.Validation variant="error">{daysError}</FormControl.Validation>}
        </FormControl>
      </Stack>
    </Dialog>
  );
}

export default AccountPanel;

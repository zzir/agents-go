import { deletePrompt } from '@/lib/deletePrompt';
import './sessions.css';
import { memo, useState, useEffect, useImperativeHandle, useRef, type ComponentProps, type FormEvent, type Ref, type ReactElement, type RefObject } from 'react';
import { ActionList, Button, ActionMenu, Dialog, FormControl, IconButton, Spinner, TextInput, Tooltip, useConfirm } from '@primer/react';
import { AlertIcon, ClockIcon, CommentDiscussionIcon, XCircleFillIcon, KebabHorizontalIcon, PencilIcon, PinIcon, PinSlashIcon, PlusIcon, RepoForkedIcon, SearchIcon, TrashIcon, WorkflowIcon, XIcon } from '@primer/octicons-react';
import { IM_DELETE, IM_FORK, imSessionSource, slackPlace, type IMSessionSource } from '@/lib/im';
import { CompactEmpty } from '@/components/CompactEmpty';
import { Loading } from '@/components/Loading';
import { LoadError } from '@/components/LoadError';
import { api } from '@/lib/api';
import { invalidate, useApi, useDebouncedValue } from '@/lib/hooks';
import type { SessionStatus } from '@/lib/protocol';
import { filterSessionsByName } from '@/lib/sessionFilter';
import { SESSION_LISTS, SESSION_PAGE, hasMoreSessions, readSessionOrigin, saveSessionOrigin, sessionListKey, type SessionOrigin } from '@/lib/sessionPages';
import { toast } from '@/lib/toast';

interface Session {
  id: string;
  name: string;
  pinned: boolean;
  origin?: string;
  im_kind?: string;
  im_source?: IMSessionSource;
  // The status the server derived when the list was read; absent on a row a
  // mutation returned.
  status?: SessionStatus;
  created_at: string;
  updated_at: string;
}

interface SessionItemProps {
  s: Session;
  sourceHint?: string;
  activeId: string | null;
  sessionStatus?: SessionStatus;
  onSelect: (id: string | null) => void;
  onPin: (id: string, pinned: boolean) => void;
  onRename: (s: Session, anchor: RefObject<HTMLButtonElement | null>) => void;
  onFork: (id: string, anchor: HTMLButtonElement | null) => void;
  onDelete: (id: string, anchor: HTMLButtonElement | null) => void;
}

type Origin = Exclude<SessionOrigin, 'all'>;

export interface SessionListActions {
  openSearch: () => void;
  reveal: (origin: Origin) => void;
}

interface SessionRowsProps {
  userId?: string;
  activeId: string | null;
  onSelect: (id: string | null, reveal?: Origin) => void;
  onDelete?: (id: string) => void;
  // A rename landed: the app patches the open conversation's title.
  onRenamed?: (id: string, name: string) => void;
  // Each conversation's status as session.status last announced it; a row
  // not named here shows the status the list carried (invariant 3).
  statuses?: Record<string, SessionStatus>;
}

interface SessionListProps extends SessionRowsProps {
  ref?: Ref<SessionListActions>;
  collapseButton?: React.ReactNode;
  onNew: () => void;
  // Only the mobile drawer keeps Workflows next to New.
  onOpenHub?: () => void;
}

// LinkItem's polymorphic trigger puts both the button and its popover inside
// the li, alongside the kebab. Native buttons already handle Enter and Space.
function SessionButton({ ref, topic, source, status, onKeyPress: _onKeyPress, ...props }: ComponentProps<'button'> & { topic: string; source?: string; status: string }) {
  const trigger = useRef<HTMLButtonElement>(null);
  useImperativeHandle(ref, () => trigger.current!, []);
  const [clipped, setClipped] = useState(false);
  useEffect(() => {
    if (source || status || typeof ResizeObserver === 'undefined') return;
    const title = trigger.current?.querySelector('.session-title');
    if (!title) return;
    const observer = new ResizeObserver(() => setClipped(title.scrollWidth > title.clientWidth));
    observer.observe(title);
    return () => observer.disconnect();
  }, [topic, source, status]);

  const label = topic + status;
  const text = source ? label + '\n' + source : label;
  // An empty tooltip keeps the focused button mounted as the pane resizes.
  return (
    <Tooltip ref={trigger} className="session-source-tip" type={source ? 'description' : 'label'} direction="e" delay="medium"
      text={source || status || clipped ? text : ''} aria-label={source}>
      <button type="button" {...props} />
    </Tooltip>
  );
}

interface SessionRowProps extends Pick<SessionItemProps, 'sessionStatus' | 'onSelect' | 'sourceHint'> {
  id: string;
  name: string;
  source?: string;
  isActive: boolean;
  anchorRef: Ref<HTMLButtonElement>;
  menuOpen: boolean;
  setMenuOpen: (value: boolean) => void;
}

const activity = {
  running: { label: 'running', className: 'session-running', visual: <Spinner size="small" srText={null} /> },
  requires_action: { label: 'awaiting your approval', className: 'session-awaiting', visual: <AlertIcon /> },
  awaiting_requester: { label: 'waiting for the requester in Slack', className: 'session-requester', visual: <ClockIcon /> },
  failed: { label: 'failed', className: 'session-failed', visual: <XCircleFillIcon /> },
};

// Keep the focused title and its menu stable when other rows change.
const SessionRow = memo(function SessionRow({ id, name, source, sourceHint, isActive, sessionStatus, onSelect, anchorRef, menuOpen, setMenuOpen }: SessionRowProps) {
  const marker = sessionStatus && sessionStatus !== 'idle' ? activity[sessionStatus] : undefined;
  const status = marker ? ' — ' + marker.label : '';
  return (
    <ActionList.LinkItem as={SessionButton} topic={name} source={source} status={status}
      className="session-row" active={isActive} aria-current={isActive ? 'page' : undefined} onClick={() => onSelect(id)}>
      <span className="session-title">{name}</span>
      {sourceHint && <span className="session-source-hint" aria-hidden="true">{sourceHint}</span>}
      {marker && <>
        <span className={marker.className} aria-hidden="true">{marker.visual}</span>
        <span className="sr-only">{status}</span>
      </>}
      <ActionList.TrailingAction
        ref={anchorRef}
        className="session-kebab"
        icon={KebabHorizontalIcon}
        label={sourceHint ? `Actions for ${name} (${sourceHint})` : `Actions for ${name}`}
        aria-haspopup="menu"
        aria-expanded={menuOpen}
        onClick={() => setMenuOpen(!menuOpen)}
      />
    </ActionList.LinkItem>
  );
});

function SessionItem({ s, sourceHint, activeId, sessionStatus, onSelect, onPin, onRename, onFork, onDelete }: SessionItemProps): ReactElement {
  const [menuOpen, setMenuOpen] = useState(false);
  const anchorRef = useRef<HTMLButtonElement>(null);
  return (
    <>
      <SessionRow id={s.id} name={s.name} sourceHint={sourceHint} source={s.origin === 'im' && s.im_source ? imSessionSource(s.im_source) : undefined}
        isActive={s.id === activeId} sessionStatus={sessionStatus} onSelect={onSelect}
        anchorRef={anchorRef} menuOpen={menuOpen} setMenuOpen={setMenuOpen} />
      <ActionMenu open={menuOpen} onOpenChange={setMenuOpen} anchorRef={anchorRef as RefObject<HTMLElement>}>
        <ActionMenu.Overlay width="small" align="end">
          <ActionList className="session-actions-menu">
            {s.im_kind !== 'detached' && <>
              <ActionList.Item onSelect={() => onPin(s.id, !s.pinned)}>
                <ActionList.LeadingVisual>
                  {s.pinned ? <PinSlashIcon size={16} /> : <PinIcon size={16} />}
                </ActionList.LeadingVisual>
                {s.pinned ? 'Unpin' : 'Pin'}
              </ActionList.Item>
              <ActionList.Item onSelect={() => onRename(s, anchorRef)}>
                <ActionList.LeadingVisual><PencilIcon size={16} /></ActionList.LeadingVisual>
                Rename
              </ActionList.Item>
              <ActionList.Item onSelect={() => onFork(s.id, anchorRef.current)}>
                <ActionList.LeadingVisual><RepoForkedIcon size={16} /></ActionList.LeadingVisual>
                {s.origin === 'im' ? 'Fork privately' : 'Fork'}
              </ActionList.Item>
              <ActionList.Divider />
            </>}
            <ActionList.Item variant="danger" onSelect={() => onDelete(s.id, anchorRef.current)}>
              <ActionList.LeadingVisual><TrashIcon size={16} /></ActionList.LeadingVisual>
              Delete
            </ActionList.Item>
          </ActionList>
        </ActionMenu.Overlay>
      </ActionMenu>
    </>
  );
}

type RenameTarget = { session: Session; anchor: RefObject<HTMLButtonElement | null> };
function RenameDialog({ session, anchor, onClose, onRenamed }: RenameTarget & { onClose: () => void; onRenamed: (id: string, name: string) => void }) {
  const [name, setName] = useState(session.name);
  const [busy, setBusy] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);
  const trimmed = name.trim();
  const disabled = busy || !trimmed || trimmed === session.name;
  const save = async () => {
    if (disabled) return;
    setBusy(true);
    try {
      await api.sessions.update(session.id, trimmed);
      onRenamed(session.id, trimmed);
    } catch (e) {
      toast.error((e as Error).message || 'Could not rename session');
      setBusy(false);
    }
  };
  return (
    <Dialog
      className="mobile-actions"
      title="Rename session"
      onClose={() => { if (!busy) onClose(); }}
      width="large"
      initialFocusRef={inputRef}
      returnFocusRef={anchor}
      footerButtons={[
        { buttonType: 'default', content: 'Cancel', disabled: busy, onClick: onClose },
        { buttonType: 'primary', content: busy ? 'Saving…' : 'Save', disabled, onClick: () => { void save(); } },
      ]}
    >
      <form onSubmit={(e: FormEvent) => { e.preventDefault(); void save(); }}>
        <FormControl required>
          <FormControl.Label>Name</FormControl.Label>
          <TextInput ref={inputRef} block disabled={busy} value={name} onChange={e => setName(e.target.value)} />
        </FormControl>
      </form>
    </Dialog>
  );
}

const originLabels = { all: 'All', chat: 'Chat', im: 'IM' };

export function SessionList({ ref, onNew, onOpenHub, collapseButton, ...rows }: SessionListProps): ReactElement {
  const [origin, setOrigin] = useState(() => readSessionOrigin(rows.userId));
  const chooseOrigin = (value: SessionOrigin) => {
    setOrigin(value);
    saveSessionOrigin(rows.userId, value);
  };
  const [query, setQuery] = useState('');
  const debounced = useDebouncedValue(query.trim(), 250);
  const q = query.trim() ? debounced : '';
  const [searchOpen, setSearchOpen] = useState(false);
  const searchRef = useRef<HTMLInputElement>(null);
  const clearSearch = () => { setQuery(''); searchRef.current?.focus(); };
  const searchButton = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (searchOpen) searchRef.current?.focus();
  }, [searchOpen]);
  const closeSearch = () => {
    setQuery('');
    setSearchOpen(false);
  };

  useImperativeHandle(ref, () => ({
    openSearch() {
      setSearchOpen(true);
      searchRef.current?.focus();
    },
    reveal(value) {
      closeSearch();
      if (origin !== 'all' && origin !== value) chooseOrigin(value);
    },
  }));

  return (
    <>
      <div className="sidebar-actions mobile-actions">
        {collapseButton}
        <ActionMenu>
          <ActionMenu.Button className="sidebar-origin" variant="invisible" aria-label={originLabels[origin] + ' sessions'}>
            {originLabels[origin]}<span className="sidebar-origin-suffix"> sessions</span>
          </ActionMenu.Button>
          <ActionMenu.Overlay align="start">
            <ActionList className="session-actions-menu" selectionVariant="single">
              {(['all', 'chat', 'im'] as const).map(value => (
                <ActionList.Item key={value} selected={origin === value} onSelect={() => chooseOrigin(value)}>
                  {originLabels[value]} sessions
                </ActionList.Item>
              ))}
            </ActionList>
          </ActionMenu.Overlay>
        </ActionMenu>
        <IconButton ref={searchButton} icon={SearchIcon} variant="invisible" aria-label="Search"
          aria-expanded={searchOpen} onClick={() => searchOpen ? closeSearch() : setSearchOpen(true)} />
        {onOpenHub && <IconButton icon={WorkflowIcon} variant="invisible" aria-label="Workflows" onClick={onOpenHub} />}
        <IconButton icon={PlusIcon} variant="invisible" aria-label="New" onClick={onNew} />
      </div>
      {searchOpen && (
        <div className="sidebar-search mobile-actions">
          <TextInput
            ref={searchRef}
            block
            leadingVisual={SearchIcon}
            placeholder={`Search ${origin === 'im' ? 'IM' : origin} sessions…`}
            aria-label="Search sessions"
            value={query}
            onChange={e => setQuery(e.target.value)}
            onKeyDown={e => {
              if (e.key !== 'Escape' || e.nativeEvent.isComposing) return;
              e.preventDefault();
              e.stopPropagation();
              closeSearch();
              searchButton.current?.focus();
            }}
            trailingAction={query ? <TextInput.Action icon={XIcon} aria-label="Clear search"
              onClick={clearSearch} /> : undefined}
          />
        </div>
      )}
      <SessionRows key={origin + ':' + q} {...rows} origin={origin} query={query.trim()} q={q} clearSearch={clearSearch} />
    </>
  );
}

// A new scope or settled search starts at page one without showing the previous results.
function SessionRows({ userId, activeId, onSelect, onDelete: onDeleteNotify, onRenamed: onRenamedNotify, statuses, origin, query, q, clearSearch }:
  SessionRowsProps & { origin: SessionOrigin; query: string; q: string; clearSearch: () => void }): ReactElement {
  const confirmDialog = useConfirm();
  // How much of the list is shown: a page, then one more per scroll to the
  // end. A longer prefix, not a next page, so a refresh keeps it whole.
  const [limit, setLimit] = useState(SESSION_PAGE);
  const { data: sessions, loading, error, reload, mutateData } = useApi(
    () => api.sessions.list({ limit, q: q || undefined, origin }) as Promise<Session[]>,
    [limit, q, origin], sessionListKey(limit, q, origin, userId));
  const filtering = query !== q;
  const hasMore = !filtering && !!sessions && hasMoreSessions(sessions, limit);
  const showMore = () => { if (hasMore && !loading) setLimit(l => l + SESSION_PAGE); };
  // The end of the list asks for more as it scrolls into view.
  const moreRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = moreRef.current;
    if (!el || !hasMore || typeof IntersectionObserver === 'undefined') return;
    const io = new IntersectionObserver(entries => { if (entries.some(e => e.isIntersecting)) showMore(); });
    io.observe(el);
    return () => io.disconnect();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hasMore, loading, limit]);

  const [renaming, setRenaming] = useState<RenameTarget | null>(null);

  // The heaviest delete in the app — the conversation goes with its messages,
  // traces and tasks — so it confirms like every other one (invariant 41).
  const handleDelete = async (id: string, anchor: HTMLButtonElement | null) => {
    const row = sessions?.find(s => s.id === id);
    const name = row?.name || id.slice(0, 8);
    const ok = await confirmDialog(deletePrompt('Delete session?', name,
      row?.im_kind === 'thread' ? IM_DELETE : 'This permanently deletes the session, messages, traces and tasks. This cannot be undone.'));
    // The selected menu item has unmounted by the time the dialog closes.
    if (!ok) {
      anchor?.focus({ preventScroll: true });
      return;
    }
    try {
      await api.sessions.delete(id);
    } catch (e) {
      toast.error((e as Error).message || 'Could not delete session');
      return;
    }
    mutateData(prev => (prev ? prev.filter(s => s.id !== id) : prev));
    if (onDeleteNotify) onDeleteNotify(id);
    if (activeId === id) onSelect(null);
    invalidate(SESSION_LISTS);
  };

  const handleFork = async (id: string, anchor: HTMLButtonElement | null) => {
    const row = sessions?.find(s => s.id === id);
    if (!row || row.im_kind === 'detached') return;
    if (row.origin === 'im' && !await confirmDialog({ ...IM_FORK, className: 'mobile-actions', width: 'large' })) {
      anchor?.focus({ preventScroll: true });
      return;
    }
    try {
      const forked = await api.sessions.fork(id) as Session;
      onSelect(forked.id, 'chat');
      invalidate(SESSION_LISTS);
    } catch (e) {
      toast.error((e as Error).message || 'Could not fork session');
    }
  };

  const handlePin = async (id: string, pinned: boolean) => {
    try {
      await api.sessions.pin(id, pinned);
    } catch (e) {
      toast.error((e as Error).message || 'Could not update pin');
      return;
    }
    mutateData(prev => (prev ? prev.map(s => (s.id === id ? { ...s, pinned } : s)) : prev));
    invalidate(SESSION_LISTS);
  };

  // The server does not announce a rename over the socket: the list and the
  // open conversation's title are patched here, then reconciled.
  const handleRenamed = (id: string, name: string) => {
    setRenaming(null);
    mutateData(prev => (prev ? prev.map(s => (s.id === id ? { ...s, name } : s)) : prev));
    if (onRenamedNotify) onRenamedNotify(id, name);
    invalidate(SESSION_LISTS);
  };

  // Narrow by title and source while typing. The server also matches the first message.
  const visible = filtering ? filterSessionsByName(sessions || [], query) : sessions || [];
  const pinned = visible.filter(s => s.pinned);
  const recents = visible.filter(s => !s.pinned);
  const names = new Map<string, number>();
  for (const { name } of visible) names.set(name, (names.get(name) ?? 0) + 1);
  const pending = filtering || loading;
  const emptyText = query ? 'No matching sessions' : origin === 'im' ? 'No IM sessions yet' : 'No sessions yet';

  const renderItem = (s: Session) => {
    const status = statuses?.[s.id] ?? s.status;
    const source = s.origin === 'im' && (names.get(s.name) ?? 0) > 1 ? s.im_source : undefined;
    return (
      <SessionItem
        key={s.id}
        s={s}
        sourceHint={source && (slackPlace({ name: source.place, dm: source.dm }) || source.agent || 'Slack')}
        activeId={activeId}
        sessionStatus={status}
        onSelect={onSelect}
        onPin={handlePin}
        onRename={(session, anchor) => setRenaming({ session, anchor })}
        onFork={handleFork}
        onDelete={handleDelete}
      />
    );
  };

  return (
    <>
      <div className="sidebar-scroll">
        {error && <LoadError what="sessions" error={error} onRetry={() => reload()} />}
        {!error && !visible.length && (pending
          ? query ? <div className="compact-empty" role="status">Searching…</div> : <Loading kind="list" />
          : <CompactEmpty title={emptyText} icon={query ? SearchIcon : CommentDiscussionIcon}>
              {query ? <Button size="small" onClick={clearSearch}>Clear search</Button>
                : origin === 'im' ? 'Conversations from IM will appear here.' : 'Choose New to start a conversation.'}
            </CompactEmpty>)}
        {visible.length > 0 && (
          <ActionList>
            {pinned.length > 0 && (
              <ActionList.Group>
                {/* Primer requires an explicit heading level on list-role
                    ActionLists; omitting `as` throws and unmounts the app. */}
                <ActionList.GroupHeading as="h3">Pinned</ActionList.GroupHeading>
                {pinned.map(renderItem)}
              </ActionList.Group>
            )}
            {pinned.length > 0 && recents.length > 0 && (
              <ActionList.Group>
                <ActionList.GroupHeading as="h3">Recents</ActionList.GroupHeading>
                {recents.map(renderItem)}
              </ActionList.Group>
            )}
            {!pinned.length && recents.map(renderItem)}
          </ActionList>
        )}
        {hasMore && (
          <div ref={moreRef} className="sidebar-more">
            <button type="button" className="sidebar-more-button" onClick={showMore} disabled={loading}>
              {loading ? 'Loading…' : 'Show more'}
            </button>
          </div>
        )}
      </div>
      {renaming && <RenameDialog {...renaming} onClose={() => setRenaming(null)} onRenamed={handleRenamed} />}
    </>
  );
}

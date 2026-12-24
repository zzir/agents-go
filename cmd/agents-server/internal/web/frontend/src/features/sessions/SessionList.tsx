import './sessions.css';
import { memo, useState, useEffect, useImperativeHandle, useRef, type ComponentProps, type FormEvent, type Ref, type ReactElement, type RefObject } from 'react';
import { ActionList, ActionMenu, Dialog, FormControl, IconButton, TextInput, Tooltip, useConfirm } from '@primer/react';
import { KebabHorizontalIcon, PencilIcon, PinIcon, PinSlashIcon, PlusIcon, RepoForkedIcon, SearchIcon, TrashIcon, WorkflowIcon, XIcon } from '@primer/octicons-react';
import { IM_DELETE, IM_FORK, imSessionSource, type IMSessionSource } from '@/lib/im';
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
  activeId: string | null;
  isRunning: boolean;
  isAwaiting: boolean;
  onSelect: (id: string | null) => void;
  onPin: (id: string, pinned: boolean) => void;
  onRename: (s: Session) => void;
  onFork: (id: string) => void;
  onDelete: (id: string) => void;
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
  onNew: () => void;
  // Only the mobile drawer keeps Workflows next to New.
  onOpenHub?: () => void;
}

// LinkItem's polymorphic trigger puts both the button and its popover inside
// the li, alongside the kebab. Native buttons already handle Enter and Space.
function IMSessionButton({ ref, topic, source, onKeyPress: _onKeyPress, ...props }: ComponentProps<'button'> & { topic: string; source: string }) {
  // Tooltip reads its trigger via .current; LinkItem supplies a callback ref.
  const trigger = useRef<HTMLButtonElement>(null);
  useImperativeHandle(ref, () => trigger.current!, []);
  return (
    <Tooltip ref={trigger} className="session-source-tip" type="description" direction="e" delay="medium"
      text={topic + '\n' + source} aria-label={source}>
      <button type="button" {...props} />
    </Tooltip>
  );
}

interface SessionRowProps extends Pick<SessionItemProps, 'isRunning' | 'isAwaiting' | 'onSelect'> {
  id: string;
  name: string;
  source?: string;
  isActive: boolean;
  anchorRef: Ref<HTMLButtonElement>;
  menuOpen: boolean;
  setMenuOpen: (value: boolean) => void;
}

// LinkItem recreates its trigger on render. Don't disturb the focused title
// when other rows change, and keep the menu outside this subtree altogether.
const SessionRow = memo(function SessionRow({ id, name, source, isActive, isRunning, isAwaiting, onSelect, anchorRef, menuOpen, setMenuOpen }: SessionRowProps) {
  const active = isActive || isRunning || isAwaiting;
  const select = () => onSelect(id);
  const title = (
    <>
      {/* Awaiting approval (red) takes precedence over running (orange): a
          paused run is still "running" live, but the red bar is the signal that
          needs the user's attention, so the markers are mutually exclusive. */}
      {isAwaiting && <span className="session-awaiting" hidden />}
      {isRunning && !isAwaiting && <span className="session-running" hidden />}
      {isActive && <span className="session-selected" hidden />}
      {name}
      {/* The bars are color alone; the words reach a screen reader here. */}
      {isAwaiting && <span className="sr-only"> — awaiting your approval</span>}
      {isRunning && !isAwaiting && <span className="sr-only"> — running</span>}
    </>
  );
  // TrailingAction is a sibling of the title button inside the li.
  const actions = (
    <ActionList.TrailingAction
      ref={anchorRef}
      className="session-kebab"
      icon={KebabHorizontalIcon}
      label={`Actions for ${name}`}
      aria-haspopup="menu"
      aria-expanded={menuOpen}
      onClick={() => setMenuOpen(!menuOpen)}
    />
  );
  return source
    ? <ActionList.LinkItem as={IMSessionButton} topic={name} source={source} className="session-row" active={active} onClick={select}>{title}{actions}</ActionList.LinkItem>
    : <ActionList.Item className="session-row" active={active} onSelect={select}>{title}{actions}</ActionList.Item>;
});

function SessionItem({ s, activeId, isRunning, isAwaiting, onSelect, onPin, onRename, onFork, onDelete }: SessionItemProps): ReactElement {
  const [menuOpen, setMenuOpen] = useState(false);
  const anchorRef = useRef<HTMLButtonElement>(null);
  return (
    <>
      <SessionRow id={s.id} name={s.name} source={s.origin === 'im' && s.im_source ? imSessionSource(s.im_source) : undefined}
        isActive={s.id === activeId} isRunning={isRunning} isAwaiting={isAwaiting} onSelect={onSelect}
        anchorRef={anchorRef} menuOpen={menuOpen} setMenuOpen={setMenuOpen} />
      <ActionMenu open={menuOpen} onOpenChange={setMenuOpen} anchorRef={anchorRef as RefObject<HTMLElement>}>
        <ActionMenu.Overlay>
          <ActionList>
            {s.im_kind !== 'detached' && <>
              <ActionList.Item onSelect={() => onPin(s.id, !s.pinned)}>
                <ActionList.LeadingVisual>
                  {s.pinned ? <PinSlashIcon size={16} /> : <PinIcon size={16} />}
                </ActionList.LeadingVisual>
                {s.pinned ? 'Unpin' : 'Pin'}
              </ActionList.Item>
              <ActionList.Item onSelect={() => onRename(s)}>
                <ActionList.LeadingVisual><PencilIcon size={16} /></ActionList.LeadingVisual>
                Rename
              </ActionList.Item>
              <ActionList.Item onSelect={() => onFork(s.id)}>
                <ActionList.LeadingVisual><RepoForkedIcon size={16} /></ActionList.LeadingVisual>
                {s.origin === 'im' ? 'Fork privately' : 'Fork'}
              </ActionList.Item>
              <ActionList.Divider />
            </>}
            <ActionList.Item variant="danger" onSelect={() => onDelete(s.id)}>
              <ActionList.LeadingVisual><TrashIcon size={16} /></ActionList.LeadingVisual>
              Delete
            </ActionList.Item>
          </ActionList>
        </ActionMenu.Overlay>
      </ActionMenu>
    </>
  );
}

// RenameDialog takes the new name; Enter saves like the footer button.
function RenameDialog({ session, onClose, onRenamed }: { session: Session; onClose: () => void; onRenamed: (id: string, name: string) => void }) {
  const [name, setName] = useState(session.name);
  const [busy, setBusy] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);
  const trimmed = name.trim();
  const save = async () => {
    if (busy || !trimmed) return;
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
      title="Rename session"
      onClose={onClose}
      width="medium"
      initialFocusRef={inputRef}
      footerButtons={[
        { buttonType: 'default', content: 'Cancel', onClick: onClose },
        { buttonType: 'primary', content: busy ? 'Saving…' : 'Save', disabled: busy || !trimmed || trimmed === session.name, onClick: () => { void save(); } },
      ]}
    >
      <form onSubmit={(e: FormEvent) => { e.preventDefault(); void save(); }}>
        <FormControl required>
          <FormControl.Label>Name</FormControl.Label>
          <TextInput ref={inputRef} block value={name} onChange={e => setName(e.target.value)} />
        </FormControl>
      </form>
    </Dialog>
  );
}

const originLabels = { all: 'All sessions', chat: 'Chat sessions', im: 'IM sessions' };

export function SessionList({ ref, onNew, onOpenHub, ...rows }: SessionListProps): ReactElement {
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
      <div className="sidebar-actions">
        <ActionMenu>
          <ActionMenu.Button className="sidebar-origin" variant="invisible">{originLabels[origin]}</ActionMenu.Button>
          <ActionMenu.Overlay align="start">
            <ActionList selectionVariant="single">
              {(['all', 'chat', 'im'] as const).map(value => (
                <ActionList.Item key={value} selected={origin === value} onSelect={() => chooseOrigin(value)}>
                  {originLabels[value]}
                </ActionList.Item>
              ))}
            </ActionList>
          </ActionMenu.Overlay>
        </ActionMenu>
        <IconButton ref={searchButton} icon={SearchIcon} variant="invisible" aria-label="Search"
          aria-expanded={searchOpen} onClick={() => searchOpen ? closeSearch() : setSearchOpen(true)} />
        {onOpenHub && <IconButton className="workflow-entry" icon={WorkflowIcon} variant="invisible" aria-label="Workflows" onClick={onOpenHub} />}
        <IconButton icon={PlusIcon} variant="invisible" aria-label="New" onClick={onNew} />
      </div>
      {searchOpen && (
        <div className="sidebar-search">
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
              onClick={() => { setQuery(''); searchRef.current?.focus(); }} /> : undefined}
          />
        </div>
      )}
      <SessionRows key={origin + ':' + q} {...rows} origin={origin} query={query.trim()} q={q} />
    </>
  );
}

// A new scope or settled search starts at page one without showing the previous results.
function SessionRows({ userId, activeId, onSelect, onDelete: onDeleteNotify, onRenamed: onRenamedNotify, statuses, origin, query, q }:
  SessionRowsProps & { origin: SessionOrigin; query: string; q: string }): ReactElement {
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

  const [renaming, setRenaming] = useState<Session | null>(null);

  // The heaviest delete in the app — the conversation goes with its messages,
  // traces and tasks — so it confirms like every other one (invariant 41).
  const handleDelete = async (id: string) => {
    const row = sessions?.find(s => s.id === id);
    const name = row?.name || id.slice(0, 8);
    const ok = await confirmDialog({
      title: `Delete “${name}”?`,
      content: row?.im_kind === 'thread' ? IM_DELETE : 'The session is removed with its messages, traces and tasks. This cannot be undone.',
      confirmButtonContent: 'Delete',
      confirmButtonType: 'danger',
    });
    if (!ok) return;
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

  const handleFork = async (id: string) => {
    const row = sessions?.find(s => s.id === id);
    if (!row || row.im_kind === 'detached') return;
    if (row.origin === 'im' && !await confirmDialog(IM_FORK)) return;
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
  const pending = filtering || loading;
  const emptyText = query ? 'No matching sessions' : origin === 'im' ? 'No IM sessions yet' : 'No sessions yet';

  const renderItem = (s: Session) => {
    const status = statuses?.[s.id] ?? s.status;
    return (
      <SessionItem
        key={s.id}
        s={s}
        activeId={activeId}
        isRunning={status === 'running'}
        isAwaiting={status === 'requires_action'}
        onSelect={onSelect}
        onPin={handlePin}
        onRename={setRenaming}
        onFork={handleFork}
        onDelete={handleDelete}
      />
    );
  };

  return (
    <>
      <div className="sidebar-scroll">
        {error && <LoadError what="sessions" error={error} onRetry={() => reload()} />}
        {!error && !visible.length && (
          <div className="blankslate" role="status">
            {pending ? (query ? 'Searching…' : 'Loading sessions…') : emptyText}
          </div>
        )}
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
      {renaming && <RenameDialog session={renaming} onClose={() => setRenaming(null)} onRenamed={handleRenamed} />}
    </>
  );
}

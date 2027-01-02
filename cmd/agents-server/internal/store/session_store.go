package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/agents/session"
)

// SessionStore persists sessions; a delete cascades to everything keyed by the session.
type SessionStore struct {
	db *bun.DB
}

// NewSessionStore returns a SessionStore backed by db.
func NewSessionStore(db *bun.DB) *SessionStore {
	return &SessionStore{db: db}
}

// Ref addresses the session's entries: its id and the generation owning them.
func (s *Session) Ref() session.Ref { return session.Ref{ID: s.ID, Gen: s.Gen} }

// IsIM also covers a session whose account was removed.
func (s *Session) IsIM() bool { return s.Origin == "im" }

// Detached reports an IM transcript that cannot be resumed.
func (s *Session) Detached() bool { return s.IsIM() && s.IMKind == "detached" }

// CheckAutomationTarget applies to ordinary triggers and manual workflows.
// Slack schedules and tool calls use their own launch rules.
func (s *Session) CheckAutomationTarget() error {
	if s.IsIM() {
		return errors.New("ordinary triggers and manual workflows cannot target Slack sessions")
	}
	if s.Hidden {
		return errors.New("select a conversation outside a background task")
	}
	return nil
}

// OpenEntries returns the entry store of the session currently answering to id.
func (s *SessionStore) OpenEntries(ctx context.Context, id string) (*EntryStore, error) {
	ref, err := RefFor(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	return NewEntryStoreFor(s.db, ref), nil
}

// Create inserts sess, stamping its timestamps; an owner is required.
func (s *SessionStore) Create(ctx context.Context, sess *Session) error {
	if sess.OwnerID == "" {
		return errors.New("creating session: no owner")
	}
	if sess.Gen == "" {
		// Assigned here so no creating path can forget it.
		gen, err := session.NewGeneration()
		if err != nil {
			return err
		}
		sess.Gen = gen
	}
	now := time.Now().UTC()
	sess.CreatedAt = now
	sess.UpdatedAt = now
	if err := writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		_, err := tx.NewInsert().Model(sess).Exec(ctx)
		return err
	}); err != nil {
		return fmt.Errorf("creating session: %w", err)
	}
	return nil
}

// EveryOwner is the owner argument that lists every owner's rows — the
// admin's explicit ask; an empty owner lists nothing.
const EveryOwner = "*"

var errListNoOwner = errors.New("listing without an owner")

// List returns one owner's chat sessions, most recently CHANGED first (spec
// §2.5e2). Hidden task-transcript sessions are excluded; EveryOwner lists
// every owner's.
func (s *SessionStore) List(ctx context.Context, ownerID string) ([]Session, error) {
	if ownerID == "" {
		return nil, errListNoOwner
	}
	var sessions []Session
	q := s.db.NewSelect().Model(&sessions).Where("hidden = ?", false)
	if ownerID != EveryOwner {
		q = q.Where("owner_id = ?", ownerID)
	} else {
		q = q.Where("origin <> 'im'").Where("NOT EXISTS (SELECT 1 FROM management_sessions AS ms WHERE ms.session_id=s.id)")
	}
	if err := q.OrderExpr("updated_at DESC").Scan(ctx); err != nil {
		return nil, fmt.Errorf("listing sessions: %w", err)
	}
	return sessions, nil
}

// SessionPage selects one page of a listing: Limit unpinned sessions (0 = all)
// before the one Before names ("" = the newest), matching Query on the name
// or the first user message, plus IM sources in workbench listings. Pinned
// sessions come whole with the first page.
type SessionPage struct {
	// IDs restricts a listing before pagination. Nil leaves it unrestricted.
	IDs []string
	// Within limits model access before applying search and pagination.
	Within *Session
	// Origin selects "chat" or "im". Empty and "all" include both.
	Origin string
	Limit  int
	Before string
	Query  string
	// Workbench-only projection. Model searches stay inside Within.
	IMHeads func(context.Context, string, []string) ([]IMSessionHead, error)
}

// ListPage returns one owner's chat sessions newest first by (updated_at, id):
// on the first page every pinned session, then the unpinned ones Limit at a
// time. A Before that names no listable session of the owner is ErrNotFound.
func (s *SessionStore) ListPage(ctx context.Context, ownerID string, page SessionPage) ([]Session, error) {
	if ownerID == "" {
		return nil, errListNoOwner
	}
	visible := func() *bun.SelectQuery {
		q := s.db.NewSelect().Where("s.hidden = ?", false)
		if ownerID != EveryOwner {
			q = q.Where("s.owner_id = ?", ownerID)
		} else {
			q = q.Where("s.origin <> 'im'")
		}
		if page.IDs != nil {
			q = q.Where("s.id IN (?)", bun.List(page.IDs))
		}
		if ownerID == EveryOwner || page.Within != nil {
			q = q.Where("NOT EXISTS (SELECT 1 FROM management_sessions AS ms WHERE ms.session_id=s.id)")
		}
		if src := page.Within; src != nil {
			if src.IsIM() {
				q = q.Where("s.origin='im' AND s.im_kind IN ('derived','thread') AND s.im_account_id=? AND s.im_place_id=?", src.IMAccountID, src.IMPlaceID)
			} else {
				q = q.Where("s.origin<>'im'")
			}
		}
		switch page.Origin {
		case "chat":
			q = q.Where("s.origin <> 'im'")
		case "im":
			q = q.Where("s.origin = 'im'")
		}
		return q
	}
	var cursor *Session
	if page.Before != "" {
		cursor = new(Session)
		if err := visible().Model(cursor).Where("s.id = ?", page.Before).Scan(ctx); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("session cursor %s: %w", page.Before, ErrNotFound)
			}
			return nil, fmt.Errorf("resolving session cursor: %w", err)
		}
	}

	var out []Session
	list := func(pinned bool, limit int) error {
		after := cursor
		for {
			var batch []Session
			q := visible().Model(&batch).Where("s.pinned = ?", pinned).OrderExpr("s.updated_at DESC, s.id DESC")
			if after != nil {
				q = q.Where("(s.updated_at, s.id) < (?, ?)", after.UpdatedAt, after.ID)
			}
			if page.Query != "" {
				q = q.Limit(historyPage)
			} else if limit > 0 {
				q = q.Limit(int64(limit))
			}
			if err := q.Scan(ctx); err != nil {
				return fmt.Errorf("listing sessions: %w", err)
			}
			if page.Query == "" || len(batch) == 0 {
				out = append(out, batch...)
				return nil
			}
			after = &batch[len(batch)-1]
			matches, err := s.searchSessions(ctx, ownerID, page, batch)
			if err != nil {
				return err
			}
			// History was searched after the first visibility check.
			if ownerID == EveryOwner || page.Within != nil {
				var protected []string
				ids := make([]string, 0, len(batch))
				for _, row := range batch {
					ids = append(ids, row.ID)
				}
				if err := s.db.NewSelect().Model((*managementSession)(nil)).Column("session_id").Where("session_id IN (?)", bun.List(ids)).Scan(ctx, &protected); err != nil {
					return err
				}
				for _, id := range protected {
					delete(matches, id)
				}
			}
			for _, row := range batch {
				if matches[row.ID] {
					out = append(out, row)
					if limit > 0 {
						limit--
						if limit == 0 {
							return nil
						}
					}
				}
			}
			if len(batch) < historyPage {
				return nil
			}
		}
	}
	if cursor == nil {
		if err := list(true, 0); err != nil {
			return nil, err
		}
	}
	if err := list(false, page.Limit); err != nil {
		return nil, err
	}
	return out, nil
}

// Get returns the session with the given id, or an ErrNotFound-wrapping error
// when it doesn't exist.
func (s *SessionStore) Get(ctx context.Context, id string) (*Session, error) {
	return getByID[Session](ctx, s.db, "session", id)
}

// DefaultSessionName is the name a session is created with until it is named
// by the person or the title generator.
const DefaultSessionName = "New Session"

// AutoNameMax is how long a name the workbench makes for a session may be,
// in runes, including any ellipsis (invariant 78).
const AutoNameMax = 40

// ClipName shortens a machine-made session name to AutoNameMax runes.
func ClipName(s string) string { return ClipRunes(s, AutoNameMax) }

// ClipRunes cuts s to n runes, the last one an ellipsis when it was cut.
func ClipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

// NameIfDefault sets the name only while the session still carries the
// default one, the same generation and the same owner.
func (s *SessionStore) NameIfDefault(ctx context.Context, sess *Session, name string) (bool, error) {
	res, err := s.db.NewUpdate().Model((*Session)(nil)).
		Set("name = ?", name).Set("edit_version=edit_version+1").Where("delete_claim=''").
		Where("id = ? AND gen = ? AND owner_id = ?", sess.ID, sess.Gen, sess.OwnerID).
		Where("name = ?", DefaultSessionName).Where("origin <> 'im'").
		Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("naming session %s: %w", sess.ID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("naming session %s: %w", sess.ID, err)
	}
	return n > 0, nil
}

// UpdateFields applies a partial update to the session (non-nil fields only).
// Name and pin are metadata: updated_at, which orders the listing, stays
// (invariant 76). ErrNotFound-wrapping error when absent.
func (s *SessionStore) UpdateFields(ctx context.Context, id string, name *string, pinned *bool) error {
	_, err := s.Patch(ctx, id, name, pinned)
	return err
}

// Patch writes metadata and reads its new revision under the same row lock.
func (s *SessionStore) Patch(ctx context.Context, id string, name *string, pinned *bool) (*Session, error) {
	var saved Session
	err := writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		if err := lockRow(ctx, tx, &saved, "id=?", id); err != nil {
			return err
		}
		if err := reviewSession(ctx, &saved); err != nil {
			return err
		}
		q := tx.NewUpdate().Model((*Session)(nil)).Set("edit_version=edit_version+1").Where("id=?", id).Where("origin <> 'im' OR im_kind IN ('thread','derived')")
		if name != nil {
			q = q.Set("name=?", *name)
		}
		if pinned != nil {
			q = q.Set("pinned=?", *pinned)
		}
		res, err := q.Exec(ctx)
		if err != nil {
			return err
		}
		if err := requireRows(res); err != nil {
			return err
		}
		if name != nil && saved.IsIM() {
			_, err := tx.ExecContext(ctx, `INSERT INTO im_session_titles (session_id, session_gen, account_id, manual)
 SELECT id, gen, im_account_id, TRUE FROM sessions WHERE id=? AND origin='im'
 ON CONFLICT (session_id, session_gen) DO UPDATE SET manual=TRUE`, id)
			if err != nil {
				return err
			}
		}
		return tx.NewSelect().Model(&saved).Where("id=?", id).Scan(ctx)
	})
	return &saved, err
}

// BindAgentIfEmpty records which agent config a session ran with, unless it
// is already bound: the first binding stands. A bound or absent session is
// not an error, and updated_at is left alone.
func (s *SessionStore) BindAgentIfEmpty(ctx context.Context, id, agentConfigID string) error {
	if agentConfigID == "" {
		return nil
	}
	if _, err := s.db.NewUpdate().Model((*Session)(nil)).
		Set("agent_config_id = ?", agentConfigID).Set("edit_version=edit_version+1").Where("delete_claim=''").
		Where("id = ?", id).
		Where("agent_config_id IS NULL").Where("origin <> 'im'").
		Exec(ctx); err != nil {
		return fmt.Errorf("binding session %s to agent config %s: %w", id, agentConfigID, err)
	}
	return nil
}

// BindWorkspaceIfEmpty permanently binds workspace_id to the session unless it is
// already bound (decisions §5.28), reporting whether THIS call bound it, under
// a share lock on the workspace row: a deleted workspace binds nothing. An
// empty workspaceID binds nothing; a missing session is (false, nil).
func (s *SessionStore) BindWorkspaceIfEmpty(ctx context.Context, id, workspaceID string) (bound bool, err error) {
	if workspaceID == "" {
		return false, nil
	}
	err = writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		var session Session
		if err := lockRow(ctx, tx, &session, "id=?", id); err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil
			}
			return err
		}
		if session.WorkspaceID != "" || session.IsIM() {
			return nil
		}
		if err := checkAutomation(ctx, tx, id); err != nil {
			return err
		}
		var workspace Workspace
		if err := shareRow(ctx, tx, &workspace, "id = ?", workspaceID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil
			}
			return err
		}
		if workspace.OwnerID != session.OwnerID {
			return ErrNotFound
		}
		res, err := tx.NewUpdate().Model((*Session)(nil)).
			Set("workspace_id = ?", workspaceID).Set("edit_version=edit_version+1").Where("delete_claim=''").
			Where("id = ?", id).
			Where("workspace_id IS NULL").Where("origin <> 'im'").
			Exec(ctx)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		bound = n > 0
		if err == nil && bound {
			return cancelSessionOrders(ctx, tx, id)
		}
		return err
	})
	if err != nil {
		return false, fmt.Errorf("binding session %s to workspace %s: %w", id, workspaceID, err)
	}
	return bound, nil
}

// CountWorkspaceRefs reports how many sessions bind workspaceID — the unit the
// SandboxManager caches an instance per. An empty id counts the unbound (NULL).
func (s *SessionStore) CountWorkspaceRefs(ctx context.Context, workspaceID string) (int, error) {
	q := s.db.NewSelect().Model((*Session)(nil))
	if workspaceID == "" {
		// PostgreSQL refuses "" as a uuid; SQLite would merely match nothing.
		q = q.Where("workspace_id IS NULL")
	} else {
		q = q.Where("workspace_id = ?", workspaceID)
	}
	n, err := countRows(ctx, q)
	if err != nil {
		return 0, fmt.Errorf("counting sessions bound to workspace %s: %w", workspaceID, err)
	}
	return n, nil
}

// Delete removes the session with everything keyed by it and cascades through
// its tasks' hidden child sessions over LIVE edges only (liveParent /
// liveChild), in one transaction. The root's absence is ErrNotFound; a child's is not.
func (s *SessionStore) Delete(ctx context.Context, id string) error {
	return writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		if err := reviewRoot(ctx, tx, id); err != nil {
			return err
		}
		tree, err := sessionTree(ctx, tx, id)
		if err != nil {
			return err
		}
		for _, cur := range tree {
			if err := deleteSessionRows(ctx, tx, cur, cur == id); err != nil {
				return err
			}
		}
		return nil
	})
}

// SetOwner reassigns the session and every hidden session serving it
// (recursively) to ownerID. ErrNotFound when the root is absent.
func (s *SessionStore) SetOwner(ctx context.Context, id, ownerID string) error {
	return writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		if err := reviewRoot(ctx, tx, id); err != nil {
			return err
		}
		tree, err := sessionTree(ctx, tx, id)
		if err != nil {
			return err
		}
		for _, sid := range tree {
			var member Session
			if err := lockRow(ctx, tx, &member, "id=?", sid); err != nil {
				return err
			}
			if member.DeleteClaim != "" || member.IsIM() {
				return ErrRevisionConflict
			}
			if member.WorkspaceID != "" {
				var ws Workspace
				if err := shareRow(ctx, tx, &ws, "id=?", member.WorkspaceID); err != nil {
					return linkError(err)
				}
				if ws.OwnerID != ownerID {
					return ErrRevisionConflict
				}
			}
			if Protected(ctx, tx, sid) {
				return ErrPrivateContext
			}
			if member.OwnerID != ownerID {
				if err := suspendTransferredTriggers(ctx, tx, sid); err != nil {
					return err
				}
			}
		}
		res, err := tx.NewUpdate().Model((*Session)(nil)).
			Set("edit_version=edit_version+1").Set("owner_id = ?", ownerID).Where("origin <> 'im'").
			Where("id IN (?)", bun.List(tree)).
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("reassigning session %s: %w", id, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		for _, model := range []any{(*SessionNoteProposal)(nil), (*noteProgress)(nil)} {
			if _, err := tx.NewDelete().Model(model).Where("session_id IN (?) AND owner_id<>?", bun.List(tree), ownerID).Exec(ctx); err != nil {
				return err
			}
		}
		_, err = tx.NewDelete().Model((*SessionOrder)(nil)).
			Where("(parent_id=? OR session_id=?) AND owner_id<>?", id, id, ownerID).Exec(ctx)
		return err
	})
}

// Tree lists id and every hidden session serving it, parents before children
// — what a delete cascades over and a transfer moves. A missing root is a
// tree of one.
func (s *SessionStore) Tree(ctx context.Context, id string) ([]string, error) {
	return sessionTree(ctx, s.db, id)
}

// sessionTree lists id and every hidden session serving it, parents before
// children, following the live task edges only.
func sessionTree(ctx context.Context, db bun.IDB, id string) ([]string, error) {
	tree := []string{id}
	visited := map[string]bool{id: true}
	for i := 0; i < len(tree); i++ {
		var childIDs []string
		if err := db.NewSelect().Model((*Task)(nil)).
			Column("child_session_id").
			Where("parent_session_id = ?", tree[i]).
			Where(liveParent).Where(liveChild).
			Scan(ctx, &childIDs); err != nil {
			return nil, fmt.Errorf("listing task sessions for %s: %w", tree[i], err)
		}
		for _, c := range childIDs {
			if !visited[c] {
				visited[c] = true
				tree = append(tree, c)
			}
		}
	}
	return tree, nil
}

// deleteSessionRows removes one session of the tree: its row, everything keyed
// by its id, the task rows naming it as PARENT or CHILD, its triggers;
// attachments only it referenced are unbound for the reaper. mustExist makes a
// missing row ErrNotFound.
func deleteSessionRows(ctx context.Context, tx bun.Tx, id string, mustExist bool) error {
	// The session row's lock first, the order every entry write takes
	// (EntryStore.lockSessionIn).
	var sess Session
	if err := lockRow(ctx, tx, &sess, "id = ?", id); err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("deleting session %s: %w", id, err)
	}
	if sess.DeleteClaim != "" && sess.DeleteClaim != ctx.Value(deleteClaimKey{}) {
		return ErrRevisionConflict
	}
	if sess.Hidden {
		if err := rotateSessionAncestors(ctx, tx, id, false); err != nil {
			return err
		}
	}
	if sess.IsIM() {
		if err := deleteIMSession(ctx, tx, id); err != nil {
			return err
		}
	}
	if err := cancelSessionOrders(ctx, tx, id); err != nil {
		return err
	}
	attachmentIDs, err := attachmentRefsOf(ctx, tx, id)
	if err != nil {
		return err
	}
	if err := rotateTriggerParents(ctx, tx, id); err != nil {
		return err
	}
	// Match TriggerStore.UpdateSettings when a trigger is being moved away.
	for _, model := range []any{
		(*SessionSummary)(nil), (*SessionNoteProposal)(nil), (*noteProgress)(nil), (*entryRow)(nil), (*appendPointRow)(nil), (*TraceEvent)(nil), (*TraceBlob)(nil),
		(*PendingApproval)(nil), (*ContextProfile)(nil), (*Trigger)(nil), (*Wakeup)(nil),
		(*managementRead)(nil), (*managementSession)(nil),
	} {
		if _, err := tx.NewDelete().Model(model).
			Where("session_id = ?", id).
			Exec(ctx); err != nil {
			return fmt.Errorf("deleting session %s data: %w", id, err)
		}
	}
	if err := unbindUnreferenced(ctx, tx, attachmentIDs); err != nil {
		return err
	}
	if _, err := tx.NewDelete().Model((*Task)(nil)).
		Where("parent_session_id = ?", id).
		WhereOr("child_session_id = ?", id).
		Exec(ctx); err != nil {
		return fmt.Errorf("deleting tasks of session %s: %w", id, err)
	}
	if err := deleteMemoriesOf(ctx, tx, MemoryScopeSession, id); err != nil {
		return err
	}
	res, err := tx.NewDelete().Model((*Session)(nil)).Where("id = ?", id).Exec(ctx)
	if err == nil && mustExist {
		err = requireRows(res)
	}
	if err != nil {
		return fmt.Errorf("deleting session %s: %w", id, err)
	}
	return nil
}

// attachmentRefsOf lists the attachment ids the session's entries reference,
// read before the cascade takes the rows.
func attachmentRefsOf(ctx context.Context, tx bun.Tx, sessionID string) ([]string, error) {
	var raws []string
	if err := tx.NewSelect().Model((*entryRow)(nil)).Column("entry").
		Where("session_id = ?", sessionID).
		Where("entry LIKE ?", "%"+AttachmentScheme+"%").
		Scan(ctx, &raws); err != nil {
		return nil, fmt.Errorf("listing the attachments of session %s: %w", sessionID, err)
	}
	seen := map[string]bool{}
	var ids []string
	for _, raw := range raws {
		var e session.Entry
		if json.Unmarshal([]byte(raw), &e) != nil {
			continue
		}
		for _, id := range entryAttachmentIDs(e.Item) {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	return ids, nil
}

// unbindUnreferenced hands the attachments no remaining entry references to
// the reaper (bound = false); one another session's entry still shows stays bound.
func unbindUnreferenced(ctx context.Context, tx bun.Tx, ids []string) error {
	for _, id := range ids {
		if _, err := tx.NewUpdate().Model((*Attachment)(nil)).
			Set("bound = ?", false).
			Where("id = ?", id).
			Where("NOT EXISTS (SELECT 1 FROM entries AS e WHERE e.entry LIKE ?)", "%"+AttachmentSentinelURL(id)+"%").
			Exec(ctx); err != nil {
			return fmt.Errorf("unbinding attachment %s: %w", id, err)
		}
	}
	return nil
}

// DeleteOrphanHidden removes the hidden sessions no task names as its child
// over a live edge, created before cutoff — invariant 72. The cutoff spares
// a spawn between writing its session and its task row. Returns the count.
func (s *SessionStore) DeleteOrphanHidden(ctx context.Context, cutoff time.Time) (int, error) {
	const orphan = `NOT EXISTS (SELECT 1 FROM tasks AS t WHERE t.child_session_id = s.id AND t.child_session_gen = s.gen)`
	var ids []string
	if err := s.db.NewSelect().Model((*Session)(nil)).Column("id").
		Where("s.hidden = ?", true).Where("s.origin <> 'im'").Where("s.created_at < ?", cutoff).Where(orphan).
		Scan(ctx, &ids); err != nil {
		return 0, fmt.Errorf("listing orphan hidden sessions: %w", err)
	}
	return s.collect(ctx, ids, func(ctx context.Context, tx bun.Tx, id string) (bool, error) {
		return tx.NewSelect().Model((*Session)(nil)).
			Where("s.id = ?", id).Where("s.hidden = ?", true).Where("s.origin <> 'im'").Where("s.created_at < ?", cutoff).Where(orphan).
			Exists(ctx)
	})
}

// DeleteTaskSessionsBefore removes the hidden child sessions of tasks
// terminal since before cutoff (subtree included, as Delete does) and their
// task rows. Returns the count of sessions removed.
func (s *SessionStore) DeleteTaskSessionsBefore(ctx context.Context, cutoff time.Time) (int, error) {
	done := func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where(liveChild).Where("t.status IN "+taskTerminalSet).Where("t.updated_at < ?", cutoff)
	}
	var ids []string
	if err := done(s.db.NewSelect().Model((*Task)(nil)).Column("child_session_id")).
		Scan(ctx, &ids); err != nil {
		return 0, fmt.Errorf("listing the sessions of finished tasks: %w", err)
	}
	return s.collect(ctx, ids, func(ctx context.Context, tx bun.Tx, id string) (bool, error) {
		// Locked after the session (the cascade's order): a retry claimed
		// meanwhile keeps the row.
		q := done(tx.NewSelect().Model((*Task)(nil)).Column("id").Where("t.child_session_id = ?", id))
		err := rowLock(q, "UPDATE").Scan(ctx, new(string))
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	})
}

// collect deletes each session's tree in its own transaction, re-checking
// the row under its lock; one that no longer qualifies is skipped.
func (s *SessionStore) collect(ctx context.Context, ids []string, still func(ctx context.Context, tx bun.Tx, id string) (bool, error)) (int, error) {
	n := 0
	for _, id := range ids {
		err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			var sess Session
			if err := lockRow(ctx, tx, &sess, "id = ?", id); err != nil {
				return err
			}
			ok, err := still(ctx, tx, id)
			if err != nil {
				return err
			}
			if !ok {
				return ErrNotFound
			}
			if err := reviewRoot(ctx, tx, id); err != nil {
				return err
			}
			tree, err := sessionTree(ctx, tx, id)
			if err != nil {
				return err
			}
			for _, cur := range tree {
				if err := deleteSessionRows(ctx, tx, cur, false); err != nil {
					return err
				}
			}
			return nil
		})
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return n, fmt.Errorf("collecting session %s: %w", id, err)
		}
		n++
	}
	return n, nil
}

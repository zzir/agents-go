package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"

	"github.com/zzir/agents-go/agents/session"
)

// MessagePage is a window of the transcript in append order. A reset
// replaces the previous window and both cursors.
type MessagePage struct {
	Entries []EntryView `json:"entries"`
	Before  string      `json:"before,omitempty"`
	After   string      `json:"after"`
	Reset   bool        `json:"reset,omitempty"`
}

// These entries can change earlier messages, even outside the visible window.
const projectionChanges = "kind IN ('leaf', 'update', 'compaction')"

// MessagePage keeps the gated generation, append point, boundaries and bodies
// in one snapshot. SQLite already gives a read transaction a stable snapshot.
func (s *SessionStore) MessagePage(ctx context.Context, sess *Session, before, after string, limit int) (MessagePage, error) {
	var page MessagePage
	var opts sql.TxOptions
	if s.db.Dialect().Name() == dialect.PG {
		opts.Isolation, opts.ReadOnly = sql.LevelRepeatableRead, true
	}
	err := s.db.RunInTx(ctx, &opts, func(ctx context.Context, tx bun.Tx) error {
		es := NewEntryStoreFor(s.db, sess.Ref())
		var err error
		page, err = es.messagePage(ctx, tx, before, after, limit)
		return err
	})
	return page, err
}

func (s *EntryStore) messagePage(ctx context.Context, tx bun.Tx, before, after string, limit int) (MessagePage, error) {
	at, err := s.appendPointIn(ctx, tx)
	if err != nil {
		return MessagePage{}, err
	}
	page := MessagePage{Entries: []EntryView{}, After: "empty"}
	cursor := cmp.Or(before, after)
	if at.LastSeq == 0 {
		page.Reset = cursor != "" && after != "empty"
		return page, nil
	}
	var anchor entryRow
	if cursor != "" && after != "empty" {
		// A move's tip is in its payload. Ordinary cursors fetch no body.
		err := s.scoped(tx.NewSelect().Model(&anchor)).
			Column("seq", "entry_id", "parent_id", "kind").
			ColumnExpr("CASE WHEN kind='leaf' THEN entry ELSE '' END AS entry").
			Where("id = ?", cursor).Scan(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			page.Reset = true
		} else if err != nil {
			return MessagePage{}, err
		}
	}
	if after != "" && !page.Reset {
		if anchor.Seq == at.LastSeq {
			page.After = after
			return page, nil
		}
		var added []entryRow
		if err := s.scoped(tx.NewSelect().Model(&added)).Where("seq > ?", anchor.Seq).
			OrderExpr("seq ASC").Limit(int64(limit) + 1).Scan(ctx); err != nil {
			return MessagePage{}, err
		}
		if len(added) > 0 && len(added) <= limit && linearMessages(added, tipOfRows([]entryRow{anchor}), at.Leaf) {
			views := projectMessages(ctx, tx, added, nil)
			changed, err := s.retargetsUpdate(ctx, tx, views)
			if err != nil {
				return MessagePage{}, err
			}
			if !changed {
				page.Entries = views
				page.After = added[len(added)-1].ID
				return page, nil
			}
		}
		page.Reset = true
	}

	// Only branch moves and compaction require the whole transcript.
	var changes []string
	if err := s.scoped(tx.NewSelect().Model((*entryRow)(nil))).Column("kind").
		Where(projectionChanges).Distinct().Scan(ctx, &changes); err != nil {
		return MessagePage{}, err
	}
	var rows []entryRow
	var lower, upper int64
	q := s.scoped(tx.NewSelect().Model(&rows))
	updated := slices.Contains(changes, string(session.EntryKindUpdate))
	if slices.Contains(changes, string(session.EntryKindLeaf)) || slices.Contains(changes, string(session.EntryKindCompaction)) {
		page.Reset = cursor != ""
		updated = false
	} else {
		if before != "" && !page.Reset {
			upper = anchor.Seq
			q = q.Where("seq < ?", upper)
		}
		if updated {
			q = q.Where("kind <> 'update'")
		}
		lower, err = messageBoundary(ctx, q, limit)
		if err != nil {
			return MessagePage{}, err
		}
		if lower > 0 {
			q = q.Where("seq > ?", lower)
		}
	}
	if err := q.OrderExpr("seq ASC").Scan(ctx); err != nil {
		return MessagePage{}, err
	}
	if len(rows) > 0 {
		if lower > 0 {
			page.Before = rows[0].ID
		}
		page.After = rows[len(rows)-1].ID
	}
	var superseded map[string]bool
	if updated {
		var updates []entryRow
		if err := s.messageUpdates(tx).Scan(ctx, &updates); err != nil {
			return MessagePage{}, err
		}
		// ORDER BY seq makes SQLite walk the transcript instead of the partial index.
		slices.SortFunc(updates, func(a, b entryRow) int { return cmp.Compare(a.Seq, b.Seq) })
		if upper == 0 {
			// A trailing amendment advances the cursor without adding a message.
			if last := updates[len(updates)-1]; last.Seq == at.LastSeq {
				page.After = last.ID
			}
		} else {
			superseded, err = s.newerCalls(ctx, tx, upper, rows, updates)
			if err != nil {
				return MessagePage{}, err
			}
		}
		// Preserve amendment order and parent links. LeafOf uses the last
		// visible entry, even when an amendment belongs to a newer page.
		rows = slices.Concat(updates, rows)
	}
	page.Entries = projectMessages(ctx, tx, rows, superseded)
	return page, nil
}

func (s *EntryStore) messageUpdates(db bun.IDB) *bun.SelectQuery {
	return s.scoped(db.NewSelect().Model((*entryRow)(nil))).
		Column("id", "seq", "entry_id", "parent_id", "entry").
		Where(projectionChanges).Where("kind = 'update'")
}

// A reused call ID moves an amendment to the last call in the transcript.
// Only inspect newer displays if this window contains an amended call.
func (s *EntryStore) newerCalls(ctx context.Context, tx bun.Tx, upper int64, rows, updates []entryRow) (map[string]bool, error) {
	targets := make(map[string]bool)
	for i := range updates {
		if u, ok := decodeUpdate(updates[i].Entry); ok && u.TargetCallID != "" {
			targets[u.TargetCallID] = true
		}
	}
	if len(targets) == 0 {
		return nil, nil
	}
	var ids []string
	for i := range rows {
		var e session.Entry
		if json.Unmarshal([]byte(rows[i].Entry), &e) == nil && e.Display != nil && e.Display.Kind == session.DisplayToolCall && targets[e.Display.CallID] {
			ids = append(ids, e.Display.CallID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	display := "entry -> 'display'"
	if tx.Dialect().Name() == dialect.PG {
		display = "(entry::json) -> 'display'"
	}
	var matches []string
	if err := s.scoped(tx.NewSelect().Model((*entryRow)(nil))).
		ColumnExpr(display+" ->> 'call_id'").Distinct().Where("seq >= ?", upper).
		Where("kind <> 'update'").Where(display+" ->> 'kind' = ?", session.DisplayToolCall).
		Where(display+" ->> 'call_id' IN (?)", bun.List(ids)).Scan(ctx, &matches); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(matches))
	for _, id := range matches {
		seen[id] = true
	}
	return seen, nil
}

// A page may grow past the limit to include the whole run at its older edge.
func messageBoundary(ctx context.Context, q *bun.SelectQuery, limit int) (int64, error) {
	var edge []entryRow
	if err := q.Clone().Column("seq", "run_id").OrderExpr("seq DESC").Offset(int64(limit)-1).Limit(2).Scan(ctx, &edge); err != nil {
		return 0, err
	}
	if len(edge) < 2 {
		return 0, nil
	}
	if edge[0].RunID == "" || edge[0].RunID != edge[1].RunID {
		return edge[1].Seq, nil
	}
	var previous int64
	err := q.Clone().ColumnExpr("COALESCE(MAX(seq),0)").
		Where("seq < ?", edge[1].Seq).Where("run_id IS NULL OR run_id <> ?", edge[0].RunID).Scan(ctx, &previous)
	return previous, err
}

func linearMessages(rows []entryRow, parent, leaf string) bool {
	for i := range rows {
		row := &rows[i]
		if row.ParentID != parent || row.Kind == string(session.EntryKindLeaf) || row.Kind == string(session.EntryKindUpdate) || row.Kind == string(session.EntryKindCompaction) {
			return false
		}
		parent = row.EntryID
	}
	return parent == leaf
}

func decodeUpdate(body string) (session.UpdatePayload, bool) {
	var e session.Entry
	if json.Unmarshal([]byte(body), &e) != nil {
		return session.UpdatePayload{}, false
	}
	u, err := e.UpdatePayload()
	return u, err == nil
}

// An update can precede its target. A repeated call ID also moves the
// display amendment to the newest call, which invalidates a cached turn.
func (s *EntryStore) retargetsUpdate(ctx context.Context, tx bun.Tx, views []EntryView) (bool, error) {
	var updates []string
	if err := s.scoped(tx.NewSelect().Model((*entryRow)(nil))).Column("entry").
		Where(projectionChanges).Where("kind = ?", string(session.EntryKindUpdate)).Scan(ctx, &updates); err != nil {
		return false, err
	}
	for _, body := range updates {
		u, ok := decodeUpdate(body)
		if !ok {
			continue
		}
		if slices.ContainsFunc(views, func(v EntryView) bool {
			return v.EntryID == u.TargetID || u.TargetCallID != "" && v.Display != nil && v.Display.Kind == session.DisplayToolCall && v.Display.CallID == u.TargetCallID
		}) {
			return true, nil
		}
	}
	return false, nil
}

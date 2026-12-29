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
			views := projectMessages(ctx, tx, added)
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

	// A fork switcher, a hidden approval or a folded update can depend on
	// any earlier row. Reuse the complete projection for these transcripts.
	needsFullHistory, err := s.scoped(tx.NewSelect().Model((*entryRow)(nil))).Where(projectionChanges).Exists(ctx)
	if err != nil {
		return MessagePage{}, err
	}
	var rows []entryRow
	var lower int64
	q := s.scoped(tx.NewSelect().Model(&rows))
	if needsFullHistory {
		page.Reset = cursor != ""
	} else {
		if before != "" && !page.Reset {
			q = q.Where("seq < ?", anchor.Seq)
		}
		lower, err = s.messageBoundary(ctx, tx, q, limit)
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
		page.Entries = projectMessages(ctx, tx, rows)
	}
	return page, nil
}

// A page may grow past the limit to include the whole run at its older edge.
func (s *EntryStore) messageBoundary(ctx context.Context, tx bun.Tx, q *bun.SelectQuery, limit int) (int64, error) {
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
	err := s.scoped(tx.NewSelect().Model((*entryRow)(nil))).ColumnExpr("COALESCE(MAX(seq),0)").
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

// An update can precede its target. A repeated call ID also moves the
// display amendment to the newest call, which invalidates a cached turn.
func (s *EntryStore) retargetsUpdate(ctx context.Context, tx bun.Tx, views []EntryView) (bool, error) {
	var updates []string
	if err := s.scoped(tx.NewSelect().Model((*entryRow)(nil))).Column("entry").
		Where(projectionChanges).Where("kind = ?", string(session.EntryKindUpdate)).Scan(ctx, &updates); err != nil {
		return false, err
	}
	for _, body := range updates {
		var e session.Entry
		if json.Unmarshal([]byte(body), &e) != nil {
			continue
		}
		u, err := e.UpdatePayload()
		if err != nil {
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

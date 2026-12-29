package store

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/zzir/agents-go/agents/session"
)

var _ session.HistorySearcher = (*EntryStore)(nil)

// historyPage is how many candidate bodies one read fetches.
const historyPage = 64

// SearchHistory reads the active branch including compacted entries. Fetch
// candidate bodies newest first until the SDK matcher fills a page.
func (s *EntryStore) SearchHistory(ctx context.Context, q session.HistoryQuery) ([]session.Entry, bool, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = session.DefaultHistoryLimit
	}
	rows, on, err := s.branchRows(ctx, "id", "kind", "seq")
	if err != nil {
		return nil, false, fmt.Errorf("history search: resolving the active branch: %w", err)
	}
	if q.Before != "" && !on[q.Before] {
		return nil, false, nil
	}
	keep, err := s.rowsContaining(ctx, q.Query)
	if err != nil {
		return nil, false, err
	}
	var ids []string
	var beforeSeq int64
	for i := range rows {
		r := &rows[i]
		if r.EntryID == q.Before {
			beforeSeq = r.Seq
			break
		}
		if r.Kind == string(session.EntryKindItem) && on[r.EntryID] && (keep == nil || keep[r.ID]) {
			ids = append(ids, r.ID)
		}
	}
	var calls map[string]string
	if q.ToolName != "" && len(ids) > 0 {
		if calls, err = s.callToolNames(ctx, on, beforeSeq); err != nil {
			return nil, false, err
		}
	}

	var hits []session.Entry
	slices.Reverse(ids)
	for page := range slices.Chunk(ids, historyPage) {
		bodies, err := s.entryBodies(ctx, page)
		if err != nil {
			return nil, false, err
		}
		for _, id := range page {
			e, ok := bodies[id]
			if !ok || !session.MatchesHistory(e, q, calls) {
				continue
			}
			if len(hits) == limit {
				return hits, true, nil
			}
			hits = append(hits, e)
		}
	}
	return hits, false, nil
}

// rowsContaining returns candidate row IDs, or nil when filtering needs decoded items.
func (s *EntryStore) rowsContaining(ctx context.Context, query string) (map[string]bool, error) {
	q := s.scoped(s.db.NewSelect().Model((*entryRow)(nil))).
		Column("id").
		Where("kind = ?", string(session.EntryKindItem))
	if !narrowEntryText(q, query) {
		return nil, nil
	}
	var ids []string
	if err := q.Scan(ctx, &ids); err != nil {
		return nil, fmt.Errorf("history search: narrowing by query: %w", err)
	}
	keep := make(map[string]bool, len(ids))
	for _, id := range ids {
		keep[id] = true
	}
	return keep, nil
}

// Call IDs can repeat. Match the SDK's last call on the active prefix,
// independently of the requested tool name or output text.
func (s *EntryStore) callToolNames(ctx context.Context, on map[string]bool, beforeSeq int64) (map[string]string, error) {
	q := s.scoped(s.db.NewSelect().Model((*entryRow)(nil))).
		Column("id", "entry_id").
		Where("kind = ?", string(session.EntryKindItem)).
		Where(`(entry LIKE ? OR entry LIKE ? ESCAPE '!')`, `%"function_call"%`, `%\u%`).
		OrderExpr("seq ASC")
	if beforeSeq != 0 {
		q = q.Where("seq < ?", beforeSeq)
	}
	// The broad LIKE also finds escaped text and abandoned calls. Fetch only
	// the active candidates' bodies, keeping the last call across page breaks.
	var candidates []struct{ ID, EntryID string }
	if err := q.Scan(ctx, &candidates); err != nil {
		return nil, fmt.Errorf("history search: finding tool calls: %w", err)
	}
	var ids []string
	for _, row := range candidates {
		if on[row.EntryID] {
			ids = append(ids, row.ID)
		}
	}
	names := make(map[string]string)
	for page := range slices.Chunk(ids, historyPage) {
		bodies, err := s.entryBodies(ctx, page)
		if err != nil {
			return nil, err
		}
		entries := make([]session.Entry, 0, len(page))
		for _, id := range page {
			entries = append(entries, bodies[id])
		}
		maps.Copy(names, session.CallToolNames(entries))
	}
	return names, nil
}

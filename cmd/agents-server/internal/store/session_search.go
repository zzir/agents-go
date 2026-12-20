package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/agents/session"
)

// searchSessions works on a bounded, already-authorized batch. Matching in
// Go keeps Unicode case folding and literal punctuation the same on both DBs.
func (s *SessionStore) searchSessions(ctx context.Context, owner string, page SessionPage, rows []Session) (map[string]bool, error) {
	query := strings.ToLower(page.Query)
	contains := func(text string) bool { return strings.Contains(strings.ToLower(text), query) }
	found := make(map[string]bool)
	generations := make(map[string]string, len(rows))
	var ids []string
	for _, row := range rows {
		generations[row.ID] = row.Gen
		if contains(row.Name) {
			found[row.ID] = true
		} else if page.Within == nil && owner != EveryOwner && row.IsIM() && !row.Detached() {
			ids = append(ids, row.ID)
		}
	}
	if len(ids) > 0 {
		resolve := page.IMHeads
		if resolve == nil {
			resolve = s.IMSessionHeads
		}
		heads, err := resolve(ctx, owner, ids)
		if err != nil {
			return nil, err
		}
		for _, h := range heads {
			if h.Gen == generations[h.ID] && (contains(h.Agent) || contains(h.Place) || contains(h.ScheduleName) || contains(h.Name)) {
				found[h.ID] = true
			}
		}
	}

	// A serialized entry contains keys such as "user", "role" and
	// "content". They identify the first candidate, never a search hit.
	ids = ids[:0]
	for _, row := range rows {
		if !found[row.ID] {
			ids = append(ids, row.ID)
		}
	}
	if len(ids) == 0 {
		return found, nil
	}
	first := s.db.NewSelect().TableExpr("entries AS f").Column("f.id").
		Where("f.session_id=s.id AND f.gen=s.gen AND f.kind=?", string(session.EntryKindItem)).
		Where("f.entry LIKE ?", `%"role":"user"%`).OrderExpr("f.seq").Limit(1)
	q := s.db.NewSelect().TableExpr("sessions AS s").ColumnExpr("s.id, s.gen, e.entry AS body").
		Join("JOIN entries AS e ON e.id=(?)", first).
		Where("s.id IN (?)", bun.List(ids))
	if owner == EveryOwner {
		q = q.Where("s.origin <> 'im'")
	} else {
		q = q.Where("s.owner_id=?", owner)
	}
	// Narrow only AFTER choosing the first message. JSON escapes, split
	// text parts and non-ASCII case folds must still reach the Go matcher.
	if len(query) <= 256 && likeSafe(query) {
		pattern := "%" + escapeLike(query) + "%"
		q = q.Where(`(lower(e.entry) LIKE ? ESCAPE '\' OR e.entry LIKE ? OR e.entry LIKE ? ESCAPE '!' OR e.entry LIKE ? OR e.entry LIKE ?)`,
			pattern, `%"content":[%`, `%\u%`, "%K%", "%İ%")
	}
	var bodies []struct{ ID, Gen, Body string }
	if err := q.Scan(ctx, &bodies); err != nil {
		return nil, fmt.Errorf("searching first messages: %w", err)
	}
	for _, b := range bodies {
		var e session.Entry
		if b.Gen == generations[b.ID] && json.Unmarshal([]byte(b.Body), &e) == nil && session.ItemRole(e.Item) == "user" && contains(contentOf(e)) {
			found[b.ID] = true
		}
	}
	return found, nil
}

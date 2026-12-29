package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"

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
	// Narrow only after choosing the first user message.
	narrowEntryText(q, query)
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

// narrowEntryText restricts candidate rows (alias e) only when the query
// can use LIKE. Go matches the actual rendered text on both databases.
func narrowEntryText(q *bun.SelectQuery, query string) bool {
	if query == "" || len(query) > 256 {
		return false
	}
	// JSON can escape punctuation and RenderItem adds call parentheses.
	for _, r := range query {
		if r < ' ' || r >= unicode.MaxASCII || strings.ContainsRune(`"\()`, r) {
			return false
		}
	}
	escape := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")
	pattern := "%" + escape.Replace(strings.ToLower(query)) + "%"
	// Escapes and joined text parts can hide a match in JSON. Go also
	// lowercases K and İ to ASCII even when the database does not.
	q.Where(`(lower(e.entry) LIKE ? ESCAPE '!' OR e.entry LIKE ?
		OR e.entry LIKE ? ESCAPE '!' OR e.entry LIKE ? ESCAPE '!'
		OR e.entry LIKE ? OR e.entry LIKE ?)`,
		pattern, `%[%`, `%\u%`, `%\/%`, "%K%", "%İ%")
	return true
}

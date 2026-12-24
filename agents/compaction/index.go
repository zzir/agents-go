package compaction

import (
	"slices"

	"github.com/zzir/agents-go/agents/internal/history"
	"github.com/zzir/agents-go/agents/session"
)

// Index is a session's entries organized into groups, plus the accounting a
// strategy needs; Update groups only what arrived since the last pass.
type Index struct {
	Groups []*Group
}

// NewIndex groups entries; token counts are EstimateTokens'.
func NewIndex(entries []session.Entry) *Index {
	idx := &Index{}
	idx.Update(entries)
	return idx
}

// Update folds newly-arrived entries into the index, rebuilding from scratch
// when the grouped entries are no longer a prefix of what it is given.
func (idx *Index) Update(entries []session.Entry) {
	start, ok := idx.prefixMatches(entries)
	if !ok {
		idx.Groups = nil
		start = 0
	}
	if start >= len(entries) {
		return
	}
	// A resumed run can add results to a Chat turn indexed before approval.
	first, _ := history.ChatBoundary(entries, start)
	for start > first {
		last := len(idx.Groups) - 1
		start -= len(idx.Groups[last].Entries)
		idx.Groups = idx.Groups[:last]
	}
	// New entries mean a model call priced in the exclusions so far: settle
	// them (spec §2.5f).
	for _, g := range idx.Groups {
		if g.Excluded {
			g.settled = true
		}
	}
	idx.group(entries[start:])
}

// prefixMatches reports whether entries still begins with exactly the entries
// already grouped — whole entries, never ids alone (spec §2.5f) — and how many.
func (idx *Index) prefixMatches(entries []session.Entry) (n int, ok bool) {
	for _, g := range idx.Groups {
		for _, have := range g.Entries {
			if n >= len(entries) || !have.Equal(entries[n]) {
				return 0, false
			}
			n++
		}
	}
	return n, true
}

// group folds entries into groups, appending to whatever the index already has.
func (idx *Index) group(entries []session.Entry) {
	i := 0
	for i < len(entries) {
		if end, calls := history.ChatGroup(entries, i); end > i+1 {
			kind := GroupAssistantText
			if calls {
				kind = GroupToolCall
			}
			idx.add(kind, entries[i:end])
			i = end
			continue
		}
		kind, isCall, _, isReasoning := classify(entries[i])

		// Reasoning followed by a tool call belongs to that call (decisions §5.56).
		if isReasoning {
			if j := nextConversational(entries, i+1); j >= 0 {
				if _, nextIsCall, _, _ := classify(entries[j]); nextIsCall {
					consumed := idx.appendToolCallGroup(entries, i)
					i += consumed
					continue
				}
			}
		}

		if isCall {
			consumed := idx.appendToolCallGroup(entries, i)
			i += consumed
			continue
		}

		idx.add(kind, entries[i:i+1])
		i++
	}
}

// appendToolCallGroup consumes a tool call and everything that belongs with it
// — outputs, sibling calls, leading reasoning — as one group, and reports how
// many entries it took.
func (idx *Index) appendToolCallGroup(entries []session.Entry, start int) int {
	end := idx.toolCallGroupEnd(entries, start)
	idx.add(GroupToolCall, entries[start:start+end])
	return end
}

// toolCallGroupEnd finds where the group starting at start ends.
func (idx *Index) toolCallGroupEnd(entries []session.Entry, start int) int {
	i := start
	open := map[string]bool{}
	sawCall := false

	for i < len(entries) {
		kind, isCall, isOutput, isReasoning := classify(entries[i])
		switch {
		case isReasoning && !sawCall:
			// Leading reasoning joins the group.
		case isCall:
			sawCall = true
			if id := session.ProbeItem(entries[i].Item).CallID; id != "" {
				open[id] = true
			}
		case isOutput:
			if id := session.ProbeItem(entries[i].Item).CallID; id != "" {
				delete(open, id)
			}
		case kind == GroupOther:
			// A non-conversation entry between a call and its output does not
			// break the pairing.
		default:
			// Anything else ends the group, once every call it opened has its output.
			if sawCall && len(open) == 0 {
				return i - start
			}
		}
		i++
	}
	return i - start
}

// nextConversational returns the index of the next conversation entry, skipping
// GroupOther.
func nextConversational(entries []session.Entry, from int) int {
	for i := from; i < len(entries); i++ {
		if kind, _, _, _ := classify(entries[i]); kind != GroupOther {
			return i
		}
	}
	return -1
}

func (idx *Index) add(kind GroupKind, entries []session.Entry) {
	g := &Group{Kind: kind, Entries: append([]session.Entry(nil), entries...)}
	for _, e := range entries {
		g.Tokens += EstimateTokens(e)
	}
	idx.Groups = append(idx.Groups, g)
}

// includedGroups counts the groups still in the context.
func (idx *Index) includedGroups() int {
	n := 0
	for _, g := range idx.Groups {
		if !g.Excluded {
			n++
		}
	}
	return n
}

// IncludedEntries projects the index back to the entries that make up the
// context, with excluded groups dropped and replaced groups substituted.
func (idx *Index) IncludedEntries() []session.Entry {
	var out []session.Entry
	for _, g := range idx.Groups {
		if g.Excluded {
			// An excluded group may still contribute a stand-in.
			out = append(out, g.Replacement...)
			continue
		}
		out = append(out, g.Entries...)
	}
	return out
}

// ContextTokens estimates the included context's size: the newest measured usage,
// minus unsettled exclusions, plus an estimate of what follows — see spec §2.5f.
func (idx *Index) ContextTokens() int {
	// Locate the newest included entry carrying usage, and where it sits.
	usageGroup, usageEntry := -1, -1
	for gi := len(idx.Groups) - 1; gi >= 0 && usageGroup < 0; gi-- {
		g := idx.Groups[gi]
		if g.Excluded {
			continue
		}
		for ei, v := range slices.Backward(g.Entries) {
			u := v.Usage
			if u != nil && u.TotalTokens != 0 {
				usageGroup, usageEntry = gi, ei
				break
			}
		}
	}
	if usageGroup < 0 {
		total := 0
		for _, e := range idx.IncludedEntries() {
			total += EstimateTokens(e)
		}
		return total
	}

	u := idx.Groups[usageGroup].Entries[usageEntry].Usage
	total := int(u.InputTokens + u.OutputTokens)
	for gi := range usageGroup {
		g := idx.Groups[gi]
		if g.Excluded && !g.settled {
			total -= g.Tokens
			for _, re := range g.Replacement {
				total += EstimateTokens(re)
			}
		}
	}
	if total < 0 {
		total = 0
	}
	// Everything after the measured entry is estimated on top of it.
	for _, e := range idx.Groups[usageGroup].Entries[usageEntry+1:] {
		total += EstimateTokens(e)
	}
	for _, g := range idx.Groups[usageGroup+1:] {
		if g.Excluded {
			for _, re := range g.Replacement {
				total += EstimateTokens(re)
			}
			continue
		}
		for _, e := range g.Entries {
			total += EstimateTokens(e)
		}
	}
	return total
}

package session

import (
	"context"
	"fmt"
)

// LeafOf folds entries down to the id of the active branch tip: a leaf entry
// moves the tip to its target, anything else becomes the tip — spec §2.5d.
func LeafOf(entries []Entry) string {
	for i := len(entries) - 1; i >= 0; i-- {
		e := &entries[i]
		if e.Kind != EntryKindLeaf {
			return e.ID
		}
		if p, err := e.LeafPayload(); err == nil {
			return p.TargetID
		}
	}
	return ""
}

// PathToLeaf returns the entries from the root to leafID, oldest first: one
// branch, abandoned siblings left out; a checkpoint does not end the walk — spec §2.5d.
func PathToLeaf(entries []Entry, leafID string) []Entry {
	byID := make(map[string]int, len(entries))
	for i := range entries {
		if entries[i].Kind != EntryKindLeaf {
			byID[entries[i].ID] = i
		}
	}

	// Consuming each index also stops a cycle. Copy only the chosen branch.
	path := make([]int, 0, len(entries))
	for id := leafID; id != ""; {
		i, ok := byID[id]
		if !ok {
			break
		}
		delete(byID, id)
		path = append(path, i)
		id = entries[i].ParentID
	}
	out := make([]Entry, len(path))
	for i, idx := range path {
		out[len(path)-1-i] = entries[idx]
	}
	return out
}

// ActiveBranchOf follows explicit parent links from the active leaf and
// returns the branch in root-to-leaf order — spec §2.5d.
func ActiveBranchOf(entries []Entry) []Entry {
	return PathToLeaf(entries, LeafOf(entries))
}

// Branch moves the active branch to entryID, so the next append continues from
// there; everything after the old tip stays recorded — spec §2.5d.
func (s *Session) Branch(ctx context.Context, entryID string) error {
	target, err := s.storage.Entry(ctx, entryID)
	if err != nil {
		return err
	}
	if target == nil {
		return fmt.Errorf("session: branch: no entry %q in this session", entryID)
	}
	if target.Kind == EntryKindLeaf {
		// The walk excludes leaf moves, so branching to one would leave no
		// active branch.
		return fmt.Errorf("session: branch: entry %q is a branch move, not an entry to branch to", entryID)
	}
	leaf, err := NewLeafEntry(entryID)
	if err != nil {
		return err
	}
	return s.storage.Append(ctx, leaf)
}

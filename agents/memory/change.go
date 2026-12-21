package memory

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Apply errors. A conflict calls for a fresh read before another attempt.
var (
	ErrConflict = errors.New("memory: conflict")
	ErrInvalid  = errors.New("memory: invalid change")
	ErrTooLarge = errors.New("memory: file too large")
	ErrLimit    = errors.New("memory: file limit reached")
)

// Version pins a file in a change proposal. Versions are opaque to the caller.
type Version struct {
	Key     string `json:"key"`
	Version string `json:"version"`
}

// Change modifies files in one scope. Paths omit the mount name.
type Change struct {
	// Op is write, append, edit, move or delete. Only delete accepts a directory.
	Op  string `json:"op"`
	Key string `json:"key"`
	// To is a move's destination. An edit replaces Old with Text.
	To   string `json:"to,omitempty"`
	Old  string `json:"old,omitempty"`
	Text string `json:"text,omitempty"`
	// Expected, when non-nil, must match TargetVersions. An empty slice requires absence.
	Expected []Version `json:"expected"`
	// Limits follow ScopeSpec. A store may enforce tighter limits.
	MaxKeys       int `json:"max_keys,omitempty"`
	MaxBytes      int `json:"max_bytes,omitempty"`
	MaxIndexBytes int `json:"max_index_bytes,omitempty"`
}

// Mutation is the result of Plan. Delete the listed keys and, for a nonempty
// Key, store Text at Key in the same transaction.
type Mutation struct {
	Delete []string
	Key    string
	Text   string
}

// TargetVersions returns a non-nil, path-sorted snapshot of the affected files.
// A move pins its source, since its destination must always be vacant.
func TargetVersions(c Change, files []Info) []Version {
	targets := []Version{}
	prefix := strings.TrimSuffix(c.Key, "/") + "/"
	for _, f := range files {
		if f.Key == c.Key || (c.Op == "delete" && strings.HasPrefix(f.Key, prefix)) {
			targets = append(targets, Version{Key: f.Key, Version: f.Version})
		}
	}
	slices.SortFunc(targets, func(a, b Version) int { return strings.Compare(a.Key, b.Key) })
	return targets
}

func (c Change) validate() error {
	key := c.Key
	switch c.Op {
	case "write", "append":
	case "edit":
		if c.Old == "" {
			return fmt.Errorf("%w: old_text must not be empty", ErrInvalid)
		}
	case "move":
		if err := ValidKey(c.To); err != nil {
			return fmt.Errorf("%w: destination: %w", ErrInvalid, err)
		}
	case "delete":
		key = strings.TrimSuffix(key, "/")
	default:
		return fmt.Errorf("%w: unknown operation %q", ErrInvalid, c.Op)
	}
	if err := ValidKey(key); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return nil
}

// Plan validates a change against one scope's full metadata and the current
// text at c.Key (for append, edit and move). Hold the same lock through commit.
func Plan(c Change, files []Info, current string) (Mutation, error) {
	if err := c.validate(); err != nil {
		return Mutation{}, err
	}
	targets := TargetVersions(c, files)
	if c.Expected != nil && !slices.Equal(c.Expected, targets) {
		return Mutation{}, fmt.Errorf("%w: %q changed, read it again", ErrConflict, c.Key)
	}
	exists := len(targets) > 0
	if !exists && c.Op != "write" && c.Op != "append" {
		return Mutation{}, fmt.Errorf("%w: %q", ErrNotFound, c.Key)
	}

	m := Mutation{Key: c.Key, Text: c.Text}
	switch c.Op {
	case "append":
		if exists {
			m.Text = current + c.Text
		}
	case "edit":
		at := strings.Index(current, c.Old)
		// Count overlapping matches too, e.g. "aa" in "aaa".
		if at < 0 || strings.Contains(current[at+1:], c.Old) {
			return Mutation{}, fmt.Errorf("%w: old_text must occur exactly once in %q", ErrConflict, c.Key)
		}
		m.Text = current[:at] + c.Text + current[at+len(c.Old):]
	case "move":
		m = Mutation{Delete: []string{c.Key}, Key: c.To, Text: current}
	case "delete":
		if len(targets) > 1 && targets[0].Key == c.Key {
			return Mutation{}, fmt.Errorf("%w: %q is both a file and a directory, move the file or delete %q", ErrConflict, c.Key, c.Key+"/")
		}
		var del Mutation
		for _, f := range targets {
			del.Delete = append(del.Delete, f.Key)
		}
		return del, nil
	}

	for _, f := range files {
		switch {
		case c.Op == "move" && f.Key == m.Key:
			return Mutation{}, fmt.Errorf("%w: %q already exists", ErrConflict, m.Key)
		case strings.HasPrefix(f.Key, m.Key+"/"):
			return Mutation{}, fmt.Errorf("%w: %q is a directory", ErrConflict, m.Key)
		case strings.HasPrefix(m.Key, f.Key+"/"):
			return Mutation{}, fmt.Errorf("%w: %q is a file, not a directory", ErrConflict, f.Key)
		}
	}
	limit := c.MaxBytes
	if limit <= 0 {
		limit = DefaultMaxBytes
	}
	if m.Key == "MEMORY.md" && c.MaxIndexBytes > 0 {
		limit = min(limit, c.MaxIndexBytes)
	}
	if len(m.Text) > limit {
		return Mutation{}, fmt.Errorf("%w: %q would be %d bytes, limit %d", ErrTooLarge, m.Key, len(m.Text), limit)
	}
	if c.MaxKeys <= 0 {
		c.MaxKeys = DefaultMaxKeys
	}
	if !exists && len(files) >= c.MaxKeys {
		return Mutation{}, fmt.Errorf("%w: this scope already holds %d files", ErrLimit, len(files))
	}
	return m, nil
}

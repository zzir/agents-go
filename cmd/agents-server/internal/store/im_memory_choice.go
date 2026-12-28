package store

import (
	"context"
	"errors"
	"strings"

	"github.com/zzir/agents-go/agents/memory"
)

// PreviewChannelChange offers the same addition at a second, independently
// versioned path. Existing file contents never move between audiences.
func (s *MemoryStore) PreviewChannelChange(ctx context.Context, account, place string, sc MemoryScope, c *memory.Change, p *MemoryPreview) error {
	if err := s.PreviewChange(ctx, sc, c, p); err != nil {
		return err
	}
	if !isAddition(*c) {
		return nil
	}
	other := MemoryScope{Kind: MemoryScopeChat, ID: place}
	switch sc.Kind {
	case MemoryScopeChat:
		other = MemoryScope{Kind: MemoryScopeIMAgent, ID: account}
	case MemoryScopeIMAgent:
	default:
		return nil
	}
	// A create at one destination may only append at the other.
	change := *c
	change.Op = "append"
	var preview MemoryPreview
	if err := s.PreviewChange(ctx, other, &change, &preview); err != nil {
		if errors.Is(err, memory.ErrLimit) || errors.Is(err, memory.ErrTooLarge) || errors.Is(err, memory.ErrInvalid) || errors.Is(err, memory.ErrConflict) {
			return nil
		}
		return err
	}
	version := newMemoryVersion
	if len(change.Expected) > 0 {
		version = change.Expected[0].Version
	}
	p.Alternative = &MemoryAlternative{Path: preview.Path, Version: version}
	return nil
}

func isAddition(c memory.Change) bool {
	return c.Expected != nil && strings.TrimSpace(c.Text) != "" && (c.Op == "append" || c.Op == "write" && len(c.Expected) == 0)
}

// AllowsTarget requires an explicit audience for every choice and every
// publication to an IM agent. Only fixed local changes use plain approval.
func (p *MemoryPreview) AllowsTarget(target string) bool {
	if p == nil || p.Error != "" || p.Version == "" {
		return false
	}
	mount, key, ok := strings.Cut(p.Path, "/")
	if !ok || key == "" {
		return false
	}
	if target == "" {
		return p.Alternative == nil && (mount == MemoryScopeChat || mount == MemoryScopeSession)
	}
	if (mount != MemoryScopeAgent && mount != MemoryScopeChat) || (target != MemoryScopeAgent && target != MemoryScopeChat) {
		return false
	}
	return target == mount || p.Alternative != nil && p.Alternative.Path == target+"/"+key && p.Alternative.Version != ""
}

// SelectIMMemory resolves the reviewer's mount against server-side IDs only.
func (p *MemoryPreview) SelectIMMemory(account, place string, sc MemoryScope, c memory.Change, target string) (MemoryScope, memory.Change, error) {
	if !p.AllowsTarget(target) || p.Path != sc.Mount()+"/"+c.Key || c.Expected == nil {
		return sc, c, ErrIMAccess
	}
	if sc.Kind != MemoryScopeIMAgent && sc.Kind != MemoryScopeChat && sc.Kind != MemoryScopeSession {
		return sc, c, ErrIMAccess
	}
	if target == "" || target == sc.Mount() {
		return sc, c, nil
	}
	if !isAddition(c) {
		return sc, c, ErrIMAccess
	}
	if target == MemoryScopeAgent {
		sc = MemoryScope{Kind: MemoryScopeIMAgent, ID: account}
	} else {
		sc = MemoryScope{Kind: MemoryScopeChat, ID: place}
	}
	c.Op = "append"
	c.Expected = []memory.Version{}
	if v := p.Alternative.Version; v != newMemoryVersion {
		c.Expected = append(c.Expected, memory.Version{Key: c.Key, Version: v})
	}
	return sc, c, nil
}

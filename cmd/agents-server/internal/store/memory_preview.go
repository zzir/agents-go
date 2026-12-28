package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/zzir/agents-go/agents/memory"
)

const newMemoryVersion = "new"

// PreviewChange pins the same target versions for in-run and independent reviews.
func (s *MemoryStore) PreviewChange(ctx context.Context, sc MemoryScope, c *memory.Change, preview *MemoryPreview) error {
	kind := sc.Mount()
	*preview = MemoryPreview{Path: kind + "/" + c.Key}
	files, err := s.ListInfo(ctx, sc)
	if err != nil {
		return err
	}
	c.Expected = memory.TargetVersions(*c, files)
	preview.Version = newMemoryVersion
	if len(c.Expected) > 0 {
		raw, _ := json.Marshal(c.Expected)
		sum := sha256.Sum256(raw)
		preview.Version = fmt.Sprintf("%x", sum[:8])
	}
	var before string
	if c.Op != "delete" && len(c.Expected) > 0 {
		row, err := s.GetByKey(ctx, sc, c.Key)
		if err != nil || row.Version() != c.Expected[0].Version {
			return memory.ErrConflict
		}
		before = row.Content
	}
	p := MemoryPolicies[sc.Kind]
	c.MaxBytes, c.MaxKeys, c.MaxIndexBytes = p.MaxBytes, p.MaxKeys, p.MaxIndexBytes
	m, err := memory.Plan(*c, files, before)
	if err != nil {
		return err
	}
	for _, key := range m.Delete {
		preview.Paths = append(preview.Paths, kind+"/"+key)
	}
	switch c.Op {
	case "move":
		preview.Destination = kind + "/" + c.To
	case "write", "append", "edit":
		preview.Before, preview.After = before, m.Text
	}
	return nil
}

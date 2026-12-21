package bridge

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

const reviewKey = "memory_reviews"

type memoryReview struct {
	Tool     string
	Args     string
	Turn     int
	Scope    store.MemoryScope
	Expected []memory.Version
	Preview  store.MemoryPreview
}

type memoryReviews map[string]*memoryReview

func (m memoryReviews) preview(id string) *store.MemoryPreview {
	if review := m[id]; review != nil {
		return &review.Preview
	}
	return nil
}

func memoryMutation(tool string) bool {
	switch tool {
	case "memory_write", "memory_append", "memory_edit", "memory_move", "memory_delete":
		return true
	}
	return false
}

// Sibling approvals can pause the same response repeatedly before any tool runs.
func (r *Runner) prepareReviews(ctx context.Context, res *agents.RunResult, sid, agentID string, previous memoryReviews) (memoryReviews, error) {
	if res.State == nil {
		return nil, errors.New("the paused run carries no state to resume from")
	}
	reviews := memoryReviews{}
	for id, rev := range previous {
		if rev.Turn == res.State.CurrentTurn {
			reviews[id] = rev
		}
	}
	seen := map[string]bool{}
	for _, item := range res.Interruptions {
		if seen[item.CallID] {
			return nil, errors.New("duplicate tool call id in pending approvals")
		}
		seen[item.CallID] = true
		if !memoryMutation(item.ToolName) {
			continue
		}
		if old := reviews[item.CallID]; old != nil {
			if old.Tool != item.ToolName || old.Args != item.Arguments {
				return nil, errors.New("memory approval changed across pauses")
			}
			continue
		}
		rev := &memoryReview{Tool: item.ToolName, Args: item.Arguments, Turn: res.State.CurrentTurn}
		if err := r.previewMemory(ctx, sid, agentID, rev); err != nil {
			rev.Preview.Error = err.Error()
		}
		reviews[item.CallID] = rev
	}
	if len(reviews) > 0 {
		if res.State.Extra == nil {
			res.State.Extra = make(map[string]json.RawMessage)
		}
		res.State.Extra[reviewKey], _ = json.Marshal(reviews)
	}
	return reviews, nil
}

func (r *Runner) previewMemory(ctx context.Context, sid, agentID string, rev *memoryReview) error {
	kind, c, err := memory.ParseChange(rev.Tool, rev.Args)
	if err != nil {
		return fmt.Errorf("invalid memory proposal, please propose it again: %w", err)
	}
	rev.Preview.Path = kind + "/" + c.Key
	sess, err := r.Deps.Sessions.Get(ctx, sid)
	if err != nil {
		return err
	}
	sc := store.MemoryScope{Kind: kind}
	switch kind {
	case store.MemoryScopeSession:
		ref, err := store.RefFor(ctx, r.db, sid)
		if err != nil {
			return err
		}
		sc = store.SessionMemoryScope(ref)
		if c.Key == store.ApprovedPlanKey || c.To == store.ApprovedPlanKey {
			return store.ErrMemoryForbidden
		}
	case store.MemoryScopeUser:
		if sess.IsIM() {
			return store.ErrMemoryForbidden
		}
		sc.ID = sess.OwnerID
	case store.MemoryScopeChat:
		if !sess.IsIM() || sess.Detached() {
			return store.ErrMemoryForbidden
		}
		owned, err := r.Deps.Memories.OwnsChat(ctx, sess.OwnerID, sess.IMPlaceID)
		if err != nil || !owned {
			return store.ErrMemoryForbidden
		}
		sc.ID = sess.IMPlaceID
	case store.MemoryScopeAgent:
		a, err := r.Deps.AgentConfigs.Get(ctx, agentID)
		if err != nil || !store.Visible(a.Scope, a.OwnerID, sess.OwnerID, false) {
			return store.ErrMemoryForbidden
		}
		if sess.IsIM() && (a.OwnerID != sess.OwnerID || !a.Memory.AgentWrite) {
			return store.ErrMemoryForbidden
		}
		sc.ID = agentID
	default:
		return store.ErrMemoryForbidden
	}
	files, err := r.Deps.Memories.ListInfo(ctx, sc)
	if err != nil {
		return err
	}
	rev.Scope = sc
	rev.Expected = memory.TargetVersions(c, files)
	rev.Preview.Version = "new"
	if len(rev.Expected) > 0 {
		raw, _ := json.Marshal(rev.Expected)
		sum := sha256.Sum256(raw)
		rev.Preview.Version = fmt.Sprintf("%x", sum[:8])
	}
	var before string
	if c.Op != "delete" && len(rev.Expected) > 0 {
		row, err := r.Deps.Memories.GetByKey(ctx, sc, c.Key)
		if err != nil || row.Version() != rev.Expected[0].Version {
			return memory.ErrConflict
		}
		before = row.Content
	}
	p := store.MemoryPolicies[kind]
	c.MaxBytes, c.MaxKeys, c.MaxIndexBytes = p.MaxBytes, p.MaxKeys, p.MaxIndexBytes
	m, err := memory.Plan(c, files, before)
	if err != nil {
		return err
	}
	for _, key := range m.Delete {
		rev.Preview.Paths = append(rev.Preview.Paths, kind+"/"+key)
	}
	switch c.Op {
	case "move":
		rev.Preview.Destination = kind + "/" + c.To
	case "write", "append", "edit":
		rev.Preview.Before, rev.Preview.After = before, m.Text
	}
	return nil
}

type reviewContextKey struct{}

func bindMemoryReview(t *agents.Tool, b *BuildResult) {
	invoke := t.OnInvoke
	t.OnInvoke = func(ctx context.Context, tc *agents.ToolContext, args string) (agents.ToolResult, error) {
		rev := b.memoryReviews[tc.ToolCallID]
		if rev != nil {
			if rev.Tool != t.Name || rev.Args != args || rev.Preview.Error != "" || rev.Expected == nil {
				return agents.TextResult("Memory proposal is stale. Inspect the files and propose the change again."), nil
			}
			ctx = context.WithValue(ctx, reviewContextKey{}, rev)
		}
		return invoke(ctx, tc, args)
	}
}

type reviewedMemory struct{ *store.RunMemory }

func (s reviewedMemory) Apply(ctx context.Context, sc memory.Scope, c memory.Change) error {
	if rev, _ := ctx.Value(reviewContextKey{}).(*memoryReview); rev != nil {
		if rev.Scope.Kind != sc.Kind || rev.Scope.ID != sc.ID {
			return memory.ErrConflict
		}
		c.Expected = rev.Expected
		return s.ApplyReviewed(ctx, rev.Scope, c)
	} else if sc.Kind == store.MemoryScopeUser || sc.Kind == store.MemoryScopeAgent {
		return store.ErrMemoryForbidden
	}
	return s.RunMemory.Apply(ctx, sc, c)
}

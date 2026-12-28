package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

const reviewKey = "memory_reviews"

type memoryReview struct {
	Tool      string
	Args      string
	Turn      int
	Scope     store.MemoryScope
	Expected  []memory.Version
	Preview   store.MemoryPreview
	Alternate bool
	Pause     int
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
	if sess.IsIM() && !sess.Detached() && (kind == store.MemoryScopeAgent || kind == store.MemoryScopeChat) {
		channel, err := r.Deps.Memories.ActiveChannel(ctx, sess.OwnerID, sess.IMAccountID, sess.IMPlaceID)
		if err != nil {
			return err
		}
		if channel {
			rev.Scope = store.MemoryScope{Kind: store.MemoryScopeChat, ID: sess.IMPlaceID}
			if kind == store.MemoryScopeAgent {
				rev.Scope = store.MemoryScope{Kind: store.MemoryScopeIMAgent, ID: sess.IMAccountID}
			}
			err = r.Deps.Memories.PreviewChannelChange(ctx, sess.IMAccountID, sess.IMPlaceID, rev.Scope, &c, &rev.Preview)
			rev.Expected = c.Expected
			return err
		}
	}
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
		owned, err := r.Deps.Memories.ActiveChat(ctx, sess.OwnerID, sess.IMAccountID, sess.IMPlaceID)
		if err != nil || !owned {
			return store.ErrMemoryForbidden
		}
		sc.ID = sess.IMPlaceID
	case store.MemoryScopeAgent:
		if sess.IsIM() {
			return store.ErrMemoryForbidden
		}
		a, err := r.Deps.AgentConfigs.Runnable(ctx, agentID)
		if err != nil || !store.Visible(a.Scope, a.OwnerID, sess.OwnerID, false) {
			return store.ErrMemoryForbidden
		}
		sc.ID = agentID
	default:
		return store.ErrMemoryForbidden
	}
	rev.Scope = sc
	err = r.Deps.Memories.PreviewChange(ctx, sc, &c, &rev.Preview)
	rev.Expected = c.Expected
	return err
}

// Keep the model call and its approval identity intact across sibling pauses.
// Only the exact invocation may use the other pinned file.
func (rev *memoryReview) choose(run *store.IMRun, target string) error {
	_, c, err := memory.ParseChange(rev.Tool, rev.Args)
	if err != nil {
		return err
	}
	c.Expected = rev.Expected
	dest, c, err := rev.Preview.SelectIMMemory(run.AccountID, run.PlaceID, rev.Scope, c, target)
	if err != nil {
		return err
	}
	rev.Alternate = dest != rev.Scope
	rev.Pause = run.Pause
	rev.Scope, rev.Expected = dest, c.Expected
	return nil
}

type reviewContextKey struct{}

type reviewInvocation struct {
	*memoryReview
	saved string
}

func bindMemoryReview(t *agents.Tool, b *BuildResult) {
	invoke := t.OnInvoke
	t.OnInvoke = func(ctx context.Context, tc *agents.ToolContext, args string) (agents.ToolResult, error) {
		rev := b.memoryReviews[tc.ToolCallID]
		if rev != nil {
			if rev.Tool != t.Name || rev.Args != args || rev.Preview.Error != "" || rev.Expected == nil {
				return agents.TextResult("Memory proposal is stale. Inspect the files and propose the change again."), nil
			}
			if rev.Alternate {
				_, c, err := memory.ParseChange(t.Name, args)
				if err != nil {
					return agents.ToolResult{}, err
				}
				raw, _ := json.Marshal(map[string]string{"path": rev.Scope.Mount() + "/" + c.Key, "text": c.Text})
				args = string(raw)
			}
			call := &reviewInvocation{memoryReview: rev}
			out, err := invoke(context.WithValue(ctx, reviewContextKey{}, call), tc, args)
			if err == nil && b.im != nil && call.saved != "" {
				b.im.recordAddition(call.saved)
				return agents.TextResult(out.Text() + ". " + additionComplete).WithSummary(out.Text()), nil
			}
			return out, err
		}
		return invoke(ctx, tc, args)
	}
}

type reviewedMemory struct{ *store.RunMemory }

func (s reviewedMemory) Apply(ctx context.Context, sc memory.Scope, c memory.Change) error {
	if rev, _ := ctx.Value(reviewContextKey{}).(*reviewInvocation); rev != nil {
		if rev.Scope.Kind != sc.Kind || rev.Scope.ID != sc.ID {
			return memory.ErrConflict
		}
		if rev.Alternate {
			c.Op = "append"
		}
		c.Expected = rev.Expected
		err := s.ApplyReviewed(ctx, rev.Scope, c, rev.Pause)
		if err == nil && rev.Preview.Alternative != nil {
			rev.saved = additionID(c)
		}
		return err
	} else if sc.Kind == store.MemoryScopeUser || sc.Kind == store.MemoryScopeAgent || sc.Kind == store.MemoryScopeIMAgent {
		return store.ErrMemoryForbidden
	}
	return s.RunMemory.Apply(ctx, sc, c)
}

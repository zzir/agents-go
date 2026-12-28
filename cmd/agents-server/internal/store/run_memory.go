package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/agents/memory"
)

// RunMemory binds tool calls to the run's owner and current session generation.
type RunMemory struct {
	db       *bun.DB
	memories *MemoryStore
	ownerID  string
	admin    bool
	// im is pinned by the launch path. A tool cannot supply these ids.
	im *IMRun
}

// NewRunMemory binds a run's memory access to its session owner.
func NewRunMemory(db *bun.DB, memories *MemoryStore, ownerID string, admin bool) *RunMemory {
	return &RunMemory{db: db, memories: memories, ownerID: ownerID, admin: admin}
}

// NewIMRunMemory fixes the run's audience and always withholds admin rights.
func NewIMRunMemory(db *bun.DB, memories *MemoryStore, ownerID string, run *IMRun) *RunMemory {
	return &RunMemory{db: db, memories: memories, ownerID: ownerID, im: run}
}

var _ memory.Store = (*RunMemory)(nil)

// scope never takes a user id from the tool.
func (rm *RunMemory) scope(ctx context.Context, sc memory.Scope) (MemoryScope, error) {
	if sc.Kind == MemoryScopeIMAgent {
		if rm.im == nil || sc.ID != rm.im.AccountID {
			return MemoryScope{}, ErrMemoryForbidden
		}
		ok, err := rm.memories.ActiveChannel(ctx, rm.ownerID, sc.ID, rm.im.PlaceID)
		if err != nil {
			return MemoryScope{}, err
		}
		if !ok {
			return MemoryScope{}, ErrMemoryForbidden
		}
		return MemoryScope{Kind: sc.Kind, ID: sc.ID}, nil
	}
	if rm.im != nil && sc.Kind != MemoryScopeChat && (sc.Kind != MemoryScopeSession || sc.ID != rm.im.SessionID) {
		return MemoryScope{}, ErrMemoryForbidden
	}
	switch sc.Kind {
	case MemoryScopeChat:
		if rm.im == nil || rm.im.PlaceID == "" || sc.ID != rm.im.PlaceID {
			return MemoryScope{}, ErrMemoryForbidden
		}
		owned, err := rm.memories.ActiveChat(ctx, rm.ownerID, rm.im.AccountID, rm.im.PlaceID)
		if err != nil {
			return MemoryScope{}, err
		}
		if !owned {
			return MemoryScope{}, ErrNotFound
		}
		return MemoryScope{Kind: MemoryScopeChat, ID: rm.im.PlaceID}, nil
	case MemoryScopeGlobal:
		return MemoryScope{Kind: MemoryScopeGlobal}, nil
	case MemoryScopeUser:
		if rm.ownerID == "" {
			return MemoryScope{}, fmt.Errorf("%w: the run has no owner", ErrMemoryScope)
		}
		return MemoryScope{Kind: MemoryScopeUser, ID: rm.ownerID}, nil
	case MemoryScopeSession:
		sess, err := getByID[Session](ctx, rm.db, "session", sc.ID)
		if err != nil {
			return MemoryScope{}, err
		}
		if sess.OwnerID != rm.ownerID || sess.IsIM() != (rm.im != nil) || sess.Detached() ||
			(rm.im != nil && (sess.Gen != rm.im.SessionGen || sess.IMPlaceID != rm.im.PlaceID || sess.IMAccountID != rm.im.AccountID)) {
			return MemoryScope{}, ErrNotFound
		}
		return SessionMemoryScope(sess.Ref()), nil
	case MemoryScopeAgent:
		ac, err := getByID[AgentConfig](ctx, rm.db, "agent", sc.ID)
		if err != nil {
			return MemoryScope{}, err
		}
		if !Visible(ac.Scope, ac.OwnerID, rm.ownerID, false) {
			return MemoryScope{}, ErrNotFound
		}
		return MemoryScope{Kind: MemoryScopeAgent, ID: sc.ID}, nil
	}
	return MemoryScope{}, fmt.Errorf("%w: %q", ErrMemoryScope, sc.Kind)
}

// List implements memory.Store.
func (rm *RunMemory) List(ctx context.Context, sc memory.Scope) ([]memory.Info, error) {
	ms, err := rm.scope(ctx, sc)
	if err != nil {
		return nil, err
	}
	return rm.memories.ListInfo(ctx, ms)
}

// Read implements memory.Store.
func (rm *RunMemory) Read(ctx context.Context, sc memory.Scope, key string) (string, error) {
	ms, err := rm.scope(ctx, sc)
	if err != nil {
		return "", err
	}
	m, err := rm.memories.GetByKey(ctx, ms, key)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return "", memory.ErrNotFound
		}
		return "", err
	}
	return m.Content, nil
}

// Write implements memory.Store.
func (rm *RunMemory) Write(ctx context.Context, sc memory.Scope, key, text string) error {
	return rm.Apply(ctx, sc, memory.Change{Op: "write", Key: key, Text: text})
}

// Append implements memory.Store.
func (rm *RunMemory) Append(ctx context.Context, sc memory.Scope, key, text string) error {
	return rm.Apply(ctx, sc, memory.Change{Op: "append", Key: key, Text: text})
}

// Apply stamps a model's write with the run's owner.
func (rm *RunMemory) Apply(ctx context.Context, sc memory.Scope, c memory.Change) error {
	if sc.Kind == MemoryScopeIMAgent {
		return ErrMemoryForbidden
	}
	ms, err := rm.scope(ctx, sc)
	if err != nil {
		return err
	}
	return rm.apply(ctx, ms, c)
}

// ApplyReviewed pins a paused proposal to the generation its preview covered.
func (rm *RunMemory) ApplyReviewed(ctx context.Context, sc MemoryScope, c memory.Change, pause int) error {
	if c.Expected == nil {
		return memory.ErrConflict
	}
	current, err := rm.scope(ctx, memory.Scope{Kind: sc.Kind, ID: sc.ID})
	if err != nil {
		return err
	}
	if sc != current {
		return memory.ErrConflict
	}
	if rm.im != nil {
		m := &Memory{ScopeKind: sc.Kind, ScopeID: sc.ID, Gen: sc.Gen, OwnerID: rm.ownerID, WrittenBy: MemoryWrittenByModel}
		return rm.memories.applyAs(ctx, m, false, c, func(ctx context.Context, tx bun.Tx) error {
			if _, err := lockInstallation(ctx, tx, rm.im.AccountID, rm.im.Version); err != nil {
				return err
			}
			// The edit must roll back with a failed write, even on a stale preview.
			run := *rm.im
			run.Pause = pause
			return finishMemoryRequest(ctx, tx, &run, true)
		})
	}
	return rm.apply(ctx, sc, c)
}

func (rm *RunMemory) apply(ctx context.Context, ms MemoryScope, c memory.Change) error {
	return rm.memories.ApplyAs(ctx, &Memory{
		ScopeKind: ms.Kind, ScopeID: ms.ID, Gen: ms.Gen, WrittenBy: MemoryWrittenByModel, OwnerID: rm.ownerID,
	}, rm.admin, c)
}

// ApplyAs commits a user's or model's change under the scope's write rule.
func (s *MemoryStore) ApplyAs(ctx context.Context, m *Memory, admin bool, c memory.Change) error {
	return s.applyAs(ctx, m, admin, c, nil)
}

func (s *MemoryStore) applyAs(ctx context.Context, m *Memory, admin bool, c memory.Change, claim func(context.Context, bun.Tx) error) error {
	if m.OwnerID == "" {
		return ErrMemoryForbidden
	}
	return s.apply(ctx, m, c, func(ctx context.Context, tx bun.Tx) error {
		if claim != nil {
			if err := claim(ctx, tx); err != nil {
				return err
			}
		}
		switch MemoryPolicies[m.ScopeKind].Write {
		case MemoryWriteAdmin:
			if m.WrittenBy != MemoryWrittenByUser || !admin || m.ScopeID != "" {
				return ErrMemoryForbidden
			}
		case MemoryWriteSelf:
			if m.ScopeID != m.OwnerID {
				return ErrNotFound
			}
		case MemoryWriteConnectionOwner:
			var a IMAccount
			if err := shareRow(ctx, tx, &a, "id=?", m.ScopeID); err != nil {
				return err
			}
			if a.OwnerID != m.OwnerID || m.Gen != "" {
				return ErrNotFound
			}
			if m.WrittenBy == MemoryWrittenByModel && (claim == nil || c.Expected == nil) {
				return ErrMemoryForbidden
			}
		case MemoryWriteChatOwner:
			return guardChat(ctx, tx, m.OwnerID, m.ScopeID)
		case MemoryWriteSessionOwner:
			var sess Session
			if err := shareRow(ctx, tx, &sess, "id = ?", m.ScopeID); err != nil {
				return err
			}
			if sess.OwnerID != m.OwnerID || sess.Gen != m.Gen || sess.Detached() {
				return ErrNotFound
			}
			return checkSessionMemoryPath(c)
		case MemoryWriteAgentEditor:
			var ac AgentConfig
			if err := shareRow(ctx, tx, &ac, "id = ?", m.ScopeID); err != nil {
				if errors.Is(err, ErrNotFound) && admin && m.WrittenBy == MemoryWrittenByUser && c.Op == "delete" {
					return nil
				}
				return err
			}
			if !Visible(ac.Scope, ac.OwnerID, m.OwnerID, admin) {
				return ErrNotFound
			}
			if ac.OwnerID != m.OwnerID && (ac.Scope != ScopeGlobal || !admin) {
				return ErrMemoryForbidden
			}
		default:
			return ErrMemoryScope
		}
		return nil
	})
}

func checkSessionMemoryPath(c memory.Change) error {
	if c.Key == ApprovedPlanKey || c.To == ApprovedPlanKey {
		return fmt.Errorf("%w: %q holds the plan a person approved and is not yours to write", ErrMemoryForbidden, ApprovedPlanKey)
	}
	path := c.Key
	if c.Op == "move" {
		path = c.To
	}
	if c.Op != "delete" && (strings.HasPrefix(path, ApprovedPlanKey+"/") || strings.HasPrefix(path, ChecklistKey+"/")) {
		return fmt.Errorf("%w: that directory would hide a workbench file", ErrMemoryForbidden)
	}
	return nil
}

// memoryReader is the read-only store behind a reset's session snapshot.
type memoryReader struct {
	store *MemoryStore
	scope MemoryScope
}

func (r *memoryReader) List(ctx context.Context, _ memory.Scope) ([]memory.Info, error) {
	return r.store.ListInfo(ctx, r.scope)
}

func (r *memoryReader) Read(ctx context.Context, _ memory.Scope, key string) (string, error) {
	m, err := r.store.GetByKey(ctx, r.scope, key)
	if err != nil {
		return "", err
	}
	return m.Content, nil
}

func (r *memoryReader) Write(context.Context, memory.Scope, string, string) error {
	return ErrMemoryForbidden
}

func (r *memoryReader) Append(context.Context, memory.Scope, string, string) error {
	return ErrMemoryForbidden
}

func (r *memoryReader) Apply(context.Context, memory.Scope, memory.Change) error {
	return ErrMemoryForbidden
}

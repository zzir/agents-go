package bridge

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/history"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Recheck after reading. A direct run can protect a session after resolution.
type sharedHistory struct {
	history.Source
	db *bun.DB
	id string
}

func (h sharedHistory) SearchHistory(ctx context.Context, q session.HistoryQuery) ([]session.Entry, bool, error) {
	rows, more, err := h.Source.SearchHistory(ctx, q)
	if store.Protected(ctx, h.db, h.id) {
		return nil, false, errSessionTarget
	}
	return rows, more, err
}

func (h sharedHistory) Entry(ctx context.Context, key string) (*session.Entry, error) {
	e, err := h.Source.Entry(ctx, key)
	if store.Protected(ctx, h.db, h.id) {
		return nil, errSessionTarget
	}
	return e, err
}

// historyTools builds history_search / history_read for a chat run; the
// session is opened per call after checking the task or session scope.
func (r *Runner) historyTools(im *imExecution, agent string, sessions bool) []*agents.Tool {
	help := "Use a task_id as scope to search a task started in this conversation."
	if im != nil {
		help = "Leave scope empty for this thread or use task:<task_id> for a task started here."
	}
	if sessions {
		help += " Use session:<session_id> for a session returned by session_list. A task ID and session ID are different."
	}
	resolve := func(ctx context.Context, tc *agents.ToolContext, scope string) (history.Source, error) {
		sid, _ := tc.Context.(string)
		if sid == "" {
			return nil, errors.New("history: no session in the run context")
		}
		if target, ok := strings.CutPrefix(scope, "session:"); ok {
			if !sessions || !store.IsID(target) {
				return nil, errSessionTarget
			}
			src, err := r.toolSession(ctx, tc, agent, im)
			if err != nil {
				return nil, err
			}
			other, err := r.Deps.Sessions.Get(ctx, target)
			if err != nil || !src.CanReadSession(other) || store.Protected(ctx, r.db, target) {
				return nil, errSessionTarget
			}
			return sharedHistory{session.NewSession(store.NewEntryStoreFor(r.db, other.Ref())), r.db, target}, nil
		}
		scope = strings.TrimPrefix(scope, "task:")
		if im != nil && sid != im.run.SessionID {
			return nil, ErrIMBinding
		}
		if im != nil && scope != "" {
			root := im.run.ID
			if im.run.Source == "wake" {
				root = im.run.ParentID
			}
			t, err := r.Deps.Tasks.Get(ctx, scope)
			if err != nil || t.IMParentRunID != root || t.ParentSessionGen != im.run.SessionGen {
				return nil, ErrIMBinding
			}
		}
		return historySource(ctx, r.db, r.Deps.Tasks.Get, sid, scope)
	}
	return history.Tools(resolve, help)
}

// taskLookup is the one task read the scope check needs.
type taskLookup func(ctx context.Context, id string) (*store.Task, error)

// historySource opens the session a call may read: its own, or the child
// session of a task this session spawned.
func historySource(ctx context.Context, db *bun.DB, lookup taskLookup, sid, scope string) (history.Source, error) {
	target := sid
	if scope != "" {
		t, err := lookup(ctx, scope)
		if err != nil || t.ParentSessionID != sid {
			return nil, fmt.Errorf("history: scope %q names no task of this conversation", scope)
		}
		target = t.ChildSessionID
	}
	ref, err := store.RefFor(ctx, db, target)
	if err != nil {
		return nil, fmt.Errorf("history: opening the session: %w", err)
	}
	return session.NewSession(store.NewEntryStoreFor(db, ref)), nil
}

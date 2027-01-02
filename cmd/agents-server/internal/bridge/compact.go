package bridge

import (
	"context"
	"errors"
	"fmt"

	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// ErrCompactionUnavailable marks a session whose agent cannot run a compaction
// pass (none bound, disabled, no usable provider). The handler maps it to 400.
var ErrCompactionUnavailable = errors.New("compaction unavailable")

// CompactSession runs one forced compaction pass on the session's active
// branch outside any run (the Context panel's "Compact now"), through the run
// path's own construction; nothing to fold is compacted=false. The busy check
// is advisory: persistCompaction is transactional and refolds the append point.
func (r *Runner) CompactSession(ctx context.Context, sessionID string) (compacted bool, beforeItems, afterItems int, err error) {
	sess, err := r.Deps.Sessions.Get(ctx, sessionID)
	if err != nil {
		return false, 0, 0, err // store.ErrNotFound flows through to a 404
	}
	if store.Protected(ctx, r.db, sessionID) {
		return false, 0, 0, store.ErrPrivateContext
	}
	if sess.IsIM() {
		if sess.Hidden {
			return false, 0, 0, ErrIMBinding
		}
		im, err := r.imAccess(ctx, sess)
		if err != nil {
			return false, 0, 0, err
		}
		ctx = withIMOwner(ctx, im.account.OwnerID)
		sess.AgentConfigID = im.account.AgentConfigID
	}
	if sess.AgentConfigID == "" {
		return false, 0, 0, fmt.Errorf("%w: the session has no agent bound", ErrCompactionUnavailable)
	}
	ac, err := r.Deps.AgentConfigs.Runnable(ctx, sess.AgentConfigID)
	if err != nil {
		return false, 0, 0, fmt.Errorf("%w: loading agent config: %w", ErrCompactionUnavailable, err)
	}
	return r.compactSessionAs(ctx, sessionID, ac)
}

// compactSessionAs is CompactSession with the agent named: a workflow step
// folds with ITS agent's settings, whatever the child session is bound to.
func (r *Runner) compactSessionAs(ctx context.Context, sessionID string, ac *store.AgentConfig) (compacted bool, beforeItems, afterItems int, err error) {
	if rid, live := r.hub.ActiveRunForSession(sessionID); live {
		return false, 0, 0, ErrSessionBusy{RunID: rid}
	}
	if !ac.Compaction.Enabled {
		return false, 0, 0, fmt.Errorf("%w: compaction is disabled on agent %q", ErrCompactionUnavailable, ac.Name)
	}
	spec, err := DecodeAgentSpec(ac)
	if err != nil {
		return false, 0, 0, err
	}
	provider, providerType, err := resolveProvider(ctx, r.Deps, ac, spec)
	if err != nil {
		return false, 0, 0, err
	}
	if provider == nil {
		return false, 0, 0, fmt.Errorf("%w: no API key configured for provider %s", ErrCompactionUnavailable, providerType)
	}
	summaryModel, err := summaryModelFor(provider, ac.Compaction, ac.Model)
	if err != nil {
		return false, 0, 0, fmt.Errorf("%w: resolving the summary model: %w", ErrCompactionUnavailable, err)
	}
	if summaryModel == nil {
		return false, 0, 0, fmt.Errorf("%w: provider has no model %q", ErrCompactionUnavailable, ac.Model)
	}
	entries, err := r.Deps.Sessions.OpenEntries(ctx, sessionID)
	if err != nil {
		return false, 0, 0, err
	}
	notify := store.CompactionNotifier{OnDone: func(before, after int) {
		compacted, beforeItems, afterItems = true, before, after
	}}
	ca := store.NewCompactionAdapter(entries, summaryModel,
		ac.Compaction.Threshold, ac.Compaction.Window, ac.Compaction.Prompt, notify)
	ca.Mode, ca.Memories = ac.Compaction.Mode, r.Deps.Memories
	if err := ca.RunCompaction(ctx, session.CompactionArgs{Force: true}); err != nil {
		return false, 0, 0, err
	}
	return compacted, beforeItems, afterItems, nil
}

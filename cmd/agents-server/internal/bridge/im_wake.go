package bridge

import (
	"context"
	"database/sql"
	"errors"

	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// DrainIMWakeups retries delivery when a receipt, connection, or account
// concurrency slot was unavailable at the end of a run.
func (r *Runner) DrainIMWakeups(ctx context.Context, accountID string) {
	sessions, err := r.Deps.IM.WakeSessions(ctx, accountID)
	if err != nil {
		logging.Ctx(ctx).Warn("listing pending IM task results", "account_id", accountID, "error", err)
		return
	}
	for _, id := range sessions {
		r.drainWakeups(ctx, id)
	}
}

// A missing binding or revoked grant retires the debt. A disconnected socket
// or a failed lookup may be temporary, so keep the original request then.
func wakeRevoked(err error) bool {
	return errors.Is(err, store.ErrIMAccess) || errors.Is(err, store.ErrIMRelay) || errors.Is(err, ErrIMBinding) ||
		errors.Is(err, store.ErrNotFound) || errors.Is(err, sql.ErrNoRows)
}

func (r *Runner) checkWakeParent(ctx context.Context, root *store.IMRun) error {
	a, err := r.Deps.IM.CheckAccount(ctx, root.AccountID, root.Version)
	if err != nil {
		return err
	}
	cfg, err := r.Deps.AgentConfigs.Get(ctx, root.AgentConfigID)
	if err != nil {
		return err
	}
	if cfg.UpdatedAt.After(root.CreatedAt) {
		return store.ErrIMAccess
	}
	if root.Source != "peer" {
		return nil
	}
	g, err := r.Deps.IM.Relay(ctx, a.TeamID, root.ChannelID, root.ThreadTS)
	if err != nil {
		return err
	}
	if g.Stopped || g.Generation != root.Generation {
		return store.ErrIMRelay
	}
	sender, err := r.Deps.IM.GetRun(ctx, root.ParentID)
	if err != nil {
		return err
	}
	if sender.AccountID != root.SenderID || sender.Generation != root.Generation || sender.Withheld {
		return store.ErrIMRelay
	}
	_, err = r.Deps.IM.CheckAccount(ctx, sender.AccountID, sender.Version)
	return err
}

func (r *Runner) wakeIM(ctx context.Context, sid string, in store.Inherit, batch []store.Wakeup, text string) {
	cancel := func() {
		for _, w := range batch {
			r.cancelWakeup(ctx, w.SourceID, w.Attempt)
		}
	}
	root, err := r.Deps.IM.GetRun(ctx, in.IMParentRunID)
	if errors.Is(err, store.ErrNotFound) {
		cancel()
		return
	}
	if err != nil {
		return
	}
	if root.Withheld {
		cancel()
		return
	}
	switch root.Status {
	case "running", "paused":
		return
	case "completed":
	default:
		cancel()
		return
	}
	if err := r.checkWakeParent(ctx, root); err != nil {
		if wakeRevoked(err) {
			cancel()
		}
		return
	}
	sess, err := r.Deps.Sessions.Get(ctx, sid)
	if err != nil {
		return
	}
	if sess.Gen != root.SessionGen || sess.WorkspaceID != in.WorkspaceID || root.AgentConfigID != in.AgentConfigID || sess.Detached() || root.SessionID != sid {
		cancel()
		return
	}
	dest, thread := root.Destination, root.ThreadTS
	if root.Source == "schedule" || root.Source == "followup" {
		scheduled, err := r.Deps.IM.GetScheduleRun(ctx, root.ScheduleRunID)
		if errors.Is(err, store.ErrNotFound) {
			cancel()
			return
		}
		if err != nil {
			return
		}
		switch scheduled.Status {
		case "failed":
			// An owner can retry a failed opening post or later fragment.
			// A failed execution with no delivery plan can never publish.
			if scheduled.FirstPostID == "" {
				cancel()
			}
			return
		case "silent", "abandoned", "skipped", "cancelled":
			cancel()
			return
		case "posted":
			dest, thread = "thread", scheduled.ThreadTS
		default:
			return
		}
	}
	im, err := r.imParent(ctx, sess, root.ID)
	if err != nil {
		if wakeRevoked(err) {
			cancel()
		}
		return
	}
	// The first receipt may have bound the generation since the initial read.
	root = im.run
	row := &store.IMRun{ID: store.NewID(), SessionID: sid, SessionGen: sess.Gen, PlaceID: root.PlaceID, AccountID: root.AccountID,
		AgentConfigID: root.AgentConfigID, Source: "wake", ParentID: root.ID, Initiator: root.Initiator, Version: root.Version,
		ChannelID: root.ChannelID, ThreadTS: thread, Generation: root.Generation, Destination: dest, InputID: batch[0].ID,
		Input: text, Original: text, Proactive: root.Proactive}
	_, err = r.startRunReserved(row.ID, sid, in.AgentConfigID, in.WorkspaceID, RunInput{Text: text, im: true, WithholdTrust: true}, root.ID, nil, nil, func() error {
		if paused, err := r.pausedOnApproval(ctx, sid); err != nil {
			return err
		} else if paused {
			return ErrSessionAwaitingApproval
		}
		return r.Deps.IM.ClaimWake(ctx, row, batch)
	})
	if wakeRevoked(err) {
		cancel()
	}
}

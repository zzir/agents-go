package im

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

type settlement struct {
	run            *store.IMRun
	status, result string
	posts          []store.IMOutbound
}

// A transaction fills in post IDs, file plans and approval tokens even if it rolls back.
func (s *Service) writeSettlement(ctx context.Context, work settlement) error {
	posts := slices.Clone(work.posts)
	if work.run.DirectRequest() && work.status == "failed" && len(posts) == 1 {
		// Scheduling may already have succeeded before the model failed to
		// reply. Keep safety notices and never advise a duplicate request.
		t, err := s.db.PendingFollowupForRun(ctx, work.run)
		if err != nil {
			return err
		}
		if t != nil {
			receipt := "Your follow-up was scheduled. " + bridge.FollowupKind(t.FixedMessage) + " · " +
				bridge.FollowupDestination(t.PostToChannel) + " · " + bridge.FollowupTime(t, work.run.RequestZone) + "."
			if posts[0].Kind == "error" {
				posts = nil
				receipt += " I couldn’t finish the rest of the reply."
			}
			posts = append(posts, store.IMOutbound{Kind: "reply", Text: receipt})
		}
	}
	for i := range posts {
		if file := posts[i].File; file != nil {
			plan := *file
			posts[i].File = &plan
		}
		if card := posts[i].Approval; card != nil {
			approval := *card
			posts[i].Approval = &approval
		}
	}
	if err := s.db.SettleSegment(ctx, work.run, work.status, work.result, posts); err != nil {
		return err
	}
	if work.status == "paused" && work.run.DirectRequest() {
		s.wakeApprovalClock()
	}
	s.executionChanged(ctx, work.run.AccountID, work.run.SessionID, work.run.ScheduleRunID)
	return nil
}

func (s *Service) settle(ctx context.Context, work settlement) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err := s.writeSettlement(ctx, work)
	if retrySettlement(err) && ctx.Err() == nil {
		logging.Ctx(ctx).Warn("Retrying IM outcome write", "run_id", work.run.ID)
		err = s.writeSettlement(ctx, work)
	}
	if retrySettlement(err) {
		s.deferSettlement(ctx, work)
	} else if err != nil {
		logging.Ctx(ctx).Warn("IM outcome no longer applies", "run_id", work.run.ID)
	}
	return err
}

func retrySettlement(err error) bool {
	return err != nil && !errors.Is(err, store.ErrIMConflict) && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrIMAccess)
}

func (s *Service) deferSettlement(ctx context.Context, work settlement) {
	r := *work.run
	r.Input, r.Original, r.Injections, r.Result = "", "", nil, ""
	work.run = &r
	s.mu.Lock()
	if s.unsettled == nil {
		s.unsettled = make(map[string]*settlement)
	}
	s.unsettled[r.ID] = &work
	s.mu.Unlock()
	logging.Ctx(ctx).Error("IM outcome pending recovery", "run_id", r.ID, "account_id", r.AccountID, "pause", r.Pause)
}

// Only failed local writes are eligible. An old running row alone says
// nothing about whether a tool is still executing.
func (s *Service) recoverSettlements(ctx context.Context) {
	s.mu.RLock()
	batch := maps.Clone(s.unsettled)
	s.mu.RUnlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for id, work := range batch {
		if ctx.Err() != nil {
			return
		}
		err := s.recoverSettlement(ctx, *work)
		if retrySettlement(err) {
			logging.Ctx(ctx).Warn("IM outcome recovery deferred", "run_id", id)
			continue
		}
		if err != nil {
			logging.Ctx(ctx).Warn("IM outcome no longer applies", "run_id", id)
		}
		s.mu.Lock()
		if s.unsettled[id] == work {
			delete(s.unsettled, id)
		}
		s.mu.Unlock()
	}
}

func (s *Service) recoverSettlement(ctx context.Context, work settlement) error {
	if work.status == "" {
		r, err := s.db.GetRun(ctx, work.run.ID)
		if err != nil {
			return err
		}
		if live, ok := s.runner.Hub().ActiveRunForSession(r.SessionID); ok && live == r.ID {
			return errors.New("IM run still active")
		}
		work, err = s.recoveryOutcome(ctx, r)
		if err != nil || work.run == nil {
			return err
		}
	}
	return s.writeSettlement(ctx, work)
}

// Without a checked result, only a durable approval can restore a pause.
func (s *Service) recoveryOutcome(ctx context.Context, r *store.IMRun) (settlement, error) {
	if r.Status != "running" && r.Status != "paused" {
		return settlement{}, nil
	}
	_, err := s.runner.Deps.PendingApprovals.Get(ctx, r.ID)
	switch {
	case err == nil && r.Status != "paused":
		return s.planOutcome(ctx, r, &bridge.RunOutcome{RunID: r.ID, SessionID: r.SessionID, Interrupted: true}), nil
	case errors.Is(err, store.ErrNotFound):
		if s.automaticReply(ctx, r) {
			return settlement{run: r, status: "interrupted"}, nil
		}
		return settlement{run: r, status: "interrupted", posts: []store.IMOutbound{{Kind: "error", Text: interruptedReply}}}, nil
	default:
		return settlement{}, err
	}
}

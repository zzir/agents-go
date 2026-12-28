package bridge

import (
	"context"
	"hash/fnv"
	"slices"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// PendingCall is one decision a person is waited on for.
type PendingCall struct {
	// RequesterConfirmation reserves confirmation for the requesting Slack member.
	RequesterConfirmation bool   `json:"requester_confirmation,omitempty"`
	ApprovalID            string `json:"approval_id,omitempty"`
	ToolCallID            string `json:"tool_call_id"`
	ToolName              string `json:"tool_name"`
	// Kind is "step" for a workflow step waiting to start, empty for a tool call.
	Kind  string `json:"kind,omitempty"`
	RunID string `json:"run_id"`
	// SessionID is the conversation to open; a task's call names its parent
	// conversation.
	SessionID string `json:"session_id"`
	// IMScheduleAccountID identifies the Slack connection for an unpublished scheduled message.
	IMScheduleAccountID string    `json:"im_schedule_account_id,omitempty"`
	TaskID              string    `json:"task_id,omitempty"`
	TaskLabel           string    `json:"task_label,omitempty"`
	CreatedAt           time.Time `json:"created_at"`
	// ExpiresAt is when the wait ends unanswered; absent when approvals do not expire.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// SessionState is one conversation's derived status and what it waits on.
type SessionState struct {
	Status    string
	LiveRunID string
	Pending   []PendingCall
}

// Wire is the state as GET /sessions and session.status carry it.
func (s SessionState) Wire(sessionID string) protocol.SessionStatus {
	out := protocol.SessionStatus{
		SessionID: sessionID, Status: s.Status, LiveRunID: s.LiveRunID, PendingCount: len(s.Pending),
	}
	if len(s.Pending) > 0 {
		out.OldestPendingAt = &s.Pending[0].CreatedAt
	}
	return out
}

// sessionSignals is what a status is derived from, per conversation.
type sessionSignals struct {
	pending                  []PendingCall
	waiting, working, failed bool
}

// SessionStates answers the status of any conversation SessionStatuses covered.
type SessionStates struct {
	signals map[string]*sessionSignals
	live    map[string]string
}

// Of derives one conversation's state, highest priority first: a decision
// waited on, live work, a run that ended in error, idle.
func (s SessionStates) Of(sessionID string) SessionState {
	sig := s.signals[sessionID]
	if sig == nil {
		sig = &sessionSignals{}
	}
	out := SessionState{LiveRunID: s.live[sessionID], Pending: sig.pending}
	switch {
	case sig.waiting || slices.ContainsFunc(sig.pending, func(call PendingCall) bool { return !call.RequesterConfirmation }):
		out.Status = protocol.SessionRequiresAction
	case len(sig.pending) > 0:
		out.Status = protocol.SessionAwaitingRequester
	case out.LiveRunID != "" || sig.working:
		out.Status = protocol.SessionRunning
	case sig.failed:
		out.Status = protocol.SessionFailed
	default:
		out.Status = protocol.SessionIdle
	}
	return out
}

// Pending lists every decision the covered conversations wait on, oldest first.
func (s SessionStates) Pending() []PendingCall {
	out := []PendingCall{}
	for _, sig := range s.signals {
		out = append(out, sig.pending...)
	}
	slices.SortStableFunc(out, func(a, b PendingCall) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return out
}

// SessionStatuses derives status for an owner's conversations, including
// approvals before the first scheduled Slack post — invariant 3.
func (r *Runner) SessionStatuses(ctx context.Context, ownerID string, ids []string) (SessionStates, error) {
	states := SessionStates{signals: map[string]*sessionSignals{}, live: r.hub.liveBySession()}
	of := func(id string) *sessionSignals {
		if states.signals[id] == nil {
			states.signals[id] = &sessionSignals{}
		}
		return states.signals[id]
	}

	open, err := r.Deps.PendingApprovals.ListOpen(ctx, ownerID, ids)
	if err != nil {
		return states, err
	}
	ttl := time.Duration(r.Deps.SettingReader.Int(ctx, settings.KeyApprovalTTLMinutes)) * time.Minute
	offPath := map[string]map[string]bool{}
	for i := range open {
		a := &open[i]
		// A pause whose run was branched away is out of view — invariant 19.
		if a.TaskID == "" {
			off, read := offPath[a.SessionID]
			if !read {
				entries, err := r.Deps.Sessions.OpenEntries(ctx, a.SessionID)
				if err != nil {
					return states, err
				}
				if off, err = entries.RunsOffPath(ctx); err != nil {
					return states, err
				}
				offPath[a.SessionID] = off
			}
			if off[a.RunID] {
				continue
			}
		}
		sig := of(a.OpenSessionID)
		calls := a.Calls()
		deadline := approvalDeadline(a.CreatedAt, ttl, calls)
		for _, c := range calls {
			call := PendingCall{
				RequesterConfirmation: c.RequesterConfirmation, ApprovalID: c.ApprovalID, ToolCallID: c.ToolCallID, ToolName: c.ToolName, Kind: a.Kind, RunID: a.RunID,
				SessionID: a.OpenSessionID, IMScheduleAccountID: a.IMScheduleAccountID,
				TaskID: a.TaskID, TaskLabel: a.TaskLabel, CreatedAt: a.CreatedAt,
			}
			if !deadline.IsZero() {
				call.ExpiresAt = &deadline
			}
			sig.pending = append(sig.pending, call)
		}
	}
	rows, err := r.Deps.Tasks.LiveSignals(ctx, ownerID, ids)
	if err != nil {
		return states, err
	}
	for _, t := range rows {
		switch t.Status {
		case protocol.TaskInputRequired:
			of(t.ParentSessionID).waiting = true
		case protocol.TaskWorking:
			of(t.ParentSessionID).working = true
		}
	}
	failed, err := r.Deps.Sessions.EndedInError(ctx, ownerID, ids)
	if err != nil {
		return states, err
	}
	for id := range failed {
		of(id).failed = true
	}
	return states, nil
}

// statusStripes bounds the locks that order one conversation's status broadcasts.
const statusStripes = 32

// PublishSessionStatus derives the conversation's status and broadcasts it to
// its owner's connections; a task's hidden session reports its parent.
func (r *Runner) PublishSessionStatus(ctx context.Context, sessionID string) {
	// A server shutting down has nobody to tell, and soon no database to ask.
	if r.OnBroadcast == nil || sessionID == "" || r.hub.rootCtx.Err() != nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	if meta, err := r.taskMeta(ctx, sessionID); err == nil && meta != nil && meta.ParentSessionID != "" {
		sessionID = meta.ParentSessionID
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(sessionID))
	mu := &r.statusMu[h.Sum32()%statusStripes]
	mu.Lock()
	defer mu.Unlock()
	states, err := r.SessionStatuses(ctx, store.EveryOwner, []string{sessionID})
	if err != nil {
		logging.Ctx(ctx).Warn("deriving session status", "error", err, "session_id", sessionID)
		return
	}
	env, err := protocol.NewEnvelope(protocol.EventSessionStatus, states.Of(sessionID).Wire(sessionID))
	if err != nil {
		return
	}
	r.OnBroadcast(ctx, env, "", sessionID)
}

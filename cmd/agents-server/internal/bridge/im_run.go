package bridge

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// ErrIMBinding rejects a change to a Slack session's origin, destination or binding.
var ErrIMBinding = errors.New("this operation is unavailable in a Slack session")

// IMRuntime is the live installation behind a stored IM run. A runner
// without one can still serve ordinary sessions.
type IMRuntime interface {
	CheckRun(context.Context, *store.IMRun) error
	ReadImages(context.Context, *store.IMRun) ([]IMImage, error)
	ScheduleFollowup(context.Context, *store.IMRun, *store.IMSchedule) error
	CancelFollowup(context.Context, *store.IMRun, string) error
	StopRelay(context.Context, string)
	RecordOutcome(*RunOutcome)
}

// imExecution is resolved from the stored session and run at every segment.
// Only a workbench launch has no run yet when its grants are checked.
type imExecution struct {
	account    *store.IMAccount
	place      *store.IMPlace
	thread     *store.IMConversation
	run        *store.IMRun
	wakeParent *store.IMRun
	fixed      bool

	// Sibling tools can select work or record successful additions concurrently.
	memoryMu  sync.Mutex
	work      []string // nil until a review or a direct write with separate work
	additions map[string]bool
}

func (r *Runner) imAccess(ctx context.Context, sess *store.Session) (*imExecution, error) {
	if sess.Detached() || sess.IMAccountID == "" || sess.IMPlaceID == "" {
		return nil, ErrIMBinding
	}
	db := r.Deps.IM
	a, err := db.GetAccount(ctx, sess.IMAccountID)
	if err != nil {
		return nil, err
	}
	if a.OwnerID != sess.OwnerID {
		return nil, store.ErrIMAccess
	}
	if _, err = db.CheckAccount(ctx, a.ID, a.Version); err != nil {
		return nil, err
	}
	p, err := db.GetPlace(ctx, sess.IMPlaceID)
	if err != nil {
		return nil, err
	}
	if p.AccountID != a.ID || p.ChannelID == "" {
		return nil, store.ErrIMAccess
	}
	switch sess.IMKind {
	case "derived", "schedule":
		thread := &store.IMConversation{SessionID: sess.ID, SessionGen: sess.Gen, PlaceID: p.ID}
		return &imExecution{account: a, place: p, thread: thread}, nil
	case "thread":
	default:
		return nil, store.ErrIMAccess
	}
	thread, err := db.Conversation(ctx, sess.ID)
	if err != nil {
		return nil, err
	}
	if thread.PlaceID != p.ID || thread.SessionGen != sess.Gen || thread.ThreadTS == "" {
		return nil, store.ErrIMAccess
	}
	return &imExecution{account: a, place: p, thread: thread}, nil
}

// A public resume, retry or wake needs the original destination and live
// access. Keep transient Slack errors distinct from a revoked grant.
func (r *Runner) checkIMRun(ctx context.Context, im *imExecution) error {
	row := im.run
	if row.Destination == "local" {
		return nil
	}
	if r.IM == nil || row.ChannelID != im.place.ChannelID || (row.Destination == "thread" && row.ThreadTS != im.thread.ThreadTS) {
		return store.ErrIMAccess
	}
	return r.IM.CheckRun(ctx, row)
}

// A segment needs the current running grant even if approval already rebuilt the agent.
func (r *Runner) segmentIM(ctx context.Context, sess *store.Session, info RunInfo, built *BuildResult) (*imExecution, error) {
	if !sess.IsIM() {
		return nil, nil
	}
	im, err := r.execution(ctx, sess, info.RunID, info.AgentConfigID, info.WorkspaceID)
	if (info.Task != nil) != (sess.IMKind == "task") || sess.OwnerID != info.OwnerID ||
		im != nil && (im.run.Status != "running" || built != nil && built.im == nil) {
		return im, store.ErrIMAccess
	}
	return im, err
}

// execution refuses a missing or stale IM run, including after a restart.
func (r *Runner) execution(ctx context.Context, sess *store.Session, runID, agentID, workspaceID string) (*imExecution, error) {
	if sess.IMKind == "task" {
		return r.imTaskExecution(ctx, sess, runID, agentID, workspaceID)
	}
	im, err := r.imAccess(ctx, sess)
	if err != nil {
		return nil, err
	}
	row, err := r.Deps.IM.GetRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	if row.Withheld {
		return nil, store.ErrNotFound
	}
	if row.AccountID != im.account.ID || row.SessionID != sess.ID || row.SessionGen != sess.Gen ||
		row.PlaceID != im.place.ID || row.Version != im.account.Version || agentID != im.account.AgentConfigID ||
		agentID != row.AgentConfigID || workspaceID != sess.WorkspaceID {
		return nil, store.ErrIMAccess
	}
	switch row.Destination {
	case "thread":
		if sess.IMKind != "thread" || row.ThreadTS != im.thread.ThreadTS || row.ChannelID != im.place.ChannelID {
			return nil, store.ErrIMAccess
		}
		switch row.Source {
		case "slack", "peer":
		case "wake":
			if row.Proactive && im.account.ResponseMode == "active" && !im.place.DM {
				im.wakeParent, err = r.Deps.IM.GetRun(ctx, row.ParentID)
				if err != nil {
					return nil, err
				}
			}
		case "followup":
			if err := r.checkFollowup(ctx, im, row); err != nil {
				return nil, err
			}
		default:
			return nil, store.ErrIMAccess
		}
	case "root":
		if row.Source != "schedule" || sess.IMKind != "schedule" || !sess.Hidden || row.ThreadTS != "" || row.ChannelID != im.place.ChannelID || row.ScheduleRunID == "" {
			return nil, store.ErrIMAccess
		}
		if err := r.bindScheduledMessage(ctx, im, row); err != nil {
			return nil, err
		}
	case "local":
		derived := row.Source == "session" && sess.IMKind == "derived"
		if sess.IMKind == "schedule" || (row.Source != "workbench" && row.Source != "wake" && !derived) {
			return nil, store.ErrIMAccess
		}
	default:
		return nil, store.ErrIMAccess
	}
	im.run = row
	return im, nil
}

// A follow-up is proactive even though it uses an existing thread. Bind
// each segment, including a resumed approval, to the single claimed fire.
func (r *Runner) checkFollowup(ctx context.Context, im *imExecution, row *store.IMRun) error {
	if !row.Proactive || row.AllowRelay || row.ScheduleRunID == "" || row.InputID != row.ScheduleRunID ||
		row.Generation != "" || (im.place.DM && row.Initiator != im.place.UserID) || (!im.place.DM && row.Initiator != "") {
		return store.ErrIMAccess
	}
	return r.bindScheduledMessage(ctx, im, row)
}

func (r *Runner) bindScheduledMessage(ctx context.Context, im *imExecution, row *store.IMRun) error {
	fire, err := r.Deps.IM.GetScheduleRun(ctx, row.ScheduleRunID)
	if err != nil {
		return err
	}
	if fire.RunID != row.ID || fire.OwnerID != im.account.OwnerID || fire.AccountID != row.AccountID ||
		fire.SessionID != row.SessionID || fire.SessionGen != row.SessionGen || fire.ChannelID != row.ChannelID ||
		fire.ThreadTS != row.ThreadTS || fire.UserID != row.Initiator || fire.DM != im.place.DM || fire.Version != row.Version ||
		fire.Status != row.Status || fire.AllowRelay != row.AllowRelay {
		return store.ErrIMAccess
	}
	if row.Source == "followup" && (fire.FireKey != "once" || fire.Manual || fire.PostToChannel) {
		return store.ErrIMAccess
	}
	if fire.FixedMessage {
		if fire.FireKey != "once" || fire.Manual || fire.AllowRelay || fire.Brief != row.Original ||
			!store.ValidReminder(fire.Brief, fire.Silent) || fire.PostToChannel != (row.Destination == "root") {
			return store.ErrIMAccess
		}
		im.fixed = true
	}
	return nil
}

// StartIMRun reserves the hub slot before claiming a durable Slack receipt.
// It never abandons a pause, even if one landed while the request was queued.
func (r *Runner) StartIMRun(runID, sessionID, agentID, workspaceID, text string, claim func() error) (string, error) {
	if claim == nil {
		return "", ErrIMBinding
	}
	input := RunInput{Text: text, WithholdTrust: true, im: true}
	return r.startRunReserved(runID, sessionID, agentID, workspaceID, input, "", nil, func() error {
		paused, err := r.pausedOnApproval(r.hub.rootCtx, sessionID)
		if err != nil {
			return err
		}
		if paused {
			return ErrSessionAwaitingApproval
		}
		return claim()
	})
}

func (r *Runner) startLocal(ctx context.Context, sess *store.Session, agentID, workspaceID string, input RunInput, onDone func(*RunOutcome)) (string, error) {
	if sess.Hidden || (sess.IMKind != "thread" && sess.IMKind != "derived") {
		return "", ErrIMBinding
	}
	if input.Intent != "local" || strings.TrimSpace(input.Text) == "" && len(input.AttachmentIDs) == 0 {
		return "", fmt.Errorf("%w: send a new message with local intent", ErrIMBinding)
	}
	im, err := r.imAccess(ctx, sess)
	if err != nil {
		return "", err
	}
	if agentID != "" && agentID != im.account.AgentConfigID {
		return "", ErrIMBinding
	}
	if err := r.prepareAttachments(ctx, &input, sess.OwnerID, im.account.AgentConfigID); err != nil {
		return "", err
	}
	owner, err := r.Deps.Users.ByID(ctx, sess.OwnerID)
	if err != nil {
		return "", err
	}
	row := &store.IMRun{ID: store.NewID(), AccountID: im.account.ID, SessionID: sess.ID, SessionGen: sess.Gen, AgentConfigID: im.account.AgentConfigID, Original: input.Text,
		InputID: cmp.Or(input.InputID, store.NewID()), Input: workbenchInput(owner, input.Text), Version: im.account.Version}
	input.Text, input.WithholdTrust, input.im = row.Input, true, true
	return r.startRunReserved(row.ID, sess.ID, row.AgentConfigID, workspaceID, input, "", onDone, func() error {
		if _, err := r.Deps.IM.CheckAccount(ctx, im.account.ID, im.account.Version); err != nil {
			return err
		}
		waiting, err := r.Deps.PendingApprovals.ListBySession(ctx, sess.ID)
		if err != nil {
			return err
		}
		if len(waiting) != 0 || input.AbandonRunID != "" {
			if len(waiting) != 1 || waiting[0].RunID != input.AbandonRunID || !r.abandonApproval(ctx, &waiting[0], protocol.RunCancelSuperseded) {
				return ErrSessionAwaitingApproval
			}
		}
		return r.Deps.IM.StartLocal(ctx, row)
	})
}

func workbenchInput(owner *store.User, text string) string {
	name := strings.Join(strings.Fields(owner.Name), " ")
	return fmt.Sprintf("[%s · workbench · %s]\n%s", cmp.Or(name, "Owner"), time.Now().UTC().Format("2006-01-02 15:04 UTC"), text)
}

func (r *Runner) imOutcome(res *RunOutcome) {
	if r.IM == nil {
		return
	}
	r.guarded(res.RunID, "IM outcome", func() { r.IM.RecordOutcome(res) })
	if (res.Cancelled || res.ErrCode != "" || res.ErrMessage != "") && res.CancelReason != protocol.RunCancelShutdown {
		r.guarded(res.RunID, "stop IM children", func() { r.stopIMChildren(r.hub.rootCtx, res) })
	}
}

func (im *imExecution) announce(e *protocol.RunStarted) {
	if im == nil {
		return
	}
	row := im.run
	e.Origin, e.Source, e.Destination = "im", row.Source, row.Destination
	e.Proactive = row.Proactive
	e.InputID, e.ChannelID, e.Initiator = cmp.Or(row.InputID, row.InboundID), im.place.ChannelID, row.Initiator
}

// InjectInput validates the direction of a message against the actual live run.
// A local draft must never become public just because a Slack run started.
func (r *Runner) InjectInput(ctx context.Context, info RunInfo, queue, intent, inputID, text string) (bool, error) {
	sess, err := r.Deps.Sessions.Get(ctx, info.SessionID)
	if err != nil {
		return false, err
	}
	if !sess.IsIM() {
		return r.hub.Inject(info.RunID, queue, text)
	}
	ctrl := r.hub.control(info.RunID)
	if info.Status != RunRunning || ctrl == nil {
		return false, nil
	}
	im, err := r.execution(ctx, sess, info.RunID, info.AgentConfigID, info.WorkspaceID)
	if err != nil {
		return false, err
	}
	if im.run.Source == "task" || im.run.Destination == "root" ||
		(im.run.Destination == "thread" && (intent != "slack" || queue != protocol.InjectQueueSteer)) ||
		(im.run.Destination == "local" && intent != "local") {
		return false, ErrIMBinding
	}
	owner, err := r.Deps.Users.ByID(ctx, sess.OwnerID)
	if err != nil {
		return false, err
	}
	id := store.NewID()
	// Distinct server references survive the SDK's text-only pending-input queue.
	// No client text, including a purported reference, grants any authority.
	in := store.IMInjection{ID: id, InputID: cmp.Or(inputID, id), Queue: queue, Initiator: owner.ID, Original: text, Input: workbenchInput(owner, "[input "+id+"]\n"+text)}
	if err := r.Deps.IM.RecordInjection(ctx, im.run, in); err != nil {
		return false, err
	}
	if r.hub.control(info.RunID) != ctrl {
		return false, nil
	}
	return injectControl(ctrl, queue, in.Input)
}

// injectionID correlates the SDK event with the recorded request on this run.
// Equal user text sent twice has two distinct recorded input references.
func (r *Runner) injectionID(runID, input string) string {
	if !strings.Contains(input, " · workbench · ") {
		return ""
	}
	row, err := r.Deps.IM.GetRun(r.hub.rootCtx, runID)
	if err != nil {
		return ""
	}
	for _, in := range row.Injections {
		if in.Input == input {
			return in.InputID
		}
	}
	return ""
}

// A restart leaves a durable pause without a hub record. Only IM runs use
// this fallback, and a task approval must be stopped through the task itself.
func (r *Runner) stopRestoredIMApproval(ctx context.Context, pending *store.PendingApproval) {
	sess, err := r.Deps.Sessions.Get(ctx, pending.SessionID)
	if err != nil || !sess.IsIM() {
		return
	}
	if sess.IMKind != "task" {
		r.abandonApproval(ctx, pending, protocol.RunCancelStopped)
		return
	}
	if task, err := r.Deps.Tasks.ByChildSession(ctx, sess.ID); err == nil && task.RunID == pending.RunID {
		_, _ = r.StopTask(task.ID, false)
	}
}

// CancelIMRun stops work that has lost its authorization. A paused
// run may have no live hub record after a restart.
func (r *Runner) CancelIMRun(ctx context.Context, runID string) {
	if r.hub.Cancel(runID) {
		r.hub.waitDone(runID, time.Now().Add(approvalSettleTimeout))
	}
	if p, err := r.Deps.PendingApprovals.Get(ctx, runID); err == nil {
		r.abandonApproval(ctx, p, protocol.RunCancelStopped)
	}
}

func (r *Runner) imCancelled(p *store.PendingApproval, reason string) {
	out := &RunOutcome{RunID: p.RunID, SessionID: p.SessionID, Cancelled: true, CancelReason: reason}
	for _, call := range p.ParsedToolCalls() {
		if call.MemoryTool() {
			out.MemoryReview = true
			break
		}
	}
	r.imOutcome(out)
}

package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"

	"github.com/zzir/agents-go/cmd/agents-server/internal/management"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/agents/tasks"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/sandboxes"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// EventSink receives protocol envelopes emitted during a streamed run.
type EventSink func(env *protocol.Envelope)

// Runner executes streamed agent runs; lifecycle, cancellation, buffering and
// fan-out are the hub's, so a run outlives the connection that started it.
type Runner struct {
	// CloseTerminals retires workspace terminals after a reviewed sandbox change.
	CloseTerminals func(string, int64)
	// IM is attached once at startup, before recovery or any launch.
	IM   IMRuntime
	db   *bun.DB
	Deps *AgentDeps
	hub  *RunHub
	// tasks owns the background-task lifecycle. It keeps no wake-up state: the
	// debt lives in wakeups (waker.go).
	tasks *tasks.Manager
	// taskRows is the task table as the manager's tasks.Store.
	taskRows *store.TaskAdapter
	// commands holds the background commands this process runs (invariant 96).
	commands commandRuns
	// triggers pays a trigger's waiting deliveries when the waker drains; set
	// by NewTriggerScheduler, nil without one.
	triggers *TriggerScheduler

	// OnRunAttach, when set, runs with the run id right after a run registers,
	// before any publish (invariant 14). Wired once at bootstrap, read unsynchronized.
	OnRunAttach func(runID string)
	// OnBroadcast, when set, delivers an event about sessionID to every
	// connection of its owner NOT attached to exceptRunID's stream ("" = all) —
	// invariant 37. Wired like OnRunAttach; ctx carries the logger, not a cancellation.
	OnBroadcast func(ctx context.Context, env *protocol.Envelope, exceptRunID, sessionID string)

	// statusMu serializes one conversation's status broadcasts (PublishSessionStatus).
	statusMu [statusStripes]sync.Mutex
}

// NewRunner creates a Runner backed by the given database and agent
// dependencies, refusing a set missing a required one (invariant 104);
// rootCtx scopes every run's lifetime (see RunHub).
func NewRunner(rootCtx context.Context, db *bun.DB, deps *AgentDeps) (*Runner, error) {
	if db == nil || deps == nil {
		return nil, errors.New("bridge: NewRunner needs a database and its dependencies")
	}
	if err := deps.validate(); err != nil {
		return nil, err
	}
	taskRows := store.NewTaskAdapter(deps.Tasks)
	r := &Runner{
		db:       db,
		Deps:     deps,
		hub:      NewRunHub(rootCtx),
		taskRows: taskRows,
	}
	r.tasks = tasks.New(tasks.Config{
		Store: taskRows,
		Sessions: store.NewSessionRepoAdapter(deps.Sessions, func(ref session.Ref) session.Storage {
			return store.NewEntryStoreFor(db, ref)
		}),
		Resolver:          r.resolveTask,
		Launcher:          r.launchTask,
		Stopper:           r.stopTaskRun,
		OnFinished:        r.taskFinished,
		OnResultDelivered: r.taskResultDelivered,
		// The per-parent cap is a live setting and the manager its one gate —
		// decisions §5.118.
		MaxConcurrentPerParent: func() int { return deps.SettingReader.Int(rootCtx, settings.KeyMaxTasksPerSession) },
		OnTaskUpdate:           r.onTaskUpdate,
		NewID:                  store.NewID,
		// A command cannot resume from where it stopped: one attempt.
		MaxAttemptsFor: maxAttemptsFor,
		// A workflow execution is a task of several runs; this is what
		// moves it from step to step.
		Continue: r.continueTask,
		// …and this is how task_status says where one stands.
		DescribeState: describeTaskState,
	})
	return r, nil
}

// keepChecklist keeps a run's checklist, its latest state, under the session
// of the run that wrote it (invariant 91).
func (r *Runner) keepChecklist(ctx context.Context, sessionID, ownerID, markdown string) error {
	ref, err := store.RefFor(ctx, r.db, sessionID)
	if err != nil {
		return err
	}
	sc := store.SessionMemoryScope(ref)
	return r.Deps.Memories.Upsert(ctx, &store.Memory{
		ScopeKind: sc.Kind, ScopeID: sc.ID, Gen: sc.Gen, Key: store.ChecklistKey, Content: markdown,
		Metadata: store.ChecklistSource, WrittenBy: store.MemoryWrittenByModel, OwnerID: ownerID,
	}, nil)
}

// Hub exposes the run hub so handlers can subscribe to run events, query
// status, and cancel runs.
func (r *Runner) Hub() *RunHub { return r.hub }

// RunOutcome is how one run SEGMENT ended: the final text, the failure, or a
// pause on an approval. finishResult derives it from the SDK's agents.RunResult.
type RunOutcome struct {
	FinalText string
	RunID     string
	SessionID string
	// ErrCode/ErrMessage mirror the run.error event.
	ErrCode        string
	ErrMessage     string
	GuardrailStage agents.GuardrailStage
	// Cancelled mirrors the run.cancelled event (no final output, no error);
	// CancelReason is the event's reason.
	Cancelled    bool
	CancelReason string
	// Interrupted is a pause on an approval, already recorded when it is set.
	Interrupted bool
	// ChatReply is the checked output of a terminal reply_to_chat call.
	ChatReply string
	// MemoryReview leaves the acknowledgement to the original approval status.
	MemoryReview bool
}

// StartRun registers a new run for the session and launches it in the
// background under the hub's root context, returning the run id (subscribe via
// Hub()); onDone, if non-nil, fires once when the run terminates.
// ErrSessionBusy when a run is live; a run paused for approval is abandoned
// first — invariant 19.
func (r *Runner) StartRun(sessionID, agentConfigID, workspaceID string, input RunInput, onDone func(*RunOutcome)) (string, error) {
	sess, err := r.Deps.Sessions.Get(r.hub.rootCtx, sessionID)
	if err != nil {
		return "", err
	}
	if input.Admission != nil && !sameSession(input.Admission, sess) {
		return "", store.ErrNotFound
	}
	input.Admission = sess
	if sess.IsIM() {
		return r.startLocal(r.hub.rootCtx, sess, agentConfigID, workspaceID, input, onDone)
	}
	if err := r.prepareAttachments(r.hub.rootCtx, &input, sess.OwnerID, agentConfigID); err != nil {
		return "", err
	}
	return r.startRunReserved(store.NewID(), sessionID, agentConfigID, workspaceID, input, "", onDone, func() error {
		r.abandonPaused(r.hub.rootCtx, sessionID, protocol.RunCancelSuperseded)
		return nil
	})
}

// startRunReserved launches a run under a caller-chosen id (a task's row
// carries it before the launch); reserved, when non-nil, runs once the session
// is RESERVED and before the launch, an error from it withdrawing the reservation.
func (r *Runner) startRunReserved(runID, sessionID, agentConfigID, workspaceID string, input RunInput, wakeParentRunID string, onDone func(*RunOutcome), reserved func() error) (string, error) {
	seg, ctx, plan, boundNow, err := r.reserveRun(runID, sessionID, agentConfigID, workspaceID, input.Admission)
	if err != nil {
		return "", err
	}
	if input.im != plan.im {
		err = ErrIMBinding
	} else if reserved != nil {
		err = reserved()
	}
	if err != nil {
		r.withdrawRun(runID, sessionID, seg, !input.fromOrder)
		return "", err
	}
	if r.OnRunAttach != nil {
		r.OnRunAttach(runID)
	}
	// After register+OnRunAttach: every live connection receives the announcement.
	if boundNow {
		if env, err := protocol.NewEnvelope(protocol.EventSessionWorkspaceBound, protocol.SessionWorkspaceBound{
			SessionID: sessionID, WorkspaceID: plan.workspaceID,
		}); err == nil {
			r.hub.publish(runID, env)
		}
	}
	r.launchSegment(seg, runID, sessionID, plan.im, onDone, func() *RunOutcome {
		return r.runStreamed(ctx, runID, sessionID, agentConfigID, plan.workspaceID, input, wakeParentRunID)
	})
	return runID, nil
}

// withdrawRun gives a registered run's slot back before it launched. A status
// derived while the slot was held named the run as live: publish it again.
func (r *Runner) withdrawRun(runID, sessionID string, seg *runSegment, retryOrders bool) {
	r.hub.unregister(runID, seg)
	r.PublishSessionStatus(r.hub.rootCtx, sessionID)
	// Instructions may have arrived during the reservation. No postRun follows.
	if retryOrders {
		r.drainSessionOrders(r.hub.rootCtx, sessionID)
	}
}

// An IM segment settles before the session is released. postRun and
// onDone run after release, and finalize always runs last.
func (r *Runner) launchSegment(seg *runSegment, runID, sessionID string, isIM bool, onDone func(*RunOutcome), exec func() *RunOutcome) {
	r.publishRunStatus(runID, sessionID)
	go func() {
		defer seg.finalize()
		result := r.segmentOutcome(runID, sessionID, exec)
		if isIM {
			r.imOutcome(result)
		}
		r.hub.finish(runID, result.Interrupted)
		r.guarded(runID, "postRun", func() { r.postRun(runID, sessionID, result) })
		if onDone != nil {
			r.guarded(runID, "onDone", func() { onDone(result) })
		}
		r.guarded(runID, "status", func() { r.publishRunStatus(runID, sessionID) })
	}()
}

// The preamble can panic before execStreamed has installed its own recovery.
func (r *Runner) segmentOutcome(runID, sessionID string, exec func() *RunOutcome) (out *RunOutcome) {
	defer func() {
		if p := recover(); p != nil {
			logging.Ctx(r.hub.rootCtx).Error("run segment panicked", "run_id", runID, "panic", p, "stack", string(debug.Stack()))
			out = r.panicOutcome(runID, sessionID, p)
		}
	}()
	return exec()
}

// publishRunStatus announces the conversation's status as a chat run starts
// or ends; a task's run moves its parent through task.updated instead.
func (r *Runner) publishRunStatus(runID, sessionID string) {
	if info, ok := r.hub.Info(runID); ok && info.Task != nil {
		return
	}
	r.PublishSessionStatus(r.hub.rootCtx, sessionID)
}

// guarded runs one teardown step, logging a panic instead of unwinding.
func (r *Runner) guarded(runID, step string, fn func()) {
	defer func() {
		if p := recover(); p != nil {
			logging.Ctx(r.hub.rootCtx).Error("run teardown panicked", "run_id", runID, "step", step, "panic", p, "stack", string(debug.Stack()))
		}
	}()
	fn()
}

// panicOutcome ends a segment that panicked before its own recover: run.error
// is published and the outcome mirrors it.
func (r *Runner) panicOutcome(runID, sessionID string, p any) *RunOutcome {
	msg := fmt.Sprintf("internal error: %v", p)
	if env, err := protocol.NewEnvelope(protocol.EventRunError, protocol.RunError{RunID: runID, Code: protocol.CodeInternal, Message: msg}); err == nil {
		r.hub.publish(runID, env)
	}
	return &RunOutcome{RunID: runID, SessionID: sessionID, ErrCode: protocol.CodeInternal, ErrMessage: msg}
}

// segmentSpec is what differs between a fresh segment and a resume
// continuation; execStreamed holds everything they share.
type segmentSpec struct {
	// Resumes re-announce text alone. Earlier entries already hold the images.
	input RunInput
	// wakeParentRunID is a wake-up run's lineage, stamped on every trace span
	// (see wsProcessor.parentRunID). Empty for ordinary runs and resumes.
	wakeParentRunID string
	// failCode is the fallback error code for a failed stream drain.
	failCode string
	// A non-retryable resume failure still consumes the exact approval
	// and publishes its terminal outcome through the normal run lifecycle.
	resumeErr error
	// fresh gates the fresh-run extras (session pre-check, run.agent_start,
	// title generation); a resume already did them.
	fresh bool
	// built is a resume's agent, built by the approval path; the segment
	// releases it. nil means the segment builds (and releases) its own.
	built *BuildResult
	// start launches the SDK run — agents.Run for a fresh segment,
	// agents.ResumeRun for a continuation.
	start func(ctx context.Context, agent *agents.Agent, opts agents.RunOptions) (agents.RunStream, *agents.RunControl)
}

// execStreamed executes one run segment — fresh or resumed — to completion,
// publishing events to the hub, and returns its outcome.
func (r *Runner) execStreamed(ctx context.Context, runID, sessionID, agentConfigID, workspaceID string, spec segmentSpec) (out *RunOutcome) {
	// Owned from here, whatever the segment does next — a panic included.
	if spec.built != nil {
		defer spec.built.Release()
	}
	log := logging.Ctx(ctx)
	// The run id a spawn_task inside the run records as its spawner (the trace
	// panel nests on it).
	ctx = tasks.WithParentRunID(ctx, runID)

	sendEvent := func(typ string, payload any) {
		env, err := protocol.NewEnvelope(typ, payload)
		if err != nil {
			log.Error("marshal event", "error", err, "type", typ)
			return
		}
		r.hub.publish(runID, env)
	}

	// From the hub record, as the run registered, not a second store lookup.
	info, _ := r.hub.Info(runID)
	task, ownerID := info.Task, info.OwnerID
	sess, lookupErr := r.Deps.Sessions.Get(ctx, sessionID)
	var im *imExecution
	if lookupErr == nil {
		im, lookupErr = r.segmentIM(ctx, sess, info, spec.built)
	}
	// The run's own grants, kept by run id for a resume and the tasks it spawns.
	if im != nil || r.withholdsTrust(ctx, runID, task, spec.fresh, spec.input.WithholdTrust) {
		own := r.Deps.SandboxManager.Trust().WithholdRun(trustSessionID(sessionID, task), runID)
		ctx = sandboxes.WithRunTrust(ctx, own)
	}
	started := protocol.RunStarted{
		RunID: runID, SessionID: sessionID, Input: spec.input.Text,
		InputID: spec.input.InputID, Attachments: spec.input.attachments,
	}
	im.announce(&started)
	if task != nil {
		started.ParentSessionID = task.ParentSessionID
		started.ParentRunID = task.ParentRunID
		started.TaskID = task.TaskID
		started.ToolCallID = task.ToolCallID
		started.Label = task.Label
		started.Kind = task.Kind
		started.Attempt = task.Attempt
		started.MaxAttempts = task.MaxAttempts
	}
	// A correlated send consumes a draft. A failed build cannot save unchecked input.
	pending := spec.input.InputID != ""
	if !pending {
		sendEvent(protocol.EventRunStarted, started)
	}
	sendError := func(e protocol.RunError) {
		if pending {
			e.InputID, e.SessionID = spec.input.InputID, sessionID
		}
		sendEvent(protocol.EventRunError, e)
	}

	mkResult := func() *RunOutcome {
		return &RunOutcome{RunID: runID, SessionID: sessionID}
	}
	mkErrResult := func(code, msg string) *RunOutcome {
		res := mkResult()
		res.ErrCode, res.ErrMessage = code, msg
		return res
	}

	// What the stream showed since the SDK's last write: a failure records it.
	var partial streamedPartial
	allowPromptFallback := false

	// failCancelled ends the segment as a cancellation: save the abandoned
	// turn (on its own context), then run.cancelled with who cancelled it.
	failCancelled := func(turn partialTurn) *RunOutcome {
		if allowPromptFallback {
			turn.userAttachments = spec.input.AttachmentIDs
		} else {
			turn.userInput = ""
			turn.userAttachments = nil
		}
		turn.annRole = "cancelled"
		r.savePartialTurn(turn)
		reason := protocol.RunCancelStopped
		if _, shutdown := errors.AsType[ErrShuttingDown](context.Cause(ctx)); shutdown {
			reason = protocol.RunCancelShutdown
		}
		if pending {
			sendError(protocol.RunError{RunID: runID, Code: protocol.CodeStreamError, Message: "run cancelled before start"})
		} else {
			sendEvent(protocol.EventRunCancelled, protocol.RunCancelled{RunID: runID, Reason: reason})
		}
		res := mkResult()
		res.Cancelled = true
		res.CancelReason = reason
		return res
	}

	// failLookup ends the segment on a failed session lookup: a cancel is a
	// cancel; only ErrNotFound is session_not_found (as the REST path's classify).
	failLookup := func(err error, absentMsg string) *RunOutcome {
		if isCancellation(ctx, err) {
			return failCancelled(partialTurn{sessionID: sessionID, runID: runID, userInput: spec.input.Text})
		}
		code, msg := protocol.CodeConfigError, err.Error()
		if errors.Is(err, store.ErrNotFound) {
			code, msg = protocol.CodeSessionNotFound, absentMsg
		}
		sendError(protocol.RunError{RunID: runID, Code: code, Message: msg})
		return mkErrResult(code, msg)
	}

	// failTurn persists the prompt and why the segment stopped (the SDK may not
	// have saved the turn; a failed resume consumed its row), then reports it.
	failTurn := func(model, code string, err error, partialReasoning, partialText string) *RunOutcome {
		turn := partialTurn{
			sessionID:        sessionID,
			runID:            runID,
			model:            model,
			userInput:        spec.input.Text,
			userAttachments:  spec.input.AttachmentIDs,
			injected:         partial.injected,
			partialReasoning: partialReasoning,
			partialText:      partialText,
		}
		if !allowPromptFallback {
			turn.userInput = ""
			turn.userAttachments = nil
		}
		if isCancellation(ctx, err) {
			return failCancelled(turn)
		}
		gerr := runErrorFor(runID, err, code)
		turn.annRole, turn.annMsg, turn.code = "error", err.Error(), gerr.Code
		turn.guardrail, turn.stage = gerr.Guardrail, gerr.Stage
		r.savePartialTurn(turn)
		sendError(gerr)
		result := mkErrResult(gerr.Code, err.Error())
		result.GuardrailStage = agents.GuardrailStage(gerr.Stage)
		return result
	}

	// A panic below fails THIS segment, recorded by failTurn with what the
	// stream had shown.
	defer func() {
		if p := recover(); p != nil {
			log.Error("run panicked", "run_id", runID, "panic", p, "stack", string(debug.Stack()))
			out = failTurn("", protocol.CodeInternal, fmt.Errorf("internal error: %v", p), partial.Reasoning(), partial.Text())
		}
	}()

	// A session that does not exist refuses the run; this read (RefFor for a
	// resume) is what lets EndSessionDelete lift the mark.
	if lookupErr != nil {
		return failLookup(lookupErr, "session not found: "+sessionID)
	}
	if spec.resumeErr != nil {
		return failTurn("", spec.failCode, spec.resumeErr, "", "")
	}

	// A BACKGROUND run (a task's, a workflow step's) is built without what only
	// a chat has — invariant 34.
	built := spec.built
	if built == nil {
		var err error
		var m *management.Run
		ctx, m, err = r.prepareManagement(ctx, sessionID, ownerID, agentConfigID, runID, spec.fresh && task == nil && im == nil && spec.input.Direct, nil)
		if err != nil {
			return failTurn("", protocol.CodeConfigError, err, "", "")
		}
		built, err = r.buildForRun(ctx, agentConfigID, workspaceID, task != nil, ownerID, im)
		if err == nil {
			if err = r.attachManagement(ctx, built, m); err != nil {
				built.Release()
			}
		}
		if err != nil {
			return failTurn("", protocol.CodeConfigError, err, "", "")
		}
		// This segment is the build's only holder.
		defer built.Release()
	}
	// The session THIS run writes: a task's is its own, not the parent's the
	// run context names (trustSessionID).
	built.runSessionID = sessionID
	// Secondary requests, including guardrail checks on resume, use the same authority.
	if built.management != nil {
		ctx = context.WithValue(ctx, managementRoute{}, built.management.Binding)
	} else if im != nil {
		ctx = withIMOwner(ctx, im.account.OwnerID)
	}
	freshChat := spec.fresh && task == nil && im == nil
	if freshChat && spec.input.Direct {
		built.selectSkill(spec.input.Text)
	}
	partial.reviewOutput = built.reviewOutput

	agent := built.Agent
	provider := built.Provider

	if provider == nil {
		allowPromptFallback = !pending && !built.guarded && len(spec.input.AttachmentIDs) == 0
		return failTurn(agent.Model, protocol.CodeConfigError, errors.New("no API key configured for this agent"), "", "")
	}

	sessionRef, refErr := store.RefFor(ctx, r.db, sessionID)
	if refErr != nil {
		return failLookup(refErr, "cannot resolve this session's history")
	}
	if len(spec.input.AttachmentIDs) > 0 {
		if !built.Config.Behavior.Vision {
			return failTurn(agent.Model, protocol.CodeConfigError, errVisionDisabled, "", "")
		}
		if !r.Deps.SettingReader.S3Config(ctx).Complete() {
			return failTurn(agent.Model, protocol.CodeConfigError, ErrAttachmentStorage, "", "")
		}
		// Bound NOW: a run paused on an approval can outlive the orphan reaper's grace.
		if err := r.Deps.Attachments.MarkBound(ctx, spec.input.AttachmentIDs); err != nil {
			return failTurn(agent.Model, protocol.CodePersistError, err, "", "")
		}
	}

	allowPromptFallback = !built.guarded
	if pending {
		sendEvent(protocol.EventRunStarted, started)
		pending = false
	}
	if spec.fresh {
		sendEvent(protocol.EventRunAgentStart, protocol.RunAgentStart{RunID: runID, AgentName: agent.Name, AgentConfigID: agentConfigID})
	}
	sa := store.NewEntryStoreFor(r.db, sessionRef)
	sa.SetRunID(runID)
	sa.SetModel(agent.Model)
	sa.SetProviderID(built.Config.ProviderID)
	if err := r.Deps.ContextProfiles.Save(ctx, sessionID, built.Profile); err != nil {
		log.Warn("failed to record the session's context profile", "error", err)
	}
	runCtx, tracer := newTracer(ctx, sendEvent, r.Deps.Traces, sessionID, runID, spec.wakeParentRunID, r.Deps.SettingReader.SpanDataCap(ctx), r.traceAttachmentRefs)

	runSession := wrapCompaction(sa, built, provider, sendEvent, runID, r.Deps.Memories, task != nil)

	opts := runOptionsFor(built, runSession, provider, tracer, trustSessionID(sessionID, task), logging.Ctx(ctx),
		contextBudget(ctx, built, sa))
	if built.management != nil {
		opts.Log.SensitiveData = false
	}
	if im.readsImage() {
		// Resolve again after an approval, before the SDK may execute
		// even the first previously approved call.
		model, err := r.imImageModel(ctx, built, im)
		if err != nil {
			return failTurn(agent.Model, CodeIMImage, err, "", "")
		}
		// Bind only the entry agent. Nested runs inherit model overrides.
		agent.ModelImpl = model
		defer func() { agent.ModelImpl = nil }()
		opts.Observe.IncludeSensitiveData = new(false)
		opts.Log.SensitiveData = false
	}

	stream, ctrl := spec.start(runCtx, agent, opts)
	r.hub.setControl(runID, ctrl)
	// The stream carries the whole outcome: the result as its terminal event,
	// or a terminal error.
	res, err := r.drainStream(stream, runID, sendEvent, &partial, built.AgentIDs)
	// Only the first pause of a direct turn is eligible. A second pause
	// always follows the ordinary durable approval path.
	personal := freshChat && !sess.Hidden && spec.wakeParentRunID == "" && !spec.input.WithholdTrust
	if err == nil && personal && spec.input.Direct && len(spec.input.AttachmentIDs) == 0 && ctrl.Pending().Empty() {
		if r.reviewCommand(ctx, built, res, ctrl, spec.input.Text, sessionID, runID, ownerID) {
			r.hub.setControl(runID, ctrl)
			sendEvent(protocol.EventRunDiagnostic, protocol.RunDiagnostic{RunID: runID, Type: "command_review", Message: "Approved one read-only command for this request."})
			res, err = r.drainStream(agents.ResumeRunWith(runCtx, res.State, opts, ctrl), runID, sendEvent, &partial, built.AgentIDs)
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
	}
	streamedText, streamedReasoning := partial.Text(), partial.Reasoning()
	if err != nil {
		return failTurn(agent.Model, spec.failCode, err, streamedReasoning, streamedText)
	}

	if personal && built.management == nil {
		go r.maybeGenerateTitle(r.hub.rootCtx, sess, built.Config.ID, spec.input.Text, sendEvent)
	}

	out, err = r.finishResult(res, runID, sessionID, workspaceID, built, sendEvent)
	if err != nil {
		// The pause could not be made durable (invariant 37): the segment
		// fails, retryable.
		return failTurn(agent.Model, protocol.CodePersistError, err, streamedReasoning, streamedText)
	}
	return out
}

// runStreamed executes one fresh run segment to completion, publishing events
// to the hub, and returns its outcome.
func (r *Runner) runStreamed(ctx context.Context, runID, sessionID, agentConfigID, workspaceID string, input RunInput, wakeParentRunID string) *RunOutcome {
	return r.execStreamed(ctx, runID, sessionID, agentConfigID, workspaceID, segmentSpec{
		input:           input,
		wakeParentRunID: wakeParentRunID,
		failCode:        protocol.CodeStreamError,
		fresh:           true,
		start: func(ctx context.Context, agent *agents.Agent, opts agents.RunOptions) (agents.RunStream, *agents.RunControl) {
			// Empty input means "continue from the branch point" (regenerate):
			// an empty ITEM LIST.
			var runInput any = input.Text
			if len(input.AttachmentIDs) > 0 {
				runInput = input.items()
			} else if input.Text == "" {
				runInput = []agents.InputItem{}
			}
			return agents.Run(ctx, agent, runInput, opts)
		},
	})
}

// ResumeRun launches a continuation of a paused run in the background under the
// SAME hub run id. built is released by the segment once this returns nil;
// onDone fires when the continuation terminates; verify, when non-nil, runs
// between register and launch, an error withdrawing the run. ErrSessionBusy
// when a run is live.
func (r *Runner) ResumeRun(runID string, state *agents.RunState, built *BuildResult, sessionID, agentConfigID, workspaceID string, verify func() error, onDone func(*RunOutcome)) (string, error) {
	spec := segmentSpec{
		input:    TextInput(session.UserText(state.UserInput)),
		failCode: protocol.CodeResumeError,
		built:    built,
		start: func(ctx context.Context, _ *agents.Agent, opts agents.RunOptions) (agents.RunStream, *agents.RunControl) {
			return agents.ResumeRun(ctx, state, opts)
		},
	}
	return r.resumeSegment(runID, sessionID, agentConfigID, workspaceID, spec, verify, onDone)
}

func (r *Runner) resumeSegment(runID, sessionID, agentConfigID, workspaceID string, spec segmentSpec, verify func() error, onDone func(*RunOutcome)) (string, error) {
	meta, err := r.taskMeta(r.hub.rootCtx, sessionID)
	if err != nil {
		return "", err
	}
	sess, err := r.Deps.Sessions.Get(r.hub.rootCtx, sessionID)
	if err != nil {
		return "", err
	}
	seg, ctx, reopened, err := r.hub.resume(runID, sessionID, sess.OwnerID, agentConfigID, workspaceID, meta)
	if err != nil {
		return "", err
	}
	if verify != nil {
		if verr := verify(); verr != nil {
			// Withdrawn, not unregistered: a reopened record keeps its
			// subscribers and goes back to interrupted.
			r.hub.abortResume(runID, seg, reopened)
			r.PublishSessionStatus(r.hub.rootCtx, sessionID)
			r.drainSessionOrders(r.hub.rootCtx, sessionID)
			return "", verr
		}
	}
	if r.OnRunAttach != nil {
		r.OnRunAttach(runID)
	}
	r.launchSegment(seg, runID, sessionID, sess.IsIM(), onDone, func() *RunOutcome {
		return r.execStreamed(ctx, runID, sessionID, agentConfigID, workspaceID, spec)
	})
	return runID, nil
}

// finishResult turns a finished SDK result into the outcome. A pause is made
// DURABLE (the approval row) before it is announced; a failed write fails it.
func (r *Runner) finishResult(res *agents.RunResult, runID, sessionID, workspaceID string, built *BuildResult, sendEvent func(string, any)) (*RunOutcome, error) {
	agentConfigID := built.Config.ID
	if len(res.Interruptions) > 0 {
		reviews, err := r.prepareReviews(context.Background(), res, sessionID, agentConfigID, built.memoryReviews)
		if err != nil {
			return nil, err
		}
		approvalID := store.NewID()
		if err := r.persistInterruption(res, runID, sessionID, workspaceID, approvalID, built, reviews); err != nil {
			return nil, fmt.Errorf("recording the pending approval: %w", err)
		}
		for _, item := range res.Interruptions {
			var preview json.RawMessage
			if p := reviews.preview(item.CallID); p != nil {
				preview, _ = json.Marshal(p)
			}
			_, requester := built.followupPause(item)
			sendEvent(protocol.EventRunToolCall, protocol.RunToolCall{
				RequesterConfirmation: requester,
				ApprovalID:            approvalID,
				RunID:                 runID,
				ToolCallID:            item.CallID,
				ToolName:              item.ToolName,
				Arguments:             item.Arguments,
				NeedsApproval:         true, ManagementPreview: built.management.Wire(item.CallID), MemoryPreview: preview, CommandReview: built.commandReview, OnceOnly: built.onceOnly(item),
			})
		}
		// Terminal for this segment; the decision reopens this run id.
		sendEvent(protocol.EventRunInterrupted, protocol.RunInterrupted{RunID: runID})
		return &RunOutcome{RunID: runID, SessionID: sessionID, Interrupted: true}, nil
	}

	r.bindSessionAgent(sessionID, agentConfigID)

	finalText := res.FinalOutputString()
	sendEvent(protocol.EventRunOutput, protocol.RunOutput{RunID: runID, FinalOutput: finalText})
	out := &RunOutcome{FinalText: finalText, RunID: runID, SessionID: sessionID}
	if built.im.canReply() {
		out.ChatReply = chatReply(res)
		out.MemoryReview = len(built.memoryReviews) > 0 && len(built.im.work) == 0
	}
	return out, nil
}

// StopRunAfterTurn asks the in-flight run to stop after its current turn; a
// run with no live stop hook (between turns, paused) takes CancelRun's path.
func (r *Runner) StopRunAfterTurn(runID string) {
	r.stopRun(runID, true)
}

// CancelRun cancels the in-flight run with the given run id; a chat run
// paused for approval is abandoned (abandonApproval), a task's is its task's to stop.
func (r *Runner) CancelRun(runID string) {
	r.stopRun(runID, false)
}

func (r *Runner) stopRun(runID string, graceful bool) {
	ctx := r.hub.rootCtx
	if r.IM != nil {
		r.IM.StopRelay(ctx, runID)
	}
	if graceful && r.hub.StopAfterTurn(runID) {
		return
	}
	info, _ := r.hub.Info(runID)
	pausedChat := info.Status == RunInterrupted && info.Task == nil
	if !pausedChat && r.hub.Cancel(runID) {
		return
	}
	pending, err := r.Deps.PendingApprovals.Get(ctx, runID)
	if err != nil {
		// A concurrent resume may have claimed the pause.
		if pausedChat {
			r.hub.Cancel(runID)
		}
		return
	}
	if pausedChat {
		r.abandonApproval(ctx, pending, protocol.RunCancelStopped)
		return
	}
	r.stopRestoredIMApproval(ctx, pending)
}

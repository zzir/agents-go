package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/agents/tasks"
	"github.com/zzir/agents-go/cmd/agents-server/internal/attachments"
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
	// IMCheck verifies current Slack access before a public run resumes.
	IMCheck     func(context.Context, *store.IMRun) error
	IMFollowups IMFollowups
	IMStop      func(context.Context, string)
	// IMImages resolves this request's complete, ordered Slack image batch.
	// IMImageSent records the first successful model call with that batch.
	IMImages    func(context.Context, *store.IMRun) ([]IMImage, error)
	IMImageSent func(context.Context, *store.IMRun) error
	// IMOutcome persists segment outcomes before releasing the session.
	IMOutcome func(*RunOutcome)
	db        *bun.DB
	Deps      *AgentDeps
	hub       *RunHub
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

// keepSessionMemory writes content under one of the keys the workbench keeps
// in a session's memory, replacing what an earlier write kept there.
func (r *Runner) keepSessionMemory(ctx context.Context, ref session.Ref, ownerID, key, content, source, writtenBy string) error {
	sc := store.SessionMemoryScope(ref)
	return r.Deps.Memories.Upsert(ctx, &store.Memory{
		ScopeKind: sc.Kind, ScopeID: sc.ID, Gen: sc.Gen, Key: key, Content: content,
		Metadata: source, WrittenBy: writtenBy, OwnerID: ownerID,
	}, nil)
}

// keepApprovedPlan keeps the plan a person approved (invariant 87).
func (r *Runner) keepApprovedPlan(ctx context.Context, ref session.Ref, ownerID, plan string) error {
	return r.keepSessionMemory(ctx, ref, ownerID, store.ApprovedPlanKey, plan, store.ApprovedPlanSource, store.MemoryWrittenByUser)
}

// keepChecklist keeps a run's checklist, its latest state, under the session
// of the run that wrote it (invariant 91).
func (r *Runner) keepChecklist(ctx context.Context, sessionID, ownerID, markdown string) error {
	ref, err := store.RefFor(ctx, r.db, sessionID)
	if err != nil {
		return err
	}
	return r.keepSessionMemory(ctx, ref, ownerID, store.ChecklistKey, markdown, store.ChecklistSource, store.MemoryWrittenByModel)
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
func (r *Runner) StartRun(sessionID, agentConfigID, workspaceID string, input RunInput, plan *bool, onDone func(*RunOutcome)) (string, error) {
	sess, err := r.Deps.Sessions.Get(r.hub.rootCtx, sessionID)
	if err != nil {
		return "", err
	}
	if sess.IsIM() {
		return r.startLocal(r.hub.rootCtx, sess, agentConfigID, workspaceID, input, plan, onDone)
	}
	r.abandonPaused(r.hub.rootCtx, sessionID, protocol.RunCancelSuperseded)
	return r.startRunReserved(store.NewID(), sessionID, agentConfigID, workspaceID, input, "", plan, onDone, nil)
}

// startWakeRun is StartRun for a task notification delivery: same launch, plus
// the lineage (the run whose spawn started the chain) the trace records.
// withholdTrust is set for a delivery of work a trigger started.
func (r *Runner) startWakeRun(sessionID, agentConfigID, workspaceID, input, parentRunID string, withholdTrust bool) (string, error) {
	return r.startRunReserved(store.NewID(), sessionID, agentConfigID, workspaceID, RunInput{Text: input, WithholdTrust: withholdTrust}, parentRunID, nil, nil, nil)
}

// startRunReserved launches a run under a caller-chosen id (a task's row
// carries it before the launch); reserved, when non-nil, runs once the session
// is RESERVED and before the launch, an error from it withdrawing the reservation.
func (r *Runner) startRunReserved(runID, sessionID, agentConfigID, workspaceID string, input RunInput, wakeParentRunID string, planIntent *bool, onDone func(*RunOutcome), reserved func() error) (string, error) {
	seg, ctx, plan, boundNow, err := r.reserveRun(runID, sessionID, agentConfigID, workspaceID)
	if err != nil {
		return "", err
	}
	if input.im != plan.im {
		r.withdrawRun(runID, sessionID, seg)
		return "", ErrIMBinding
	}
	if reserved != nil {
		if err := reserved(); err != nil {
			r.withdrawRun(runID, sessionID, seg)
			return "", err
		}
	}
	// The slot is held: the plan phase is set atomically with the run using it.
	if err := r.ApplyPlanIntent(r.hub.rootCtx, sessionID, planIntent); err != nil {
		r.withdrawRun(runID, sessionID, seg)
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
	r.launchSegment(seg, runID, sessionID, onDone, func() *RunOutcome {
		return r.runStreamed(ctx, runID, sessionID, agentConfigID, plan.workspaceID, input, wakeParentRunID)
	})
	return runID, nil
}

// withdrawRun gives a registered run's slot back before it launched. A status
// derived while the slot was held named the run as live: publish it again.
func (r *Runner) withdrawRun(runID, sessionID string, seg *runSegment) {
	r.hub.unregister(runID, seg)
	r.PublishSessionStatus(r.hub.rootCtx, sessionID)
}

// launchSegment runs one segment's exec in the background. Order matters: the
// approval row lands inside exec, before finish frees the slot; finalize runs last.
func (r *Runner) launchSegment(seg *runSegment, runID, sessionID string, onDone func(*RunOutcome), exec func() *RunOutcome) {
	r.publishRunStatus(runID, sessionID)
	go func() {
		defer seg.finalize()
		// Last-resort recover (exec recovers its own past its preamble): the
		// segment ends as an internal error.
		defer func() {
			if p := recover(); p != nil {
				logging.Ctx(r.hub.rootCtx).Error("run segment panicked", "run_id", runID, "panic", p, "stack", string(debug.Stack()))
				r.endSegment(runID, sessionID, r.panicOutcome(runID, sessionID, p), onDone)
			}
		}()
		r.endSegment(runID, sessionID, exec(), onDone)
	}()
}

// endSegment is a segment's terminal bookkeeping: free the slot, drain and
// settle (postRun), tell the caller; the last two each recover on their own.
func (r *Runner) endSegment(runID, sessionID string, result *RunOutcome, onDone func(*RunOutcome)) {
	r.imOutcome(result)
	r.hub.finish(runID, result.Interrupted)
	r.guarded(runID, "postRun", func() { r.postRun(runID, sessionID, result) })
	if onDone != nil {
		r.guarded(runID, "onDone", func() { onDone(result) })
	}
	r.guarded(runID, "status", func() { r.publishRunStatus(runID, sessionID) })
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
	// input is the user text announced in run.started and persisted when the
	// segment fails before the SDK's own per-turn save.
	input string
	// attachmentIDs are the message's image attachments (fresh runs only;
	// resumes re-announce text alone — the entries already hold the images).
	attachmentIDs []string
	// wakeParentRunID is a wake-up run's lineage, stamped on every trace span
	// (see wsProcessor.parentRunID). Empty for ordinary runs and resumes.
	wakeParentRunID string
	// failCode is the fallback error code for a failed stream drain.
	failCode string
	// A non-retryable resume failure still consumes the exact approval
	// and publishes its terminal outcome through the normal run lifecycle.
	resumeErr error
	// fresh gates the fresh-run extras (session pre-check, run.agent_start,
	// arming the plan unlock, title generation); a resume already did them.
	fresh bool
	// The chat transport and automation flags are independent of model input.
	direct        bool
	withholdTrust bool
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
	var task *TaskMeta
	var ownerID string
	if info, ok := r.hub.Info(runID); ok {
		task, ownerID = info.Task, info.OwnerID
	}
	// The run's own grants, kept by run id for a resume and the tasks it spawns.
	sess, lookupErr := r.Deps.Sessions.Get(ctx, sessionID)
	var im *imExecution
	if lookupErr == nil && sess.IsIM() {
		im, lookupErr = r.execution(ctx, sess, runID, agentConfigID, workspaceID)
		if im != nil && (im.run.Status != "running" || (spec.built != nil && spec.built.im == nil)) {
			lookupErr = store.ErrIMAccess
		}
		if (task != nil) != (sess.IMKind == "task") || sess.OwnerID != ownerID {
			lookupErr = store.ErrIMAccess
		}
	}
	if im != nil || r.withholdsTrust(ctx, runID, task, spec.fresh, spec.withholdTrust) {
		own := r.Deps.SandboxManager.Trust().WithholdRun(trustSessionID(sessionID, task), runID)
		ctx = sandboxes.WithRunTrust(ctx, own)
	}
	// Attachments are validated before anything is announced; run.started
	// carries their metadata.
	attMeta, attErr := r.validateAttachments(ctx, ownerID, spec.attachmentIDs)
	if attErr != nil {
		// Ids that failed validation never reach the turn's record.
		spec.attachmentIDs = nil
	}

	// A resume re-announces the prompt for a browser attached at resume;
	// earlier subscribers dedup it.
	started := protocol.RunStarted{RunID: runID, SessionID: sessionID, Input: spec.input}
	im.announce(&started)
	if attErr == nil && len(spec.attachmentIDs) > 0 {
		base := r.Deps.SettingReader.S3Config(ctx).PublicBaseURL
		for _, id := range spec.attachmentIDs {
			a := attMeta[id]
			started.Attachments = append(started.Attachments, protocol.AttachmentRef{
				ID: a.ID, URL: attachments.PublicURL(base, a.Key),
			})
		}
	}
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
	sendEvent(protocol.EventRunStarted, started)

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
			turn.userAttachments = spec.attachmentIDs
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
		sendEvent(protocol.EventRunCancelled, protocol.RunCancelled{RunID: runID, Reason: reason})
		res := mkResult()
		res.Cancelled = true
		res.CancelReason = reason
		return res
	}

	// failLookup ends the segment on a failed session lookup: a cancel is a
	// cancel; only ErrNotFound is session_not_found (as the REST path's classify).
	failLookup := func(err error, absentMsg string) *RunOutcome {
		if isCancellation(ctx, err) {
			return failCancelled(partialTurn{sessionID: sessionID, runID: runID, userInput: spec.input})
		}
		code, msg := protocol.CodeConfigError, err.Error()
		if errors.Is(err, store.ErrNotFound) {
			code, msg = protocol.CodeSessionNotFound, absentMsg
		}
		sendEvent(protocol.EventRunError, protocol.RunError{RunID: runID, Code: code, Message: msg})
		return mkErrResult(code, msg)
	}

	// failTurn persists the prompt and why the segment stopped (the SDK may not
	// have saved the turn; a failed resume consumed its row), then reports it.
	failTurn := func(model, code string, err error, partialReasoning, partialText string) *RunOutcome {
		turn := partialTurn{
			sessionID:        sessionID,
			runID:            runID,
			model:            model,
			userInput:        spec.input,
			userAttachments:  spec.attachmentIDs,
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
		sendEvent(protocol.EventRunError, gerr)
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

	if attErr != nil {
		return failTurn("", protocol.CodeConfigError, attErr, "", "")
	}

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
		built, err = r.buildForRun(ctx, agentConfigID, workspaceID, task != nil, ownerID, im)
		if err != nil {
			return failTurn("", protocol.CodeConfigError, err, "", "")
		}
		// This segment is the build's only holder.
		defer built.Release()
	}
	// The session THIS run writes: a task's is its own, not the parent's the
	// run context names (trustSessionID).
	built.runSessionID = sessionID
	allowPromptFallback = !built.guarded
	partial.reviewOutput = built.reviewOutput

	agent := built.Agent
	provider := built.Provider

	if len(spec.attachmentIDs) > 0 {
		if !built.Config.Behavior.Vision {
			return failTurn(agent.Model, protocol.CodeConfigError,
				errors.New("this agent does not accept images — enable Vision in its Behavior settings"), "", "")
		}
		if !r.Deps.SettingReader.S3Config(ctx).Complete() {
			return failTurn(agent.Model, protocol.CodeConfigError,
				errors.New("image attachments are not configured — an admin must fill the Attachment storage settings"), "", "")
		}
		// Bound NOW: a run paused on an approval can outlive the orphan reaper's grace.
		if err := r.Deps.Attachments.MarkBound(ctx, spec.attachmentIDs); err != nil {
			return failTurn(agent.Model, protocol.CodePersistError, err, "", "")
		}
	}

	if provider == nil {
		return failTurn(agent.Model, protocol.CodeConfigError, errors.New("no API key configured for this agent"), "", "")
	}

	if spec.fresh {
		sendEvent(protocol.EventRunAgentStart, protocol.RunAgentStart{RunID: runID, AgentName: agent.Name, AgentConfigID: agentConfigID})
	}

	sessionRef, refErr := store.RefFor(ctx, r.db, sessionID)
	if refErr != nil {
		return failLookup(refErr, "cannot resolve this session's history")
	}
	sa := store.NewEntryStoreFor(r.db, sessionRef)
	sa.SetRunID(runID)
	sa.SetModel(agent.Model)
	sa.SetProviderID(built.Config.ProviderID)
	if spec.fresh {
		// The SESSION's plan phase (invariant 33), and the unlock this run may
		// perform. Fresh-only: a resume's rebuild already restored it.
		if err := r.restorePlanPhase(ctx, built.PlanPhase, sa, sessionRef, ownerID); err != nil {
			return failTurn("", protocol.CodeConfigError, err, "", "")
		}
	}
	// The profile as this segment sends it, for the Context panel; a failure
	// costs a panel section, never the run.
	if err := r.Deps.ContextProfiles.Save(ctx, sessionID, built.SentProfile()); err != nil {
		log.Warn("failed to record the session's context profile", "error", err)
	}
	runCtx, tracer := newTracer(ctx, sendEvent, r.Deps.Traces, sessionID, runID, spec.wakeParentRunID, r.Deps.SettingReader.SpanDataCap(ctx), r.traceAttachmentRefs)

	runSession := wrapCompaction(sa, built, provider, sendEvent, runID, r.Deps.Memories, task != nil)

	opts := runOptionsFor(built, runSession, provider, tracer, trustSessionID(sessionID, task), logging.Ctx(ctx),
		contextBudget(ctx, built, sa))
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
	personal := spec.fresh && task == nil && im == nil && !sess.Hidden && spec.wakeParentRunID == "" && !spec.withholdTrust
	if err == nil && personal && spec.direct && len(spec.attachmentIDs) == 0 && ctrl.Pending().Empty() {
		if r.reviewCommand(ctx, built, res, ctrl, spec.input, sessionID, runID, ownerID) {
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

	if personal {
		go r.maybeGenerateTitle(r.hub.rootCtx, sess, built.Config.ID, spec.input, sendEvent)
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
		input:           input.Text,
		attachmentIDs:   input.AttachmentIDs,
		wakeParentRunID: wakeParentRunID,
		failCode:        protocol.CodeStreamError,
		fresh:           true,
		direct:          input.Direct,
		withholdTrust:   input.WithholdTrust,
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
		input:    session.UserText(state.UserInput),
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
			return "", verr
		}
	}
	if r.OnRunAttach != nil {
		r.OnRunAttach(runID)
	}
	r.launchSegment(seg, runID, sessionID, onDone, func() *RunOutcome {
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
				NeedsApproval:         true, MemoryPreview: preview, CommandReview: built.commandReview, OnceOnly: built.onceOnly(item),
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
	if r.IMStop != nil {
		r.IMStop(r.hub.rootCtx, runID)
	}
	if !r.hub.StopAfterTurn(runID) {
		r.CancelRun(runID)
	}
}

// CancelRun cancels the in-flight run with the given run id; a chat run
// paused for approval is abandoned (abandonApproval), a task's is its task's to stop.
func (r *Runner) CancelRun(runID string) {
	if r.IMStop != nil {
		r.IMStop(r.hub.rootCtx, runID)
	}
	if info, ok := r.hub.Info(runID); ok && info.Status == RunInterrupted && info.Task == nil {
		if pending, err := r.Deps.PendingApprovals.Get(r.hub.rootCtx, runID); err == nil {
			r.abandonApproval(r.hub.rootCtx, pending, protocol.RunCancelStopped)
			return
		}
	}
	if !r.hub.Cancel(runID) {
		// A restart leaves a durable pause without a hub record.
		if pending, err := r.Deps.PendingApprovals.Get(r.hub.rootCtx, runID); err == nil {
			if sess, err := r.Deps.Sessions.Get(r.hub.rootCtx, pending.SessionID); err == nil && sess.IsIM() {
				if sess.IMKind == "task" {
					if task, err := r.Deps.Tasks.ByChildSession(r.hub.rootCtx, sess.ID); err == nil && task.RunID == runID {
						_, _ = r.StopTask(task.ID, false)
					}
					return
				}
				r.abandonApproval(r.hub.rootCtx, pending, protocol.RunCancelStopped)
			}
		}
	}
}

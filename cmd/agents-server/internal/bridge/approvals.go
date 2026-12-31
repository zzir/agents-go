package bridge

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/management"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/agents/tasks"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/mcpservers"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/sandboxes"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// approvalSettleTimeout bounds the wait for the paused segment's postRun.
const approvalSettleTimeout = 5 * time.Second

// ApprovalVoidError reports an approval whose background task reached a
// terminal state first (a concurrent stop or reap won). Handlers map it to 409.
type ApprovalVoidError struct{ TaskID string }

func (e *ApprovalVoidError) Error() string {
	return "task " + e.TaskID + " is no longer awaiting approval; the decision is void"
}

// ApprovalNotReadyError reports a decision that arrived before the paused run
// settled; the pending row stays, so the decision is retried. Handlers map it to 409.
type ApprovalNotReadyError struct{ RunID string }

func (e *ApprovalNotReadyError) Error() string {
	return "run " + e.RunID + " is not yet ready for an approval decision; retry"
}

// StaleApprovalAttemptError reports an approval whose attempt is no longer the
// task's current one: the row is discarded, the current attempt untouched.
// Handlers map it to 409.
type StaleApprovalAttemptError struct {
	TaskID        string
	ApprovalRunID string
	CurrentRunID  string
}

func (e *StaleApprovalAttemptError) Error() string {
	return "task " + e.TaskID + " was retried past the paused run " + e.ApprovalRunID +
		" (now on " + e.CurrentRunID + "); the approval is stale and was discarded"
}

// Require an explicit ID registry so a name cannot be mistaken for a configuration ID.
const agentRegistryKey = "agent_registry"
const configIDRegistry = `"config_id"`
const mcpRevisionsKey = "mcp_revisions"
const commandScopeKey = "command_scope"

// ErrCommandScopeChanged prevents replay under another command executor.
var ErrCommandScopeChanged = errors.New("command executor changed while awaiting approval. Restart the run")

func (b *BuildResult) pausedCommandScope(state *agents.RunState) (sandboxes.CommandScope, bool) {
	if state.InterruptedResponse != nil {
		for _, out := range state.InterruptedResponse.Output {
			if out.Type == "function_call" && out.AsFunctionCall().Name == execCommandToolName {
				return b.commandScopes[b.AgentIDs[state.CurrentAgent]], true
			}
		}
	}
	return sandboxes.CommandScope{}, false
}

// Resume replays the whole response, including siblings of the paused call.
// Save only the server IDs and revisions that could handle those calls.
func (b *BuildResult) mcpRevisions(state *agents.RunState) map[string]int64 {
	if state.InterruptedResponse == nil {
		return nil
	}
	servers := b.mcpByAgent[b.AgentIDs[state.CurrentAgent]]
	var revisions map[string]int64
	for _, output := range state.InterruptedResponse.Output {
		if output.Type != "function_call" {
			continue
		}
		name := output.AsFunctionCall().Name
		for _, server := range servers {
			if strings.HasPrefix(name, mcpservers.ToolPrefix(server.name)) {
				if revisions == nil {
					revisions = make(map[string]int64)
				}
				revisions[server.id] = server.updatedAt.UnixNano()
			}
		}
	}
	return revisions
}

// persistInterruption writes an interrupted run's SDK state and pending calls
// BEFORE the pause is announced; a failure fails the segment instead.
func (r *Runner) persistInterruption(res *agents.RunResult, runID, sessionID, workspaceID, approvalID string, built *BuildResult, reviews memoryReviews) error {
	if res.State == nil {
		return errors.New("the paused run carries no state to resume from")
	}
	if len(built.AgentIDs) == 0 {
		return errors.New("the paused run has no agent configuration IDs")
	}
	if res.State.Extra == nil {
		res.State.Extra = make(map[string]json.RawMessage)
	}
	res.State.Extra[agentRegistryKey] = json.RawMessage(configIDRegistry)
	if built.im != nil {
		built.im.pinWork(res.State)
	}
	if built.im != nil && len(built.im.additions) > 0 {
		res.State.Extra[savedAdditionsKey], _ = json.Marshal(built.im.additions)
	}
	if scope, ok := built.pausedCommandScope(res.State); ok {
		if scope.AgentID == "" {
			return ErrCommandScopeChanged
		}
		res.State.Extra[commandScopeKey], _ = json.Marshal(scope)
	}
	if revisions := built.mcpRevisions(res.State); len(revisions) > 0 {
		res.State.Extra[mcpRevisionsKey], _ = json.Marshal(revisions)
	}
	var created time.Time
	if built.management != nil {
		created = time.Now().UTC()
		ttl := time.Duration(r.Deps.SettingReader.Int(context.Background(), settings.KeyApprovalTTLMinutes)) * time.Minute
		if err := built.saveManagement(res.State, res.Interruptions, approvalID, &created, ttl); err != nil {
			return err
		}
	}
	stateJSON, err := res.State.MarshalJSONWithAgentKeys(built.AgentIDs)
	if err != nil {
		return fmt.Errorf("serializing run state: %w", err)
	}
	calls := make([]store.PendingToolCall, 0, len(res.Interruptions))
	for _, item := range res.Interruptions {
		at, requester := built.followupPause(item)
		calls = append(calls, store.PendingToolCall{
			FollowupAt: at, RequesterConfirmation: requester,
			ApprovalID:        approvalID,
			ManagementPreview: built.management.Preview(item.CallID), MemoryPreview: reviews.preview(item.CallID), CommandReview: built.commandReview, OnceOnly: built.onceOnly(item),
			ToolCallID: item.CallID,
			ToolName:   item.ToolName,
			Arguments:  item.Arguments,
		})
	}
	callsJSON, _ := json.Marshal(calls)
	approval := &store.PendingApproval{
		CreatedAt:     created,
		RunID:         runID,
		SessionID:     sessionID,
		AgentConfigID: built.Config.ID,
		WorkspaceID:   workspaceID,
		State:         string(stateJSON),
		ToolCalls:     callsJSON,
		// The paused turn's user text, a fallback for a reload during the pause.
		UserInput: session.UserText(res.State.UserInput),
	}
	// A task's run pauses its TASK in the same write (TaskStore.Pause) —
	// invariant 37; the manager's later mark finds the row already paused.
	if info, ok := r.hub.Info(runID); ok && info.Task != nil && info.Task.TaskID != "" {
		won, err := r.Deps.Tasks.Pause(context.Background(), info.Task.TaskID, runID, nil, approval)
		if err != nil {
			return err
		}
		if !won {
			return fmt.Errorf("task %s is no longer working on run %s", info.Task.TaskID, runID)
		}
		return nil
	}
	return r.Deps.PendingApprovals.Save(context.Background(), approval)
}

// ErrApprovalAgentConflict leaves the decision pending when the rebuilt agents
// cannot be matched to a saved pause.
var ErrApprovalAgentConflict = errors.New("cannot match the saved approval to the current agents. Check the handoff configuration or restart the run")

// ErrApprovalMCPConflict prevents replaying a saved call against a different server or tool policy.
var ErrApprovalMCPConflict = errors.New("MCP access changed while awaiting approval. Reconnect the original server or restart the run")

func (b *BuildResult) approvalRegistry() map[string]*agents.Agent {
	registry := make(map[string]*agents.Agent, len(b.AgentIDs))
	for agent, id := range b.AgentIDs {
		registry[id] = agent
	}
	return registry
}

func (b *BuildResult) restoreApproval(data []byte) (*agents.RunState, error) {
	state, err := agents.RunStateFromJSON(data, b.approvalRegistry())
	if err != nil {
		if _, ok := errors.AsType[*agents.UserError](err); ok {
			return nil, fmt.Errorf("%w: %w", ErrApprovalAgentConflict, err)
		}
		return nil, fmt.Errorf("restoring run state: %w", err)
	}
	if scope, ok := b.pausedCommandScope(state); ok {
		var saved sandboxes.CommandScope
		if scope.AgentID == "" || json.Unmarshal(state.Extra[commandScopeKey], &saved) != nil || saved != scope {
			return nil, ErrCommandScopeChanged
		}
	}
	if raw := state.Extra[mcpRevisionsKey]; len(raw) != 0 {
		var saved map[string]int64
		if json.Unmarshal(raw, &saved) != nil || !maps.Equal(saved, b.mcpRevisions(state)) {
			return nil, ErrApprovalMCPConflict
		}
	}
	return state, nil
}

// errResumeStopped is the verify hook's refusal: stopped between the claim and
// the launch.
var errResumeStopped = errors.New("the work was stopped before the approval could resume it")

// ResolveOwnedCall keeps the exact row that passed the caller's ownership
// check. A repeated tool id elsewhere cannot redirect this decision.
func (r *Runner) ResolveOwnedCall(ctx context.Context, pending *store.PendingApproval, call *store.PendingToolCall, approve bool, scope ApprovalScope, reason string, onDone func(*RunOutcome)) (runID, sessionID string, err error) {
	return r.resolveCall(ctx, pending, call, approve, scope, reason, "", nil, onDone)
}

// ApproveMemoryAt selects an IM destination without granting standing tool trust.
func (r *Runner) ApproveMemoryAt(ctx context.Context, pending *store.PendingApproval, call *store.PendingToolCall, target string) (string, string, error) {
	return r.resolveCall(ctx, pending, call, true, ApprovalOnce, "", target, nil, nil)
}

// ResolveSlackCall accepts only a button action corroborated by its durable
// receipt. The clicker never becomes the resumed run's initiator.
func (r *Runner) ResolveSlackCall(ctx context.Context, pending *store.PendingApproval, call *store.PendingToolCall, in *store.IMInbound, approve bool) error {
	if in == nil || pending.Kind != "" {
		return store.ErrIMAccess
	}
	_, _, err := r.resolveCall(ctx, pending, call, approve, ApprovalOnce, "", in.MemoryTarget(), in, nil)
	return err
}

func (r *Runner) resolveCall(ctx context.Context, pending *store.PendingApproval, call *store.PendingToolCall, approve bool, scope ApprovalScope, reason, target string, click *store.IMInbound, onDone func(*RunOutcome)) (runID, sessionID string, err error) {
	toolCallID := call.ToolCallID
	if target != "" && (!approve || pending.Kind != "" || !memoryMutation(call.ToolName) || !call.MemoryPreview.AllowsTarget(target)) {
		return "", pending.SessionID, store.ErrIMAccess
	}
	if approve && memoryMutation(call.ToolName) && (call.MemoryPreview == nil || call.MemoryPreview.Error != "") {
		return "", pending.SessionID, errors.New("this memory proposal cannot be applied. Reject it and ask for a fresh proposal")
	}
	// A workflow step waiting to START has no run to resume.
	if pending.Kind == store.ApprovalKindStep {
		if call.ApprovalID != "" && scope != ApprovalOnce && scope != "" {
			return "", pending.SessionID, ErrIMBinding
		}
		runID, err = r.resolveStepApproval(ctx, pending, approve, reason)
		return runID, pending.SessionID, err
	}
	var item *agents.ToolApprovalItem
	d := approvalDecision{scope: scope, im: store.IMDecision{Pending: pending, Call: *call, Approve: approve, MemoryScope: target, Click: click}, apply: func(state *agents.RunState) error {
		if item = findApprovalItem(state, toolCallID); item == nil {
			return fmt.Errorf("tool call %s not found in run state", toolCallID)
		}
		if approve {
			state.Approve(item, false)
		} else {
			state.Reject(item, false, reason)
		}
		return nil
	}}
	if approve {
		d.trust = func(trustSession, runID string, b *BuildResult) {
			if !call.OnceOnly && !b.onceOnly(item) {
				r.applyCommandTrust(scope, item, trustSession, runID, b.commandScopes[b.AgentIDs[item.Agent]])
			}
		}
	}
	runID, err = r.resolvePending(ctx, pending, d, onDone)
	return runID, pending.SessionID, err
}

// perCallApprovals are the decisions ApproveAll leaves to a person one by
// one: a workflow definition or a memory the model proposes.
var perCallApprovals = map[string]bool{
	"memory_write": true, "memory_append": true,
	"memory_edit": true, "memory_move": true, "memory_delete": true,
}

// ErrNothingToApproveAll is ApproveAll on a pause whose every call is one a
// person confirms one by one.
var ErrNothingToApproveAll = errors.New("every call of this pause is confirmed one by one")

// ErrApprovalChanged asks the caller to review the current pause before retrying.
var ErrApprovalChanged = errors.New("the pending calls changed, refresh and review them before approving")

// ApprovalBatch identifies one displayed pause, including all eligible calls.
type ApprovalBatch struct {
	RunID       string
	ApprovalID  string
	ToolCallIDs []string
}

func (batch ApprovalBatch) match(pending *store.PendingApproval) (map[string]string, error) {
	calls := pending.ParsedToolCalls()
	if batch.RunID != pending.RunID || batch.ApprovalID == "" || len(calls) == 0 {
		return nil, ErrApprovalChanged
	}
	eligible := make(map[string]string, len(calls))
	seen := make(map[string]bool, len(calls))
	for _, call := range calls {
		if call.ApprovalID != batch.ApprovalID || call.ToolCallID == "" || call.ToolName == "" || seen[call.ToolCallID] {
			return nil, ErrApprovalChanged
		}
		seen[call.ToolCallID] = true
		if !perCallApprovals[call.ToolName] && !management.Writer(call.ToolName) {
			eligible[call.ToolCallID] = call.ToolName
		}
	}
	if len(eligible) == 0 {
		return eligible, nil // resolvePending checks IM and task restrictions first.
	}

	if len(batch.ToolCallIDs) != len(eligible) {
		return nil, ErrApprovalChanged
	}
	clear(seen)
	for _, id := range batch.ToolCallIDs {
		if id == "" || seen[id] || eligible[id] == "" {
			return nil, ErrApprovalChanged
		}
		seen[id] = true
	}
	return eligible, nil
}

// ApproveAll resumes once only if the displayed batch still matches the pause.
func (r *Runner) ApproveAll(ctx context.Context, sessionID string, batch ApprovalBatch, onDone func(*RunOutcome)) (runID string, n int, err error) {
	rows, err := r.Deps.PendingApprovals.ListBySession(ctx, sessionID)
	if err != nil {
		return "", 0, err
	}
	var pending *store.PendingApproval
	for i := range rows {
		if rows[i].Kind == "" {
			pending = &rows[i]
			break
		}
	}
	if pending == nil {
		return "", 0, fmt.Errorf("session %s has no pause of its own: %w", sessionID, store.ErrNotFound)
	}
	eligible, err := batch.match(pending)
	if err != nil {
		return "", 0, err
	}
	d := approvalDecision{batch: true, apply: func(state *agents.RunState) error {
		// The SDK executes the restored interruptions, not their UI projection.
		var items []*agents.ToolApprovalItem
		for _, item := range state.Interruptions {
			if perCallApprovals[item.ToolName] || management.Writer(item.ToolName) {
				continue
			}
			if name, ok := eligible[item.CallID]; !ok || name != item.ToolName {
				return ErrApprovalChanged
			}
			delete(eligible, item.CallID)
			items = append(items, item)
		}
		if len(eligible) != 0 {
			return ErrApprovalChanged
		}
		if len(items) == 0 {
			return ErrNothingToApproveAll
		}
		for _, item := range items {
			state.Approve(item, false)
		}
		n = len(items)
		return nil
	}}
	runID, err = r.resolvePending(ctx, pending, d, onDone)
	return runID, n, err
}

// approvalDecision is what a resolve applies to a pause's restored state: apply
// decides the calls (before anything is claimed), trust writes standing trust
// after the claim.
type approvalDecision struct {
	im    store.IMDecision
	scope ApprovalScope
	batch bool
	apply func(state *agents.RunState) error
	trust func(trustSession, runID string, b *BuildResult)
}

// resolvePending restores the pause's state, applies the decision, claims the
// row and resumes the run under the same id: every tool-call decision's path.
func (r *Runner) resolvePending(ctx context.Context, pending *store.PendingApproval, d approvalDecision, onDone func(*RunOutcome)) (runID string, err error) {
	// Every MUTATION below runs detached from the request's cancellation (a
	// half-done resolve strands the run); reads do not.
	mctx := context.WithoutCancel(ctx)

	var header struct {
		SchemaVersion string                     `json:"schema_version"`
		Extra         map[string]json.RawMessage `json:"extra"`
	}
	if store.RetiredCall(pending) {
		r.abandonApproval(ctx, pending, errRetired.Error())
		return "", errRetired
	}
	data := []byte(pending.State)
	if err := json.Unmarshal(data, &header); err != nil {
		return "", fmt.Errorf("reading pending run state: %w", err)
	}
	// Discarding a task's pause must also end the matching attempt (invariant 23).
	taskMeta, err := r.taskMeta(ctx, pending.SessionID)
	if err != nil {
		return "", err
	}
	if d.batch && taskMeta != nil {
		return "", ErrApprovalChanged
	}
	if v := header.SchemaVersion; !agents.RunStateVersionSupported(v) {
		if taskMeta != nil {
			err = r.cancelTaskApproval(mctx, taskMeta.TaskID, pending, "approval cancelled because the run state schema changed")
		} else {
			err = r.discardPause(mctx, pending, "invalidated")
		}
		if err != nil {
			return "", fmt.Errorf("discarding incompatible approval: %w", err)
		}
		r.imCancelled(pending, protocol.RunCancelSuperseded)
		r.PublishSessionStatus(mctx, pending.SessionID)
		return "", &StaleApprovalStateError{RunID: pending.RunID, HaveVersion: v, WantVersion: agents.RunStateSchemaVersion}
	}
	// The rebuild carries the owner's role like the original build did.
	sess, err := r.Deps.Sessions.Get(ctx, pending.SessionID)
	if err != nil {
		return "", err
	}
	var im *imExecution
	if !sess.IsIM() && (d.im.Click != nil || d.im.MemoryScope != "") {
		return "", store.ErrIMAccess
	}
	if sess.IsIM() {
		if d.batch || d.scope != ApprovalOnce && d.scope != "" || (taskMeta != nil) != (sess.IMKind == "task") || (taskMeta != nil && d.im.Click != nil) {
			return "", ErrIMBinding
		}
		r.hub.waitDone(pending.RunID, time.Now().Add(approvalSettleTimeout))
		im, err = r.execution(ctx, sess, pending.RunID, pending.AgentConfigID, pending.WorkspaceID)
		if err != nil {
			return "", err
		}
		if im.run.Source == "followup" && d.im.Click != nil && !d.im.Click.DM {
			return "", store.ErrIMAccess
		}
		ttl := time.Duration(r.Deps.SettingReader.Int(ctx, settings.KeyApprovalTTLMinutes)) * time.Minute
		d.im.ExpiresAt = approvalDeadline(pending.CreatedAt, ttl, pending.ParsedToolCalls())
		if !d.im.ExpiresAt.IsZero() && !time.Now().Before(d.im.ExpiresAt) {
			if taskMeta != nil {
				return "", r.checkIMExpiry(mctx, pending, taskMeta.TaskID)
			}
			r.abandonApproval(mctx, pending, "expired")
			return "", store.ErrNotFound
		}
		if d.im.Call.RequesterConfirmation && d.im.Approve && d.im.Click == nil {
			return "", store.ErrIMAccess
		}
		if im.run.Status != "paused" {
			return "", store.ErrIMConflict
		}
		if err := r.checkIMRun(ctx, im); err != nil {
			return "", err
		}
	}
	if string(header.Extra[agentRegistryKey]) != configIDRegistry {
		return "", ErrApprovalAgentConflict
	}
	if (taskMeta != nil || im != nil) && len(header.Extra[managementKey]) > 0 {
		return "", store.ErrManagementAccess
	}
	ctx, m, err := r.prepareManagement(ctx, pending.SessionID, sess.OwnerID, pending.AgentConfigID, pending.RunID, false, header.Extra[managementKey])
	if err != nil {
		if errors.Is(err, store.ErrPrivateContext) {
			r.abandonApproval(ctx, pending, "management permissions changed")
		}
		return "", err
	}
	decision, err := r.managementDecision(ctx, pending, d, m)
	if err != nil {
		return "", err
	}
	rebuilt, err := r.buildForRun(ctx, pending.AgentConfigID, pending.WorkspaceID, taskMeta != nil, sess.OwnerID, im)
	if err != nil {
		if im.readsImage() && errors.Is(err, ErrIMVision) {
			// A revoked model grant cannot be retried on this upload. Claim
			// the exact decision as usual, then end the run without tools.
			verify := func() error { return r.Deps.IM.Resume(mctx, im.run, d.im) }
			spec := segmentSpec{input: TextInput(pending.UserInput), resumeErr: ErrIMVision, failCode: CodeIMImage}
			return r.resumeSegment(pending.RunID, pending.SessionID, pending.AgentConfigID, pending.WorkspaceID, spec, verify, onDone)
		}
		return "", fmt.Errorf("rebuilding agent: %w", err)
	}
	// The rebuilt agent is the resumed run's executor: the segment releases
	// its sandbox reference once handed off, else here.
	handedOff := false
	defer func() {
		if !handedOff {
			rebuilt.Release()
		}
	}()
	if err := r.attachManagement(ctx, rebuilt, m); err != nil {
		return "", err
	}
	state, err := rebuilt.restoreApproval(data)
	if err != nil {
		return "", err
	}
	if raw := state.Extra[reviewKey]; len(raw) > 0 {
		if err := json.Unmarshal(raw, &rebuilt.memoryReviews); err != nil {
			return "", fmt.Errorf("restoring memory reviews: %w", err)
		}
	}
	if raw := state.Extra[savedAdditionsKey]; im != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, &im.additions); err != nil {
			return "", fmt.Errorf("restoring saved IM additions: %w", err)
		}
	}
	if raw := state.Extra[imWorkKey]; im != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, &im.work); err != nil {
			return "", fmt.Errorf("restoring requested Slack work: %w", err)
		}
	}
	if im != nil && d.im.Approve && memoryMutation(d.im.Call.ToolName) {
		rev := rebuilt.memoryReviews[d.im.Call.ToolCallID]
		if rev == nil || rev.Args != d.im.Call.Arguments || rev.Tool != d.im.Call.ToolName ||
			(im.place.DM && d.im.MemoryScope != "") {
			return "", store.ErrIMAccess
		}
		if err := rev.choose(im.run, d.im.MemoryScope); err != nil {
			return "", err
		}
	}
	if !d.batch {
		call := d.im.Call
		for _, item := range state.Interruptions {
			if item.CallID == call.ToolCallID && (management.Writer(item.ToolName) || decision != nil) && (decision == nil || item.Agent != rebuilt.Agent || item.ToolName != call.ToolName || item.Arguments != call.Arguments) {
				return "", store.ErrManagementAccess
			}
		}
	}
	if err := d.apply(state); err != nil {
		return "", err
	}

	// The paused segment's postRun marks the task input_required before closing
	// its gate.
	r.hub.waitDone(pending.RunID, time.Now().Add(approvalSettleTimeout))

	// Deleting the record is the exclusive claim, ahead of the resume; for a
	// task the claim and the row's CAS are ONE write — invariant 23.
	switch {
	case taskMeta != nil && taskMeta.TaskID != "":
		outcome, cerr := r.Deps.Tasks.ClaimPendingWorking(mctx, taskMeta.TaskID, pending)
		if cerr != nil {
			return "", fmt.Errorf("reclaiming task %s: %w", taskMeta.TaskID, cerr)
		}
		switch outcome {
		case store.ClaimTaken:
			return "", fmt.Errorf("claiming pending approval: %w", store.ErrNotFound)
		case store.ClaimTaskNotPaused:
			return "", r.notPausedError(mctx, taskMeta.TaskID, pending.RunID)
		}
	case decision != nil:
		if err := r.Deps.PendingApprovals.Decide(mctx, pending, decision); err != nil {
			return "", err
		}
	case im == nil:
		if err := r.Deps.PendingApprovals.Claim(mctx, pending); err != nil {
			return "", fmt.Errorf("claiming pending approval: %w", err)
		}
	}

	// The continuation reopens the SAME run id; verify runs after the run
	// registers and BEFORE its goroutine launches (a stop meanwhile wins).
	verify := func() error {
		if taskMeta != nil && taskMeta.TaskID != "" {
			if cur, gerr := r.Deps.Tasks.Get(mctx, taskMeta.TaskID); gerr == nil && tasks.Status(cur.Status).Terminal() {
				return errResumeStopped
			}
			if im != nil {
				_, err := r.imTaskExecution(mctx, sess, pending.RunID, pending.AgentConfigID, pending.WorkspaceID)
				return err
			}
		}
		if im != nil {
			// The pending row, card and run are claimed in the same transaction.
			return r.Deps.IM.Resume(mctx, im.run, d.im)
		}
		// Standing trust is written after the claim held and before the launch.
		if d.trust != nil {
			d.trust(trustSessionID(pending.SessionID, taskMeta), pending.RunID, rebuilt)
		}
		return nil
	}
	runID, err = r.ResumeRun(pending.RunID, state, rebuilt, pending.SessionID, pending.AgentConfigID, pending.WorkspaceID, verify, onDone)
	if err != nil && decision != nil {
		_ = store.Invalidate(mctx, r.db, decision.ID, "invalidated")
		return "", err
	}
	if errors.Is(err, errResumeStopped) {
		// Stopped between the claim and the launch: nothing ran, nothing to
		// restore (409).
		return "", ErrRunNotResumable{RunID: pending.RunID, Status: RunCancelled}
	}
	if err != nil {
		// A session mid-delete gets nothing back (the cascade removes the rows).
		if _, deleting := errors.AsType[ErrSessionDeleting](err); deleting {
			return "", err
		}
		// The approval goes back for a retry; for a task the row and its
		// input_required in ONE write (Pause).
		if taskMeta != nil && taskMeta.TaskID != "" {
			if _, perr := r.Deps.Tasks.Pause(mctx, taskMeta.TaskID, pending.RunID, nil, pending); perr != nil {
				logging.Ctx(ctx).Error("restoring the paused task after a failed resume", "error", perr, "task_id", taskMeta.TaskID)
			}
		} else if im == nil {
			r.restorePendingApproval(mctx, pending)
		}
		return "", err
	}
	handedOff = true
	// Working again: tell the clients — the run's own run.started follows.
	if taskMeta != nil && taskMeta.TaskID != "" {
		if t, gerr := r.taskRows.Get(mctx, taskMeta.TaskID); gerr == nil {
			r.publishTaskUpdated(mctx, t)
		}
	}
	return runID, nil
}

func (r *Runner) checkIMExpiry(ctx context.Context, p *store.PendingApproval, taskID string) error {
	ttl := r.Deps.SettingReader.Int(ctx, settings.KeyApprovalTTLMinutes)
	if ttl <= 0 || time.Now().Before(p.CreatedAt.Add(time.Duration(ttl)*time.Minute)) {
		return nil
	}
	if err := r.cancelTaskApproval(ctx, taskID, p, "approval expired"); err != nil {
		return err
	}
	return store.ErrNotFound
}

func (r *Runner) cancelTaskApproval(ctx context.Context, taskID string, p *store.PendingApproval, reason string) error {
	claimed, ended, err := r.Deps.Tasks.ClaimPendingCancelled(ctx, taskID, p, reason)
	if err != nil {
		return err
	}
	if !claimed {
		return store.ErrNotFound
	}
	if ended {
		r.AnnounceTask(ctx, taskID)
	}
	return nil
}

// notPausedError names why a task's approval claim found it not paused:
// terminal is void; another attempt is stale (the row stays and refuses); this
// attempt not paused yet is not ready, retry.
func (r *Runner) notPausedError(ctx context.Context, taskID, approvalRunID string) error {
	cur, err := r.Deps.Tasks.Get(ctx, taskID)
	if err != nil || tasks.Status(cur.Status).Terminal() {
		return &ApprovalVoidError{TaskID: taskID}
	}
	if cur.RunID != approvalRunID {
		return &StaleApprovalAttemptError{TaskID: taskID, ApprovalRunID: approvalRunID, CurrentRunID: cur.RunID}
	}
	return &ApprovalNotReadyError{RunID: approvalRunID}
}

// ErrSessionAwaitingApproval refuses a machine-started turn on a session whose
// run is paused for a person's decision.
var ErrSessionAwaitingApproval = errors.New("the session is paused on an approval; answer it first")

// Automatic starts check again under the session reservation, before any claim.
func (r *Runner) requireUnpaused(ctx context.Context, sessionID string) error {
	paused, err := r.Deps.PendingApprovals.HasForSession(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("checking pending approvals for session %s: %w", sessionID, err)
	}
	if paused {
		return ErrSessionAwaitingApproval
	}
	return nil
}

// abandonPaused abandons the session's chat run paused for approval, if any
// (invariant 19); a task's paused run is left to its task.
func (r *Runner) abandonPaused(ctx context.Context, sessionID, reason string) {
	rows, err := r.Deps.PendingApprovals.ListBySession(ctx, sessionID)
	if err != nil {
		logging.Ctx(ctx).Warn("listing the session's pending approvals", "error", err, "session_id", sessionID)
		return
	}
	for i := range rows {
		if rows[i].Kind != "" {
			continue
		}
		if meta, err := r.taskMeta(ctx, sessionID); err != nil || meta != nil {
			continue
		}
		r.abandonApproval(ctx, &rows[i], reason)
	}
}

// abandonApproval ends a paused chat run for good: deleting the row is the
// claim, the pending calls persist as not run, the hub record ends with run.cancelled.
func (r *Runner) abandonApproval(ctx context.Context, pending *store.PendingApproval, reason string) bool {
	status := "cancelled"
	if reason == "expired" {
		status = "expired"
	}
	if reason == "management permissions changed" {
		status = "invalidated"
	}
	if err := r.discardPause(ctx, pending, status); err != nil {
		return false
	}
	var calls []store.PendingToolCall
	_ = json.Unmarshal(pending.ToolCalls, &calls)
	turn := partialTurn{sessionID: pending.SessionID, runID: pending.RunID, userInput: pending.UserInput, notRun: calls, notRunReason: reason}
	if reason != protocol.RunCancelSuperseded {
		turn.annRole = "cancelled"
	}
	r.savePartialTurn(turn)
	// The record must be paused before it can be ended (the segment's finish
	// may still be in flight).
	r.hub.waitDone(pending.RunID, time.Now().Add(approvalSettleTimeout))
	if !r.hub.endPaused(pending.RunID, reason) {
		logging.Ctx(ctx).Info("abandoned approval had no paused hub run to end", "run_id", pending.RunID, "reason", reason)
	}
	r.imCancelled(pending, reason)
	r.PublishSessionStatus(ctx, pending.SessionID)
	// A paused segment has already run postRun. An explicit stop frees its
	// queue now. Supersession leaves the slot for the user's replacement.
	switch reason {
	case protocol.RunCancelStopped:
		r.drainSessionOrders(r.hub.rootCtx, pending.SessionID)
	case "expired":
		r.drainWakeups(ctx, pending.SessionID)
	}
	return true
}

// restorePendingApproval writes a claimed row back after a failed claim/resume
// (pre-decision state, so a retry re-applies cleanly). Detached context.
func (r *Runner) restorePendingApproval(ctx context.Context, pending *store.PendingApproval) {
	if saveErr := r.Deps.PendingApprovals.Save(context.WithoutCancel(ctx), pending); saveErr != nil {
		logging.Ctx(ctx).Error("restoring pending approval after failed claim/resume", "error", saveErr, "run_id", pending.RunID)
	}
}

// StaleApprovalStateError reports a persisted RunState whose schema version
// this binary cannot resume; the record is discarded first, so the caller
// re-initiates the run rather than retrying.
type StaleApprovalStateError struct {
	RunID       string
	HaveVersion string
	WantVersion string
}

func (e *StaleApprovalStateError) Error() string {
	have := e.HaveVersion
	have = cmp.Or(have, "unknown")
	return fmt.Sprintf("paused run %s has an incompatible state schema (%s, want %s). Start the run again",
		e.RunID, have, e.WantVersion)
}

// findApprovalItem returns the interruption in state matching callID, or nil.
func findApprovalItem(state *agents.RunState, callID string) *agents.ToolApprovalItem {
	for _, item := range state.Interruptions {
		if item.CallID == callID {
			return item
		}
	}
	return nil
}

// ApprovalScope is how far an approve extends for exec_command: once = this
// call; same = this exact command for the rest of the session; all = every
// command. Ignored for other tools.
type ApprovalScope string

// Approval scopes determine how far a decision extends.
const (
	ApprovalOnce        ApprovalScope = "once"
	ApprovalSameCommand ApprovalScope = "same"
	ApprovalAll         ApprovalScope = "all"
)

// ParseApprovalScope maps a client scope string to an ApprovalScope, defaulting
// to once for an empty or unknown value.
func ParseApprovalScope(s string) ApprovalScope {
	switch ApprovalScope(s) {
	case ApprovalSameCommand:
		return ApprovalSameCommand
	case ApprovalAll:
		return ApprovalAll
	default:
		return ApprovalOnce
	}
}

// execCommandToolName is the fixed name of the sandbox shell tool whose
// executions carry per-session command-trust grants.
const execCommandToolName = "exec_command"

// applyCommandTrust records an exec_command grant per scope on the session,
// or on the run when it runs on its own grants — invariant 84.
func (r *Runner) applyCommandTrust(scope ApprovalScope, item *agents.ToolApprovalItem, sessionID, runID string, executor sandboxes.CommandScope) {
	if item.ToolName != execCommandToolName || sessionID == "" || executor.AgentID == "" || sandboxes.CommandHash(item.Arguments) == "" {
		return
	}
	store := r.Deps.SandboxManager.Trust()
	grant := func(trust *sandboxes.CommandTrust) {
		switch scope {
		case ApprovalSameCommand:
			trust.AllowCommand(executor, sandboxes.CommandHash(item.Arguments))
		case ApprovalAll:
			trust.AllowAll(executor)
		}
	}
	grant(store.ForSession(sessionID))
	if own := store.RunTrust(runID); own != nil {
		grant(own)
	}
}

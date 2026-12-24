package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/openai/openai-go/v4/responses"

	"github.com/zzir/agents-go/agents/session"
)

// RunStateSchemaVersion is the version stamped into serialized RunState;
// decoding accepts the same major, minor within the window — see decisions §5.18.
const RunStateSchemaVersion = "1.10"

// runStateOldestDecodableMinor is the oldest minor this decoder accepts — see
// decisions §5.18.
const runStateOldestDecodableMinor = 4

// RunState is the serializable state of a run paused for tool approval: take
// it from RunResult.State, Approve/Reject, then ResumeRun. MarshalJSON and
// RunStateFromJSON carry it across processes.
type RunState struct {
	CurrentAgent        *Agent
	OriginalInput       []InputItem
	GeneratedItems      []*RunItem
	RawResponses        []*ModelResponse
	InterruptedResponse *ModelResponse
	Interruptions       []*ToolApprovalItem
	Approvals           *ApprovalStore
	// Usage is a detached copy of the usage accumulated up to the pause; a
	// resumed run adopts it and keeps adding.
	Usage       *Usage
	CurrentTurn int

	// MaxTurns is the interrupted run's turn budget, which ResumeRun continues
	// under; zero means DefaultMaxTurns, negative unlimited.
	MaxTurns int

	// UserInput is the new input the interrupted Run was invoked with, for the
	// resumed run to persist.
	UserInput []InputItem

	// SessionItems is the run's full item log; GeneratedItems is its tail, the
	// items the model still sees. Nil means the two are one.
	SessionItems []*RunItem

	// PersistedSessionItems counts the leading SessionItems already written
	// before the pause; zero re-persists all.
	PersistedSessionItems int

	// ToolsUsed lists the agents that had called tools when the run paused
	// (tool_choice reset).
	ToolsUsed []string

	// ContextReset is a new_context request cut off before its save point;
	// ContextFresh says the context is the last reset's — see spec §2.5i.
	ContextReset bool
	ContextFresh bool

	// PendingInput carries input queued through RunControl and not yet consumed
	// — see spec §2.11b.
	PendingInput PendingInput

	// ReasoningItemIDPolicy carries the interrupted run's policy. Absent → Preserve.
	ReasoningItemIDPolicy ReasoningItemIDPolicy

	// GuardrailResults carries every result accumulated before the pause,
	// serialized lossily: a decoded result carries a name-only stub guardrail.
	GuardrailResults []GuardrailResult

	// Extra is host-owned state riding the pause, never read by the SDK — see
	// decisions §5.18.
	Extra map[string]json.RawMessage

	// cursor is the server-managed-conversation cursor at the pause.
	cursor serverCursor

	// nestedToolStates carries paused agent-as-tool states by parent call id.
	// Absent → nil.
	nestedToolStates map[string]*RunState

	// usagePending records whether the interrupted response's usage was still
	// unattributed at the pause — see spec §2.7f.
	usagePending bool

	// toolLoop is what the tool-loop valves had counted at the pause.
	toolLoop toolLoopState

	// overflowRetries counts retries spent before the pause (spec §2.5g).
	overflowRetries int
}

// Approve records approval for a pending tool call; always approves every
// call to the tool without a decision of its own. Concurrent calls are safe
// once Approvals is non-nil, which every SDK-produced state guarantees.
func (s *RunState) Approve(item *ToolApprovalItem, always bool) {
	owner := s.approvalStore(item)
	owner.Approve(item, always)
	if always && owner != s.Approvals {
		s.Approvals.setStanding(item.ToolName, approvalDecision{approved: true})
	}
}

// Reject records rejection for a pending tool call, with an optional message
// for the model; always rejects every call to the tool without a decision of its own.
func (s *RunState) Reject(item *ToolApprovalItem, always bool, message string) {
	owner := s.approvalStore(item)
	owner.Reject(item, always, message)
	if always && owner != s.Approvals {
		s.Approvals.setStanding(item.ToolName, approvalDecision{message: message})
	}
}

// Nested interruptions surface in parent call order, even after a JSON round trip.
// Their positions distinguish identical calls in concurrent child runs.
func (s *RunState) approvalStore(item *ToolApprovalItem) *ApprovalStore {
	if s.Approvals == nil {
		s.Approvals = NewApprovalStore()
	}
	if len(s.nestedToolStates) == 0 || s.InterruptedResponse == nil {
		return s.Approvals
	}
	index := slices.Index(s.Interruptions, item)
	if index < 0 {
		return s.Approvals
	}
	for _, output := range s.InterruptedResponse.Output {
		if output.Type != "function_call" {
			continue
		}
		child := s.nestedToolStates[output.AsFunctionCall().CallID]
		if child == nil {
			continue
		}
		if index >= len(child.Interruptions) {
			index -= len(child.Interruptions)
			continue
		}
		pending := child.Interruptions[index]
		if pending.Agent != item.Agent || pending.ToolName != item.ToolName || pending.CallID != item.CallID {
			break
		}
		return child.approvalStore(pending)
	}
	return s.Approvals
}

// ResumeRun continues a paused run after approvals are recorded, with Run's
// shape; items emitted before the pause are not re-emitted and opts.Middlewares
// apply as in Run — see spec §2.12.
func ResumeRun(ctx context.Context, state *RunState, opts RunOptions) (RunStream, *RunControl) {
	ctrl := newResumedControl(state)
	return resumeWithMiddleware(ctx, state, opts, ctrl, true), ctrl
}

// ResumeRunSync continues a paused run to completion and returns its result
// (ResumeRun as RunSync).
func ResumeRunSync(ctx context.Context, state *RunState, opts RunOptions) (*RunResult, error) {
	ctrl := newResumedControl(state)
	return resumeWithMiddleware(ctx, state, opts, ctrl, false).Collect()
}

// ResumeRunWith is ResumeRun under the control of the run that paused, its
// live queue carried as is — see spec §2.11b. A nil ctrl is ResumeRun's own.
func ResumeRunWith(ctx context.Context, state *RunState, opts RunOptions, ctrl *RunControl) RunStream {
	if ctrl == nil {
		ctrl = newResumedControl(state)
	}
	return resumeWithMiddleware(ctx, state, opts, ctrl, true)
}

// newResumedControl mints a control seeded from the paused state's queue.
func newResumedControl(state *RunState) *RunControl {
	ctrl := &RunControl{}
	if state != nil {
		ctrl.restore(state.PendingInput)
	}
	return ctrl
}

// resumeWithMiddleware is the resume side of launch: the paused agent and
// input enter the chain, and the runner is rebuilt from state.
func resumeWithMiddleware(ctx context.Context, state *RunState, opts RunOptions, ctrl *RunControl, rawEvents bool) RunStream {
	if state == nil {
		return singleUse(func(yield func(StreamEvent, error) bool) {
			yield(nil, NewUserError("ResumeRun: state must not be nil"))
		})
	}
	return launch(ctx, state.CurrentAgent, state.OriginalInput, opts, ctrl, rawEvents, func(in RunInput) (*runner, error) {
		return newResumedRunner(state, *in.Opts)
	})
}

// newResumedRunner builds the runner a paused run continues on, its carried
// state restored from state.
func newResumedRunner(state *RunState, opts RunOptions) (*runner, error) {
	if state.CurrentAgent == nil {
		return nil, NewUserError("ResumeRun: state.CurrentAgent must not be nil")
	}
	if err := validateServerState(opts); err != nil {
		return nil, err
	}
	// The interrupted run's own budget wins; only a zero falls back to the default.
	maxTurns := state.MaxTurns
	if maxTurns == 0 {
		maxTurns = DefaultMaxTurns
	}
	// An explicit opts override wins, else the state's own policy.
	if opts.Exec.ReasoningItemIDPolicy == ReasoningItemIDPreserve {
		opts.Exec.ReasoningItemIDPolicy = state.ReasoningItemIDPolicy
	}
	rc := NewRunContext(opts.Context)
	if state.Approvals != nil {
		// Completing a call must leave the caller's pause snapshot intact.
		rc.Approvals.restore(state.Approvals.snapshot())
	}
	rc.contextReset.Store(state.ContextReset)
	rc.contextFresh.Store(state.ContextFresh)
	if state.Usage != nil {
		// A copy, so a second resume of the same state starts from the pause snapshot.
		u := state.Usage.Snapshot()
		rc.Usage = &u
	}
	rc.nestedToolStates = state.resumeNestedStates(rc.Approvals)
	rc.inheritedOpts = &opts
	// Scrubbed like session history: a hand-edited state may carry a dangling call.
	state.OriginalInput = normalizeStoredInput(state.OriginalInput)
	r := &runner{opts: opts, rc: rc, maxTurns: maxTurns, resume: state, userInput: state.UserInput}
	// A copy, so a second resume of the same state counts from the pause.
	r.toolLoop = state.toolLoop.carried()
	r.overflowRetries = state.overflowRetries
	// First-turn input guardrails are not re-run on resume; this is their only source.
	r.guardrailResults = state.GuardrailResults
	// tool_choice stays reset for every agent that had used tools before the pause.
	if len(state.ToolsUsed) > 0 {
		r.toolsUsedBy = make(map[string]bool, len(state.ToolsUsed))
		for _, name := range state.ToolsUsed {
			r.toolsUsedBy[name] = true
		}
	}
	return r, nil
}

type approvalKey struct {
	tool, callID string
}

// Older pauses recorded child decisions on the parent. Transfer an exact
// decision only when a single child owns the key and no parent call claims it.
func (s *RunState) resumeNestedStates(parent *ApprovalStore) map[string]*RunState {
	if len(s.nestedToolStates) == 0 {
		return nil
	}
	parentCalls := make(map[approvalKey]bool)
	if s.InterruptedResponse != nil {
		for _, out := range s.InterruptedResponse.Output {
			if out.Type == "function_call" {
				call := out.AsFunctionCall()
				parentCalls[approvalKey{call.Name, call.CallID}] = true
			}
		}
	}
	seen := make(map[approvalKey]bool)
	for _, nested := range s.nestedToolStates {
		for _, it := range nested.Interruptions {
			key := approvalKey{it.ToolName, it.CallID}
			if seen[key] && !parentCalls[key] {
				parent.finishCall(it.ToolName, it.CallID)
			}
			seen[key] = true
		}
	}
	states := make(map[string]*RunState, len(s.nestedToolStates))
	for id, nested := range s.nestedToolStates {
		child := *nested
		child.Approvals = NewApprovalStore()
		child.Approvals.restore(nested.Approvals.snapshot())
		parent.mirrorInto(child.Approvals, nested.Interruptions, parentCalls)
		states[id] = &child
	}
	return states
}

// --- Serialization ---

type serialItem struct {
	Type  string          `json:"type"`
	Agent string          `json:"agent"`
	Input json.RawMessage `json:"input"`
	// Source and Display carry the item's provenance and UI projection across
	// an interruption.
	Source  Source      `json:"source,omitzero"`
	Display ItemDisplay `json:"display,omitzero"`
}

type serialResponse struct {
	ID     string            `json:"id"`
	Output []json.RawMessage `json:"output"`
	Usage  *Usage            `json:"usage,omitempty"`
	// Status and IncompleteReason survive so Truncated() holds after a resume —
	// see spec §2.7e.
	Status           string `json:"status,omitempty"`
	IncompleteReason string `json:"incomplete_reason,omitempty"`
}

// serialApprovalEntry is the per-tool approval entry (schema ≥ 1.1): a permanent
// allow/deny plus per-call id sets and messages.
type serialApprovalEntry struct {
	ApprovedAll   bool              `json:"approved_all,omitempty"`
	RejectedAll   bool              `json:"rejected_all,omitempty"`
	ApprovedIDs   []string          `json:"approved_ids,omitempty"`
	RejectedIDs   []string          `json:"rejected_ids,omitempty"`
	Messages      map[string]string `json:"messages,omitempty"`
	StickyMessage string            `json:"sticky_message,omitempty"`
}

type serialInterruption struct {
	Agent     string          `json:"agent"`
	ToolName  string          `json:"tool_name"`
	CallID    string          `json:"call_id"`
	Arguments string          `json:"arguments"`
	Raw       json.RawMessage `json:"raw"`
}

type serialRunState struct {
	SchemaVersion         string                         `json:"schema_version"`
	CurrentAgent          string                         `json:"current_agent"`
	CurrentTurn           int                            `json:"current_turn"`
	MaxTurns              int                            `json:"max_turns,omitempty"`
	OriginalInput         []json.RawMessage              `json:"original_input"`
	UserInput             []json.RawMessage              `json:"user_input,omitempty"`
	GeneratedItems        []serialItem                   `json:"generated_items"`
	SessionItems          []serialItem                   `json:"session_items,omitempty"`
	PersistedSessionItems int                            `json:"persisted_session_items,omitempty"`
	ToolsUsed             []string                       `json:"tools_used,omitempty"`
	ContextReset          bool                           `json:"context_reset,omitempty"`
	ContextFresh          bool                           `json:"context_fresh,omitempty"`
	PendingInput          *serialPendingInput            `json:"pending_input,omitempty"`
	ServerCursor          *serverCursor                  `json:"server_cursor,omitempty"`
	ModelResponses        []serialResponse               `json:"model_responses"`
	InterruptedResponse   *serialResponse                `json:"interrupted_response"`
	Interruptions         []serialInterruption           `json:"interruptions"`
	ApprovalEntries       map[string]serialApprovalEntry `json:"approval_entries,omitempty"`
	Usage                 *Usage                         `json:"usage,omitempty"`
	ReasoningItemIDPolicy string                         `json:"reasoning_item_id_policy,omitempty"`
	Extra                 map[string]json.RawMessage     `json:"extra,omitempty"`
	// NestedToolStates holds each agent-as-tool nested run's serialized paused
	// RunState, keyed by parent tool call id; decoded with the same registry.
	NestedToolStates map[string]json.RawMessage `json:"nested_tool_states,omitempty"`
	// UsagePending records an unattributed interrupted-response usage (see
	// RunState.usagePending); a pointer so absent decodes as re-arm.
	UsagePending *bool `json:"usage_pending,omitempty"`
	// ToolLoop is the tool-loop valves' count (schema ≥ 1.9); absent starts
	// it from zero.
	ToolLoop *toolLoopState `json:"tool_loop,omitempty"`
	// OverflowRetries defaults to zero for states from before schema 1.10.
	OverflowRetries int `json:"overflow_retries,omitempty"`

	// Guardrail results accumulated before the pause (schema ≥ 1.3), serialized
	// lossily as name + output payload — the live guardrail func is not restored.
	GuardrailResults []serialGuardrailResult `json:"guardrail_results,omitempty"`
}

// serialPendingInput is the persisted form of RunState.PendingInput: one item
// list per RunControl queue.
type serialPendingInput struct {
	Steer    []json.RawMessage `json:"steer,omitempty"`
	NextTurn []json.RawMessage `json:"next_turn,omitempty"`
	FollowUp []json.RawMessage `json:"follow_up,omitempty"`
}

// serialGuardrailResult is the persisted form of a guardrail result: name,
// stage and decision. The live Run func does not round-trip.
type serialGuardrailResult struct {
	Name       string          `json:"name,omitempty"`
	Stage      string          `json:"stage,omitempty"`
	Action     int             `json:"action,omitempty"`
	Message    string          `json:"message,omitempty"`
	ToolName   string          `json:"tool_name,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	Arguments  string          `json:"arguments,omitempty"`
	OutputInfo json.RawMessage `json:"output_info,omitempty"`
}

// marshalOutputInfo serializes a guardrail's OutputInfo, or nil when it is nil
// or unserializable — best-effort diagnostic data never fails the state.
func marshalOutputInfo(info any) json.RawMessage {
	if info == nil {
		return nil
	}
	raw, err := json.Marshal(info)
	if err != nil {
		return nil
	}
	return raw
}

// unmarshalOutputInfo decodes a raw OutputInfo payload back into a generic
// value; nil raw (absent) stays nil.
func unmarshalOutputInfo(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil
	}
	return v
}

func toSerialGuardrailResults(rs []GuardrailResult) []serialGuardrailResult {
	if len(rs) == 0 {
		return nil
	}
	out := make([]serialGuardrailResult, len(rs))
	for i, r := range rs {
		out[i] = serialGuardrailResult{
			Name:       r.Guardrail.Name,
			Stage:      string(r.Stage),
			Action:     int(r.Decision.Action),
			Message:    r.Decision.Message,
			ToolName:   r.ToolName,
			ToolCallID: r.ToolCallID,
			Arguments:  r.Arguments,
			OutputInfo: marshalOutputInfo(r.Decision.OutputInfo),
		}
	}
	return out
}

// The from-serial helpers rebuild results with a name-only stub guardrail (the
// live Run func does not round-trip).

func fromSerialGuardrailResults(rs []serialGuardrailResult) []GuardrailResult {
	if len(rs) == 0 {
		return nil
	}
	out := make([]GuardrailResult, len(rs))
	for i, r := range rs {
		stage := GuardrailStage(r.Stage)
		out[i] = GuardrailResult{
			Guardrail:  Guardrail{Name: r.Name, Stages: []GuardrailStage{stage}},
			Stage:      stage,
			Decision:   GuardrailDecision{Action: GuardrailAction(r.Action), Message: r.Message, OutputInfo: unmarshalOutputInfo(r.OutputInfo)},
			ToolName:   r.ToolName,
			ToolCallID: r.ToolCallID,
			Arguments:  r.Arguments,
		}
	}
	return out
}

// reasoningPolicyToString / reasoningPolicyFromString map the policy to its
// serialized form; Preserve (the default) serializes as absent.
func reasoningPolicyToString(p ReasoningItemIDPolicy) string {
	if p == ReasoningItemIDOmit {
		return "omit"
	}
	return ""
}

func reasoningPolicyFromString(s string) ReasoningItemIDPolicy {
	if s == "omit" {
		return ReasoningItemIDOmit
	}
	return ReasoningItemIDPreserve
}

// MarshalJSON serializes the run state to JSON for persistence.
func (s *RunState) MarshalJSON() ([]byte, error) {
	return s.marshalJSON(nil)
}

// MarshalJSONWithAgentKeys writes stable registry keys in place of agent names
// for the current agent, items, interruptions and nested pauses. Pass the same
// keys to RunStateFromJSON. A non-nil map must cover every referenced agent
// with a unique, nonempty key. A nil map uses names as MarshalJSON does.
func (s *RunState) MarshalJSONWithAgentKeys(keys map[*Agent]string) ([]byte, error) {
	seen := make(map[string]bool, len(keys))
	for agent, key := range keys {
		if agent == nil || key == "" {
			return nil, NewUserError("run state requires non-nil agents and nonempty registry keys")
		}
		if seen[key] {
			return nil, NewUserError("duplicate run state agent key %q", key)
		}
		seen[key] = true
	}
	return s.marshalJSON(keys)
}

type stateAgentKeys map[*Agent]string

func (keys stateAgentKeys) key(agent *Agent) (string, error) {
	if agent == nil {
		return "", nil
	}
	if keys == nil {
		return agent.Name, nil
	}
	if key, ok := keys[agent]; ok {
		return key, nil
	}
	return "", NewUserError("missing run state key for agent %q", agent.Name)
}

func (s *RunState) marshalJSON(keys stateAgentKeys) ([]byte, error) {
	current, err := keys.key(s.CurrentAgent)
	if err != nil {
		return nil, err
	}
	out := serialRunState{
		CurrentAgent:          current,
		SchemaVersion:         RunStateSchemaVersion,
		CurrentTurn:           s.CurrentTurn,
		MaxTurns:              s.MaxTurns,
		PersistedSessionItems: s.PersistedSessionItems,
		ToolsUsed:             s.ToolsUsed,
		ContextReset:          s.ContextReset,
		ContextFresh:          s.ContextFresh,
		Usage:                 s.Usage,
		ReasoningItemIDPolicy: reasoningPolicyToString(s.ReasoningItemIDPolicy),
		GuardrailResults:      toSerialGuardrailResults(s.GuardrailResults),
		Extra:                 s.Extra,
		UsagePending:          &s.usagePending,
		OverflowRetries:       s.overflowRetries,
	}
	if s.toolLoop.Turns > 0 {
		out.ToolLoop = &s.toolLoop
	}
	if s.cursor != (serverCursor{}) {
		out.ServerCursor = &s.cursor
	}
	// Nested agent-as-tool states serialize recursively.
	if len(s.nestedToolStates) > 0 {
		out.NestedToolStates = make(map[string]json.RawMessage, len(s.nestedToolStates))
		for callID, nested := range s.nestedToolStates {
			raw, err := nested.marshalJSON(keys)
			if err != nil {
				return nil, err
			}
			out.NestedToolStates[callID] = raw
		}
	}
	if out.OriginalInput, err = marshalInputItems(s.OriginalInput); err != nil {
		return nil, err
	}
	if out.UserInput, err = marshalInputItems(s.UserInput); err != nil {
		return nil, err
	}
	if !s.PendingInput.Empty() {
		p := &serialPendingInput{}
		if p.Steer, err = marshalInputItems(s.PendingInput.Steer); err != nil {
			return nil, err
		}
		if p.NextTurn, err = marshalInputItems(s.PendingInput.NextTurn); err != nil {
			return nil, err
		}
		if p.FollowUp, err = marshalInputItems(s.PendingInput.FollowUp); err != nil {
			return nil, err
		}
		out.PendingInput = p
	}
	if out.GeneratedItems, err = serializeItems(s.GeneratedItems, keys); err != nil {
		return nil, err
	}
	if out.SessionItems, err = serializeItems(s.SessionItems, keys); err != nil {
		return nil, err
	}
	for _, resp := range s.RawResponses {
		out.ModelResponses = append(out.ModelResponses, serializeResponse(resp))
	}
	if s.InterruptedResponse != nil {
		ir := serializeResponse(s.InterruptedResponse)
		out.InterruptedResponse = &ir
	}
	for _, it := range s.Interruptions {
		raw := json.RawMessage(it.Raw.RawJSON())
		agentKey, err := keys.key(it.Agent)
		if err != nil {
			return nil, err
		}
		out.Interruptions = append(out.Interruptions, serialInterruption{
			Agent: agentKey, ToolName: it.ToolName, CallID: it.CallID, Arguments: it.Arguments, Raw: raw,
		})
	}
	if s.Approvals != nil {
		out.ApprovalEntries = s.Approvals.snapshot()
	}
	return json.Marshal(out)
}

// marshalInputItems and unmarshalInputItems round-trip a Responses input-item
// list, one raw message per item.
func marshalInputItems(items []InputItem) ([]json.RawMessage, error) {
	var out []json.RawMessage
	for i := range items {
		raw, err := json.Marshal(items[i])
		if err != nil {
			return nil, err
		}
		out = append(out, raw)
	}
	return out, nil
}

func unmarshalInputItems(raw []json.RawMessage) ([]InputItem, error) {
	var out []InputItem
	for _, r := range raw {
		item, err := session.UnmarshalInputItem(r)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}

// serializeItems converts RunItems to their serialized input-item form.
func serializeItems(items []*RunItem, keys stateAgentKeys) ([]serialItem, error) {
	var out []serialItem
	for _, it := range items {
		in, err := it.ToInputItem()
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		agentKey, err := keys.key(it.Agent)
		if err != nil {
			return nil, err
		}
		si := serialItem{
			Type:    string(it.Kind),
			Agent:   agentKey,
			Input:   raw,
			Source:  it.Source,
			Display: it.Display(),
		}
		out = append(out, si)
	}
	return out, nil
}

func serializeResponse(resp *ModelResponse) serialResponse {
	sr := serialResponse{
		ID:               resp.ResponseID,
		Usage:            resp.Usage,
		Status:           resp.Status,
		IncompleteReason: resp.IncompleteReason,
	}
	for i := range resp.Output {
		sr.Output = append(sr.Output, json.RawMessage(resp.Output[i].RawJSON()))
	}
	return sr
}

// RunStateVersionSupported reports whether a serialized state stamped with
// version can be decoded by this SDK, from the version string alone.
func RunStateVersionSupported(version string) bool {
	return checkRunStateSchemaVersion(version) == nil
}

// checkRunStateSchemaVersion decides whether a serialized state can be decoded
// by this build: same major, minor within the window.
func checkRunStateSchemaVersion(v string) error {
	major, minor, ok := parseSchemaVersion(v)
	if !ok {
		return NewUserError("malformed run state schema version %q (want major.minor, e.g. %q)", v, RunStateSchemaVersion)
	}
	// The literal this package stamps, so it parses.
	wantMajor, wantMinor, _ := parseSchemaVersion(RunStateSchemaVersion)
	switch {
	case major != wantMajor:
		return NewUserError("run state schema version %q is from a different major version than this SDK's %q and cannot be decoded", v, RunStateSchemaVersion)
	case minor > wantMinor:
		return NewUserError("run state schema version %q is newer than this SDK's %q; resume it with the SDK that wrote it, or upgrade", v, RunStateSchemaVersion)
	case minor < runStateOldestDecodableMinor:
		return NewUserError("run state schema version %q is older than the oldest this SDK decodes (%d.%d)", v, wantMajor, runStateOldestDecodableMinor)
	}
	return nil
}

// parseSchemaVersion splits a "major.minor" version. Anything else — an absent
// version, a three-part one, a non-number — is not ok.
func parseSchemaVersion(v string) (major, minor int, ok bool) {
	majorText, minorText, found := strings.Cut(v, ".")
	if !found {
		return 0, 0, false
	}
	major, err := strconv.Atoi(majorText)
	if err != nil || major < 0 {
		return 0, 0, false
	}
	minor, err = strconv.Atoi(minorText)
	if err != nil || minor < 0 {
		return 0, 0, false
	}
	return major, minor, true
}

// RunStateFromJSON rebuilds a RunState from MarshalJSON output of a decodable
// schema version. The registry maps names (or keys from MarshalJSONWithAgentKeys)
// to every agent that participated in the run.
func RunStateFromJSON(data []byte, registry map[string]*Agent) (*RunState, error) {
	var in serialRunState
	if err := json.Unmarshal(data, &in); err != nil {
		return nil, fmt.Errorf("decoding run state: %w", err)
	}
	if err := checkRunStateSchemaVersion(in.SchemaVersion); err != nil {
		return nil, err
	}
	if in.OverflowRetries < 0 {
		return nil, NewUserError("run state overflow_retries must be non-negative")
	}
	// Collects the names the registry misses (an empty name is "no agent") —
	// see spec §2.5.
	var missingAgents []string
	seenMissing := map[string]bool{}
	lookup := func(name string) *Agent {
		a := registry[name]
		if a == nil && name != "" && !seenMissing[name] {
			seenMissing[name] = true
			missingAgents = append(missingAgents, name)
		}
		return a
	}

	st := &RunState{
		CurrentAgent:          lookup(in.CurrentAgent),
		CurrentTurn:           in.CurrentTurn,
		MaxTurns:              in.MaxTurns,
		PersistedSessionItems: in.PersistedSessionItems,
		ToolsUsed:             in.ToolsUsed,
		ContextReset:          in.ContextReset,
		ContextFresh:          in.ContextFresh,
		Usage:                 in.Usage,
		ReasoningItemIDPolicy: reasoningPolicyFromString(in.ReasoningItemIDPolicy),
		GuardrailResults:      fromSerialGuardrailResults(in.GuardrailResults),
		Extra:                 in.Extra,
		Approvals:             NewApprovalStore(),
		overflowRetries:       in.OverflowRetries,
		// Absent means the debt exists: re-arming is the safe direction.
		usagePending: in.UsagePending == nil || *in.UsagePending,
	}
	if st.CurrentAgent == nil {
		return nil, NewUserError("run state references unknown agent %q; add it to the registry", in.CurrentAgent)
	}
	if st.Usage == nil {
		st.Usage = NewUsage()
	}
	if in.ToolLoop != nil {
		st.toolLoop = *in.ToolLoop
	}
	if in.ServerCursor != nil {
		st.cursor = *in.ServerCursor
	}

	var err error
	if st.OriginalInput, err = unmarshalInputItems(in.OriginalInput); err != nil {
		return nil, err
	}
	if st.UserInput, err = unmarshalInputItems(in.UserInput); err != nil {
		return nil, err
	}
	if in.PendingInput != nil {
		if st.PendingInput.Steer, err = unmarshalInputItems(in.PendingInput.Steer); err != nil {
			return nil, err
		}
		if st.PendingInput.NextTurn, err = unmarshalInputItems(in.PendingInput.NextTurn); err != nil {
			return nil, err
		}
		if st.PendingInput.FollowUp, err = unmarshalInputItems(in.PendingInput.FollowUp); err != nil {
			return nil, err
		}
	}
	if st.GeneratedItems, err = deserializeItems(in.GeneratedItems, lookup); err != nil {
		return nil, err
	}
	if st.SessionItems, err = deserializeItems(in.SessionItems, lookup); err != nil {
		return nil, err
	}
	for _, sr := range in.ModelResponses {
		resp, err := deserializeResponse(sr)
		if err != nil {
			return nil, err
		}
		st.RawResponses = append(st.RawResponses, resp)
	}
	if in.InterruptedResponse != nil {
		resp, err := deserializeResponse(*in.InterruptedResponse)
		if err != nil {
			return nil, err
		}
		st.InterruptedResponse = resp
	}
	for _, si := range in.Interruptions {
		var raw responses.ResponseOutputItemUnion
		if err := json.Unmarshal(si.Raw, &raw); err != nil {
			return nil, err
		}
		st.Interruptions = append(st.Interruptions, &ToolApprovalItem{
			Agent: lookup(si.Agent), ToolName: si.ToolName, CallID: si.CallID, Arguments: si.Arguments, Raw: raw,
		})
	}
	st.Approvals.restore(in.ApprovalEntries)
	// Nested agent-as-tool states rebuild recursively via the same registry.
	// Absent → nil.
	if len(in.NestedToolStates) > 0 {
		st.nestedToolStates = make(map[string]*RunState, len(in.NestedToolStates))
		for callID, raw := range in.NestedToolStates {
			nested, err := RunStateFromJSON(raw, registry)
			if err != nil {
				return nil, fmt.Errorf("decoding nested tool state %q: %w", callID, err)
			}
			st.nestedToolStates[callID] = nested
		}
	}
	if len(missingAgents) > 0 {
		return nil, NewUserError("run state names agents missing from the registry: %s", strings.Join(missingAgents, ", "))
	}
	return st, nil
}

// deserializeItems rebuilds RunItems from their serialized input-item form.
func deserializeItems(items []serialItem, lookup func(string) *Agent) ([]*RunItem, error) {
	var out []*RunItem
	for _, si := range items {
		item, err := session.UnmarshalInputItem(si.Input)
		if err != nil {
			return nil, err
		}
		disp := si.Display
		out = append(out, &RunItem{
			Kind:     ItemKind(si.Type),
			Agent:    lookup(si.Agent),
			Source:   si.Source,
			RawInput: &item,
			// SDK-only tool-result data survives the round-trip on the item
			// itself; Output is not serialized — only the replayed input form.
			Extra:   disp.Extra,
			IsError: disp.IsError,
			display: &disp,
		})
	}
	return out, nil
}

func deserializeResponse(sr serialResponse) (*ModelResponse, error) {
	resp := &ModelResponse{
		ResponseID:       sr.ID,
		Usage:            sr.Usage,
		Status:           sr.Status,
		IncompleteReason: sr.IncompleteReason,
	}
	if resp.Usage == nil {
		resp.Usage = NewUsage()
	}
	for _, raw := range sr.Output {
		var item responses.ResponseOutputItemUnion
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		resp.Output = append(resp.Output, item)
	}
	return resp, nil
}

// mergeNestedStates combines nested states still cached on the run context
// with those freshly paused this turn, preferring the fresh; nil when empty.
func mergeNestedStates(carried, fresh map[string]*RunState) map[string]*RunState {
	if len(carried) == 0 && len(fresh) == 0 {
		return nil
	}
	out := make(map[string]*RunState, len(carried)+len(fresh))
	maps.Copy(out, carried)
	maps.Copy(out, fresh)
	return out
}

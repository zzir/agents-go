package agents

import (
	"context"
	"fmt"
	"runtime/debug"
	"slices"
)

// GuardrailStage identifies where in a run a guardrail is consulted.
type GuardrailStage string

const (
	// StageInput inspects the run's input before the first model call,
	// concurrently with it unless Guardrail.Blocking is set.
	StageInput GuardrailStage = "input"
	// StageOutput inspects the final output before it is persisted.
	StageOutput GuardrailStage = "output"
	// StageToolInput inspects a tool call's arguments before the tool runs.
	StageToolInput GuardrailStage = "tool_input"
	// StageToolOutput inspects a tool's result before it is fed back to the model.
	StageToolOutput GuardrailStage = "tool_output"
)

// GuardrailAction is a guardrail's verdict.
type GuardrailAction int

const (
	// GuardrailAllow lets the run proceed unchanged. The zero value.
	GuardrailAllow GuardrailAction = iota
	// GuardrailReplace substitutes GuardrailDecision.Message for the inspected
	// content and lets the run continue.
	GuardrailReplace
	// GuardrailTrip halts the run with a *GuardrailTripwireError.
	GuardrailTrip
)

// GuardrailDecision is what a guardrail returns.
type GuardrailDecision struct {
	// Action is the verdict. The zero value allows.
	Action GuardrailAction
	// Message is the replacement content when Action is GuardrailReplace: the
	// run input, the final output, the tool's result or its output, by stage —
	// see spec §2.6.
	Message string
	// OutputInfo is diagnostic data carried on the result whatever the action.
	OutputInfo any
}

// Allow returns an allowing decision carrying optional diagnostic data.
func Allow(outputInfo any) GuardrailDecision {
	return GuardrailDecision{Action: GuardrailAllow, OutputInfo: outputInfo}
}

// Replace returns a decision that substitutes message for the inspected
// content and lets the run continue.
func Replace(message string, outputInfo any) GuardrailDecision {
	return GuardrailDecision{Action: GuardrailReplace, Message: message, OutputInfo: outputInfo}
}

// Trip returns a decision that halts the run with a *GuardrailTripwireError.
func Trip(outputInfo any) GuardrailDecision {
	return GuardrailDecision{Action: GuardrailTrip, OutputInfo: outputInfo}
}

// GuardrailPayload is what a guardrail inspects; Agent is always the agent
// whose turn is guarded, the other fields are populated per Stage.
type GuardrailPayload struct {
	Stage GuardrailStage
	Agent *Agent

	// Input is the run input under inspection (StageInput).
	Input []InputItem
	// NewInput contains only the submitted items or the injected batch.
	// On a handoff, it is the full filtered input offered to the target.
	NewInput []InputItem
	// Output is the run's final output (StageOutput) or a tool's result
	// (StageToolOutput).
	Output any

	// ToolName, ToolCallID and Arguments describe the tool call at the tool
	// stages; Arguments is the raw JSON the model emitted.
	ToolName   string
	ToolCallID string
	Arguments  string
	// ToolCallCount counts all function calls in the original response,
	// including handoffs and unknown tools. It stays the same on resume.
	ToolCallCount int
}

// Guardrail inspects a run at one or more stages and decides whether to allow,
// substitute or halt; placement decides scope — see spec §2.6.
//
//	scanner := agents.Guardrail{
//	    Name:   "pii",
//	    Stages: []agents.GuardrailStage{agents.StageInput, agents.StageToolInput, agents.StageOutput},
//	    Run: func(ctx context.Context, rc *agents.RunContext, p agents.GuardrailPayload) (agents.GuardrailDecision, error) {
//	        ...
//	    },
//	}
type Guardrail struct {
	// Name identifies the guardrail in results and errors.
	Name string
	// Stages lists where this guardrail is consulted; none means never run.
	Stages []GuardrailStage
	// Blocking makes a StageInput guardrail a gate before the first model call
	// instead of racing it. No effect at other stages.
	Blocking bool
	// Run inspects the payload and returns a decision.
	Run func(ctx context.Context, rc *RunContext, p GuardrailPayload) (GuardrailDecision, error)
}

// Covers reports whether the guardrail participates in the given stage.
func (g Guardrail) Covers(stage GuardrailStage) bool {
	return slices.Contains(g.Stages, stage)
}

// resolvedName returns Name, or a stable label when unset.
func (g Guardrail) resolvedName() string {
	if g.Name != "" {
		return g.Name
	}
	return "guardrail"
}

// GuardrailResult pairs a guardrail with the decision it made at one stage;
// every consulted guardrail produces one, allowing decisions included.
type GuardrailResult struct {
	Guardrail Guardrail
	Stage     GuardrailStage
	Decision  GuardrailDecision
	// Agent is the agent whose turn was guarded.
	Agent *Agent
	// Checked is the inspected value; nil at StageToolInput, where Arguments
	// carries it.
	Checked any
	// ToolName, ToolCallID and Arguments identify the call at the tool stages.
	ToolName   string
	ToolCallID string
	Arguments  string
}

// GuardrailTripwireError is returned when a guardrail trips, at any stage.
type GuardrailTripwireError struct {
	Result GuardrailResult
}

func (e *GuardrailTripwireError) Error() string {
	return fmt.Sprintf("%s guardrail %s tripwire triggered", e.Result.Stage, e.Result.Guardrail.resolvedName())
}

// Stage reports where the tripwire fired.
func (e *GuardrailTripwireError) Stage() GuardrailStage { return e.Result.Stage }

func newTripwireError(res GuardrailResult) *GuardrailTripwireError {
	return &GuardrailTripwireError{Result: res}
}

// --- execution --------------------------------------------------------------

// selectStage returns the guardrails covering stage, preserving order.
func selectStage(guardrails []Guardrail, stage GuardrailStage) []Guardrail {
	var out []Guardrail
	for _, g := range guardrails {
		if g.Covers(stage) {
			out = append(out, g)
		}
	}
	return out
}

// guardrailPanicError converts a recovered guardrail panic into an error with a
// truncated stack.
func guardrailPanicError(stage GuardrailStage, name string, recovered any) error {
	stack := debug.Stack()
	const maxStack = 4096
	if len(stack) > maxStack {
		stack = append(stack[:maxStack:maxStack], "... (stack truncated)"...)
	}
	return fmt.Errorf("%s guardrail %q panicked: %v\n%s", stage, name, recovered, stack)
}

// runOne invokes a guardrail, recovering panics into errors.
func runOne(ctx context.Context, rc *RunContext, g Guardrail, p GuardrailPayload) (d GuardrailDecision, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = guardrailPanicError(p.Stage, g.resolvedName(), rec)
		}
	}()
	return g.Run(ctx, rc, p)
}

// runStageConcurrent runs sel — the guardrails covering p.Stage — concurrently,
// failing fast on the first tripwire or error; results come back in declaration
// order — see spec §2.6.
func runStageConcurrent(ctx context.Context, rc *RunContext, sel []Guardrail, p GuardrailPayload) ([]GuardrailResult, error) {
	if len(sel) == 0 {
		return nil, nil
	}
	gctx, cancel := context.WithCancel(ctx)
	defer cancel()

	type outcome struct {
		index  int
		result GuardrailResult
		err    error
	}
	// Buffered to len(sel) so a late goroutine can deliver and exit after an
	// early return.
	done := make(chan outcome, len(sel))
	for i, g := range sel {
		go func() {
			d, err := runOne(gctx, rc, g, p)
			done <- outcome{index: i, result: newGuardrailResult(g, p, d), err: err}
		}()
	}
	outcomes := make([]outcome, 0, len(sel))
	declared := func() []GuardrailResult {
		slices.SortFunc(outcomes, func(a, b outcome) int { return a.index - b.index })
		results := make([]GuardrailResult, 0, len(outcomes))
		for _, oc := range outcomes {
			results = append(results, oc.result)
		}
		return results
	}
	for range sel {
		oc := <-done
		if oc.err != nil {
			return declared(), oc.err
		}
		outcomes = append(outcomes, oc)
		if oc.result.Decision.Action == GuardrailTrip {
			return declared(), newTripwireError(oc.result)
		}
	}
	return declared(), nil
}

// inputReplacement reports the substituted run input when a StageInput
// guardrail returned Replace — see spec §2.6.
func inputReplacement(results []GuardrailResult) ([]InputItem, bool) {
	for _, r := range results {
		if r.Decision.Action == GuardrailReplace {
			return InputItemsFromText(r.Decision.Message), true
		}
	}
	return nil, false
}

// checkedValue is the inspected value recorded on a result; nil at StageToolInput.
func checkedValue(p GuardrailPayload) any {
	switch p.Stage {
	case StageInput:
		return p.Input
	case StageOutput, StageToolOutput:
		return p.Output
	default:
		return nil
	}
}

// newGuardrailResult records g's decision d over payload p.
func newGuardrailResult(g Guardrail, p GuardrailPayload, d GuardrailDecision) GuardrailResult {
	return GuardrailResult{
		Guardrail:  g,
		Stage:      p.Stage,
		Decision:   d,
		Agent:      p.Agent,
		Checked:    checkedValue(p),
		ToolName:   p.ToolName,
		ToolCallID: p.ToolCallID,
		Arguments:  p.Arguments,
	}
}

// runStageSequential runs sel — the guardrails covering p.Stage — in order,
// stopping at the first Replace or Trip; it returns the results so far — see
// spec §2.6.
func runStageSequential(ctx context.Context, rc *RunContext, sel []Guardrail, p GuardrailPayload) (results []GuardrailResult, replacement string, replaced bool, err error) {
	for _, g := range sel {
		d, rerr := runOne(ctx, rc, g, p)
		res := newGuardrailResult(g, p, d)
		if rerr != nil {
			return results, "", false, rerr
		}
		results = append(results, res)
		switch d.Action {
		case GuardrailReplace:
			return results, d.Message, true, nil
		case GuardrailTrip:
			return results, "", false, newTripwireError(res)
		}
	}
	return results, "", false, nil
}

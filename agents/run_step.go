package agents

import (
	"context"
	"log/slog"
	"slices"
)

// nextStepKind enumerates what the runner should do after a single turn.
type nextStepKind int

const (
	stepRunAgain nextStepKind = iota
	stepFinalOutput
	stepHandoff
	stepInterruption
)

// singleStepResult is the outcome of processing one model response and running
// any resulting tools/handoffs.
type singleStepResult struct {
	NewStepItems  []*RunItem
	NextStep      nextStepKind
	FinalOutput   any
	TerminalTools []string
	NewAgent      *Agent
	Handoff       *Handoff // the handoff taken, when NextStep is stepHandoff
	Interruptions []*ToolApprovalItem
	// NestedStates carries the paused RunState of each agent-as-tool nested run
	// that interrupted this turn, keyed by parent tool call id.
	NestedStates map[string]*RunState
}

// toolRunFunction pairs a function tool call with the tool that handles it.
type toolRunFunction struct {
	Tool      *Tool
	Call      functionCall
	callCount int
}

// toolRunHandoff pairs a handoff tool call with the handoff that handles it.
type toolRunHandoff struct {
	Handoff Handoff
	Call    functionCall
}

// functionCall is the minimal view of a model-emitted function/handoff call.
type functionCall struct {
	CallID    string
	Name      string
	Arguments string
	Raw       OutputItem
}

// ToolNotFoundBehavior controls handling of a model tool call that names no
// known tool on the agent.
type ToolNotFoundBehavior int

const (
	// ToolNotFoundError aborts the run with a ModelBehaviorError (default).
	ToolNotFoundError ToolNotFoundBehavior = iota
	// ToolNotFoundReturnToModel synthesizes an error tool output and continues,
	// letting the model correct itself on the next turn.
	ToolNotFoundReturnToModel
)

// ParseToolNotFoundBehavior converts a string to a ToolNotFoundBehavior:
// "error" (or ""), "return_to_model" or "return_error_to_model"; else error.
func ParseToolNotFoundBehavior(s string) ToolNotFoundBehavior {
	switch s {
	case "return_to_model", "return_error_to_model":
		return ToolNotFoundReturnToModel
	default:
		return ToolNotFoundError
	}
}

// String returns the string representation of the behavior.
func (b ToolNotFoundBehavior) String() string {
	switch b {
	case ToolNotFoundReturnToModel:
		return "return_to_model"
	default:
		return "error"
	}
}

// processedResponse is the classified content of a model response.
type processedResponse struct {
	NewItems     []*RunItem
	Functions    []toolRunFunction
	Handoffs     []toolRunHandoff
	ToolsUsed    []string
	UnknownTools []functionCall
	// CallIDs is every function-shaped call — tool, handoff or unknown — in
	// the order the model emitted them; results merge back in this order.
	CallIDs []string
}

func (p *processedResponse) hasToolsToRun() bool {
	return len(p.Functions) > 0 || len(p.Handoffs) > 0 || len(p.UnknownTools) > 0
}

// processModelResponse classifies each output item of a model response into
// run items and pending tool/handoff actions.
func processModelResponse(
	agent *Agent,
	tools []*Tool,
	handoffs []Handoff,
	resp *ModelResponse,
	toolNotFound ToolNotFoundBehavior,
) (*processedResponse, error) {
	handoffMap := make(map[string]Handoff, len(handoffs))
	for _, h := range handoffs {
		handoffMap[h.ToolName] = h
	}
	// A tool with no OnInvoke fails AT INVOCATION as a UserError; filtering it
	// here would route the call to not-found and blame the model.
	functionMap := make(map[string]*Tool)
	for _, t := range tools {
		functionMap[t.Name] = t
	}

	pr := &processedResponse{}
	for _, output := range resp.Output {
		switch output.Type {
		case "message":
			pr.NewItems = append(pr.NewItems, NewModelItem(ItemMessage, agent, output))
		case "reasoning":
			pr.NewItems = append(pr.NewItems, NewModelItem(ItemReasoning, agent, output))
		case "function_call":
			fc := output.AsFunctionCall()
			call := functionCall{CallID: fc.CallID, Name: fc.Name, Arguments: fc.Arguments, Raw: output}
			pr.ToolsUsed = append(pr.ToolsUsed, fc.Name)
			pr.CallIDs = append(pr.CallIDs, fc.CallID)
			if h, ok := handoffMap[fc.Name]; ok {
				pr.NewItems = append(pr.NewItems, NewModelItem(ItemHandoffCall, agent, output))
				pr.Handoffs = append(pr.Handoffs, toolRunHandoff{Handoff: h, Call: call})
				continue
			}
			ft, ok := functionMap[fc.Name]
			if !ok {
				if toolNotFound == ToolNotFoundReturnToModel {
					// Record the call and let executeToolsAndSideEffects synthesize
					// an error output, so the model can correct itself next turn.
					pr.NewItems = append(pr.NewItems, NewModelItem(ItemToolCall, agent, output))
					pr.UnknownTools = append(pr.UnknownTools, call)
					continue
				}
				return nil, NewModelBehaviorError("tool %q not found on agent %q", fc.Name, agent.Name)
			}
			pr.NewItems = append(pr.NewItems, NewModelItem(ItemToolCall, agent, output))
			pr.Functions = append(pr.Functions, toolRunFunction{Tool: ft, Call: call})
		default:
			// An item type this SDK does not model: dropping it would corrupt the
			// next turn's history, so ItemUnknown carries the bytes through.
			pr.NewItems = append(pr.NewItems, NewModelItem(ItemUnknown, agent, output))
		}
	}
	for i := range pr.Functions {
		pr.Functions[i].callCount = len(pr.CallIDs)
	}
	return pr, nil
}

// executeToolsAndSideEffects runs the tools and handoffs the turn's response
// requested and decides the next step; preStep is the model's view before the
// turn, and a resumed turn skips re-appending its items.
func (r *runner) executeToolsAndSideEffects(ctx context.Context, call *turnCall, preStep []*RunItem) (*singleStepResult, error) {
	// A buffered model response can finish even after the caller cancels.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	agent, pr, resp, resumed := r.state.agent, call.processed, call.resp, call.resumed
	newStepItems := make([]*RunItem, 0, len(pr.NewItems))
	if !resumed {
		newStepItems = append(newStepItems, pr.NewItems...)
	}

	// A resume re-processes the interrupted response; sibling calls that
	// completed before the pause are dropped, unknown ones included.
	functions, unknown := pr.Functions, pr.UnknownTools
	if resumed {
		completed := completedCallIDs(preStep)
		functions = slices.DeleteFunc(slices.Clone(functions), func(f toolRunFunction) bool {
			return completed[f.Call.CallID]
		})
		unknown = slices.DeleteFunc(slices.Clone(unknown), func(c functionCall) bool {
			return completed[c.CallID]
		})
	}

	// Partition calls by approval — except on a truncated response, whose
	// calls must neither run nor ASK: all go to truncatedCallResults (§2.7e).
	var toRun []toolRunFunction
	var interruptions []*ToolApprovalItem
	var rejected []functionToolResult
	var err error
	if resp.Truncated() {
		toRun = functions
	} else {
		toRun, interruptions, rejected, err = r.partitionByApproval(ctx, agent, functions)
		if err != nil {
			return nil, err
		}
	}

	// If any tool call awaits approval, pause the run before executing anything
	// so that nothing runs twice when the run resumes.
	if len(interruptions) > 0 {
		r.log.component("tool").Info(ctx, "waiting for approval",
			slog.Int("pending", len(interruptions)))
		return &singleStepResult{
			NewStepItems:  newStepItems,
			NextStep:      stepInterruption,
			Interruptions: interruptions,
		}, nil
	}

	// Run the approved tools in parallel, then merge with the rejected results
	// in original call order so items and hooks see every call.
	var executed, refusedHandoffs []functionToolResult
	handoffs := pr.Handoffs
	if resp.Truncated() {
		// None of the calls run, the handoffs included: each is answered with
		// a refusal and the model resends (spec §2.7e).
		r.log.component("tool").Warn(ctx, "response truncated; refusing to run its tool calls",
			slog.Int("calls", len(toRun)+len(handoffs)))
		RecordDiagnostic(ctx, DiagResponseTruncated, nil, map[string]any{
			"calls": len(toRun) + len(handoffs), "response_id": resp.ResponseID,
		})
		calls := make([]functionCall, 0, len(toRun))
		for _, run := range toRun {
			calls = append(calls, run.Call)
		}
		executed = truncatedCallResults(agent, calls)
		calls = calls[:0]
		for _, h := range handoffs {
			calls = append(calls, h.Call)
		}
		refusedHandoffs = truncatedCallResults(agent, calls)
		handoffs = nil
	} else {
		executed, err = r.runFunctionTools(ctx, agent, toRun)
		if err != nil {
			return nil, err
		}
	}
	// Unknown calls (ToolNotFoundReturnToModel) are answered with an error
	// output like any other failed call; hasToolsToRun stays true, forcing
	// another turn.
	if len(unknown) > 0 {
		names := make([]string, len(unknown))
		for i, call := range unknown {
			names[i] = call.Name
		}
		// Data, not SetError: the run is not failed. The name is model-chosen,
		// recorded regardless.
		r.agentSpan.Set("tool_not_found", names)
	}
	functionResults := orderToolResults(pr.CallIDs, executed, rejected, refusedHandoffs, unknownCallResults(agent, unknown))

	var nestedInterruptions []*ToolApprovalItem
	var nestedStates map[string]*RunState
	for _, fr := range functionResults {
		if len(fr.nestedInterruptions) > 0 {
			// A nested run paused for approval: gather its interruptions and
			// cache its state by call id; its output is withheld until resume.
			nestedInterruptions = append(nestedInterruptions, fr.nestedInterruptions...)
			if fr.nestedState != nil {
				if nestedStates == nil {
					nestedStates = map[string]*RunState{}
				}
				nestedStates[fr.call.CallID] = fr.nestedState
			}
			continue
		}
		if fr.outputItem != nil {
			r.rc.Approvals.finishCall(fr.call.Name, fr.call.CallID)
			newStepItems = append(newStepItems, fr.outputItem)
		}
	}

	// A paused nested run pauses the parent too, surfacing its interruptions
	// as the parent's own; completed siblings keep their outputs.
	if len(nestedInterruptions) > 0 {
		return &singleStepResult{
			NewStepItems:  newStepItems,
			NextStep:      stepInterruption,
			Interruptions: nestedInterruptions,
			NestedStates:  nestedStates,
		}, nil
	}

	// The tool-loop valves see a turn that did not pause — see spec §2.7d.
	if err := r.noteToolTurn(ctx, functionResults); err != nil {
		return nil, err
	}

	// Handoffs take precedence: switch to the first requested target agent.
	if len(handoffs) > 0 {
		return r.executeHandoff(ctx, agent, handoffs, newStepItems)
	}

	// Every tool in the batch asked to stop: honor it with the last output.
	// Unanimity, not "any" — spec §2.3c.
	if allTerminate(functionResults) {
		return &singleStepResult{
			NewStepItems:  newStepItems,
			NextStep:      stepFinalOutput,
			FinalOutput:   coerceToolFinalOutput(agent, functionResults[len(functionResults)-1].terminalOutput),
			TerminalTools: pr.ToolsUsed,
		}, nil
	}

	// Determine whether the model produced a final output this turn.
	lastMessage := lastMessageItem(newStepItems)
	// Tool activity without any message (e.g. only rejected calls): the results
	// must go back to the model.
	hasToolActivityWithoutMessage := lastMessage == nil && len(pr.ToolsUsed) > 0
	if !pr.hasToolsToRun() && !hasToolActivityWithoutMessage {
		return r.decideFinalOutput(ctx, call, preStep, lastMessage, newStepItems)
	}

	// Otherwise, feed tool results back to the model for another turn.
	return &singleStepResult{NewStepItems: newStepItems, NextStep: stepRunAgain}, nil
}

// decideFinalOutput reads a tool-free turn's last message as the final output;
// a refusal or a bad structured output goes through ErrorHandlers — spec §2.3.
func (r *runner) decideFinalOutput(ctx context.Context, call *turnCall, preStep []*RunItem, lastMessage *RunItem, newStepItems []*RunItem) (*singleStepResult, error) {
	agent, outputSchema := r.state.agent, call.snapshot.OutputSchema
	// recoverVia asks an ErrorHandlers hook to complete the run in place of
	// cause, appending its message; ok is false when no handler took it.
	recoverVia := func(kind string, handler RunErrorHandler, cause error) (final any, ok bool, err error) {
		rec, err := r.resolveErrorRecovery(ctx, kind, handler, cause, agent,
			r.state.originalInput, slices.Concat(preStep, newStepItems), []*ModelResponse{call.resp})
		if err != nil || rec == nil {
			return nil, false, err
		}
		if rec.message != nil {
			newStepItems = append(newStepItems, rec.message)
		}
		return rec.finalOutput, true, nil
	}
	finalOutput := func(final any) (*singleStepResult, error) {
		return &singleStepResult{NewStepItems: newStepItems, NextStep: stepFinalOutput, FinalOutput: final}, nil
	}

	var text string
	if lastMessage != nil {
		text = lastMessage.Text()
		if refusal := lastMessage.refusal(); refusal != "" {
			refErr := &ModelRefusalError{Refusal: refusal}
			final, ok, err := recoverVia("model_refusal", r.opts.Exec.ErrorHandlers.ModelRefusal, refErr)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, refErr
			}
			return finalOutput(final)
		}
	}
	if outputSchema == nil {
		// Plain text: the message text, or "" when the model produced nothing.
		return finalOutput(text)
	}
	if text == "" {
		mbErr := NewModelBehaviorError("model returned no final output for the structured output type")
		final, ok, err := recoverVia("invalid_final_output", r.opts.Exec.ErrorHandlers.InvalidFinalOutput, mbErr)
		if err != nil {
			return nil, err
		}
		if !ok {
			return &singleStepResult{NewStepItems: newStepItems, NextStep: stepRunAgain}, nil
		}
		return finalOutput(final)
	}
	final, err := outputSchema.ValidateJSON(text)
	if err != nil {
		mbErr := NewModelBehaviorError("failed to parse structured output: %v", err)
		var ok bool
		final, ok, err = recoverVia("invalid_final_output", r.opts.Exec.ErrorHandlers.InvalidFinalOutput, mbErr)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, mbErr
		}
	}
	return finalOutput(final)
}

// orderToolResults merges every group of results back into the model's call
// order (callIDs), matched by call id; a call without a result is skipped.
func orderToolResults(callIDs []string, groups ...[]functionToolResult) []functionToolResult {
	byCallID := make(map[string]functionToolResult, len(callIDs))
	for _, g := range groups {
		for _, r := range g {
			byCallID[r.call.CallID] = r
		}
	}
	out := make([]functionToolResult, 0, len(byCallID))
	for _, id := range callIDs {
		if res, ok := byCallID[id]; ok {
			out = append(out, res)
			delete(byCallID, id)
		}
	}
	return out
}

// completedCallIDs lists the calls whose output already exists among
// priorItems: on a resume they must be neither re-run nor re-output.
func completedCallIDs(priorItems []*RunItem) map[string]bool {
	completed := map[string]bool{}
	for _, it := range priorItems {
		if id, isCall, isOutput := runItemCallID(it); isCall {
			delete(completed, id)
		} else if isOutput {
			completed[id] = true
		}
	}
	return completed
}

// allTerminate reports whether every tool in the batch asked the run to stop.
// An empty batch does not.
func allTerminate(results []functionToolResult) bool {
	if len(results) == 0 {
		return false
	}
	for _, res := range results {
		if res.terminalOutput == nil {
			return false
		}
	}
	return true
}

// coerceToolFinalOutput renders a tool's output as the run's final output: the raw
// value for an agent with an output type, else a string via stringifyToolOutput.
func coerceToolFinalOutput(agent *Agent, output any) any {
	if agent.OutputType != nil {
		return output
	}
	if s, ok := output.(string); ok {
		return s
	}
	return stringifyToolOutput(output)
}

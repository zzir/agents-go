package agents

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/zzir/agents-go/tracing"
)

// functionToolResult bundles a tool's output item with the tool and raw value.
// A paused nested run has a nil outputItem and the nested fields set.
type functionToolResult struct {
	tool                *Tool
	outputItem          *RunItem
	output              any
	call                functionCall
	nestedInterruptions []*ToolApprovalItem
	nestedState         *RunState
	// usage is what the tool spent on model calls of its own (an agent-as-tool's
	// nested run, a summarization step). Nil when the tool called no model.
	usage *Usage
	// A terminating tool keeps its checked output for the caller. Even an
	// empty ToolResult produces a non-nil string. Nil means continue.
	terminalOutput any
	// failed marks a call that did not run to a result — see spec §2.7d.
	failed bool
}

// toolPanicError is a panic recovered from user tool code. Error() is one line
// (fed back to the model); the stack is appended only on the fatal path.
type toolPanicError struct {
	toolName string
	value    any
	stack    []byte
}

// newToolPanicError captures the panic value and stack; call it inside the
// recovering defer so the stack still shows the origin frames.
func newToolPanicError(toolName string, p any) *toolPanicError {
	return &toolPanicError{toolName: toolName, value: p, stack: debug.Stack()}
}

func (e *toolPanicError) Error() string {
	return fmt.Sprintf("tool %q panicked: %v", e.toolName, e.value)
}

// fatalError formats the panic for the run-aborting path, appending the stack
// and classifying it as CodeToolPanic; errors.As still reaches *toolPanicError.
func (e *toolPanicError) fatalError() error {
	return &codedError{
		code:  CodeToolPanic,
		msg:   fmt.Sprintf("%v\n\n%s", e, e.stack),
		cause: e,
	}
}

// runFunctionTools invokes every function tool call concurrently, returning
// results in the original call order. Hook callbacks fire around each call.
func (r *runner) runFunctionTools(ctx context.Context, agent *Agent, runs []toolRunFunction) ([]functionToolResult, error) {
	if len(runs) == 0 {
		return nil, nil
	}
	results := make([]functionToolResult, len(runs))
	// fatalErrs records each call's aborting error by index, so the error
	// surfaced is the lowest index, not whichever goroutine finished first.
	fatalErrs := make([]error, len(runs))
	g, gctx := errgroup.WithContext(ctx)
	if limit := r.opts.Exec.MaxToolConcurrency; limit > 0 {
		g.SetLimit(limit)
	}
	// Tools hand progress to this goroutine, the only one that yields — see
	// spec §2.7g. A blocking run has no consumer and push stays nil.
	progress := make(chan *ToolProgressEvent)
	batchDone := make(chan struct{})
	defer close(batchDone)
	var push func(*ToolProgressEvent)
	if r.rawEvents {
		push = func(ev *ToolProgressEvent) {
			select {
			case progress <- ev:
			case <-batchDone:
			}
		}
	}
	// Launched off this goroutine: g.Go blocks at the concurrency limit while
	// the calls already running still have progress to drain.
	waited := make(chan error, 1)
	go func() {
		for i, run := range runs {
			g.Go(func() (err error) {
				defer func() {
					// errgroup does not recover panics: the tool body's own is already
					// an error (invokeTool); anything else here aborts the run.
					if p := recover(); p != nil {
						err = newToolPanicError(run.Call.Name, p).fatalError()
					}
					if err != nil {
						fatalErrs[i] = err
					}
				}()
				// A call may have waited for a concurrency slot. Check the run
				// context separately from errgroup's sibling cancellation.
				if err := ctx.Err(); err != nil {
					return err
				}
				results[i], err = r.runOneTool(gctx, ctx, agent, run, push)
				return err
			})
		}
		waited <- g.Wait()
	}()
	var werr error
	for waiting := true; waiting; {
		select {
		case ev := <-progress:
			r.emit(ev)
		case werr = <-waited:
			waiting = false
		}
	}
	if werr != nil {
		// The first cause, not the first casualty: skip a context.Canceled that
		// is only errgroup cancelling a sibling, unless it is all there is.
		var cancelled error
		for _, fe := range fatalErrs {
			if fe == nil {
				continue
			}
			if !errors.Is(fe, context.Canceled) {
				return nil, fe
			}
			cancelled = cmp.Or(cancelled, fe)
		}
		if cancelled != nil {
			return nil, cancelled
		}
		return nil, werr
	}
	return results, nil
}

// runOneTool executes one call end to end: input guardrails, the invocation
// under its span, and the shared tail — a handled failure is an IsError output.
func (r *runner) runOneTool(ctx, runCtx context.Context, agent *Agent, run toolRunFunction, push func(*ToolProgressEvent)) (res functionToolResult, err error) {
	tc := &ToolContext{
		RunContext: r.rc,
		ToolName:   run.Call.Name,
		ToolCallID: run.Call.CallID,
		Agent:      agent,
		ToolCall:   run.Call.Raw,
	}
	// Progress is delivered only on a streamed run; on a blocking run nobody
	// is watching and buffering it would grow without bound.
	if push != nil {
		tc.emit = func(partial ToolResult) {
			push(&ToolProgressEvent{
				ToolName: run.Call.Name,
				CallID:   run.Call.CallID,
				Agent:    agent,
				Result:   partial,
			})
		}
	}
	defer tc.finish()

	tlog := r.log.component("tool").with(
		slog.String("tool", run.Call.Name), slog.String("call_id", run.Call.CallID))
	tlog.Debug(ctx, "tool started", Sensitive("arguments", run.Call.Arguments))
	started := time.Now()
	defer func() {
		if err != nil {
			tlog.Error(ctx, "tool failed",
				slog.Duration("elapsed", time.Since(started)),
				slog.String("error", err.Error()))
			return
		}
		tlog.Debug(ctx, "tool finished", slog.Duration("elapsed", time.Since(started)))
	}()

	// Tool input guardrails run BEFORE the tool: a Replace resolves the call
	// with a substituted output and the tool never runs.
	if rejected, msg, err := r.runToolStage(ctx, agent, StageToolInput, run, nil); err != nil {
		return functionToolResult{}, err
	} else if rejected {
		return functionToolResult{
			tool:       run.Tool,
			outputItem: newFunctionCallOutputItem(agent, run.Call.CallID, msg),
			output:     msg,
			call:       run.Call,
		}, nil
	}

	if err := runCtx.Err(); err != nil {
		return functionToolResult{}, err
	}
	span := r.trace.StartFunctionSpan(run.Call.Name, r.agentParentID())
	defer span.Finish() // idempotent
	if span.Span != nil {
		tc.functionSpanID = span.Span.SpanID
	}
	// The call id ties the span to the conversation item the tool produced —
	// an id, not payload, so it is recorded whether or not sensitive data is.
	span.Set("call_id", run.Call.CallID)
	logToolData := r.traceIncludeSensitiveData()
	if logToolData {
		span.Set("input", run.Call.Arguments)
	}
	// The function span parents whatever the tool does — an MCP round trip, a
	// sandbox exec — via the context.
	result, err := invokeTool(tracing.WithSpan(ctx, span), run.Tool, tc, run.Call.Arguments)
	out := result.ModelOutput()
	failed := false
	if err != nil {
		// A nested run paused for approval is not a failure: record the
		// interruptions and paused state (no output item) so the parent pauses.
		if ni, ok := errors.AsType[*nestedRunInterrupt](err); ok {
			return functionToolResult{
				tool:                run.Tool,
				call:                run.Call,
				nestedInterruptions: ni.interruptions,
				nestedState:         ni.state,
			}, nil
		}
		// A panic and a timeout are recorded whether or not a
		// FailureErrorFunction converts them into model-visible output below.
		if pe, ok := errors.AsType[*toolPanicError](err); ok {
			RecordDiagnostic(ctx, DiagToolPanic, pe, map[string]any{
				"tool": run.Call.Name, "call_id": run.Call.CallID,
			})
		}
		if te, ok := errors.AsType[*ToolTimeoutError](err); ok {
			RecordDiagnostic(ctx, DiagToolTimeout, te, map[string]any{
				"tool": run.Call.Name, "call_id": run.Call.CallID,
			})
		}
		// Tool errors routinely embed the call arguments, so the span error is
		// gated like input/output.
		if logToolData {
			span.SetError(err.Error(), nil)
		} else {
			span.SetError(redactedToolErrorMessage, nil)
		}
		// Without a FailureErrorFunction the error aborts the run; a panic gets
		// its stack attached on the way out.
		if run.Tool.FailureErrorFunction == nil {
			if pe, ok := errors.AsType[*toolPanicError](err); ok {
				err = pe.fatalError()
			}
			return functionToolResult{}, fmt.Errorf("tool %q failed: %w", run.Call.Name, err)
		}
		// The failure message becomes the tool output and flows through the same
		// tail as a success — output guardrails and custom data see it.
		var herr error
		out, herr = toolHandleFailure(ctx, run.Tool, tc, err)
		if herr != nil {
			// The handler itself panicked: fatal, like a tool without one.
			return functionToolResult{}, herr
		}
		// A handled failure is still a failure as far as the UI is concerned;
		// the model sees the message either way.
		result = TextResult(stringifyToolOutput(out))
		result.IsError = true
		failed = true
	} else if logToolData {
		span.Set("output", stringifyToolOutput(out))
	}
	span.Finish()

	// Tool output guardrails: may reject (substitute content) or raise.
	if rejected, msg, err := r.runToolStage(ctx, agent, StageToolOutput, run, out); err != nil {
		return functionToolResult{}, err
	} else if rejected {
		out = msg
	}
	var terminalOutput any
	if result.Terminate {
		terminalOutput = out
	}
	out = capToolOutput(out, r.opts.Exec.ToolOutputLimit)

	outputItem := newFunctionCallOutputItem(agent, run.Call.CallID, out)
	// The tool's own view of its call: UI data, renderer, error flag, straight
	// from the result.
	details, derr := normalizeDetails(result.Details)
	if derr != nil {
		return functionToolResult{}, fmt.Errorf("tool %q: %w", run.Call.Name, derr)
	}
	outputItem.Extra = details
	outputItem.Renderer = result.Display
	outputItem.Title = result.Title
	outputItem.Summary = result.Summary
	outputItem.IsError = result.IsError
	outputItem.NestedUsage = result.Usage
	return functionToolResult{
		call:           run.Call,
		tool:           run.Tool,
		outputItem:     outputItem,
		output:         out,
		usage:          result.Usage,
		terminalOutput: terminalOutput,
		failed:         failed,
	}, nil
}

// DefaultRejectionMessage is sent back to the model when a tool call is rejected
// without a custom message.
const DefaultRejectionMessage = "Tool execution was not approved."

// redactedToolErrorMessage replaces a tool error's text on its function span
// when sensitive-data tracing is off (error strings embed the arguments).
const redactedToolErrorMessage = "Tool execution failed. Error details are redacted."

// partitionByApproval splits calls into ready, awaiting approval, and rejected
// (already resolved to results so they keep their call order) — spec §2.7.
func (r *runner) partitionByApproval(ctx context.Context, agent *Agent, runs []toolRunFunction) (toRun []toolRunFunction, interruptions []*ToolApprovalItem, rejected []functionToolResult, err error) {
	rejectResult := func(run toolRunFunction, msg string) functionToolResult {
		return functionToolResult{
			tool:       run.Tool,
			outputItem: newFunctionCallOutputItem(agent, run.Call.CallID, msg),
			output:     msg,
			call:       run.Call,
		}
	}
	store := r.rc.Approvals
	for _, run := range runs {
		// A recorded decision wins before anything else, so NeedsApprovalFunc's
		// side effects or errors never re-fire for a resolved call.
		if store != nil {
			if decision, decided := store.decisionFor(agent, run.Call.Name, run.Call.CallID); decided {
				if !decision.approved {
					msg := decision.message
					msg = cmp.Or(msg, DefaultRejectionMessage)
					rejected = append(rejected, rejectResult(run, msg))
				} else {
					toRun = append(toRun, run)
				}
				continue
			}
		}
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, err
		}
		needs, aerr := run.Tool.needsApproval(ctx, r.rc, run.Call.Arguments, run.Call.CallID)
		if aerr != nil {
			return nil, nil, nil, aerr
		}
		if !needs {
			needs = agentApprovesToolName(agent, run.Call.Name)
		}
		if !needs {
			toRun = append(toRun, run)
			continue
		}
		// Pre-approval input guardrails (opt-in): a rejection resolves the call
		// without a human round-trip; passing calls re-run them after approval.
		if r.opts.Exec.PreApprovalToolInputGuardrails {
			preRejected, msg, gerr := r.runToolStage(ctx, agent, StageToolInput, run, nil)
			if gerr != nil {
				return nil, nil, nil, gerr
			}
			if preRejected {
				rejected = append(rejected, rejectResult(run, msg))
				continue
			}
		}
		interruptions = append(interruptions, &ToolApprovalItem{
			Agent:     agent,
			ToolName:  run.Call.Name,
			CallID:    run.Call.CallID,
			Arguments: run.Call.Arguments,
			Raw:       run.Call.Raw,
		})
	}
	return toRun, interruptions, rejected, nil
}

func agentApprovesToolName(agent *Agent, toolName string) bool {
	for _, name := range agent.ApproveTools {
		if name == "*" || name == toolName {
			return true
		}
	}
	return false
}

// toolGuardrails is the set consulted for one tool call: run-level and
// agent-level guardrails first, then the tool's own.
func (r *runner) toolGuardrails(agent *Agent, tool *Tool) []Guardrail {
	runLevel := r.runGuardrails(agent)
	if len(runLevel) == 0 {
		return tool.Guardrails
	}
	own := tool.Guardrails
	out := make([]Guardrail, 0, len(runLevel)+len(own))
	out = append(out, runLevel...)
	out = append(out, own...)
	return out
}

// runToolStage runs the guardrails covering stage for one call; replaced means
// the call's result is the message (input: tool skipped; output: substituted).
func (r *runner) runToolStage(ctx context.Context, agent *Agent, stage GuardrailStage, run toolRunFunction, output any) (bool, string, error) {
	guardrails := selectStage(r.toolGuardrails(agent, run.Tool), stage)
	if len(guardrails) == 0 {
		return false, "", nil
	}
	var msg string
	var replaced bool
	_, err := r.guardStage(stage, func() (res []GuardrailResult, err error) {
		res, msg, replaced, err = runStageSequential(ctx, r.rc, guardrails, GuardrailPayload{
			Stage:         stage,
			Agent:         agent,
			ToolName:      run.Call.Name,
			ToolCallID:    run.Call.CallID,
			ToolCallCount: run.callCount,
			Arguments:     run.Call.Arguments,
			Output:        output,
		})
		return res, err
	})
	if err != nil {
		return false, "", err
	}
	return replaced, msg, nil
}

// invokeTool runs OnInvoke, enforcing Tool.Timeout in a goroutine so the
// deadline holds for tools that ignore ctx; a panic becomes *toolPanicError.
func invokeTool(ctx context.Context, tool *Tool, tc *ToolContext, argsJSON string) (out ToolResult, err error) {
	if tool.OnInvoke == nil {
		return ToolResult{}, NewUserError("tool %q has no OnInvoke", tool.Name)
	}
	timeout := tool.Timeout
	if timeout <= 0 {
		// User code: a panic becomes the call's error, on the path a returned
		// error takes.
		defer func() {
			if p := recover(); p != nil {
				out, err = ToolResult{}, newToolPanicError(tool.Name, p)
			}
		}()
		return tool.OnInvoke(ctx, tc, argsJSON)
	}
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type invokeOutcome struct {
		out ToolResult
		err error
	}
	// Buffered so the goroutine can always deliver its (possibly late) result
	// and exit, even after the select below has returned on the timeout.
	ch := make(chan invokeOutcome, 1)
	go func() {
		// The same recovery as the direct path, delivered through the channel.
		defer func() {
			if p := recover(); p != nil {
				ch <- invokeOutcome{err: newToolPanicError(tool.Name, p)}
			}
		}()
		out, err := tool.OnInvoke(tctx, tc, argsJSON)
		ch <- invokeOutcome{out: out, err: err}
	}()

	timeoutErr := func() error {
		return &ToolTimeoutError{ToolName: tool.Name, Timeout: timeout}
	}
	select {
	case res := <-ch:
		// A cooperative tool that returned on our deadline reports the same
		// timeout as the deadline branch; an unrelated error passes through.
		if res.err != nil && errors.Is(res.err, context.DeadlineExceeded) &&
			tctx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
			return ToolResult{}, timeoutErr()
		}
		return res.out, res.err
	case <-tctx.Done():
		// Only the tool's own deadline (not a caller cancellation) is a timeout.
		if ctx.Err() != nil {
			return ToolResult{}, ctx.Err()
		}
		return ToolResult{}, timeoutErr()
	}
}

// toolHandleFailure invokes the failure handler with the tool body's panic
// protection, so a panicking handler is the fatal error it is (decisions §5.46).
func toolHandleFailure(ctx context.Context, tool *Tool, tc *ToolContext, cause error) (msg string, fatal error) {
	defer func() {
		if p := recover(); p != nil {
			perr := newToolPanicError(tool.Name, p)
			RecordDiagnostic(ctx, DiagToolPanic, perr, map[string]any{
				"tool": tool.Name, "source": "failure_handler",
			})
			fatal = perr.fatalError()
		}
	}()
	if tool.FailureErrorFunction != nil {
		return tool.FailureErrorFunction(ctx, tc, cause), nil
	}
	return "", nil
}

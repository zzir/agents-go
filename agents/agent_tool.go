package agents

import (
	"context"
	"errors"
	"fmt"
)

// AgentToolConfig configures Agent.AsTool: the tool surface; the nested run is
// ModifyRunOptions's job — see decisions §5.13.
type AgentToolConfig struct {
	// Name is the tool name exposed to the calling agent; defaults to the
	// agent's name, sanitized.
	Name string
	// Description tells the calling model what the tool does and when to use it.
	Description string
	// CustomOutputExtractor derives the tool's string result from the nested
	// run; the default is the final output.
	CustomOutputExtractor func(*RunResult) (string, error)

	// IsEnabled, when non-nil, hides the tool from the calling model on false.
	IsEnabled func(ctx context.Context, rc *RunContext, agent *Agent) (bool, error)

	// NeedsApproval pauses the parent run before the nested agent executes;
	// NeedsApprovalFunc decides per call and takes precedence.
	NeedsApproval     bool
	NeedsApprovalFunc func(ctx context.Context, rc *RunContext, argsJSON, callID string) (bool, error)

	// FailureErrorFunction renders a failed nested run back to the calling
	// model; nil keeps DefaultToolErrorFunction. Clear it on the *Tool for fatal.
	FailureErrorFunction func(ctx context.Context, tc *ToolContext, err error) string

	// ModifyRunOptions edits the nested run's RunOptions, applied over what it
	// inherits (nestedRunOptions). No Session unless set here.
	ModifyRunOptions func(*RunOptions)
}

// agentToolInput is the argument schema: one input string forwarded to the agent.
type agentToolInput struct {
	Input string `json:"input" jsonschema:"The input to pass to the agent"`
}

// AsTool turns the agent into a Tool callable by other agents: the nested run
// takes the single `input` string verbatim and returns control when done — see
// spec §2.8 and decisions §5.110.
func (a *Agent) AsTool(cfg AgentToolConfig) *Tool {
	name := cfg.Name
	if name == "" {
		name = transformToolName(a.Name)
	}
	schema, err := SchemaFor[agentToolInput](true)
	if err != nil {
		panic(fmt.Sprintf("agents: AsTool(%q): schema generation failed: %v", a.Name, err))
	}
	validator := newSchemaValidator(schema)
	failureFn := cfg.FailureErrorFunction
	if failureFn == nil {
		failureFn = DefaultToolErrorFunction
	}
	return &Tool{
		Name:                 name,
		Description:          cfg.Description,
		ParamsJSONSchema:     schema,
		Strict:               true,
		FailureErrorFunction: failureFn,
		IsEnabled:            cfg.IsEnabled,
		NeedsApproval:        cfg.NeedsApproval,
		NeedsApprovalFunc:    cfg.NeedsApprovalFunc,
		OnInvoke: func(ctx context.Context, tc *ToolContext, argsJSON string) (result ToolResult, err error) {
			nestedOpts := nestedRunOptions(tc.RunContext)
			if cfg.ModifyRunOptions != nil {
				cfg.ModifyRunOptions(&nestedOpts)
			}
			// Parent the nested run's agent spans under this call's function span.
			nestedOpts.parentSpanID = tc.functionSpanID

			var paused *RunState
			if tc.RunContext != nil {
				paused = tc.takeNestedToolState(tc.ToolCallID)
			}
			var args agentToolInput
			if paused != nil {
				// The serialized state already carries the conversation so far.
				nestedOpts.Conversation.ConversationID = ""
			} else if err := decodeToolArgs(name, validator, argsJSON, &args); err != nil {
				return ToolResult{}, err
			}
			res, err := runNestedAgent(ctx, a, args.Input, paused, nestedOpts, tc)
			if err != nil {
				if failed, ok := errors.AsType[*RunError](err); ok && failed.Result != nil {
					result.Usage = failed.Result.Usage
				}
				return result, fmt.Errorf("agent tool %q run failed: %w", name, err)
			}
			// A paused nested run surfaces its interruptions to the parent via
			// the sentinel.
			if len(res.Interruptions) > 0 {
				return ToolResult{}, &nestedRunInterrupt{
					callID:        tc.ToolCallID,
					state:         res.State,
					interruptions: res.Interruptions,
				}
			}
			// The child has finished even if extraction fails or panics.
			defer func() {
				result.Usage = res.Usage
				if p := recover(); p != nil {
					err = newToolPanicError(name, p)
				}
			}()
			if cfg.CustomOutputExtractor == nil {
				return TextResult(agentToolOutput(res)), nil
			}
			out, err := cfg.CustomOutputExtractor(res)
			if err != nil {
				return ToolResult{}, err
			}
			return TextResult(out), nil
		},
	}
}

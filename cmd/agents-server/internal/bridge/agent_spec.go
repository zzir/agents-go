package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// ModelSettings is the workbench JSON form shared by agent configuration
// and Replay. Only body fields can be added to the typed SDK settings.
type ModelSettings struct {
	agents.ModelSettings
	// ExtraBody adds top-level JSON fields to the provider request.
	ExtraBody map[string]any `json:"extra_body,omitempty"`
}

// ForModel returns the settings for one model call.
func (s ModelSettings) ForModel() *agents.ModelSettings {
	s.ModelSettings.ExtraBody = s.ExtraBody
	return &s.ModelSettings
}

// AgentSpec is an agent config's JSON-encoded fields decoded once into typed
// values, through DecodeAgentSpec at save time and at build time alike; what
// the config already holds typed is read off the config.
type AgentSpec struct {
	// ModelSettings is nil when unset.
	ModelSettings *agents.ModelSettings
	// OutputType is nil when no structured-output schema is configured.
	OutputType agents.OutputSchema
	// RetryPolicy is decoded unconditionally (the zero value is a valid policy)
	// and applied only when RetryEnabled.
	RetryPolicy agents.RetryPolicy
	// ErrorHandlers is the declarative run-error recovery config (nil when
	// unset): per-error-kind static fallback outputs.
	ErrorHandlers *ErrorHandlersSpec
}

// ErrorHandlersSpec is the decoded error_handlers config field: per run error
// kind, a static fallback that turns the failure into a normal completion.
// Only the top-level agent's applies (run-level options, like max_turns).
type ErrorHandlersSpec struct {
	MaxTurns           *ErrorHandlerEntry `json:"max_turns,omitempty"`
	ModelRefusal       *ErrorHandlerEntry `json:"model_refusal,omitempty"`
	InvalidFinalOutput *ErrorHandlerEntry `json:"invalid_final_output,omitempty"`
}

// ErrorHandlerEntry is one kind's static fallback: the final output the run
// completes with (a JSON string for a plain-text agent, else an object of the
// output schema) and whether to keep the synthesized message out of the history.
type ErrorHandlerEntry struct {
	FinalOutput        json.RawMessage `json:"final_output"`
	ExcludeFromHistory bool            `json:"exclude_from_history,omitempty"`
}

// decodeErrorHandlers parses error_handlers: unknown keys rejected, every entry
// needs a final_output, and a plain-text agent's must be a JSON string.
func decodeErrorHandlers(raw string, outputType agents.OutputSchema) (*ErrorHandlersSpec, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	var spec ErrorHandlersSpec
	if err := dec.Decode(&spec); err != nil {
		return nil, fmt.Errorf("error_handlers is invalid: %w", err)
	}
	for _, kind := range []struct {
		name  string
		entry *ErrorHandlerEntry
	}{
		{"max_turns", spec.MaxTurns},
		{"model_refusal", spec.ModelRefusal},
		{"invalid_final_output", spec.InvalidFinalOutput},
	} {
		if kind.entry == nil {
			continue
		}
		if len(kind.entry.FinalOutput) == 0 {
			return nil, fmt.Errorf("error_handlers.%s: final_output is required", kind.name)
		}
		if !json.Valid(kind.entry.FinalOutput) {
			return nil, fmt.Errorf("error_handlers.%s: final_output is not valid JSON", kind.name)
		}
		if outputType == nil {
			var s string
			if err := json.Unmarshal(kind.entry.FinalOutput, &s); err != nil {
				return nil, fmt.Errorf("error_handlers.%s: final_output must be a JSON string for a plain-text agent (configure output_schema for structured fallbacks)", kind.name)
			}
		}
	}
	return &spec, nil
}

// BuildErrorHandlers converts the spec into the SDK's run-level handlers, each
// configured kind returning its static fallback; a nil spec (or kind) leaves
// that error fatal. The SDK validates a fallback against the output schema when
// it fires.
func (s *ErrorHandlersSpec) BuildErrorHandlers() agents.RunErrorHandlers {
	if s == nil {
		return agents.RunErrorHandlers{}
	}
	return agents.RunErrorHandlers{
		MaxTurns:           s.MaxTurns.staticHandler(),
		ModelRefusal:       s.ModelRefusal.staticHandler(),
		InvalidFinalOutput: s.InvalidFinalOutput.staticHandler(),
	}
}

// staticHandler returns a RunErrorHandler that always recovers with the
// entry's fallback, or nil when the entry is not configured.
func (e *ErrorHandlerEntry) staticHandler() agents.RunErrorHandler {
	if e == nil {
		return nil
	}
	// Decoded once: RunErrorData consumers expect plain Go values.
	var v any
	if err := json.Unmarshal(e.FinalOutput, &v); err != nil {
		return nil // unreachable: decodeErrorHandlers validated the JSON
	}
	exclude := e.ExcludeFromHistory
	return func(_ context.Context, _ agents.RunErrorHandlerInput) (*agents.RunErrorHandlerResult, error) {
		return &agents.RunErrorHandlerResult{FinalOutput: v, ExcludeFromHistory: exclude}, nil
	}
}

// DecodeAgentSpec decodes every JSON-encoded field of an agent config into
// typed values exactly once, returning the first structural error unprefixed
// (the caller adds "agent %q:"). No I/O, no external references.
func DecodeAgentSpec(ac *store.AgentConfig) (*AgentSpec, error) {
	if ac.Behavior.Purpose != "" {
		return nil, fmt.Errorf("only general agents can run")
	}
	spec := &AgentSpec{}

	// Enum fields are refused at save, not coerced at run.
	switch ac.Compaction.Mode {
	case "", store.CompactionModeSummary, store.CompactionModeReset, store.CompactionModeHybrid:
	default:
		return nil, fmt.Errorf("compaction_mode %q: use summary, reset, hybrid, or leave it unset", ac.Compaction.Mode)
	}
	if ac.Compaction.ResetMode() && !ac.Compaction.Enabled {
		return nil, fmt.Errorf("compaction_mode %q needs compaction_enabled", ac.Compaction.Mode)
	}
	switch ac.Behavior.ToolNotFoundBehavior {
	case "", "return_to_model", "return_error_to_model", "error":
	default:
		return nil, fmt.Errorf("tool_not_found_behavior %q: use return_to_model, error, or leave it unset", ac.Behavior.ToolNotFoundBehavior)
	}
	switch ac.Behavior.ToolLoop {
	case "", "abort", "off":
	default:
		return nil, fmt.Errorf("tool_loop %q: use abort, off, or leave it unset", ac.Behavior.ToolLoop)
	}
	switch ac.Behavior.ReasoningItemIDPolicy {
	case "", "preserve", "omit":
	default:
		return nil, fmt.Errorf("reasoning_item_id_policy %q: use preserve, omit, or leave it unset", ac.Behavior.ReasoningItemIDPolicy)
	}

	if ac.ModelSettings != "" {
		var ms ModelSettings
		if err := json.Unmarshal([]byte(ac.ModelSettings), &ms); err != nil {
			return nil, fmt.Errorf("model_settings is invalid: %w", err)
		}
		spec.ModelSettings = ms.ForModel()
	}

	if ac.Guardrails.OutputSchema != "" {
		// BuildOutputSchema's error already names output_schema.
		os, err := BuildOutputSchema(ac.Guardrails.OutputSchema)
		if err != nil {
			return nil, err
		}
		spec.OutputType = os
	}

	switch ac.Approval.CommandReview {
	case "", "off", "assist":
	case "auto":
		if ac.Approval.Mode != store.ApprovalModeOnChange || slices.Contains(ac.Approval.ApproveTools, execCommandToolName) {
			return nil, fmt.Errorf("automatic command review requires on_change without an explicit exec_command rule")
		}
	default:
		return nil, fmt.Errorf("unknown command review mode")
	}
	switch ac.Approval.Mode {
	case "", store.ApprovalModeNever, store.ApprovalModeOnChange, store.ApprovalModeAlways:
	default:
		return nil, fmt.Errorf("approval mode %q: use never, on_change, always, or leave it unset", ac.Approval.Mode)
	}
	// "*" would route exec_command around its per-command gate (invariant 90).
	if slices.Contains(ac.Approval.ApproveTools, "*") {
		return nil, fmt.Errorf("approve_tools %q: with approval mode %s, name the tools to add or leave the list empty", "*", ac.Approval.Mode)
	}

	if ac.Resilience.RetryPolicy != "" {
		if err := json.Unmarshal([]byte(ac.Resilience.RetryPolicy), &spec.RetryPolicy); err != nil {
			return nil, fmt.Errorf("retry_policy is invalid: %w", err)
		}
	}
	if ac.ErrorHandlers != "" {
		// Depends on spec.OutputType (decoded above): a plain-text agent's
		// fallback must be a JSON string.
		eh, err := decodeErrorHandlers(ac.ErrorHandlers, spec.OutputType)
		if err != nil {
			return nil, err
		}
		spec.ErrorHandlers = eh
	}

	return spec, nil
}

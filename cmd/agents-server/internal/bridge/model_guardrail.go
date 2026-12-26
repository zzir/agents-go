package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"

	"github.com/zzir/agents-go/agents"
)

// A single closed string field also works on providers that ignore schemas.
// Reject duplicate keys, comments and prefixes instead of guessing a verdict.
var verdictPattern = regexp.MustCompile(`^\{\s*"decision"\s*:\s*"([a-z_]+)"\s*\}$`)

func verdictSchema(name string, choices ...string) agents.OutputSchema {
	values := make([]any, len(choices))
	for i, v := range choices {
		values[i] = v
	}
	schema, err := agents.NewDynamicOutputSchema(name, map[string]any{
		"type": "object", "properties": map[string]any{"decision": map[string]any{"type": "string", "enum": values}},
		"required": []any{"decision"}, "additionalProperties": false,
	}, true)
	if err != nil {
		panic(err)
	}
	return schema
}

var guardrailSchema = verdictSchema("guardrail", "allow", "block", "uncertain")
var errReviewUnavailable = errors.New("guardrail reviewer unavailable")

func (d *AgentDeps) reviewGuardrail(ctx context.Context, policy string, p agents.GuardrailPayload) (agents.GuardrailDecision, error) {
	data, err := guardrailInput(p)
	if err != nil || len(data) > 65536 {
		return agents.GuardrailDecision{}, errReviewUnavailable
	}
	result, err := d.decide(ctx, "", guardrailQuestion(policy, string(data)))
	if err != nil {
		if ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled) {
			return agents.GuardrailDecision{}, ctx.Err()
		}
		return agents.GuardrailDecision{}, errReviewUnavailable
	}
	switch result.Choice {
	case "allow":
		return agents.Allow(nil), nil
	case "block", "uncertain":
		return agents.Trip(result.Choice), nil
	}
	return agents.GuardrailDecision{}, errReviewUnavailable
}

func guardrailInput(p agents.GuardrailPayload) ([]byte, error) {
	var subject any
	switch p.Stage {
	case agents.StageInput:
		subject = p.Input
	case agents.StageToolInput:
		subject = p.Arguments
	default:
		subject = p.Output
	}
	return json.Marshal(map[string]any{"stage": p.Stage, "tool": p.ToolName, "content": subject})
}

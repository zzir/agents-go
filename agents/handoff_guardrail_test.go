package agents_test

import (
	"context"
	"errors"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/internal/agentstest"
)

func TestHandoffInputGuardrailsAfterFilter(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		seen := 0
		target := &agents.Agent{Name: "target", ModelImpl: agentstest.NewResponseBuilder().Text("done").Build()}
		target.Guardrails = []agents.Guardrail{{Name: "target-check", Stages: []agents.GuardrailStage{agents.StageInput}, Run: func(_ context.Context, _ *agents.RunContext, p agents.GuardrailPayload) (agents.GuardrailDecision, error) {
			seen++
			if len(p.NewInput) != 1 || session.ItemText(p.NewInput[0]) != "filtered" {
				t.Errorf("unexpected handoff input")
			}
			return agents.Trip("blocked"), nil
		}}}
		source := &agents.Agent{Name: "source", ModelImpl: agentstest.NewResponseBuilder().FunctionCall("transfer_to_target", "h", "{}").Build(), Handoffs: []agents.Handoff{agents.HandoffTo(target)}}
		opts := agents.RunOptions{Exec: agents.ExecOptions{RunHandoffInputGuardrails: enabled}}
		opts.Model.InputFilter = func(_ context.Context, _ *agents.RunContext, a *agents.Agent, d agents.ModelInputData) (agents.ModelInputData, error) {
			if a == target {
				d.Input = agents.InputItemsFromText("filtered")
			}
			return d, nil
		}
		_, err := agents.RunSync(t.Context(), source, "start", opts)
		if enabled {
			if _, ok := errors.AsType[*agents.GuardrailTripwireError](err); !ok || seen != 1 {
				t.Fatalf("seen %d: %v", seen, err)
			}
		} else if err != nil || seen != 0 {
			t.Fatalf("unexpected check: %v", err)
		}
	}
}

func TestNewInputExcludesPriorMessages(t *testing.T) {
	opts := agents.RunOptions{Conversation: agents.ConversationOptions{Session: session.NewInMemorySession()}}
	a := &agents.Agent{Name: "assistant", ModelImpl: agentstest.NewResponseBuilder().Text("earlier").NewTurn().Text("done").Build()}
	if _, err := agents.RunSync(t.Context(), a, "first", opts); err != nil {
		t.Fatal(err)
	}
	a.Guardrails = []agents.Guardrail{{Name: "new", Stages: []agents.GuardrailStage{agents.StageInput}, Blocking: true, Run: func(_ context.Context, _ *agents.RunContext, p agents.GuardrailPayload) (agents.GuardrailDecision, error) {
		if len(p.Input) < 2 || len(p.NewInput) != 1 || session.ItemText(p.NewInput[0]) != "second" {
			t.Error("input scope")
		}
		return agents.Allow(nil), nil
	}}}
	if _, err := agents.RunSync(t.Context(), a, "second", opts); err != nil {
		t.Fatal(err)
	}
}

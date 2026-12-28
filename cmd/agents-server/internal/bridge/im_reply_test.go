package bridge

import (
	"context"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/internal/agentstest"
)

func TestIMReplyToChat(t *testing.T) {
	const answer = "Memory updated. Release approval pending. 记忆已更新，审批被拒。"
	const args = `{"message":"` + answer + `"}`
	call := func() *agentstest.ResponseBuilder {
		return agentstest.NewResponseBuilder().FunctionCall(chatReplyTool, "reply", args)
	}
	for _, tc := range []struct {
		name  string
		model *agentstest.FakeModel
		turns int
		want  string
	}{
		{"terminal", call().NewTurn().Text("unreachable").Build(), 1, answer},
		{"ordinary text", agentstest.TextModel(answer), 1, ""},
		{"invalid audience", agentstest.NewResponseBuilder().FunctionCall(chatReplyTool, "reply", `{"channel":"other","message":"no"}`).NewTurn().Text("private").Build(), 2, ""},
		{"blank", agentstest.NewResponseBuilder().FunctionCall(chatReplyTool, "empty", `{"message":" "}`).NewTurn().Text("private").Build(), 2, ""},
		{"duplicate", call().FunctionCall(chatReplyTool, "second", args).Build(), 1, ""},
		{"mixed", call().FunctionCall("lookup", "read", "{}").NewTurn().Text("private").Build(), 2, ""},
		{"retry alone", call().FunctionCall("lookup", "read", "{}").NewTurn().FunctionCall(chatReplyTool, "final", `{"message":"ready"}`).Build(), 2, "ready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookup := agents.NewTool("lookup", "look up", func(context.Context, *agents.ToolContext, struct{}) (string, error) {
				return "private result", nil
			})
			agent := &agents.Agent{Name: "bot", ModelImpl: tc.model, Tools: []*agents.Tool{replyToChatTool(), lookup}}
			res, err := agents.RunSync(t.Context(), agent, "question", agents.RunOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if got := chatReply(res); got != tc.want || tc.model.Calls() != tc.turns {
				t.Fatalf("reply = %q after %d turns", got, tc.model.Calls())
			}
		})
	}
}

func TestIMReplyToChatUsesGuardedOutput(t *testing.T) {
	model := agentstest.NewResponseBuilder().Text("private preamble").
		FunctionCall(chatReplyTool, "reply", `{"message":"draft"}`).Build()
	agent := &agents.Agent{Name: "bot", ModelImpl: model, Tools: []*agents.Tool{replyToChatTool()}}
	guard := agents.Guardrail{Name: "review", Stages: []agents.GuardrailStage{agents.StageOutput},
		Run: func(_ context.Context, _ *agents.RunContext, p agents.GuardrailPayload) (agents.GuardrailDecision, error) {
			if p.Output != "draft" {
				t.Errorf("guardrail saw %q", p.Output)
			}
			return agents.Replace("checked", nil), nil
		}}
	res, err := agents.RunSync(t.Context(), agent, "question", agents.RunOptions{Guardrails: []agents.Guardrail{guard}})
	if err != nil {
		t.Fatal(err)
	}
	if reply := chatReply(res); reply != "checked" {
		t.Fatalf("reply = %q", reply)
	}
}

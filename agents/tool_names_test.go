package agents_test

import (
	"context"
	"strings"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/internal/agentstest"
)

type listedTools []*agents.Tool

func (listedTools) Name() string { return "test" }
func (listedTools) Close() error { return nil }
func (tools listedTools) ListTools(context.Context, *agents.RunContext, *agents.Agent) ([]*agents.Tool, error) {
	return tools, nil
}

func TestRun_ToolNameConflicts(t *testing.T) {
	first := agents.HandoffTo(&agents.Agent{Name: "Data Team"})
	second := agents.HandoffTo(&agents.Agent{Name: "Data-Team"})
	tool := &agents.Tool{Name: first.ToolName}
	server := listedTools{tool}
	for _, tc := range []struct {
		name  string
		agent agents.Agent
		want  string
	}{
		{"generated handoff names", agents.Agent{Handoffs: []agents.Handoff{first, second}}, first.ToolName},
		{"reverse order", agents.Agent{Handoffs: []agents.Handoff{second, first}}, first.ToolName},
		{"local and handoff", agents.Agent{Tools: []*agents.Tool{tool}, Handoffs: []agents.Handoff{first}}, first.ToolName},
		{"MCP and handoff", agents.Agent{MCPServers: []agents.MCPServer{server}, Handoffs: []agents.Handoff{first}}, first.ToolName},
		{"local and MCP", agents.Agent{Tools: []*agents.Tool{tool}, MCPServers: []agents.MCPServer{server}}, first.ToolName},
		{"blank handoff", agents.Agent{Handoffs: []agents.Handoff{{}}}, "empty"},
		{"blank tool", agents.Agent{Tools: []*agents.Tool{{Name: " "}}}, "empty"},
		{"nil MCP server", agents.Agent{MCPServers: []agents.MCPServer{nil}}, "nil"},
		{"nil MCP tool", agents.Agent{MCPServers: []agents.MCPServer{listedTools{nil}}}, "nil"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := agentstest.TextModel("unreachable")
			tc.agent.Name, tc.agent.ModelImpl = "router", model
			_, err := agents.RunSync(t.Context(), &tc.agent, "hi", agents.RunOptions{})
			if agents.CodeOf(err) != agents.CodeUserError || !strings.Contains(err.Error(), tc.want) || model.Calls() != 0 {
				t.Fatalf("got %v after %d model calls, want configuration error naming %q before invocation", err, model.Calls(), tc.want)
			}
		})
	}
}

func TestRun_OnlyEnabledNamesParticipateInDispatch(t *testing.T) {
	target := &agents.Agent{Name: "Data Team", ModelImpl: agentstest.TextModel("received")}
	h := agents.HandoffTo(target)
	checks := 0
	hide := func(context.Context, *agents.RunContext, *agents.Agent) (bool, error) {
		checks++
		return false, nil
	}
	other := h
	other.IsEnabled = hide
	hidden := &agents.Tool{Name: h.ToolName, IsEnabled: hide}
	model := agentstest.NewResponseBuilder().FunctionCall(h.ToolName, "call", "{}").Build()
	agent := &agents.Agent{Name: "router", ModelImpl: model, Tools: []*agents.Tool{hidden},
		MCPServers: []agents.MCPServer{listedTools{hidden}}, Handoffs: []agents.Handoff{h, other}}
	result, err := agents.RunSync(t.Context(), agent, "hi", agents.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	req := model.Requests()[0]
	if checks != 3 || len(req.Tools) != 0 || len(req.Handoffs) != 1 || result.LastAgent != target {
		t.Fatalf("checks=%d, tools=%d, handoffs=%d, receiver=%p", checks, len(req.Tools), len(req.Handoffs), result.LastAgent)
	}
}

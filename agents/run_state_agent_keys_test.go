package agents_test

import (
	"bytes"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/internal/agentstest"
)

func TestRunStateAgentKeysNestedApproval(t *testing.T) {
	var ran bool
	child := &agents.Agent{
		Name: "Helper", Tools: []*agents.Tool{approvalLookup(&ran)},
		ModelImpl: agentstest.NewResponseBuilder().FunctionCall("lookup", "inner", "{}").NewTurn().Text("ok").Build(),
	}
	parent := &agents.Agent{
		Name: "Helper", Tools: []*agents.Tool{child.AsTool(agents.AgentToolConfig{Name: "delegate"})},
		ModelImpl: agentstest.NewResponseBuilder().FunctionCall("delegate", "outer", `{"input":"go"}`).NewTurn().Text("done").Build(),
	}
	res, err := agents.RunSync(t.Context(), parent, "go", agents.RunOptions{})
	if err != nil || res.State == nil || len(res.Interruptions) != 1 || ran {
		t.Fatalf("expected a nested pause, got %v, error %v", res, err)
	}
	data, err := res.State.MarshalJSONWithAgentKeys(map[*agents.Agent]string{parent: "private", child: "global"})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(`"session_items":`)) {
		t.Fatal("an unfiltered pause encoded its item log twice")
	}
	state, err := agents.RunStateFromJSON(data, map[string]*agents.Agent{"private": parent, "global": child})
	if err != nil {
		t.Fatal(err)
	}
	if state.CurrentAgent != parent || len(state.Interruptions) != 1 || state.Interruptions[0].Agent != child {
		t.Fatal("the parent must own the run and the child must own the interruption")
	}
	for _, items := range [][]*agents.RunItem{state.GeneratedItems, state.SessionItems} {
		if len(items) == 0 || items[0].Agent != parent {
			t.Fatal("the outer call lost its agent")
		}
	}
	state.Approve(state.Interruptions[0], false)
	res, err = agents.ResumeRunSync(t.Context(), state, agents.RunOptions{})
	if err != nil || !ran {
		t.Fatalf("approved nested tool ran=%v, error %v", ran, err)
	}
	agentstest.AssertFinalOutput(t, res, "done")
}

func TestRunStateAgentKeysDefaultAndInvalid(t *testing.T) {
	a, b := &agents.Agent{Name: "a"}, &agents.Agent{Name: "b"}
	state := &agents.RunState{CurrentAgent: a, Interruptions: []*agents.ToolApprovalItem{{
		Agent: b, Raw: agentstest.FunctionCallItem("fc", "lookup", "call", "{}"),
	}}}
	for name, keys := range map[string]map[*agents.Agent]string{
		"missing":   {a: "one"},
		"nil agent": {a: "one", b: "two", nil: "three"},
		"empty":     {a: "one", b: ""},
		"duplicate": {a: "one", b: "one"},
	} {
		if _, err := state.MarshalJSONWithAgentKeys(keys); err == nil {
			t.Errorf("accepted %s agent key", name)
		}
	}
	want, err := state.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	data, err := state.MarshalJSONWithAgentKeys(nil)
	if err != nil || !bytes.Equal(data, want) {
		t.Fatalf("nil keys changed default serialization, error %v", err)
	}
	if _, err := agents.RunStateFromJSON(data, map[string]*agents.Agent{"a": a, "b": b}); err != nil {
		t.Fatal(err)
	}
}

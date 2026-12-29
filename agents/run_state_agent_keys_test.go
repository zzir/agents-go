package agents_test

import (
	"bytes"
	"errors"
	"slices"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/internal/agentstest"
)

func TestToolChoiceFollowsAgentAcrossHandoffsAndResume(t *testing.T) {
	for _, mode := range []string{"in memory", "registry keys"} {
		t.Run(mode, func(t *testing.T) {
			model := agentstest.NewResponseBuilder().
				FunctionCall("transfer_to_helper", "first", "{}").NewTurn().
				FunctionCall("lookup", "gate", "{}").
				FunctionCall("transfer_to_helper", "second", "{}").NewTurn().
				FunctionCall("back", "third", "{}").NewTurn().
				Text("done").Build()
			entry := &agents.Agent{
				Name: "Helper", ModelImpl: model,
				ModelSettings: &agents.ModelSettings{ToolChoice: agents.ToolChoiceRequired},
			}
			gated, fresh := entry.Clone(), entry.Clone()
			entry.Handoffs = []agents.Handoff{agents.HandoffTo(gated)}
			gated.Handoffs = []agents.Handoff{agents.HandoffTo(fresh)}
			var ran bool
			gated.Tools = []*agents.Tool{approvalLookup(&ran)}
			// The entry's call survives in the full log only.
			entry.Handoffs[0].InputFilter = func(agents.HandoffInputData) agents.HandoffInputData {
				return agents.HandoffInputData{InputHistory: agents.InputItemsFromText("continue")}
			}
			res, err := agents.RunSync(t.Context(), entry, "go", agents.RunOptions{})
			if err != nil || res.LastAgent != gated || len(res.Interruptions) != 1 {
				t.Fatalf("expected a pause on the second agent, got %v, error %v", res, err)
			}
			state := res.State
			if mode == "registry keys" {
				data, err := state.MarshalJSONWithAgentKeys(map[*agents.Agent]string{entry: "one", gated: "two"})
				if err != nil {
					t.Fatal(err)
				}
				entry, gated = entry.Clone(), gated.Clone()
				entry.Name = "Renamed"
				state, err = agents.RunStateFromJSON(data, map[string]*agents.Agent{"one": entry, "two": gated})
				if err != nil {
					t.Fatal(err)
				}
			}
			if !slices.Equal(state.ToolsUsed, []string{"Helper"}) {
				t.Fatalf("tools_used lost its name summary: %v", state.ToolsUsed)
			}
			fresh.Handoffs = []agents.Handoff{{ToolName: "back", Target: entry}}
			state.Approve(state.Interruptions[0], false)
			res, err = agents.ResumeRunSync(t.Context(), state, agents.RunOptions{})
			if err != nil || !ran || res.LastAgent != entry {
				t.Fatalf("expected a return to the entry agent, got %v, error %v", res, err)
			}
			agentstest.AssertFinalOutput(t, res, "done")
			var choices []agents.ToolChoice
			for _, req := range model.Requests() {
				choices = append(choices, req.Settings.ToolChoice)
			}
			if want := []agents.ToolChoice{"required", "required", "required", ""}; !slices.Equal(choices, want) {
				t.Errorf("tool choices = %q, want %q", choices, want)
			}
		})
	}
}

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
	_, err = res.State.MarshalJSON()
	if _, ok := errors.AsType[*agents.UserError](err); !ok {
		t.Fatalf("ambiguous names: got %v, want *UserError", err)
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

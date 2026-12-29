package agents_test

import (
	"context"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/internal/agentstest"
)

// Even when a filtered model input no longer includes the first tool call,
// its approval and result cannot settle a later call with the same ID.
func TestApprovalReuseAfterToolResult(t *testing.T) {
	ran := 0
	tool := agents.NewTool("lookup", "read a value", func(context.Context, *agents.ToolContext, struct{}) (string, error) {
		ran++
		return "ok", nil
	})
	tool.NeedsApproval = true
	model := agentstest.NewResponseBuilder().
		FunctionCall("lookup", "c", "{}").NewTurn().
		FunctionCall("lookup", "c", "{}").NewTurn().
		FunctionCall("lookup", "c", "{}").NewTurn().
		Text("done").Build()
	a := &agents.Agent{Name: "test", Tools: []*agents.Tool{tool}, ModelImpl: model}
	opts := agents.RunOptions{}
	r, err := agents.RunSync(t.Context(), a, "look up", opts)
	for i := range 3 {
		if err != nil || len(r.Interruptions) != 1 {
			t.Fatalf("pause %d: result %v, error %v", i, r, err)
		}
		if i == 1 {
			r.State.Reject(r.Interruptions[0], false, "decline once")
		} else {
			r.State.Approve(r.Interruptions[0], false)
		}
		r, err = agents.ResumeRunSync(t.Context(), r.State, opts)
	}
	if err != nil || ran != 2 || r.FinalOutput != "done" {
		t.Fatalf("executions=%d result=%v error=%v", ran, r, err)
	}
}

func restoreApprovalPause(t *testing.T, state *agents.RunState, registry ...*agents.Agent) *agents.RunState {
	t.Helper()
	data, err := state.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	byName := make(map[string]*agents.Agent)
	for _, a := range registry {
		byName[a.Name] = a
	}
	restored, err := agents.RunStateFromJSON(data, byName)
	if err != nil {
		t.Fatal(err)
	}
	return restored
}

func approvalLookup(ran *bool) *agents.Tool {
	tool := agents.NewTool("lookup", "", func(context.Context, *agents.ToolContext, struct{}) (string, error) {
		*ran = true
		return "ok", nil
	})
	tool.NeedsApproval = true
	return tool
}

func TestNestedApprovalDoesNotSettleParentCall(t *testing.T) {
	for _, tc := range []struct {
		name    string
		approve bool
		always  bool
		restore bool
	}{
		{"approve once", true, false, false},
		{"reject once", false, false, false},
		{"restore and approve once", true, false, true},
		{"restore and reject once", false, false, true},
		{"always approve", true, true, true},
		{"always reject", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var childRan, parentRan bool
			child := &agents.Agent{Name: "child", Tools: []*agents.Tool{approvalLookup(&childRan)},
				ModelImpl: agentstest.NewResponseBuilder().FunctionCall("lookup", "c", "{}").NewTurn().Text("ok").Build()}
			parent := &agents.Agent{Name: "parent", Tools: []*agents.Tool{child.AsTool(agents.AgentToolConfig{}), approvalLookup(&parentRan)},
				ModelImpl: agentstest.NewResponseBuilder().FunctionCall("child", "outer", `{"input":"go"}`).NewTurn().
					FunctionCall("lookup", "c", "{}").NewTurn().Text("done").Build()}
			r, err := agents.RunSync(t.Context(), parent, "go", agents.RunOptions{})
			if err != nil || len(r.Interruptions) != 1 || r.Interruptions[0].Agent != child {
				t.Fatalf("child pause: result=%v error=%v", r, err)
			}
			state := r.State
			if tc.restore {
				state = restoreApprovalPause(t, state, parent, child)
			}
			if tc.approve {
				state.Approve(state.Interruptions[0], tc.always)
			} else {
				state.Reject(state.Interruptions[0], tc.always, "declined")
			}
			if tc.restore {
				state = restoreApprovalPause(t, state, parent, child)
			}
			before, err := state.MarshalJSON()
			if err != nil {
				t.Fatal(err)
			}
			r, err = agents.ResumeRunSync(t.Context(), state, agents.RunOptions{})
			if err != nil || childRan != tc.approve || parentRan {
				t.Fatalf("child ran=%v parent ran=%v error=%v", childRan, parentRan, err)
			}
			if len(r.Interruptions) != 1 || r.Interruptions[0].Agent != parent {
				t.Fatalf("expected a fresh parent approval, got %v", r)
			}
			if after, err := state.MarshalJSON(); err != nil || string(before) != string(after) {
				t.Errorf("resuming mutated the paused state: %v", err)
			}
		})
	}
}

func TestNestedApprovalsWithIdenticalSiblingCallIDs(t *testing.T) {
	var firstRan, secondRan bool
	child := func(name string, ran *bool) *agents.Agent {
		return &agents.Agent{Name: name, Tools: []*agents.Tool{approvalLookup(ran)},
			ModelImpl: agentstest.NewResponseBuilder().FunctionCall("lookup", "same", "{}").NewTurn().Text("ok").Build()}
	}
	first, second := child("first", &firstRan), child("second", &secondRan)
	parent := &agents.Agent{Name: "parent", Tools: []*agents.Tool{first.AsTool(agents.AgentToolConfig{}), second.AsTool(agents.AgentToolConfig{})},
		ModelImpl: agentstest.NewResponseBuilder().
			FunctionCall("first", "one", `{"input":"go"}`).
			FunctionCall("second", "two", `{"input":"go"}`).NewTurn().Text("done").Build()}
	r, err := agents.RunSync(t.Context(), parent, "go", agents.RunOptions{})
	if err != nil || len(r.Interruptions) != 2 {
		t.Fatalf("expected two approvals: result=%v error=%v", r, err)
	}
	state := restoreApprovalPause(t, r.State, parent, first, second)
	state.Approve(state.Interruptions[0], false)
	state.Reject(state.Interruptions[1], false, "declined")
	state = restoreApprovalPause(t, state, parent, first, second)
	r, err = agents.ResumeRunSync(t.Context(), state, agents.RunOptions{})
	if err != nil || !firstRan || secondRan {
		t.Fatalf("first ran=%v second ran=%v error=%v", firstRan, secondRan, err)
	}
	agentstest.AssertFinalOutput(t, r, "done")
}

func TestNestedApprovalDoesNotReuseWrapperDecision(t *testing.T) {
	var ran bool
	child := &agents.Agent{Name: "child", Tools: []*agents.Tool{approvalLookup(&ran)},
		ModelImpl: agentstest.NewResponseBuilder().FunctionCall("lookup", "c", "{}").NewTurn().Text("ok").Build()}
	wrapper := child.AsTool(agents.AgentToolConfig{Name: "lookup", NeedsApproval: true})
	parent := &agents.Agent{Name: "parent", Tools: []*agents.Tool{wrapper},
		ModelImpl: agentstest.NewResponseBuilder().FunctionCall("lookup", "c", `{"input":"go"}`).NewTurn().Text("done").Build()}
	r, err := agents.RunSync(t.Context(), parent, "go", agents.RunOptions{})
	if err != nil || len(r.Interruptions) != 1 || r.Interruptions[0].Agent != parent {
		t.Fatalf("wrapper pause: result=%v error=%v", r, err)
	}
	r.State.Approve(r.Interruptions[0], false)
	r, err = agents.ResumeRunSync(t.Context(), r.State, agents.RunOptions{})
	if err != nil || len(r.Interruptions) != 1 || r.Interruptions[0].Agent != child {
		t.Fatalf("child pause: result=%v error=%v", r, err)
	}
	state := restoreApprovalPause(t, r.State, parent, child)
	state.Reject(state.Interruptions[0], true, "declined")
	r, err = agents.ResumeRunSync(t.Context(), state, agents.RunOptions{})
	if err != nil || ran {
		t.Fatalf("child ran=%v error=%v", ran, err)
	}
	agentstest.AssertFinalOutput(t, r, "done")
}

func TestApprovalRoundTripPreservesCallIDs(t *testing.T) {
	var ran bool
	target := &agents.Agent{Name: "receiver", Tools: []*agents.Tool{approvalLookup(&ran)},
		ModelImpl: agentstest.NewResponseBuilder().FunctionCall("lookup", "pending", "{}").Build()}
	h := agents.HandoffTo(target)
	router := &agents.Agent{Name: "router", Handoffs: []agents.Handoff{h}, Tools: []*agents.Tool{timeTool(t)},
		ModelImpl: agentstest.NewResponseBuilder().FunctionCall("get_time", "done", "{}").
			NewTurn().FunctionCall(h.ToolName, "transfer", "{}").Build()}
	result, err := agents.RunSync(t.Context(), router, "hi", agents.RunOptions{})
	if err != nil || result.State == nil {
		t.Fatalf("expected a pause, got %v, %v", result, err)
	}
	restored := restoreApprovalPause(t, result.State, router, target)
	want := []string{"done", "done", "transfer", "transfer", "pending"}
	for _, state := range []*agents.RunState{result.State, restored} {
		if len(state.GeneratedItems) != len(want) {
			t.Fatalf("got %d items, want %d", len(state.GeneratedItems), len(want))
		}
		for i, item := range state.GeneratedItems {
			if item.CallID() != want[i] || item.Display().CallID != want[i] {
				t.Errorf("%s: call ID %q, display %q, want %q", item.Kind, item.CallID(), item.Display().CallID, want[i])
			}
		}
	}
}

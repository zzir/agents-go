package agents_test

import (
	"context"
	"errors"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/internal/agentstest"
)

func TestToolUsageAcrossNestedPause(t *testing.T) {
	for _, mode := range []string{"memory", "json"} {
		t.Run(mode, func(t *testing.T) {
			var ran bool
			child := &agents.Agent{Name: "child", Tools: []*agents.Tool{approvalLookup(&ran)},
				ModelImpl: agentstest.NewResponseBuilder().FunctionCall("lookup", "gate", "{}").NewTurn().Text("ok").Build()}
			tool := agents.NewTool("summarize", "", func(context.Context, *agents.ToolContext, struct{}) (agents.ToolResult, error) {
				out := agents.TextResult("summary")
				out.Usage = &agents.Usage{Requests: 1, TotalTokens: 42}
				return out, nil
			})
			parent := &agents.Agent{Name: "parent", Tools: []*agents.Tool{tool, child.AsTool(agents.AgentToolConfig{})},
				ModelImpl: agentstest.NewResponseBuilder().FunctionCall("summarize", "summary", "{}").
					FunctionCall("child", "delegate", `{"input":"go"}`).NewTurn().Text("done").Build()}
			sess := session.NewInMemorySession()
			opts := agents.RunOptions{Conversation: agents.ConversationOptions{Session: sess}}
			r, err := agents.RunSync(t.Context(), parent, "go", opts)
			if err != nil || len(r.Interruptions) != 1 {
				t.Fatalf("pause: result=%v error=%v", r, err)
			}
			// The completed sibling counts now. The child contributes only on completion.
			if r.Usage.Requests != 2 || r.Usage.TotalTokens != 50 {
				t.Errorf("pause usage = %+v", r.Usage)
			}
			state := r.State
			if mode == "json" {
				state = restoreApprovalPause(t, state, parent, child)
			}
			state.Approve(state.Interruptions[0], false)
			done, err := agents.ResumeRunSync(t.Context(), state, opts)
			if err != nil {
				t.Fatal(err)
			}
			if !ran || done.Usage.Requests != 5 || done.Usage.TotalTokens != 74 || len(done.Usage.RequestUsageEntries) != 5 {
				t.Errorf("resumed: ran=%v usage=%+v", ran, done.Usage)
			}
			entries, err := sess.Entries(t.Context(), session.Cursor{})
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]int64{"summary": 42, "delegate": 16}
			for _, e := range entries {
				if e.Display == nil || e.Display.Kind != session.DisplayToolOutput {
					continue
				}
				id := e.Display.CallID
				if e.NestedUsage == nil || e.NestedUsage.TotalTokens != want[id] {
					t.Errorf("call %q: nested usage = %+v, want %d tokens", id, e.NestedUsage, want[id])
				}
				delete(want, id)
			}
			if len(want) > 0 {
				t.Errorf("missing outputs: %v", want)
			}
		})
	}
}

func TestToolUsageOnFailure(t *testing.T) {
	type input struct {
		Input string `json:"input"`
	}
	failure := errors.New("failed after the model call")
	failed := agents.ToolResult{Usage: &agents.Usage{Requests: 1, TotalTokens: 8}}
	child := func() *agents.Agent {
		return &agents.Agent{Name: "child", ModelImpl: agentstest.TextModel("answer")}
	}
	broken := child()
	broken.OnEnd = func(context.Context, *agents.RunContext, any) error { return failure }
	for _, tc := range []struct {
		name string
		tool *agents.Tool
	}{
		{"typed", agents.NewTool("typed", "", func(context.Context, *agents.ToolContext, input) (agents.ToolResult, error) {
			return failed, failure
		})},
		{"typed pointer", agents.NewToolNonStrict("pointer", "", func(context.Context, *agents.ToolContext, input) (*agents.ToolResult, error) {
			return &failed, failure
		})},
		{"failed child", broken.AsTool(agents.AgentToolConfig{})},
		{"extractor error", child().AsTool(agents.AgentToolConfig{CustomOutputExtractor: func(*agents.RunResult) (string, error) {
			return "", failure
		}})},
		{"extractor panic", child().AsTool(agents.AgentToolConfig{CustomOutputExtractor: func(*agents.RunResult) (string, error) {
			panic(failure)
		}})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := &agents.Agent{Name: "parent", Tools: []*agents.Tool{tc.tool},
				ModelImpl: agentstest.NewResponseBuilder().FunctionCall(tc.tool.Name, "c", `{"input":"go"}`).NewTurn().Text("done").Build()}
			r, err := agents.RunSync(t.Context(), parent, "go", agents.RunOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if r.Usage.Requests != 3 || r.Usage.TotalTokens != 24 {
				t.Errorf("usage = %+v", r.Usage)
			}
			if tc.name == "extractor panic" && (len(r.Diagnostics) != 1 || r.Diagnostics[0].Type != agents.DiagToolPanic) {
				t.Errorf("missing panic diagnostic: %+v", r.Diagnostics)
			}
			for _, item := range r.NewItems {
				if item.IsError && item.NestedUsage != nil && item.NestedUsage.TotalTokens == 8 {
					return
				}
			}
			t.Error("missing usage on the failed tool output")
		})
	}
}

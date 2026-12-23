package agents_test

import (
	"context"
	"errors"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/internal/agentstest"
)

type dropOldestEntry struct{}

func (dropOldestEntry) Compact(_ context.Context, entries []session.Entry) ([]session.Entry, error) {
	return entries[min(1, len(entries)):], nil
}

// Spend one retry on each side of an in-process approval. After the next
// approval crosses a process boundary, the run has no retries left.
func TestOverflow_RetryBudgetSurvivesApprovals(t *testing.T) {
	ctx := t.Context()
	sess := session.NewInMemorySession()
	if err := sess.AppendItems(ctx, agents.InputItemsFromText("old"), session.Source{}); err != nil {
		t.Fatal(err)
	}
	tool := agents.NewTool("probe", "", func(context.Context, *agents.ToolContext, struct{}) (string, error) {
		return "ok", nil
	})
	tool.NeedsApproval = true
	overflow := errors.New("context_length_exceeded")
	model := agentstest.NewResponseBuilder().
		Fail(overflow).NewTurn().
		FunctionCall("probe", "c1", "{}").NewTurn().
		Fail(overflow).NewTurn().
		FunctionCall("probe", "c2", "{}").NewTurn().
		Fail(overflow).NewTurn().
		Text("unexpected extra retry").Build()
	agent := &agents.Agent{Name: "a", Tools: []*agents.Tool{tool}, ModelImpl: model}
	opts := agents.RunOptions{
		Conversation: agents.ConversationOptions{Session: sess},
		Compaction:   agents.CompactionOptions{Compactor: dropOldestEntry{}, Points: agents.CompactAtSavePoint},
		Exec:         agents.ExecOptions{Overflow: agents.OverflowPolicy{MaxRetries: 2}},
	}

	stream, _ := agents.Run(ctx, agent, "go", opts)
	_, first := agentstest.CollectRun(t, stream)
	if len(first.Interruptions) != 1 || first.Interruptions[0].CallID != "c1" {
		t.Fatalf("first pause = %+v, want c1", first.Interruptions)
	}
	first.State.Approve(first.Interruptions[0], false)
	second, err := agents.ResumeRunSync(ctx, first.State, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Interruptions) != 1 || second.Interruptions[0].CallID != "c2" {
		t.Fatalf("second pause = %+v, want c2", second.Interruptions)
	}
	data, err := second.State.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	state, err := agents.RunStateFromJSON(data, map[string]*agents.Agent{"a": agent})
	if err != nil {
		t.Fatal(err)
	}
	state.Approve(state.Interruptions[0], false)
	resumed, _ := agents.ResumeRun(ctx, state, opts)
	if _, err := resumed.Collect(); !errors.Is(err, overflow) {
		t.Errorf("third overflow = %v, want the original error", err)
	}
	agentstest.AssertModelCalls(t, model, 5)
}

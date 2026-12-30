package agents_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/compaction"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/internal/agentstest"
)

type fakeCompactionSession struct {
	*session.InMemoryStorage
	calls []session.CompactionArgs
	reads int
}

func (s *fakeCompactionSession) Entries(ctx context.Context, cur session.Cursor) ([]session.Entry, error) {
	s.reads++
	return s.InMemoryStorage.Entries(ctx, cur)
}

func (s *fakeCompactionSession) RunCompaction(_ context.Context, args session.CompactionArgs) error {
	s.calls = append(s.calls, args)
	return nil
}

func TestRunnerInvokesCompaction(t *testing.T) {
	sess := &fakeCompactionSession{InMemoryStorage: session.NewInMemoryStorage("test")}
	agent := &agents.Agent{Name: "a", ModelImpl: agentstest.TextModel("hi")}

	_, err := agents.RunSync(t.Context(), agent, "hello", agents.RunOptions{
		Conversation: agents.ConversationOptions{Session: session.NewSession(sess)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sess.calls) != 1 {
		t.Fatalf("RunCompaction calls = %d, want 1", len(sess.calls))
	}
	// History was still persisted to the underlying session.
	items, _ := session.NewSession(sess).ContextItems(t.Context(), session.Cursor{})
	if len(items) == 0 {
		t.Error("expected persisted items in the underlying session")
	}
}

func TestCompaction_SelfCompactingStorageReadsHistoryOnce(t *testing.T) {
	for name, pause := range map[string]bool{"fresh": false, "resumed": true} {
		t.Run(name, func(t *testing.T) {
			st := &fakeCompactionSession{InMemoryStorage: session.NewInMemoryStorage("test")}
			sess := session.NewSession(st)
			seedParser(t, sess)
			c := compaction.New(&compaction.ToolResultStrategy{})
			opts := agents.RunOptions{
				Conversation: agents.ConversationOptions{Session: sess},
				Compaction:   agents.CompactionOptions{Compactor: c},
			}
			script := agentstest.NewResponseBuilder()
			for i := range 5 {
				script.FunctionCall("lookup", fmt.Sprintf("c%d", i), fmt.Sprintf(`{"n":%d}`, i)).NewTurn()
			}
			model := script.Text("done").Build()
			type lookupArgs struct {
				N int `json:"n"`
			}
			tool := agents.NewTool("lookup", "", func(context.Context, *agents.ToolContext, lookupArgs) (string, error) {
				return "ok", nil
			})
			tool.NeedsApproval = pause
			a := &agents.Agent{Name: "a", ModelImpl: model, Tools: []*agents.Tool{tool}}
			r, err := agents.RunSync(t.Context(), a, "go", opts)
			if err != nil {
				t.Fatal(err)
			}
			if pause {
				if len(r.Interruptions) != 1 || len(st.calls) != 0 {
					t.Fatal("expected an approval pause before storage compaction")
				}
				state := restoreApprovalPause(t, r.State, a)
				state.Approve(state.Interruptions[0], true)
				r, err = agents.ResumeRunSync(t.Context(), state, opts)
				if err != nil {
					t.Fatal(err)
				}
			}
			agentstest.AssertFinalOutput(t, r, "done")
			agentstest.AssertModelCalls(t, model, 6)
			if st.reads != 1 || len(st.calls) != 1 || c.Index() != nil {
				t.Fatalf("history reads=%d, storage passes=%d, runner indexed history=%v, want 1, 1, false", st.reads, len(st.calls), c.Index() != nil)
			}
		})
	}
}

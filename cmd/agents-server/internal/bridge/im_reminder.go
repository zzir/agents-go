package bridge

import (
	"context"
	"encoding/json"
	"iter"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/models/modelkit"
)

// Run the reviewed message through the same terminal reply, guardrails,
// transcript and delivery path without granting tools or calling a provider.
func reminderBuild(im *imExecution, ac *store.AgentConfig, guards []agents.Guardrail) *BuildResult {
	return &BuildResult{
		im:       im,
		Agent:    &agents.Agent{Name: ac.Name, Model: "fixed-reminder", OnStart: traceAgent(ac.ID), Guardrails: guards},
		Provider: reminderModel{id: im.run.ID, text: im.run.Original},
		Config: store.AgentConfig{
			ID: ac.ID, Name: ac.Name, Model: "fixed-reminder",
			Behavior: store.BehaviorGroup{MaxTurns: 1, Subagents: new(false)},
			Session:  store.SessionGroup{HistoryLimit: 1},
		},
	}
}

type reminderModel struct {
	id, text string
}

func (m reminderModel) Model(string) (agents.Model, error) { return m, nil }

func (m reminderModel) Respond(context.Context, agents.ModelRequest) (*agents.ModelResponse, error) {
	args, err := json.Marshal(chatReplyArgs{Message: m.text})
	if err != nil {
		return nil, err
	}
	call, err := modelkit.FunctionCallItem("fc_"+m.id, "call_"+m.id, chatReplyTool, string(args))
	if err != nil {
		return nil, err
	}
	return &agents.ModelResponse{ResponseID: "resp_" + m.id, Output: []agents.OutputItem{call}, Model: "fixed-reminder", Status: "completed"}, nil
}

func (m reminderModel) StreamResponse(ctx context.Context, req agents.ModelRequest) iter.Seq2[*agents.ResponseStreamEvent, error] {
	return func(yield func(*agents.ResponseStreamEvent, error) bool) {
		res, err := m.Respond(ctx, req)
		if err != nil {
			yield(nil, err)
			return
		}
		ev, err := modelkit.OutputItemDoneEvent(0, res.Output[0])
		if !yield(&ev, err) || err != nil {
			return
		}
		final, err := modelkit.CompletedEvent(modelkit.FinalResponse{ID: res.ResponseID, Output: res.Output, Model: res.Model, OmitUsage: true})
		yield(&final, err)
	}
}

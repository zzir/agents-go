package bridge

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
)

const imWorkKey = "im_requested_work"

// Work is selected from the member's message before any reviewer can decide.
// An empty list means the only requested response is the server's status.
type imMemoryRequest struct {
	Work   []string `json:"work"`
	Source string   `json:"source"`
	Text   string   `json:"text"`
}

func parseIMMemoryRequest(args string) (req imMemoryRequest, ok bool) {
	ok = json.Unmarshal([]byte(args), &req) == nil && req.Work != nil
	return req, ok
}

func (im *imExecution) bindMemoryRequest(t *agents.Tool) {
	// The SDK validator retains the original schema and also handles a
	// redirected write, which only has the reviewed path and text.
	t.ParamsJSONSchema = maps.Clone(t.ParamsJSONSchema)
	props := maps.Clone(t.ParamsJSONSchema["properties"].(map[string]any))
	t.ParamsJSONSchema["properties"] = props
	props["work"] = map[string]any{
		"type": "array", "items": map[string]any{"type": "string"},
		"description": "Copy the separate questions or tasks and their inputs verbatim from the current Slack message, in order. Exclude the request to change memory. Use [] for memory alone.",
	}
	if t.Name == "memory_append" || t.Name == "memory_write" {
		props["source"] = map[string]any{
			"type": "string", "enum": []any{"message", "summary"},
			"description": "Use message for a supplied fact. Reserve summary for a synthesis such as meeting minutes, prior discussion or tool results.",
		}
		props["text"] = map[string]any{"type": "string", "description": "For message, copy the fact exactly from the member's message. For summary, write the requested content. Never add signatures, source labels or timestamps."}
	}
	if _, err := agents.EnsureStrictJSONSchema(t.ParamsJSONSchema); err != nil {
		panic(err)
	}
	t.Guardrails = append(t.Guardrails, agents.Guardrail{
		Name: "slack_memory_request", Stages: []agents.GuardrailStage{agents.StageToolInput}, Run: im.checkMemoryRequest,
	})
	// A channel or DM can allow writes without a pause. Only a paused
	// request has a status message that can replace a pure acknowledgement.
	invoke := t.OnInvoke
	t.OnInvoke = func(ctx context.Context, tc *agents.ToolContext, args string) (agents.ToolResult, error) {
		if req, ok := parseIMMemoryRequest(args); ok && len(req.Work) > 0 {
			im.memoryMu.Lock()
			if im.work == nil {
				im.work = req.Work
			}
			im.memoryMu.Unlock()
		}
		return invoke(ctx, tc, args)
	}
}

// Check quotes against the member's own text, excluding history, profile
// labels, timestamps and attachment names. A correction precedes any pause.
func (im *imExecution) checkMemoryRequest(_ context.Context, _ *agents.RunContext, p agents.GuardrailPayload) (agents.GuardrailDecision, error) {
	req, ok := parseIMMemoryRequest(p.Arguments)
	if !ok {
		return agents.Replace("Include work as an array of exact excerpts from the current message. Use [] for memory alone.", nil), nil
	}
	if p.ToolName == "memory_write" || p.ToolName == "memory_append" {
		switch req.Source {
		case "message":
			if !slack.QuotesMessage(im.run.Original, im.account.BotUserID, req.Text) {
				return agents.Replace("Copy just the supplied fact verbatim in text. Remove inferred authors, bylines, formatting and timestamps.", nil), nil
			}
		case "summary":
			// An explicitly generated note can draw on more than one message.
		default:
			return agents.Replace("Set source to message for a supplied fact or summary for a synthesis.", nil), nil
		}
	}
	body := slack.Input(im.run.Original, im.account.BotUserID, nil)
	for _, part := range req.Work {
		_, rest, found := strings.Cut(body, part)
		if !found || strings.TrimSpace(part) == "" {
			return agents.Replace("Copy each work excerpt exactly once, in order, from the current Slack message. Include the question, not its answer.", nil), nil
		}
		body = rest
	}
	return agents.Allow(nil), nil
}

func (im *imExecution) pinWork(state *agents.RunState) {
	if !im.run.DirectRequest() {
		return
	}
	if im.work == nil {
		for _, call := range state.Interruptions {
			if !memoryMutation(call.ToolName) {
				continue
			}
			if req, ok := parseIMMemoryRequest(call.Arguments); ok {
				im.work = req.Work
				if len(im.work) > 0 {
					break
				}
			}
		}
	}
	if im.work != nil {
		state.Extra[imWorkKey], _ = json.Marshal(im.work)
	}
}

func (im *imExecution) configureWork(opts *agents.RunOptions) {
	if im.work != nil && len(im.work) == 0 && len(im.run.Injections) == 0 {
		stop := opts.Exec.ShouldStopAfterTurn
		opts.Exec.ShouldStopAfterTurn = func(ctx context.Context, turn *agents.TurnResult) (bool, error) {
			if stop != nil {
				if done, err := stop(ctx, turn); done || err != nil {
					return done, err
				}
			}
			mutation := false
			for _, item := range turn.Response.Output {
				if item.Type != "function_call" {
					continue
				}
				name := item.AsFunctionCall().Name
				if memoryMutation(name) {
					mutation = true
				} else if !memoryPreparation(name) {
					return false, nil
				}
			}
			return mutation, nil
		}
	}
	next := opts.Model.InputFilter
	opts.Model.InputFilter = func(ctx context.Context, rc *agents.RunContext, agent *agents.Agent, data agents.ModelInputData) (agents.ModelInputData, error) {
		if im.work != nil {
			data.Input = im.workInput(data.Input)
		}
		if next != nil {
			return next(ctx, rc, agent, data)
		}
		return data, nil
	}
}

func memoryPreparation(name string) bool {
	return name == "memory_view" || name == "memory_search" || name == chatReplyTool
}

// Replace just the body, retaining the thread history, sender and file labels.
func (im *imExecution) workMessage() string {
	work := strings.Join(im.work, "\n")
	body := slack.Input(im.run.Original, im.account.BotUserID, nil)
	if at := strings.LastIndex(im.run.Input, "\n"+body); at >= 0 && body != "" {
		return im.run.Input[:at+1] + work + im.run.Input[at+1+len(body):]
	}
	return work
}

// Change only the model's view. The workbench retains the full message,
// proposal, decision and tool result, including failures and redirects.
func (im *imExecution) workInput(input []agents.InputItem) []agents.InputItem {
	start, through := -1, -1
	for i, item := range slices.Backward(input) {
		if through < 0 && item.OfFunctionCall != nil && memoryMutation(item.OfFunctionCall.Name) {
			through = i
		}
		if role := item.GetRole(); role != nil && *role == "user" && session.ItemText(item) == im.run.Input {
			start = i
			break
		}
	}
	// Include siblings from the same model response, even an attempted
	// reply_to_chat that could not be terminal in a mixed batch.
	for through >= 0 && through+1 < len(input) && input[through+1].OfFunctionCall != nil {
		through++
	}
	out := make([]agents.InputItem, 0, len(input))
	if start >= 0 {
		out = append(out, input[:start]...)
		if len(im.work) > 0 {
			out = append(out, agents.InputItemsFromText(im.workMessage())...)
		}
	}
	hidden := make(map[string]bool)
	for i := start + 1; i < len(input); i++ {
		item := input[i]
		preparing := start >= 0 && i <= through
		if call := item.OfFunctionCall; call != nil && (memoryMutation(call.Name) || preparing && memoryPreparation(call.Name)) {
			hidden[call.CallID] = true
			continue
		}
		if result := item.OfFunctionCallOutput; result != nil && hidden[result.CallID.Value] {
			delete(hidden, result.CallID.Value)
			continue
		}
		if preparing && (item.OfReasoning != nil || item.OfOutputMessage != nil) {
			continue
		}
		out = append(out, item)
	}
	return out
}

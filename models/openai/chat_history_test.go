package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
)

type chatHistoryMessage struct {
	Role      string
	Content   string
	Reasoning string                `json:"reasoning_content"`
	Calls     []struct{ ID string } `json:"tool_calls"`
	CallID    string                `json:"tool_call_id"`
}

func TestChatToolIdentityAcrossApprovalAndReload(t *testing.T) {
	var calls, ran atomic.Int32
	m := chatTestModel(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []chatHistoryMessage }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		n := int(calls.Add(1))
		// This gateway reuses both the completion ID and tool ID.
		if n <= 2 {
			_, _ = fmt.Fprintf(w, `{"id":"same","choices":[{"message":{"role":"assistant","reasoning_content":"step %d","tool_calls":[{"id":"c","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`, n)
			return
		}
		if len(req.Messages) < 5 {
			t.Errorf("missing turns: %+v", req.Messages)
		} else {
			for i, result := range []string{"declined", "ok"} {
				assistant, tool := req.Messages[1+2*i], req.Messages[2+2*i]
				if assistant.Role != "assistant" || assistant.Reasoning != fmt.Sprintf("step %d", i+1) ||
					len(assistant.Calls) != 1 || assistant.Calls[0].ID != "c" || tool.Role != "tool" ||
					tool.CallID != "c" || !strings.Contains(tool.Content, result) {
					t.Errorf("turn %d: %+v %+v", i, assistant, tool)
				}
			}
		}
		_, _ = io.WriteString(w, `{"id":"same","choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	})
	tool := agents.NewTool("lookup", "Look up a value", func(context.Context, *agents.ToolContext, struct{}) (string, error) {
		ran.Add(1)
		return "ok", nil
	})
	tool.NeedsApproval = true
	a := &agents.Agent{Name: "agent", ModelImpl: m, Tools: []*agents.Tool{tool}}
	opts := agents.RunOptions{Conversation: agents.ConversationOptions{Session: session.NewInMemorySession()}}
	res, err := agents.RunSync(t.Context(), a, "ask", opts)
	var first string
	for i := range 2 {
		if err != nil || len(res.Interruptions) != 1 {
			t.Fatalf("pause %d: %+v, %v", i, res, err)
		}
		raw, e := res.State.MarshalJSON()
		if e != nil {
			t.Fatal(e)
		}
		state, e := agents.RunStateFromJSON(raw, map[string]*agents.Agent{a.Name: a})
		if e != nil {
			t.Fatal(e)
		}
		it := state.Interruptions[0]
		if i == 0 {
			first = it.CallID
			state.Reject(it, false, "declined")
		} else {
			if first == it.CallID {
				t.Fatal("reused approval identity")
			}
			state.Approve(it, false)
		}
		res, err = agents.ResumeRunSync(t.Context(), state, opts)
	}
	if err != nil || res.FinalOutput != "done" || ran.Load() != 1 {
		t.Fatalf("resume: %+v, %v, executed=%d", res, err, ran.Load())
	}
	if _, err = agents.RunSync(t.Context(), a, "continue", opts); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 4 {
		t.Errorf("requests = %d", calls.Load())
	}
}

func TestChatEffectiveModelAndTurnBoundary(t *testing.T) {
	type request struct {
		Model    string
		Messages []chatHistoryMessage
	}
	posted := make(chan request, 1)
	m := chatTestModel(t, func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		posted <- req
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"id","model":"alias","choices":[{"message":{"role":"assistant","reasoning_content":"thought","content":"looking","tool_calls":[{"id":"c","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	})
	req := agents.ModelRequest{Input: agents.InputItemsFromAssistantText("handoff summary"), Settings: &agents.ModelSettings{ExtraBody: map[string]any{"model": "model-A"}}}
	resp, err := m.Respond(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if first := <-posted; first.Model != "model-A" {
		t.Fatal(first.Model)
	}
	history, err := agents.OutputToInput(resp.Output)
	if err != nil {
		t.Fatal(err)
	}
	req.Input = append(req.Input, history...)
	req.Input = append(req.Input, mustItem(t, fmt.Sprintf(`{"type":"function_call_output","call_id":%q,"output":"ok"}`, history[2].OfFunctionCall.CallID)))
	for _, omit := range []bool{false, true} {
		if omit {
			history[0].OfReasoning.ID = ""
		}
		for _, name := range []string{"model-A", "model-B"} {
			req.Settings.ExtraBody["model"] = name
			if _, err := m.Respond(t.Context(), req); err != nil {
				t.Fatal(err)
			}
			body := <-posted
			if body.Model != name {
				t.Fatal(body.Model)
			}
			messages := body.Messages
			want := ""
			if name == "model-A" {
				want = "thought"
			}
			if len(messages) != 3 || messages[0].Content != "handoff summary" || messages[0].Reasoning != "" ||
				messages[1].Content != "looking" || messages[1].Reasoning != want || len(messages[1].Calls) != 1 || messages[2].CallID != "c" {
				t.Errorf("model=%s omit=%v: %+v", name, omit, messages)
			}
		}
	}
	req.Settings.ExtraBody["model"] = nil
	if _, err := m.(*ChatCompletionsModel).buildParams(req, &chatReplay{}); err == nil {
		t.Error("null model override accepted")
	}
}

func TestChatSkipsUnpairedOutputs(t *testing.T) {
	var items []agents.InputItem
	for _, raw := range []string{
		`{"type":"function_call_output","call_id":"orphan","output":"cropped"}`,
		`{"type":"function_call","call_id":"c","name":"lookup","arguments":"{}"}`,
		`{"type":"function_call_output","call_id":"c","output":"ok"}`,
		`{"type":"function_call_output","call_id":"c","output":"duplicate"}`,
	} {
		items = append(items, mustItem(t, raw))
	}
	messages, err := chatMessages(agents.ModelRequest{Input: items}, &chatReplay{})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(messages)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 || !strings.Contains(string(raw), `"content":"ok"`) {
		t.Errorf("invalid tool history: %s", raw)
	}
}

func TestChatWireIDMatchesOnlyItsOwnTurn(t *testing.T) {
	turn := newChatTurn("marker")
	wire := "agents_call_third_party"
	local := turn.localCallID(wire)
	id := chatItemPrefix + turn.id + "_2"
	if local == wire || chatWireCallID(id, local) != wire {
		t.Fatal("reserved prefix must round-trip")
	}
	for _, other := range []string{"", "fc_1", chatItemPrefix + "other_1"} {
		if chatWireCallID(other, local) != local {
			t.Fatalf("rewrote unrelated call from %q", other)
		}
	}
}

func TestChatHiddenCallIDsRemainDistinct(t *testing.T) {
	for _, handoff := range []bool{false, true} {
		t.Run(fmt.Sprintf("handoff=%v", handoff), func(t *testing.T) {
			var count atomic.Int32
			model := chatTestModel(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				n := count.Add(1)
				if n == 1 || handoff && n == 2 || !handoff && n == 3 {
					name := "lookup"
					if handoff && n == 1 {
						name = "transfer_to_b"
					}
					_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"c","type":"function","function":{"name":%q,"arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`, name)
					return
				}
				if handoff && n == 4 || !handoff && n == 5 {
					var body struct{ Messages []chatHistoryMessage }
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					pairs := 0
					for i, msg := range body.Messages {
						if len(msg.Calls) == 0 {
							continue
						}
						if len(msg.Calls) != 1 || msg.Calls[0].ID != "c" || i+1 == len(body.Messages) || body.Messages[i+1].CallID != "c" {
							t.Errorf("unpaired calls: %+v", body.Messages)
						}
						pairs++
					}
					if pairs != 2 {
						t.Errorf("restored %d pairs", pairs)
					}
				}
				_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
			})
			tool := agents.NewTool("lookup", "read", func(context.Context, *agents.ToolContext, struct{}) (string, error) { return "ok", nil })
			b := &agents.Agent{Name: "b", ModelImpl: model, Tools: []*agents.Tool{tool}}
			opts := agents.RunOptions{Conversation: agents.ConversationOptions{Session: session.NewInMemorySession()}}
			run := func(a *agents.Agent, limit int) {
				t.Helper()
				opts.Conversation.HistoryLimit = limit
				if _, err := agents.RunSync(t.Context(), a, "go", opts); err != nil {
					t.Fatal(err)
				}
			}
			if handoff {
				h := agents.HandoffTo(b)
				h.InputFilter = agents.NestHandoffHistory
				run(&agents.Agent{Name: "a", ModelImpl: model, Handoffs: []agents.Handoff{h}}, 0)
			} else {
				run(b, 0)
				run(b, 1)
			}
			run(b, 0)
			if handoff && count.Load() != 4 || !handoff && count.Load() != 5 {
				t.Fatalf("unexpected number of requests: %d", count.Load())
			}
		})
	}
}

package openai

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/models/modelkit/conformancetest"
)

func chatTestModel(t *testing.T, serve http.HandlerFunc) agents.Model {
	t.Helper()
	srv := httptest.NewTLSServer(serve)
	t.Cleanup(srv.Close)
	p := NewChatCompletionsProvider(testServerOptions(srv)...).WithDefaultModel("flash")
	model, err := p.Model("")
	if err != nil {
		t.Fatal(err)
	}
	return model
}

func TestChatCompletionsConformance(t *testing.T) {
	conformancetest.Run(t, conformancetest.Target{
		WireCallID: chatWireCallID,
		NewModel: func(t *testing.T, scenario conformancetest.Scenario) agents.Model {
			t.Helper()
			return chatTestModel(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
					t.Errorf("unexpected endpoint %s %s", r.Method, r.URL.Path)
				}
				var req struct {
					Model   string
					Stream  bool
					Options struct {
						Usage bool `json:"include_usage"`
					} `json:"stream_options"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != "flash" || req.Stream != req.Options.Usage {
					t.Errorf("bad Chat request %+v: %v", req, err)
				}
				writeChatFixture(w, scenario.Turn, req.Stream)
			})
		},
	})
}

// Fixtures use Chat wire shapes independently of the adapter's conversion.
func writeChatFixture(w http.ResponseWriter, turn conformancetest.TurnSpec, stream bool) {
	u := turn.Usage
	usage := map[string]any{
		"prompt_tokens": u.Input, "completion_tokens": u.Output, "total_tokens": u.Input + u.Output,
		"prompt_tokens_details":     map[string]int64{"cached_tokens": u.CachedRead, "cache_write_tokens": u.CacheWrite},
		"completion_tokens_details": map[string]int64{"reasoning_tokens": u.Reasoning},
	}
	finish := "stop"
	switch {
	case turn.Truncated:
		finish = "length"
	case len(turn.ToolCalls) > 0 && turn.Refusal == "":
		finish = "tool_calls"
	}
	callPart := func(i int, first bool) map[string]any {
		c := turn.ToolCalls[i]
		args := c.ArgumentsJSON
		if stream {
			if first {
				args = args[:1]
			} else {
				args = args[1:]
			}
		}
		fn := map[string]any{"arguments": args}
		part := map[string]any{"function": fn}
		if stream {
			part["index"] = i
		}
		if first {
			part["id"], part["type"], fn["name"] = c.CallID, "function", c.Name
		}
		return part
	}
	var calls []map[string]any
	for i := range turn.ToolCalls {
		calls = append(calls, callPart(i, true))
	}
	if !stream {
		msg := map[string]any{"role": "assistant", "content": turn.Text, "refusal": turn.Refusal, "tool_calls": calls}
		if turn.Reasoning != nil {
			msg["reasoning_content"] = turn.Reasoning.Text
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": turn.ResponseID, "model": "flash-real", "usage": usage,
			"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": finish}},
		})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = fmt.Fprint(w, ": keep-alive\n\n")
	send := func(delta map[string]any, stop any) {
		chunk := map[string]any{"id": turn.ResponseID, "model": "flash-real"}
		if delta != nil {
			chunk["choices"] = []any{map[string]any{"index": 0, "delta": delta, "finish_reason": stop}}
		} else {
			chunk["choices"], chunk["usage"] = []any{}, usage
		}
		raw, _ := json.Marshal(chunk)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
	}
	send(map[string]any{"role": "assistant"}, nil)
	if turn.Reasoning != nil {
		send(map[string]any{"reasoning_content": turn.Reasoning.Text}, nil)
	}
	if turn.Text != "" {
		send(map[string]any{"content": turn.Text[:1]}, nil)
		send(map[string]any{"content": turn.Text[1:]}, nil)
	}
	if len(calls) > 0 {
		send(map[string]any{"tool_calls": calls}, nil)
		// Complete interleaved calls in reverse order.
		for i := len(calls) - 1; i >= 0; i-- {
			send(map[string]any{"tool_calls": []any{callPart(i, false)}}, nil)
		}
	}
	if turn.Refusal != "" {
		send(map[string]any{"refusal": turn.Refusal}, nil)
	}
	send(map[string]any{}, finish)
	send(nil, nil)
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
}

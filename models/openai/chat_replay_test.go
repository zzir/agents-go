package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/openai/openai-go/v4/option"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/internal/reasoning"
)

func TestChatReplayScope(t *testing.T) {
	type body struct {
		Model    string
		Messages []chatHistoryMessage
		Large    json.Number
	}
	got := make(chan body, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b body
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			t.Error(err)
		}
		got <- b
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"reported-alias","choices":[{"message":{"role":"assistant","content":"answer","reasoning_content":"private"},"finish_reason":"stop"}]}`)
	})
	a, b := httptest.NewTLSServer(handler), httptest.NewTLSServer(handler)
	defer a.Close()
	defer b.Close()
	model := func(s *httptest.Server, path, provider, name, key string) agents.Model {
		p := NewChatCompletionsProvider(option.WithAPIKey(key), option.WithBaseURL(s.URL+path), option.WithHTTPClient(s.Client())).WithProviderID(provider)
		m, err := p.Model(name)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	req := agents.ModelRequest{Input: agents.InputItemsFromText("ask")}
	resp, err := model(a, "/v1/", "alpha", "flash", "example-key").Respond(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	<-got
	history, err := agents.OutputToInput(resp.Output)
	if err != nil {
		t.Fatal(err)
	}
	marker := history[0].OfReasoning.EncryptedContent.Value
	if !strings.HasPrefix(marker, reasoning.ChatPrefix) || strings.Contains(marker, "example-key") || strings.Contains(marker, "alpha") || strings.Contains(marker, a.URL) {
		t.Fatalf("unexpected marker %q", marker)
	}
	req.Input = append(req.Input, history...)
	for _, tc := range []struct {
		name                                  string
		endpoint                              *httptest.Server
		path, provider, model, override, want string
	}{
		{"recreated with rotated key", a, "/v1", "alpha", "flash", "", "private"},
		{"different account", a, "/v1", "beta", "flash", "", ""},
		{"different host", b, "/v1", "alpha", "flash", "", ""},
		{"different deployment", a, "/v2", "alpha", "flash", "", ""},
		{"different effective model", a, "/v1", "alpha", "flash", "other", ""},
		{"same effective model", a, "/v1", "alpha", "alias", "flash", "private"},
		{"response alias", a, "/v1", "alpha", "reported-alias", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			extra := map[string]any{"large": int64(9007199254740993)}
			if tc.override != "" {
				extra["model"] = tc.override
			}
			req.Settings = &agents.ModelSettings{ExtraBody: extra}
			if _, err := model(tc.endpoint, tc.path, tc.provider, tc.model, "rotated").Respond(t.Context(), req); err != nil {
				t.Fatal(err)
			}
			posted := <-got
			if len(posted.Messages) != 2 || posted.Messages[1].Reasoning != tc.want || posted.Messages[1].Content != "answer" || posted.Large.String() != "9007199254740993" {
				t.Errorf("wrong replay %+v", posted)
			}
		})
	}
	// The same requested name can be rewritten by an openai-go client option.
	overridden, err := NewChatCompletionsProvider(append(testServerOptions(a), option.WithBaseURL(a.URL+"/v1"), option.WithJSONSet("model", "other"))...).WithProviderID("alpha").Model("flash")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := overridden.Respond(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if posted := <-got; posted.Model != "other" || len(posted.Messages) != 2 || posted.Messages[1].Reasoning != "" {
		t.Errorf("model override replayed the wrong thought: %+v", posted)
	}
	history[0].OfReasoning.EncryptedContent.Value = "chat_completions:flash"
	if _, err := model(a, "/v1", "alpha", "flash", "example-key").Respond(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if posted := <-got; len(posted.Messages) != 2 || posted.Messages[1].Reasoning != "" {
		t.Errorf("replayed legacy thought: %+v", posted)
	}
}

func TestChatFallbackAndRouterIsolateToolReasoning(t *testing.T) {
	var calls atomic.Int32
	a := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) > 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":{"message":"unavailable"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","reasoning_content":"origin A","tool_calls":[{"id":"c","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	}))
	defer a.Close()
	b := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []chatHistoryMessage }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if len(req.Messages) < 3 || len(req.Messages[1].Calls) != 1 || req.Messages[1].Calls[0].ID != "c" || req.Messages[1].Reasoning != "" || req.Messages[2].CallID != "c" {
			t.Errorf("cross-provider history: %+v", req.Messages)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer b.Close()
	provider := func(s *httptest.Server) agents.ModelProvider {
		return NewChatCompletionsProvider(testServerOptions(s)...)
	}
	router := agents.NewRouterProvider(map[string]agents.ModelProvider{"a": agents.NewFallbackProvider(provider(a), provider(b)), "b": provider(b)})
	tool := agents.NewTool("lookup", "read", func(context.Context, *agents.ToolContext, struct{}) (string, error) { return "ok", nil })
	opts := agents.RunOptions{Model: agents.ModelOptions{Provider: router}, Conversation: agents.ConversationOptions{Session: session.NewInMemorySession()}}
	for _, name := range []string{"a/flash", "b/flash"} {
		agent := &agents.Agent{Name: "test", Model: name, Tools: []*agents.Tool{tool}}
		res, err := agents.RunSync(t.Context(), agent, "go", opts)
		if err != nil || res.FinalOutput != "done" {
			t.Fatalf("run %s: %v %v", name, res, err)
		}
	}
}

func TestChatRejectsChainingOnFirstTurn(t *testing.T) {
	var calls atomic.Int32
	model := chatTestModel(t, func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	for _, stream := range []bool{false, true} {
		a := &agents.Agent{Name: "test", ModelImpl: model}
		opts := agents.RunOptions{Conversation: agents.ConversationOptions{UsePreviousResponseID: true}}
		var err error
		if stream {
			s, _ := agents.Run(t.Context(), a, "go", opts)
			_, err = s.Collect()
		} else {
			_, err = agents.RunSync(t.Context(), a, "go", opts)
		}
		if _, ok := errors.AsType[*agents.UserError](err); !ok || !strings.Contains(err.Error(), "previous_response_id") || calls.Load() != 0 {
			t.Fatalf("stream=%v calls=%d: %v", stream, calls.Load(), err)
		}
	}
}

func TestChatInterleavedResponsesCalls(t *testing.T) {
	var input []agents.InputItem
	for _, id := range []string{"a", "b"} {
		input = append(input, agents.InputItemsFromAssistantText("message "+id)...)
		input = append(input, mustItem(t, fmt.Sprintf(`{"type":"function_call","id":"fc_%s","call_id":%q,"name":"lookup","arguments":"{}"}`, id, id)))
	}
	for _, id := range []string{"b", "a"} {
		input = append(input, mustItem(t, fmt.Sprintf(`{"type":"function_call_output","call_id":%q,"output":"value %s"}`, id, id)))
	}
	msgs, err := chatMessages(agents.ModelRequest{Input: input}, &chatReplay{})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(msgs)
	if err != nil {
		t.Fatal(err)
	}
	var history []chatHistoryMessage
	if err := json.Unmarshal(raw, &history); err != nil || len(history) != 4 {
		t.Fatalf("history: %s %v", raw, err)
	}
	for i, id := range []string{"a", "b"} {
		msg, result := history[2*i], history[2*i+1]
		if msg.Content != "message "+id || len(msg.Calls) != 1 || msg.Calls[0].ID != id || result.CallID != id || result.Content != "value "+id {
			t.Fatalf("lost pair: %s", raw)
		}
	}
}

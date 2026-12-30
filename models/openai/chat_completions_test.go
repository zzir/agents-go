package openai

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	oai "github.com/openai/openai-go/v4"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/models/modelkit"
)

func TestChatRequestAndReplay(t *testing.T) {
	var calls atomic.Int32
	model := chatTestModel(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Trace") != "ok" || r.URL.Query().Get("version") != "next" {
			t.Error("per-request options lost")
		}
		var req struct {
			Messages []struct {
				Role      string
				Content   string
				Reasoning string                `json:"reasoning_content"`
				Calls     []struct{ ID string } `json:"tool_calls"`
				CallID    string                `json:"tool_call_id"`
			}
			Thinking struct{ Type string }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Thinking.Type != "enabled" {
			t.Errorf("request = %+v, %v", req, err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "trace")
		if calls.Add(1) == 1 {
			_, _ = io.WriteString(w, `{"id":"chat1","model":"flash-real","choices":[{"index":0,"message":{"role":"assistant","reasoning_content":"use both","content":"looking","tool_calls":[{"id":"a","type":"function","function":{"name":"lookup","arguments":"{}"}},{"id":"b","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":24,"prompt_cache_hit_tokens":16,"completion_tokens":3}}`)
			return
		}
		m := req.Messages
		if len(m) != 5 || m[0].Role != "system" || m[1].Role != "user" || m[2].Role != "assistant" || m[2].Reasoning != "use both" || m[2].Content != "looking" || len(m[2].Calls) != 2 || m[2].Calls[0].ID != "a" || m[2].Calls[1].ID != "b" || m[3].Role != "tool" || m[3].CallID != "a" || m[4].CallID != "b" {
			t.Errorf("wrong tool history: %+v", m)
		}
		_, _ = io.WriteString(w, `{"id":"chat2","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	})
	req := agents.ModelRequest{SystemInstructions: "rules", Input: agents.InputItemsFromText("ask"),
		Tools:    []*agents.Tool{{Name: "lookup"}},
		Settings: &agents.ModelSettings{ExtraHeaders: map[string]string{"X-Trace": "ok"}, ExtraQuery: map[string]string{"version": "next"}, ExtraBody: map[string]any{"thinking": map[string]string{"type": "enabled"}}}}
	resp, err := model.Respond(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Model != "flash-real" || resp.RequestID != "trace" || resp.Usage.TotalTokens != 27 || resp.Usage.InputTokensDetails.CachedTokens != 16 || len(resp.Output) != 4 {
		t.Fatalf("bad response: %+v usage=%+v", resp, resp.Usage)
	}
	in, err := agents.OutputToInput(resp.Output)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range in {
		raw, err := session.MarshalInputItem(it)
		if err != nil {
			t.Fatal(err)
		}
		if it.OfReasoning != nil {
			if fields, err := sanitizeConversationItem(raw); err != nil || fields != nil {
				t.Errorf("foreign reasoning in conversations, keep=%v err=%v", fields != nil, err)
			}
		}
		req.Input = append(req.Input, mustItem(t, string(raw)))
	}
	for _, it := range in {
		if it.OfFunctionCall == nil {
			continue
		}
		id := it.OfFunctionCall.CallID
		req.Input = append(req.Input, mustItem(t, fmt.Sprintf(`{"type":"function_call_output","call_id":%q,"output":"ok"}`, id)))
	}
	if _, err := model.Respond(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	other, err := chatMessages(req, &chatReplay{})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(other)
	if strings.Contains(string(raw), "use both") || !strings.Contains(string(raw), "looking") {
		t.Errorf("cross-model Chat input %s", raw)
	}
	native := responsesInput(req.Input)
	if len(native) != len(req.Input)-1 || req.Input[1].OfReasoning == nil {
		t.Fatal("Responses must drop Chat reasoning without changing stored history")
	}
}

func TestChatSettingsAndParts(t *testing.T) {
	m := &ChatCompletionsModel{model: "flash"}
	req := agents.ModelRequest{
		Input: []agents.InputItem{
			mustItem(t, `{"role":"developer","content":"rules"}`),
			mustItem(t, `{"role":"user","content":[{"type":"input_text","text":"look"},{"type":"input_image","image_url":"https://example.test/i","detail":"high"},{"type":"input_file","file_id":"f_1"}]}`),
		},
		Tools:        []*agents.Tool{{Name: "find", Description: "Search", Strict: true}},
		Handoffs:     []agents.Handoff{{ToolName: "transfer"}},
		OutputSchema: fakeSchema{strict: true},
		Settings: &agents.ModelSettings{
			ToolChoice: "transfer", TopLogprobs: new(int64(2)), MaxTokens: new(int64(400)),
			Store: new(false), ParallelToolCalls: new(true), Temperature: new(0.0), TopP: new(0.7),
			Reasoning: &agents.Reasoning{Effort: agents.ReasoningEffortHigh}, Verbosity: agents.VerbosityLow,
			PromptCacheKey: "cache", ServiceTier: agents.ServiceTierDefault, Metadata: map[string]string{"project": "demo"},
		},
	}
	p, err := m.buildParams(req, &chatReplay{})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]any{"model": "flash", "max_tokens": 400.0, "top_p": 0.7, "temperature": 0.0, "store": false, "parallel_tool_calls": true, "logprobs": true, "top_logprobs": 2.0, "reasoning_effort": "high", "verbosity": "low", "service_tier": "default", "prompt_cache_key": "cache"} {
		if wire[k] != v {
			t.Errorf("%s = %v, want %v", k, wire[k], v)
		}
	}
	for _, want := range []string{`"role":"developer"`, `"detail":"high"`, `"file_id":"f_1"`, `"type":"json_schema"`, `"name":"final_output"`, `"strict":true`, `"project":"demo"`, `"name":"find"`, `"name":"transfer"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("missing %s in %s", want, raw)
		}
	}
	if len(p.Tools) != 2 || p.ToolChoice.OfFunctionToolChoice.Function.Name != "transfer" {
		t.Fatal("handoff / tool choice missing")
	}
}

func TestChatRejectsUnsupportedRequests(t *testing.T) {
	p := NewChatCompletionsProvider()
	if _, err := p.Model(""); err == nil {
		t.Fatal("unconfigured model resolved")
	}
	m := chatTestModel(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected HTTP request") })
	unsupported := ChatCompletionsCapabilities().Unsupported
	for feature, req := range map[modelkit.Feature]agents.ModelRequest{
		modelkit.FeaturePreviousResponseID: {PreviousResponseID: "r"},
		modelkit.FeatureConversationID:     {ConversationID: "c"},
		modelkit.FeatureReasoningSummary:   {Settings: &agents.ModelSettings{Reasoning: &agents.Reasoning{Summary: "auto"}}},
		modelkit.FeatureResponseInclude:    {Settings: &agents.ModelSettings{ResponseInclude: []string{"anything"}}},
		modelkit.FeatureContextManagement:  {Settings: &agents.ModelSettings{ContextManagement: []agents.ContextManagement{{Type: "compaction"}}}},
		modelkit.FeatureTruncation:         {Settings: &agents.ModelSettings{Truncation: "auto"}},
	} {
		_, err := m.Respond(t.Context(), req)
		if _, ok := errors.AsType[*agents.UserError](err); !ok || !strings.Contains(err.Error(), string(feature)) || !slices.Contains(unsupported, feature) {
			t.Errorf("%s: %v", feature, err)
		}
	}
	for _, req := range []agents.ModelRequest{
		{Settings: &agents.ModelSettings{MaxTokens: new(int64(32)), ExtraBody: map[string]any{"max_completion_tokens": 64}}},
		{Input: []agents.InputItem{mustItem(t, `{"type":"item_reference","id":"i"}`)}},
		{Input: []agents.InputItem{mustItem(t, `{"type":"function_call_output","call_id":"c","output":[{"type":"input_image","image_url":"https://example.test/i"}]}`)}},
	} {
		var got error
		for _, err := range m.StreamResponse(t.Context(), req) {
			got = err
		}
		if _, ok := errors.AsType[*agents.UserError](got); !ok {
			t.Errorf("error=%v", got)
		}
	}
}

func TestChatStreamFailsBeforeCommittingCalls(t *testing.T) {
	for _, tc := range []struct {
		name, end string
		truncated bool
	}{
		{"no finish", "data: [DONE]\n\n", true},
		{"filtered", "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"content_filter\"}]}\n\n", false},
		{"stream error", "data: {\"error\":{\"message\":\"aborted\"}}\n\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := chatTestModel(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, `data: {"id":"test","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"type":"function","id":"c","function":{"name":"lookup","arguments":"{}"}}]}}]}`+"\n\n"+tc.end)
			})
			var got error
			for ev, err := range m.StreamResponse(t.Context(), agents.ModelRequest{Input: agents.InputItemsFromText("ask")}) {
				if err != nil {
					got = err
					break
				}
				if ev.Type == agents.EventResponseOutputItemDone || ev.Type == agents.EventResponseCompleted {
					t.Fatalf("premature %s", ev.Type)
				}
			}
			if got == nil || errors.Is(got, io.ErrUnexpectedEOF) != tc.truncated {
				t.Errorf("unexpected result %v", got)
			}
		})
	}
}

func TestChatNoImplicitRetry(t *testing.T) {
	var calls atomic.Int32
	m := chatTestModel(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"message":"slow down"}}`)
	})
	_, err := m.Respond(t.Context(), agents.ModelRequest{Input: agents.InputItemsFromText("hi"), Settings: &agents.ModelSettings{ExtraQuery: map[string]string{"q": "hidden"}}})
	if _, ok := errors.AsType[*oai.Error](err); !ok || !RetryableError(err) || calls.Load() != 1 || !strings.Contains(err.Error(), "slow down") || !strings.Contains(err.Error(), "/chat/completions") || strings.Contains(err.Error(), "hidden") {
		t.Errorf("calls=%d err=%v", calls.Load(), err)
	}
}

func TestChatLateReasoningAndTextAfterToolCall(t *testing.T) {
	m := chatTestModel(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"id":"late","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"lookup","arguments":"{}"}}]}}]}

data: {"id":"late","choices":[{"index":0,"delta":{"content":"ok"},"logprobs":{"content":[{"token":"ok","logprob":-1,"bytes":[111,107],"top_logprobs":[]}]}}]}

data: {"id":"late","choices":[{"index":0,"delta":{"reasoning_content":"check"},"finish_reason":"tool_calls"}]}

data: [DONE]

`)
	})
	var output []agents.OutputItem
	for e, err := range m.StreamResponse(t.Context(), agents.ModelRequest{Input: agents.InputItemsFromText("ask")}) {
		if err != nil {
			t.Fatal(err)
		}
		if e.Type == agents.EventResponseCompleted {
			output = e.AsResponseCompleted().Response.Output
		}
	}
	if len(output) != 3 || !strings.Contains(output[1].RawJSON(), `"logprob":-1`) {
		t.Fatalf("unexpected output: %+v", output)
	}
	items, err := agents.OutputToInput(output)
	if err != nil {
		t.Fatal(err)
	}
	var replay chatReplay
	messages, err := chatMessages(agents.ModelRequest{Input: items}, &replay)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(messages)
	if len(messages) != 1 || len(replay.thoughts) != 1 || replay.thoughts[0].text != "check" || replay.thoughts[0].message != 0 || !strings.Contains(string(raw), `"content":"ok"`) || !strings.Contains(string(raw), `"tool_calls"`) {
		t.Fatalf("replayed history %s", raw)
	}
	// Both immediate fallback and a restored session must strip synthetic IDs.
	restored := make([]agents.InputItem, 0, len(items))
	for _, item := range items {
		b, err := session.MarshalInputItem(item)
		if err != nil {
			t.Fatal(err)
		}
		restored = append(restored, mustItem(t, string(b)))
	}
	for _, history := range [][]agents.InputItem{items, restored} {
		before, _ := json.Marshal(history)
		params := (&ResponsesModel{model: "native"}).buildParams(agents.ModelRequest{Input: history})
		b, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		after, _ := json.Marshal(history)
		wire := string(b)
		if string(before) != string(after) || strings.Contains(wire, chatItemPrefix) || strings.Contains(wire, "logprobs") || strings.Contains(wire, "check") || !strings.Contains(wire, fmt.Sprintf(`"call_id":%q`, items[0].OfFunctionCall.CallID)) || !strings.Contains(wire, `"text":"ok"`) {
			t.Fatalf("invalid Responses fallback %s", wire)
		}
	}
}

func TestChatAbandonStream(t *testing.T) {
	m := chatTestModel(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"id":"a","choices":[{"index":0,"delta":{"reasoning_content":"why","content":"hello"},"finish_reason":"stop"}]}`+"\n\n")
	})
	for n := 1; n <= 7; n++ {
		seen := 0
		for _, err := range m.StreamResponse(t.Context(), agents.ModelRequest{Input: agents.InputItemsFromText("ask")}) {
			if err != nil {
				t.Fatal(err)
			}
			seen++
			if seen == n {
				break
			}
		}
		if seen != n {
			t.Fatalf("saw %d events, want %d", seen, n)
		}
	}
}

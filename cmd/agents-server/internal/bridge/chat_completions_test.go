package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/providers"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// A stored Chat Completions provider drives two streamed turns. The bridge
// receives normal run events and the second request carries the tool result.
func TestChatCompletionsStreamingToolRoundTrip(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost || req.URL.Path != "/v1/chat/completions" || req.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("unexpected endpoint or authentication on %s %s", req.Method, req.URL.Path)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		var body struct {
			Model    string
			Stream   bool
			Messages []struct {
				Role       string
				ToolCallID string `json:"tool_call_id"`
				Reasoning  string `json:"reasoning_content"`
				Content    json.RawMessage
			}
			Tools []json.RawMessage
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.Model != "deepseek-flash" || !body.Stream || len(body.Tools) == 0 {
			t.Errorf("invalid Chat Completions request: %+v, %v", body, err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		chunk := func(delta, finish string) {
			const data = `{"id":"call-test","object":"chat.completion.chunk","created":1,"model":"deepseek-flash","choices":[{"index":0,"delta":%s,"finish_reason":%s}]}`
			_, _ = fmt.Fprintf(w, "data: "+data+"\n\n", delta, finish)
		}
		switch calls.Add(1) {
		case 1:
			chunk(`{"role":"assistant","reasoning_content":"check"}`, "null")
			chunk(`{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{"}}]}`, "null")
			chunk(`{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]}`, `"tool_calls"`)
		case 2:
			var reasoning, result bool
			for _, m := range body.Messages {
				reasoning = reasoning || (m.Role == "assistant" && m.Reasoning == "check")
				result = result || (m.Role == "tool" && m.ToolCallID == "call_1" && string(m.Content) == `"42"`)
			}
			if !reasoning || !result {
				t.Errorf("second turn missing reasoning or tool result: %+v", body.Messages)
			}
			chunk(`{"role":"assistant","content":"done"}`, "null")
			chunk(`{}`, `"stop"`)
		default:
			t.Error("unexpected extra request")
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	old := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	defer func() { http.DefaultTransport = old }()

	ctx := t.Context()
	r := testRunner(ctx, t, testdb.New(t))
	pv := &store.Provider{OwnerID: store.LocalUserID, Name: "chat", Type: providers.TypeChatCompletions, APIKey: "test-key", BaseURL: srv.URL + "/v1"}
	if err := r.Deps.Providers.Create(ctx, pv); err != nil {
		t.Fatal(err)
	}
	cfg := &store.AgentConfig{OwnerID: pv.OwnerID, Name: "agent", ProviderID: pv.ID, Model: "deepseek-flash", Behavior: store.BehaviorGroup{MaxTurns: 2}}
	if err := r.Deps.AgentConfigs.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	built, err := r.BuildFullAgent(ctx, cfg.ID, "", cfg.OwnerID)
	if err != nil {
		t.Fatal(err)
	}
	defer built.Release()
	if built.ProviderType != providers.TypeChatCompletions || built.Provider == nil {
		t.Fatalf("provider = %q, %T", built.ProviderType, built.Provider)
	}
	built.Agent.Tools = append(built.Agent.Tools, agents.NewTool("lookup", "Look up the answer", func(context.Context, *agents.ToolContext, struct{}) (string, error) {
		return "42", nil
	}))
	entries := store.NewEntryStoreFor(r.db, session.Direct(store.NewID()))
	runID := store.NewID()
	entries.SetRunID(runID)
	entries.SetModel(cfg.Model)
	entries.SetProviderID(cfg.ProviderID)
	opts := runOptionsFor(built, session.NewSession(entries), built.Provider, nil, nil, nil, agents.ContextBudget{})
	stream, _ := agents.Run(ctx, built.Agent, "look it up", opts)
	var events []string
	res, err := r.drainStream(stream, runID, func(kind string, _ any) { events = append(events, kind) }, &streamedPartial{}, built.AgentIDs)
	if err != nil || res == nil || res.FinalOutput != "done" || calls.Load() != 2 {
		t.Fatalf("result = %+v, error = %v, requests = %d", res, err, calls.Load())
	}
	for _, kind := range []string{protocol.EventRunReasoning, protocol.EventRunReasoningItem, protocol.EventRunToolCall, protocol.EventRunToolResult, protocol.EventRunStep, protocol.EventRunMessage} {
		if !slices.Contains(events, kind) {
			t.Errorf("missing %s in %v", kind, events)
		}
	}
}

func TestChatCompletionsFallbackModelPin(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Model       string
			Stream      bool
			Temperature float64
			Limit       int `json:"max_completion_tokens"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Error(err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		// Only the middle attempt has a pinned model. The next fallback
		// must still inherit the primary's body override.
		i := calls.Add(1) - 1
		attempt := i % 3
		wantModel := []string{"actual", "backup", "actual"}[attempt]
		wantPath := []string{"/primary", "/pinned", "/inherited"}[attempt] + "/chat/completions"
		if req.URL.Path != wantPath || body.Model != wantModel || body.Stream != (i >= 3) || body.Temperature != 0.5 || body.Limit != 64 {
			t.Errorf("attempt %d: got %s %+v, want %s with model %s", i, req.URL.Path, body, wantPath, wantModel)
		}
		w.Header().Set("Content-Type", "application/json")
		if attempt < 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, `{"error":{"message":"unavailable"}}`)
			return
		}
		if body.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, `data: {"object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"answer"},"finish_reason":"stop"}]}

data: [DONE]

`)
			return
		}
		_, _ = fmt.Fprint(w, `{"object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	old := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	defer func() { http.DefaultTransport = old }()

	ctx := t.Context()
	r := testRunner(ctx, t, testdb.New(t))
	provider := func(name string) string {
		t.Helper()
		pv := &store.Provider{OwnerID: store.LocalUserID, Name: name, Scope: store.ScopePrivate, Type: providers.TypeChatCompletions, APIKey: "test", BaseURL: srv.URL + "/" + name}
		if err := r.Deps.Providers.Create(ctx, pv); err != nil {
			t.Fatal(err)
		}
		return pv.ID
	}
	ac := &store.AgentConfig{
		OwnerID: store.LocalUserID, Name: "agent", Scope: store.ScopePrivate, Model: "alias", ProviderID: provider("primary"),
		ModelSettings: `{"temperature":0.5,"extra_body":{"model":"actual","max_completion_tokens":64}}`,
	}
	ac.Resilience.FallbackModels = store.FallbackModels{{ProviderID: provider("pinned"), Model: "backup"}, {ProviderID: provider("inherited")}}
	spec, err := DecodeAgentSpec(ac)
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := resolveProvider(ctx, r.Deps, ac, spec)
	if err != nil {
		t.Fatal(err)
	}
	m, err := p.Model(ac.Model)
	if err != nil {
		t.Fatal(err)
	}
	req := agents.ModelRequest{SystemInstructions: "reply", Settings: spec.ModelSettings}
	if _, err := m.Respond(ctx, req); err != nil {
		t.Fatal(err)
	}
	for _, err := range m.StreamResponse(ctx, req) {
		if err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 6 || req.Settings.ExtraBody["model"] != "actual" {
		t.Fatalf("calls = %d, shared settings = %v", calls.Load(), req.Settings.ExtraBody)
	}
}

package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge/bridgetest"
	"github.com/zzir/agents-go/cmd/agents-server/internal/providers"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// Replay replaces saved settings when the editor supplies a JSON object.
// Provider-specific body fields may change, HTTP options stay server-owned.
func TestPlaygroundChatCompletionsSettings(t *testing.T) {
	bodies := make(chan map[string]any, 3)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" || r.URL.RawQuery != "" ||
			r.Header.Get("Authorization") != "Bearer test-key" || r.Header.Get("X-Override") != "" {
			t.Error("unexpected request endpoint, query or headers")
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		bodies <- body
		if body["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			const chunk = `{"id":"chat-test","object":"chat.completion.chunk","created":1,"model":"deepseek-flash","choices":[{"index":0,"delta":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"chat-test","object":"chat.completion","model":"deepseek-flash","choices":[{"index":0,"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	old := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	defer func() { http.DefaultTransport = old }()

	r := bridgetest.NewRunner(t, testdb.New(t))
	pv := &store.Provider{OwnerID: store.LocalUserID, Name: "chat", Type: providers.TypeChatCompletions, APIKey: "test-key", BaseURL: srv.URL + "/v1"}
	if err := r.Deps.Providers.Create(t.Context(), pv); err != nil {
		t.Fatal(err)
	}
	cfg := &store.AgentConfig{OwnerID: pv.OwnerID, Name: "agent", ProviderID: pv.ID, Model: "deepseek-flash",
		Behavior:      store.BehaviorGroup{Subagents: true},
		ModelSettings: `{"temperature":0.5,"extra_body":{"max_completion_tokens":64}}`}
	if err := r.Deps.AgentConfigs.Create(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	span := tracedChatGeneration(t, r, cfg)
	original := <-bodies
	var tools []playgroundTool
	if err := json.Unmarshal(span["tools"], &tools); err != nil {
		t.Fatal(err)
	}
	if original["max_completion_tokens"] != 64.0 || !slices.ContainsFunc(tools, func(tool playgroundTool) bool { return tool.Strict }) {
		t.Fatalf("missing limit or strict tools on the original generation: %v", original)
	}

	e := newTestEngine()
	e.POST("/playground/generate", wrap(NewPlaygroundHandler(r).Generate))
	for _, tc := range []struct {
		settings            string
		tokens, temperature any
	}{
		{"", 64.0, 0.5},
		{`,"stream":true,"model_settings":` + string(span["model_settings"]), 64.0, 0.5},
		{`,"model_settings":{"temperature":0,"extra_body":{"max_completion_tokens":32}}`, 32.0, 0.0},
		{`,"model_settings":{}`, nil, nil},
	} {
		payload := fmt.Sprintf(`{"agent_config_id":%q,"input_items":%s,"tools":%s%s}`, cfg.ID, span["input"], span["tools"], tc.settings)
		rec := doJSON(t, e, http.MethodPost, "/playground/generate", payload)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "done") {
			t.Fatalf("generation: %d %s", rec.Code, rec.Body.String())
		}
		body := <-bodies
		if !reflect.DeepEqual(body["tools"], original["tools"]) {
			t.Errorf("replay changed tool schemas: %v", body["tools"])
		}
		if body["temperature"] != tc.temperature || body["max_completion_tokens"] != tc.tokens || body["extra_body"] != nil {
			t.Errorf("settings %q sent body %v", tc.settings, body)
		}
	}
	for _, option := range []string{`"extra_headers":{"X-Override":"x"}`, `"extra_query":{"override":"x"}`, `"base_url":"https://example.invalid"`} {
		payload := fmt.Sprintf(`{"agent_config_id":%q,"input_items":%s,"model_settings":{%s}}`, cfg.ID, span["input"], option)
		rec := doJSON(t, e, http.MethodPost, "/playground/generate", payload)
		if rec.Code != http.StatusBadRequest || len(bodies) != 0 {
			t.Fatalf("transport override %s reached model or returned %d", option, rec.Code)
		}
	}
}

// Use the stored generation as the Replay dialog would, including the settings
// and schemas that passed through the SDK and the trace payload store.
func tracedChatGeneration(t *testing.T, r *bridge.Runner, cfg *store.AgentConfig) map[string]json.RawMessage {
	t.Helper()
	sess := &store.Session{OwnerID: cfg.OwnerID, ID: store.NewID(), Name: "chat"}
	if err := r.Deps.Sessions.Create(t.Context(), sess); err != nil {
		t.Fatal(err)
	}
	done := make(chan *bridge.RunOutcome, 1)
	if _, err := r.StartRun(sess.ID, cfg.ID, "", bridge.TextInput("hello"), func(o *bridge.RunOutcome) { done <- o }); err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-done:
		if out.ErrCode != "" {
			t.Fatalf("run: %+v", out)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run timed out")
	}
	rows, err := r.Deps.Traces.ListBySession(t.Context(), sess.ID, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Detail == "generation" {
			var span map[string]json.RawMessage
			if err := json.Unmarshal([]byte(row.Data), &span); err != nil {
				t.Fatal(err)
			}
			return span
		}
	}
	t.Fatal("generation missing from trace")
	return nil
}

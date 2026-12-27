package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestDecisionProtocols(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		var in map[string]any
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer sample" || in["model"] != "test" || len(in) != 3 {
			t.Error("unexpected request")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/decisions":
			if in["input"] != "data" {
				t.Error("missing input")
			}
			_, _ = w.Write([]byte(`{"answers":[{"name":"review","type":"choice","choice":"allow","confidence":0.6,"probabilities":[{"value":"allow","probability":0.8},{"value":"block","probability":0.2}]}],"usage":{"input_tokens":20,"output_tokens":0}}`))
		case "/compatible-mode/v1/systemone":
			q, _ := in["questions"].(map[string]any)
			review, _ := q["review"].(map[string]any)
			criteria, _ := review["criteria"].(map[string]any)
			if in["state"] != "data" || review["instructions"] != "policy" || review["type"] != "choice" || criteria["allow"] != "ok" || criteria["block"] != "stop" {
				t.Error("missing System One choice")
			}
			_, _ = w.Write([]byte(`{"answers":{"review":{"type":"choice","choice":"allow","confidence":0.6,"probabilities":{"allow":0.8,"block":0.2}}},"usage":{"input_tokens":20}}`))
		case "/invalid/systemone":
			_, _ = w.Write([]byte(`{"answers":{"review":{"type":"choice","choice":"allow","confidence":1,"probabilities":{"allow":0.3,"block":0.7}}},"usage":{"input_tokens":20,"output_tokens":0}}`))
		case "/invalid/decisions":
			_, _ = w.Write([]byte(`{"answers":[],"usage":{"input_tokens":20,"output_tokens":0}}`))
		case "/duplicate/systemone":
			_, _ = w.Write([]byte(`{"answers":{"review":{"type":"choice","choice":"block","choice":"allow","confidence":1,"probabilities":{"allow":1,"block":0}}}}`))
		case "/case/systemone":
			_, _ = w.Write([]byte(`{"answers":{"review":{"type":"choice","choice":"block","Choice":"allow","confidence":1,"probabilities":{"allow":1,"block":0}}}}`))
		case "/redirect/systemone":
			http.Redirect(w, r, "/compatible-mode/v1/systemone", http.StatusTemporaryRedirect)
		default:
			t.Errorf("unexpected endpoint %q", r.URL.Path)
		}
	}))
	old := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	t.Cleanup(func() { srv.Close(); http.DefaultTransport = old })
	choices := []Choice{{"allow", "ok"}, {"block", "stop"}}
	p := store.Provider{APIKey: "sample"}
	for _, tc := range []struct {
		typ, path string
		ok        bool
	}{
		{TypeOpenAI, "/v1", true}, {TypeSystemOne, "/compatible-mode/v1/", true}, {TypeSystemOne, "/invalid", false}, {TypeOpenAI, "/invalid", false},
		{TypeSystemOne, "/duplicate", false}, {TypeSystemOne, "/case", false}, {TypeSystemOne, "/redirect", false},
	} {
		p.Type, p.BaseURL = tc.typ, srv.URL+tc.path
		d, err := Decide(t.Context(), p, "test", "data", "policy", choices)
		if tc.ok != (err == nil) {
			t.Fatalf("%s: %v", tc.path, err)
		}
		if !tc.ok {
			if d.Choice != "" || d.Confidence != nil || d.Probabilities != nil {
				t.Errorf("returned an invalid verdict: %+v", d)
			}
			if tc.path == "/invalid" && (d.InputTokens == nil || *d.InputTokens != 20 || d.OutputTokens == nil || *d.OutputTokens != 0) {
				t.Errorf("lost reported usage: %+v", d)
			}
			continue
		}
		if d.Choice != "allow" || d.InputTokens == nil || *d.InputTokens != 20 || d.Confidence == nil || *d.Confidence != 0.6 || (tc.typ == TypeSystemOne) != (d.OutputTokens == nil) {
			t.Fatalf("result: %+v", d)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Decide(ctx, p, "test", "data", "policy", choices); err == nil || hits.Load() != 7 {
		t.Fatal("canceled, retried or redirected a request")
	}
}

func TestDecisionDestination(t *testing.T) {
	for _, p := range []store.Provider{
		{Type: TypeChatCompletions, APIKey: "sample"}, {Type: TypeOpenAI}, {Type: TypeOpenAI, AuthMode: AuthModeChatGPTLogin, APIKey: "sample"},
		{Type: TypeSystemOne, APIKey: "sample"}, {Type: TypeSystemOne, APIKey: "sample", BaseURL: "http://example.org"},
		{APIKey: "sample", BaseURL: "https://example.org/v1?secret=1"}, {APIKey: "sample", BaseURL: "https://example.org/v1/decisions"},
	} {
		if ValidateDecision(p) == nil {
			t.Error("accepted incompatible provider")
		}
	}
}

package bridge

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/providers"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// Count requests through the resolved provider, including SDK error wrapping.
func TestProviderRetryClassification(t *testing.T) {
	db := testdb.New(t)
	deps := testDeps(t, db)
	for _, tc := range []struct {
		name       string
		backend    string
		status     int
		retryAfter string
		disabled   bool
		want       int32
	}{
		{"invalid input", "", 400, "", false, 1},
		{"rate limit", "", 429, "", false, 2},
		{"retry after above cap", "", 429, "60", false, 1},
		{"unavailable", "", 503, "", false, 2},
		{"truncated stream", "", 200, "", false, 2},
		{"disabled", "", 503, "", true, 1},
		{"invalid chat request", providers.TypeChatCompletions, 400, "", false, 1},
		{"chat unavailable", providers.TypeChatCompletions, 503, "", false, 2},
		{"chat retry after above cap", providers.TypeChatCompletions, 429, "60", false, 1},
		{"truncated chat stream", providers.TypeChatCompletions, 200, "", false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				if tc.status == http.StatusOK {
					w.Header().Set("Content-Type", "text/event-stream")
					return // EOF before any output
				}
				if tc.retryAfter != "" {
					w.Header().Set("Retry-After", tc.retryAfter)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				if tc.status == http.StatusBadRequest {
					_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","message":"Invalid input[1].id"}}`)
				} else {
					_, _ = io.WriteString(w, `{"error":{"message":"temporarily unavailable"}}`)
				}
			}))
			defer srv.Close()
			oldTransport := http.DefaultTransport
			http.DefaultTransport = srv.Client().Transport
			defer func() { http.DefaultTransport = oldTransport }()

			pv := &store.Provider{Type: tc.backend, Name: tc.name, OwnerID: store.LocalUserID,
				Scope: store.ScopeGlobal, APIKey: "test", BaseURL: srv.URL}
			if err := deps.Providers.Create(t.Context(), pv); err != nil {
				t.Fatal(err)
			}
			ac := &store.AgentConfig{OwnerID: store.LocalUserID, Model: "test", ProviderID: pv.ID,
				Resilience: store.ResilienceGroup{RetryEnabled: !tc.disabled, RetryPolicy: `{"max_attempts":2,"base_delay_ms":1}`}}
			spec, err := DecodeAgentSpec(ac)
			if err != nil {
				t.Fatal(err)
			}
			p, _, err := resolveProvider(t.Context(), deps, ac, spec)
			if err != nil {
				t.Fatal(err)
			}
			m, err := p.Model(ac.Model)
			if err != nil {
				t.Fatal(err)
			}
			req := agents.ModelRequest{Input: agents.InputItemsFromText("test")}
			var streamErr error
			for _, err := range m.StreamResponse(t.Context(), req) {
				streamErr = err
			}
			if streamErr == nil || calls.Load() != tc.want {
				t.Fatalf("got %d requests and error %v, want %d requests and an error", calls.Load(), streamErr, tc.want)
			}
		})
	}
}

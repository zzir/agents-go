package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// Provider rows can point at the same gateway. Rebuilding the provider with a
// renamed model alias must retain only that row's reasoning and every wire ID.
func TestChatProviderReplayAfterRebuild(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string
			Messages []struct {
				Role    string
				Thought string                `json:"reasoning_content"`
				Calls   []struct{ ID string } `json:"tool_calls"`
				CallID  string                `json:"tool_call_id"`
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != "actual" {
			t.Errorf("request %v %v", req, err)
		}
		n := requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n <= 2 {
			_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","reasoning_content":"thought %d","tool_calls":[{"id":"c","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`, n)
			return
		}
		if len(req.Messages) < 5 {
			t.Errorf("missing messages: %+v", req.Messages)
		} else {
			for i := range 2 {
				msg, out := req.Messages[2*i+1], req.Messages[2*i+2]
				want := fmt.Sprintf("thought %d", i+1)
				if n == 5 {
					want = ""
				}
				if msg.Thought != want || len(msg.Calls) != 1 || msg.Calls[0].ID != "c" || out.CallID != "c" || out.Role != "tool" {
					t.Errorf("request %d, pair %d: %+v %+v", n, i, msg, out)
				}
			}
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	old := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	defer func() { http.DefaultTransport = old }()
	db := testdb.New(t)
	ref := session.Direct(store.NewID())
	def, err := DefFor(TypeChatCompletions)
	if err != nil {
		t.Fatal(err)
	}
	tool := agents.NewTool("lookup", "read", func(context.Context, *agents.ToolContext, struct{}) (string, error) { return "ok", nil })
	for i, id := range []string{"one", "one", "two", "one"} {
		// Image and text transports share the same history across provider switches.
		build := def.BuildForProvider
		if i == 0 || i == 2 {
			build = def.BuildForImage
		}
		provider := build(id, "test", srv.URL+"/v1", nil)
		a := &agents.Agent{Name: "test", Model: "actual", Tools: []*agents.Tool{tool}}
		if i == 0 {
			a.Model = "previous"
			a.ModelSettings = &agents.ModelSettings{ExtraBody: map[string]any{"model": "actual"}}
		}
		es := store.NewEntryStoreFor(db, ref)
		es.SetRunID(store.NewID())
		es.SetModel(a.Model)
		es.SetProviderID(id)
		_, err := agents.RunSync(t.Context(), a, "go", agents.RunOptions{Model: agents.ModelOptions{Provider: provider}, Conversation: agents.ConversationOptions{Session: session.NewSession(es)}})
		if err != nil {
			t.Fatal(err)
		}
	}
	if requests.Load() != 6 {
		t.Fatalf("requests=%d", requests.Load())
	}
}
